package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Zeitpläne (GitLab: Pipeline schedules) und Läufe per Hand (GitLab: Run pipeline).
// Beide starten einen Lauf für die Spitze eines Branches, mit eigenen Variablen;
// CI_PIPELINE_SOURCE ist schedule bzw. web, rules können darauf reagieren.

type Zeitplan struct {
	ID          string            `json:"id"`
	Repo        string            `json:"repo"`
	Ref         string            `json:"ref"`
	Cron        string            `json:"cron"`
	Text        string            `json:"text,omitempty"`
	Variablen   map[string]string `json:"variablen,omitempty"`
	Aktiv       bool              `json:"aktiv"`
	Von         string            `json:"von,omitempty"`
	Letzter     *time.Time        `json:"letzter,omitempty"`
	LetzterLauf string            `json:"letzter_lauf,omitempty"`
	Naechster   *time.Time        `json:"naechster,omitempty"` // nur in Antworten
}

// ---------- Cron ----------

type cronAusdruck struct {
	min, std, tag, mon, wtag map[int]bool
	tagFrei, wtagFrei        bool // * im Feld
}

func cronFeld(f string, lo, hi int) (map[int]bool, bool, error) {
	out := map[int]bool{}
	for _, teil := range strings.Split(f, ",") {
		schritt := 1
		if a, b, ok := strings.Cut(teil, "/"); ok {
			n, err := strconv.Atoi(b)
			if err != nil || n < 1 {
				return nil, false, fmt.Errorf("Schritt %q", b)
			}
			teil, schritt = a, n
		}
		von, bis := lo, hi
		switch {
		case teil == "*":
		case strings.Contains(teil, "-"):
			a, b, _ := strings.Cut(teil, "-")
			x, e1 := strconv.Atoi(a)
			y, e2 := strconv.Atoi(b)
			if e1 != nil || e2 != nil || x > y {
				return nil, false, fmt.Errorf("Bereich %q", teil)
			}
			von, bis = x, y
		default:
			x, err := strconv.Atoi(teil)
			if err != nil {
				return nil, false, fmt.Errorf("Wert %q", teil)
			}
			von, bis = x, x
			if schritt > 1 {
				bis = hi
			}
		}
		if von < lo || bis > hi {
			return nil, false, fmt.Errorf("%q außerhalb %d–%d", teil, lo, hi)
		}
		for i := von; i <= bis; i += schritt {
			out[i] = true
		}
	}
	return out, f == "*", nil
}

func parseCron(s string) (*cronAusdruck, error) {
	f := strings.Fields(s)
	if len(f) != 5 {
		return nil, fmt.Errorf("cron braucht 5 Felder (Minute Stunde Tag Monat Wochentag), z. B. \"0 3 * * 1-5\"")
	}
	c := &cronAusdruck{}
	var err error
	if c.min, _, err = cronFeld(f[0], 0, 59); err != nil {
		return nil, fmt.Errorf("Minute: %v", err)
	}
	if c.std, _, err = cronFeld(f[1], 0, 23); err != nil {
		return nil, fmt.Errorf("Stunde: %v", err)
	}
	if c.tag, c.tagFrei, err = cronFeld(f[2], 1, 31); err != nil {
		return nil, fmt.Errorf("Tag: %v", err)
	}
	if c.mon, _, err = cronFeld(f[3], 1, 12); err != nil {
		return nil, fmt.Errorf("Monat: %v", err)
	}
	if c.wtag, c.wtagFrei, err = cronFeld(f[4], 0, 7); err != nil {
		return nil, fmt.Errorf("Wochentag: %v", err)
	}
	if c.wtag[7] {
		c.wtag[0] = true
	}
	return c, nil
}

// passt: wie cron – sind Tag und Wochentag beide eingeschränkt, reicht einer.
func (c *cronAusdruck) passt(t time.Time) bool {
	if !c.min[t.Minute()] || !c.std[t.Hour()] || !c.mon[int(t.Month())] {
		return false
	}
	tag, wtag := c.tag[t.Day()], c.wtag[int(t.Weekday())]
	switch {
	case c.tagFrei && c.wtagFrei:
		return true
	case c.tagFrei:
		return wtag
	case c.wtagFrei:
		return tag
	}
	return tag || wtag
}

func (c *cronAusdruck) naechster(ab time.Time) time.Time {
	t := ab.Truncate(time.Minute).Add(time.Minute)
	for i := 0; i < 366*24*60; i++ {
		if c.passt(t) {
			return t
		}
		t = t.Add(time.Minute)
	}
	return time.Time{}
}

// ---------- Server ----------

// zeitplanTakt prüft jede Minute die Zeitpläne.
func (s *Server) zeitplanTakt() {
	for {
		jetzt := time.Now()
		time.Sleep(jetzt.Truncate(time.Minute).Add(time.Minute + 2*time.Second).Sub(jetzt))
		s.zeitplaeneAusfuehren(time.Now().Truncate(time.Minute))
	}
}

func (s *Server) zeitplaeneAusfuehren(minute time.Time) {
	s.mu.Lock()
	var faellig []*Zeitplan
	for _, z := range s.zeitplaene {
		c, err := parseCron(z.Cron)
		if err != nil || !z.Aktiv || !c.passt(minute) || (z.Letzter != nil && !z.Letzter.Before(minute)) {
			continue
		}
		m := minute
		z.Letzter = &m
		faellig = append(faellig, z)
	}
	s.mu.Unlock()
	for _, z := range faellig {
		p, err := s.laufStarten(z.Repo, z.Ref, "schedule", z.Variablen, "Zeitplan "+z.ID)
		s.mu.Lock()
		if err != nil {
			s.publish("zeitplan", z.Repo, fmt.Sprintf("Zeitplan %s (%s): %v", z.ID, z.Cron, err))
		} else {
			z.LetzterLauf = p.ID
		}
		s.markDirty()
		s.mu.Unlock()
	}
}

// gesperrteVariable: Namen, über die sich in einem Job fremde Befehle einschleusen
// ließen (Werkzeuge lesen sie beim Start), und die vordefinierten CI_/SAGA_-Namen.
var gesperrteVariable = regexp.MustCompile(`(?i)^(CI|CI_.*|SAGA|SAGA_.*|PATH|HOME|SHELL|IFS|ENV|BASH_.*|PROMPT_COMMAND|PS[0-9]|LD_.*|DYLD_.*|GIT_.*|SSH_.*|.*_SSH_.*|NODE_.*|NPM_CONFIG_.*|YARN_.*|PYTHON.*|PIP_.*|PERL.*|RUBY.*|GEM_.*|BUNDLE_.*|JAVA_.*|_JAVA_.*|MAVEN_.*|GRADLE_.*|GO(FLAGS|PROXY|PATH|ROOT|ENV|PRIVATE|NOSUMDB|NOSUMCHECK|INSECURE|TOOLCHAIN|WORK)|CARGO_.*|RUSTC.*|COMPOSER.*|PHPRC|PHP_.*|ANSIBLE_.*|DOCKER_.*|BUILDKIT.*|KUBE.*|HELM_.*|AWS_.*|.*_PROXY|EDITOR|VISUAL|PAGER|TMPDIR|XDG_.*|MAKEFLAGS|MAKEFILES|MFLAGS|RUSTFLAGS|RUSTDOCFLAGS|JDK_.*|OPENSSL_.*|SSL_CERT_.*|CURL_.*|WGETRC|GCONV_PATH|LOCPATH|SHELLOPTS|BASHOPTS|CDPATH|GLOBIGNORE|HOSTALIASES|RES_OPTIONS|TERMINFO.*|CC|CXX|LDFLAGS|CFLAGS|CXXFLAGS|CGO_.*|LUA_.*|DOTNET_.*|COREHOST_.*|SBT_OPTS|ANT_OPTS|R_PROFILE.*|R_ENVIRON.*|TCLLIBPATH|ERL_.*|ELIXIR_.*|MIX_.*)$`)

// laufVariablenPruefen: Variablen für Läufe per Hand und Zeitpläne. Auf main (vertraut,
// mit Secrets) darf sie nur admin setzen; gefährliche Namen niemand.
func laufVariablenPruefen(ref string, vars map[string]string, admin bool) error {
	if len(vars) > 50 {
		return fmt.Errorf("höchstens 50 Variablen")
	}
	for k, v := range vars {
		if !geheimName.MatchString(k) {
			return fmt.Errorf("Variablenname %q ungültig", k)
		}
		if gesperrteVariable.MatchString(k) {
			return fmt.Errorf("Variable %s ist gesperrt (vordefiniert oder von Werkzeugen ausgewertet)", k)
		}
		if len(v) > 8192 {
			return fmt.Errorf("Variable %s ist zu lang", k)
		}
	}
	if len(vars) > 0 && ref == landTarget && !admin {
		return fmt.Errorf("Variablen für Läufe auf %s setzt nur admin", landTarget)
	}
	return nil
}

// laufStarten startet einen Lauf für die Spitze von ref (ohne s.mu).
func (s *Server) laufStarten(repo, ref, quelle string, vars map[string]string, wer string) (*Pipeline, error) {
	if !repoName.MatchString(repo) {
		return nil, fmt.Errorf("ungültiges Repo")
	}
	if strings.HasPrefix(ref, "tags/") || strings.HasPrefix(ref, "land/") {
		return nil, fmt.Errorf("Branch-Namen unter tags/ und land/ sind reserviert")
	}
	sha := refs(s.repoDir(repo))["refs/heads/"+ref]
	if sha == "" {
		return nil, fmt.Errorf("Branch %s gibt es in %s nicht", ref, repo)
	}
	for k := range vars {
		if !geheimName.MatchString(k) {
			return nil, fmt.Errorf("Variablenname %q ungültig", k)
		}
	}
	pl := s.planeLauf(repo, sha, sha)
	pl.aend = s.aenderungenFuer(repo, sha, "", pl.konf)
	pl.quelle, pl.extra = quelle, vars
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.startRun(repo, ref, sha, pl)
	if p.Note == "" {
		p.Note = "gestartet von " + wer
	} else {
		p.Note += " · gestartet von " + wer
	}
	s.publish("pipeline", repo, fmt.Sprintf("%s startet Lauf %s für %s@%s (%s)", wer, p.ID, ref, short8(sha), quelle))
	return p, nil
}

func (s *Server) apiLaufStarten(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Ref       string            `json:"ref"`
		Variablen map[string]string `json:"variablen"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil || in.Ref == "" {
		http.Error(w, "ref fehlt", http.StatusBadRequest)
		return
	}
	if err := laufVariablenPruefen(in.Ref, in.Variablen, hatRolle(r, "admin")); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	p, err := s.laufStarten(r.PathValue("repo"), in.Ref, "web", in.Variablen, wer(r))
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	s.mu.Lock()
	b, _ := json.Marshal(p)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Write(b)
}

func (s *Server) apiZeitplaene(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.repoFromPath(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	out := []Zeitplan{}
	for _, z := range s.zeitplaene {
		if z.Repo != repo {
			continue
		}
		cp := *z
		if c, err := parseCron(z.Cron); err == nil && z.Aktiv {
			n := c.naechster(time.Now())
			cp.Naechster = &n
		}
		out = append(out, cp)
	}
	s.mu.Unlock()
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	writeJSON(w, out)
}

func (s *Server) apiZeitplanNeu(w http.ResponseWriter, r *http.Request) {
	var z Zeitplan
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&z); err != nil {
		http.Error(w, "Anfrage nicht lesbar", http.StatusBadRequest)
		return
	}
	repo, ok := s.repoFromPath(w, r)
	if !ok {
		return
	}
	z.Repo = repo
	if _, err := parseCron(z.Cron); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	if strings.HasPrefix(z.Ref, "tags/") || strings.HasPrefix(z.Ref, "land/") {
		http.Error(w, "Branch-Namen unter tags/ und land/ sind reserviert", http.StatusUnprocessableEntity)
		return
	}
	if !refName.MatchString(z.Ref) || refs(s.repoDir(z.Repo))["refs/heads/"+z.Ref] == "" {
		http.Error(w, "Branch "+z.Ref+" gibt es nicht", http.StatusUnprocessableEntity)
		return
	}
	if err := laufVariablenPruefen(z.Ref, z.Variablen, hatRolle(r, "admin")); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	s.mu.Lock()
	z.ID, z.Aktiv, z.Von, z.Letzter, z.LetzterLauf = s.newID("z"), true, wer(r), nil, ""
	s.zeitplaene = append(s.zeitplaene, &z)
	s.publish("zeitplan", z.Repo, fmt.Sprintf("%s legt Zeitplan %s an: %s auf %s", z.Von, z.ID, z.Cron, z.Ref))
	s.markDirty()
	b, _ := json.Marshal(z)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Write(b)
}

func (s *Server) apiZeitplanLoeschen(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, z := range s.zeitplaene {
		if z.ID == r.PathValue("id") {
			s.zeitplaene = append(s.zeitplaene[:i], s.zeitplaene[i+1:]...)
			s.publish("zeitplan", z.Repo, fmt.Sprintf("%s löscht Zeitplan %s", wer(r), z.ID))
			s.markDirty()
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	http.NotFound(w, r)
}

// ---------- Befehl: saga zeitplan / saga lauf ----------

func apiAufruf(server, methode, pfad string, daten any) ([]byte, int, error) {
	var body io.Reader
	if daten != nil {
		b, _ := json.Marshal(daten)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(methode, strings.TrimRight(server, "/")+pfad, body)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+clientToken())
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return b, resp.StatusCode, nil
}

type varListe map[string]string

func (v varListe) String() string { return "" }
func (v varListe) Set(s string) error {
	k, w, ok := strings.Cut(s, "=")
	if !ok {
		return fmt.Errorf("Variable als NAME=wert")
	}
	v[k] = w
	return nil
}

func runZeitplan(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Aufruf: saga zeitplan neu|liste|loeschen -repo r [-ref main] [-cron \"0 3 * * *\"] [-var NAME=wert] [-id z12]")
		os.Exit(2)
	}
	fs := flag.NewFlagSet("zeitplan "+args[0], flag.ExitOnError)
	server := fs.String("server", envOr("SAGA_SERVER", "http://127.0.0.1:7420"), "Adresse des Servers")
	repo := fs.String("repo", "", "Repo")
	ref := fs.String("ref", landTarget, "Branch")
	cron := fs.String("cron", "", "Zeitplan im cron-Format (Ortszeit des Servers)")
	text := fs.String("text", "", "Beschreibung")
	id := fs.String("id", "", "Zeitplan-ID (zum Löschen)")
	vars := varListe{}
	fs.Var(vars, "var", "Variable NAME=wert (mehrfach)")
	fs.Parse(args[1:])
	var b []byte
	var code int
	var err error
	switch args[0] {
	case "neu":
		b, code, err = apiAufruf(*server, "POST", "/api/repos/"+*repo+"/zeitplaene", Zeitplan{Ref: *ref, Cron: *cron, Text: *text, Variablen: vars})
	case "liste":
		b, code, err = apiAufruf(*server, "GET", "/api/repos/"+*repo+"/zeitplaene", nil)
		if err == nil && code == 200 {
			var l []Zeitplan
			json.Unmarshal(b, &l)
			for _, z := range l {
				n := "–"
				if z.Naechster != nil {
					n = z.Naechster.Local().Format("02.01. 15:04")
				}
				fmt.Printf("%-8s %-16s %-14s nächster %s  %s\n", feld(z.ID), feld(z.Cron), feld(z.Ref), n, feld(z.Text))
			}
			return
		}
	case "loeschen":
		b, code, err = apiAufruf(*server, "DELETE", "/api/zeitplaene/"+*id, nil)
	default:
		fmt.Fprintln(os.Stderr, "unbekannt:", args[0])
		os.Exit(2)
	}
	if err != nil || code >= 300 {
		fmt.Fprintf(os.Stderr, "Fehler (%d): %v %s\n", code, err, antwortKurz(b))
		os.Exit(1)
	}
	fmt.Println(ohneSteuerzeichen(strings.TrimSpace(string(b))))
}

func runLauf(args []string) {
	fs := flag.NewFlagSet("lauf", flag.ExitOnError)
	server := fs.String("server", envOr("SAGA_SERVER", "http://127.0.0.1:7420"), "Adresse des Servers")
	repo := fs.String("repo", "", "Repo")
	ref := fs.String("ref", landTarget, "Branch")
	vars := varListe{}
	fs.Var(vars, "var", "Variable NAME=wert (mehrfach)")
	fs.Parse(args)
	b, code, err := apiAufruf(*server, "POST", "/api/repos/"+*repo+"/laeufe", map[string]any{"ref": *ref, "variablen": vars})
	if err != nil || code >= 300 {
		fmt.Fprintf(os.Stderr, "Fehler (%d): %v %s\n", code, err, antwortKurz(b))
		os.Exit(1)
	}
	var p Pipeline
	json.Unmarshal(b, &p)
	fmt.Printf("Lauf %s für %s@%s gestartet (%s)\n", feld(p.ID), feld(p.Ref), feld(short8(p.SHA)), feld(p.Status))
}
