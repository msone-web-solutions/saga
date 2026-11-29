package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Anbindung an andere Systeme: Webhooks (Chat, eigene Dienste) und Spiegel (Push nach
// GitHub/GitLab). Beides legen nur Admins an – ein Webhook ist eine Anfrage, die der
// Server in fremde Netze schickt.

type Webhook struct {
	ID         string    `json:"id"`
	Repo       string    `json:"repo"`
	URL        string    `json:"url"`
	Ereignisse []string  `json:"ereignisse"` // push, pipeline, job, deploy, mr, land; leer = alle
	Format     string    `json:"format"`     // json oder chat (Slack/Mattermost/Teams: {"text": …})
	Schluessel string    `json:"-"`          // HMAC-Schlüssel, verschlüsselt in SchluesselEnc
	Enc        string    `json:"schluessel_enc,omitempty"`
	Von        string    `json:"von"`
	Letzte     time.Time `json:"letzte,omitzero"`
	Status     string    `json:"status,omitempty"` // letzte Zustellung
}

type Spiegel struct {
	ID       string    `json:"id"`
	Repo     string    `json:"repo"`
	URL      string    `json:"url"`
	Alle     bool      `json:"alle_branches"` // sonst main und Tags
	Benutzer string    `json:"benutzer,omitempty"`
	Enc      string    `json:"token_enc,omitempty"`
	Von      string    `json:"von"`
	Letzte   time.Time `json:"letzte,omitzero"`
	Status   string    `json:"status,omitempty"`
}

var webhookEreignisse = []string{"push", "pipeline", "job", "deploy", "mr", "land", "zeitplan"}

// spiegelDateiErlaubt: nur Tests spiegeln in lokale Ordner (file://).
var spiegelDateiErlaubt = false

func (s *Server) schutz(klar string, repo, art string) (string, error) {
	k, err := s.geheimnisse.schluessel(true)
	if err != nil {
		return "", err
	}
	e := geheimEintrag{Repo: repo, Name: art}
	if err := verschluesseln(k, &e, []byte(klar)); err != nil {
		return "", err
	}
	return e.Wert, nil
}

func (s *Server) entschuetzen(enc, repo, art string) string {
	if enc == "" {
		return ""
	}
	k, err := s.geheimnisse.schluessel(false)
	if err != nil {
		return ""
	}
	v, _ := entschluesseln(k, geheimEintrag{Repo: repo, Name: art, Wert: enc})
	return v
}

// ---------- Zustellung ----------

type zustellung struct {
	hook  *Webhook
	daten []byte
	typ   string
}

// melden: von publish für jedes Ereignis mit Repo aufgerufen (unter s.mu).
func (s *Server) melden(ev Event) {
	if ev.Repo == "" || s.zustellungen == nil {
		return
	}
	for _, h := range s.webhooks {
		if h.Repo != ev.Repo || (len(h.Ereignisse) > 0 && !slices.Contains(h.Ereignisse, ev.Type)) {
			continue
		}
		var b []byte
		if h.Format == "chat" {
			b, _ = json.Marshal(map[string]string{"text": fmt.Sprintf("[%s] %s", ev.Repo, ev.Text)})
		} else {
			b, _ = json.Marshal(map[string]any{"ereignis": ev.Type, "repo": ev.Repo, "text": ev.Text, "zeit": ev.Time, "seq": ev.Seq})
		}
		select {
		case s.zustellungen <- zustellung{hook: h, daten: b, typ: ev.Type}:
		default: // Warteschlange voll: lieber ein Ereignis verlieren als den Server blockieren
		}
	}
	if ev.Type == "land" || ev.Type == "push" {
		for _, sp := range s.spiegel {
			if sp.Repo == ev.Repo {
				select {
				case s.spiegelSchub <- sp.ID:
				default:
				}
			}
		}
	}
}

func (s *Server) zusteller() {
	for z := range s.zustellungen {
		s.mu.Lock()
		schluessel := s.entschuetzen(z.hook.Enc, z.hook.Repo, "webhook:"+z.hook.ID)
		ziel := z.hook.URL
		s.mu.Unlock()
		// Signiert wird "<Zeit>.<Inhalt>": Der Empfänger kann alte Zustellungen ablehnen.
		zeit := strconv.FormatInt(time.Now().Unix(), 10)
		mac := hmac.New(sha256.New, []byte(schluessel))
		mac.Write([]byte(zeit + "."))
		mac.Write(z.daten)
		status := ""
		for versuch, pause := 0, time.Second; versuch < 3; versuch, pause = versuch+1, pause*4 {
			req, _ := http.NewRequest(http.MethodPost, ziel, bytes.NewReader(z.daten))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", "Saga-Webhook")
			req.Header.Set("X-Saga-Ereignis", z.typ)
			req.Header.Set("X-Saga-Zeit", zeit)
			req.Header.Set("X-Saga-Signatur", "sha256="+hex.EncodeToString(mac.Sum(nil)))
			resp, err := webhookClient.Do(req)
			if err == nil {
				resp.Body.Close()
				status = fmt.Sprintf("HTTP %d", resp.StatusCode)
				if resp.StatusCode < 300 {
					break
				}
			} else {
				status = "Fehler: " + err.Error()
			}
			time.Sleep(pause)
		}
		s.mu.Lock()
		z.hook.Letzte, z.hook.Status = time.Now(), status
		s.markDirty()
		s.mu.Unlock()
	}
}

func (s *Server) spiegler() {
	for id := range s.spiegelSchub {
		time.Sleep(time.Second) // mehrere Ereignisse kurz hintereinander zusammenfassen
		for len(s.spiegelSchub) > 0 {
			<-s.spiegelSchub
		}
		s.mu.Lock()
		var sp *Spiegel
		for _, x := range s.spiegel {
			if x.ID == id {
				sp = x
			}
		}
		if sp == nil {
			s.mu.Unlock()
			continue
		}
		cp := *sp
		token := s.entschuetzen(sp.Enc, sp.Repo, "spiegel:"+sp.ID)
		s.mu.Unlock()
		status := s.spiegelSchieben(cp, token)
		s.mu.Lock()
		sp.Letzte, sp.Status = time.Now(), status
		if status != "ok" {
			s.publish("spiegel", "", fmt.Sprintf("Spiegel %s von %s nach %s: %s", sp.ID, sp.Repo, nurHost(sp.URL), status))
		}
		s.markDirty()
		s.mu.Unlock()
	}
}

func (s *Server) spiegelSchieben(sp Spiegel, token string) string {
	specs := []string{"+refs/heads/main:refs/heads/main", "+refs/tags/*:refs/tags/*"}
	if sp.Alle {
		specs = []string{"+refs/heads/*:refs/heads/*", "+refs/tags/*:refs/tags/*"}
	}
	konf, err := gitZiel(context.Background(), sp.URL)
	if err != nil {
		return "Fehler: " + err.Error()
	}
	args := append([]string{"-C", s.repoDir(sp.Repo), "push", "--porcelain", sp.URL}, specs...)
	c := exec.Command("git", args...)
	if token != "" {
		// Zugangsdaten über die Umgebung, nie in der Befehlszeile.
		auth := base64.StdEncoding.EncodeToString([]byte(sp.Benutzer + ":" + token))
		konf = append(konf, [2]string{"http.extraHeader", "Authorization: Basic " + auth})
	}
	c.Env = append(append(ohneProxyUmgebung(c.Environ()), "GIT_TERMINAL_PROMPT=0"), gitKonfigEnv(konf)...)
	out, err := c.CombinedOutput()
	if err != nil {
		t := strings.TrimSpace(string(out))
		if token != "" {
			t = strings.ReplaceAll(t, token, "[maskiert]")
		}
		if len(t) > 300 {
			t = t[:300]
		}
		return "Fehler: " + t
	}
	return "ok"
}

// ---------- API (nur admin) ----------

// nurHost: Webhook- und Spiegel-Adressen enthalten oft selbst ein Geheimnis im Pfad –
// in Ereignissen, die jeder Leser sieht, steht nur der Host.
func nurHost(u string) string {
	if p, err := url.Parse(u); err == nil && p.Host != "" {
		return p.Scheme + "://" + p.Host + "/…"
	}
	return "…"
}

// klartextMitToken: Zugangsdaten gehen nie unverschlüsselt übers Netz (http nur
// ohne Token oder zum eigenen Rechner).
func klartextMitToken(u, token string) bool {
	p, err := url.Parse(u)
	if err != nil || token == "" || p.Scheme != "http" {
		return false
	}
	ip := net.ParseIP(p.Hostname())
	return !(p.Hostname() == "localhost" || (ip != nil && ip.IsLoopback()))
}

func zielErlaubt(u string, spiegel bool) bool {
	p, err := url.Parse(u)
	if err != nil {
		return false
	}
	switch p.Scheme {
	case "https", "http":
		return p.Host != "" && p.User == nil
	case "ssh":
		return spiegel && p.Host != ""
	case "file":
		return spiegel && spiegelDateiErlaubt
	}
	return false
}

func (s *Server) apiAnbindung(w http.ResponseWriter, r *http.Request) {
	if !hatRolle(r, "admin") {
		http.Error(w, "nur mit Rolle admin", http.StatusForbidden)
		return
	}
	repo, ok := s.repoFromPath(w, r)
	if !ok {
		return
	}
	art := r.PathValue("art")
	if r.Method == http.MethodGet {
		s.mu.Lock()
		defer s.mu.Unlock()
		if art == "webhooks" {
			out := []Webhook{}
			for _, h := range s.webhooks {
				if h.Repo == repo {
					out = append(out, *h)
				}
			}
			writeJSON(w, out)
		} else {
			out := []Spiegel{}
			for _, sp := range s.spiegel {
				if sp.Repo == repo {
					out = append(out, *sp)
				}
			}
			writeJSON(w, out)
		}
		return
	}
	var in struct {
		URL        string   `json:"url"`
		Ereignisse []string `json:"ereignisse"`
		Format     string   `json:"format"`
		Alle       bool     `json:"alle_branches"`
		Benutzer   string   `json:"benutzer"`
		Token      string   `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		http.Error(w, "JSON erwartet", 400)
		return
	}
	if klartextMitToken(in.URL, in.Token) {
		http.Error(w, "mit Token nur https oder ssh", 422)
		return
	}
	if !zielErlaubt(in.URL, art == "spiegel") {
		http.Error(w, "url nicht erlaubt (https, beim Spiegel auch ssh; keine Zugangsdaten in der URL)", 422)
		return
	}
	if _, err := gitZiel(r.Context(), in.URL); err != nil {
		http.Error(w, err.Error(), 422)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch art {
	case "webhooks":
		for _, e := range in.Ereignisse {
			if !slices.Contains(webhookEreignisse, e) {
				http.Error(w, "unbekanntes Ereignis "+e, 422)
				return
			}
		}
		if in.Format != "chat" {
			in.Format = "json"
		}
		h := &Webhook{ID: s.newID("w"), Repo: repo, URL: in.URL, Ereignisse: in.Ereignisse, Format: in.Format, Von: wer(r)}
		h.Schluessel = zufall(24)
		enc, err := s.schutz(h.Schluessel, repo, "webhook:"+h.ID)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		h.Enc = enc
		s.webhooks = append(s.webhooks, h)
		s.publish("repo", repo, fmt.Sprintf("%s legt Webhook %s an (%s)", h.Von, h.ID, nurHost(h.URL)))
		s.markDirty()
		// Den Schlüssel zum Prüfen der Signatur sieht man genau einmal.
		writeJSON(w, map[string]any{"webhook": h, "schluessel": h.Schluessel})
	case "spiegel":
		sp := &Spiegel{ID: s.newID("s"), Repo: repo, URL: in.URL, Alle: in.Alle, Benutzer: in.Benutzer, Von: wer(r)}
		if in.Token != "" {
			enc, err := s.schutz(in.Token, repo, "spiegel:"+sp.ID)
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			sp.Enc = enc
			if sp.Benutzer == "" {
				sp.Benutzer = "oauth2"
			}
		}
		s.spiegel = append(s.spiegel, sp)
		s.publish("repo", repo, fmt.Sprintf("%s legt Spiegel %s an (%s)", sp.Von, sp.ID, nurHost(sp.URL)))
		s.markDirty()
		select {
		case s.spiegelSchub <- sp.ID:
		default:
		}
		writeJSON(w, sp)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) apiAnbindungLoeschen(w http.ResponseWriter, r *http.Request) {
	if !hatRolle(r, "admin") {
		http.Error(w, "nur mit Rolle admin", http.StatusForbidden)
		return
	}
	id := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.webhooks) + len(s.spiegel)
	s.webhooks = slices.DeleteFunc(s.webhooks, func(h *Webhook) bool { return h.ID == id })
	s.spiegel = slices.DeleteFunc(s.spiegel, func(sp *Spiegel) bool { return sp.ID == id })
	if len(s.webhooks)+len(s.spiegel) == n {
		http.NotFound(w, r)
		return
	}
	s.markDirty()
	w.WriteHeader(http.StatusNoContent)
}
