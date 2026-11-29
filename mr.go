package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Merge-Requests: ein Branch mit Beschreibung, Diff gegen main, Kommentaren und
// Freigaben. „Landen“ schickt ihn durch den Merge-Train – den Merge-Knopf gibt es
// nicht, main bekommt nur getestete Stände. Freigaben gelten für genau einen Stand:
// ein neuer Push macht sie ungültig.

type Kommentar struct {
	ID    string    `json:"id"`
	Von   string    `json:"von"`
	Text  string    `json:"text"`
	Zeit  time.Time `json:"zeit"`
	Datei string    `json:"datei,omitempty"`
	Zeile int       `json:"zeile,omitempty"`
	SHA   string    `json:"sha,omitempty"` // Stand, auf den sich der Kommentar bezieht
}

type Freigabe struct {
	Von  string    `json:"von"`
	SHA  string    `json:"sha"`
	Zeit time.Time `json:"zeit"`
}

type MergeRequest struct {
	ID          string      `json:"id"`
	Nr          int         `json:"nr"`
	Repo        string      `json:"repo"`
	Branch      string      `json:"branch"`
	Ziel        string      `json:"ziel"`
	Titel       string      `json:"titel"`
	Text        string      `json:"text,omitempty"`
	Autor       string      `json:"autor"`
	AutorPerson string      `json:"autor_person,omitempty"` // Mensch hinter dem Autor (Besitzer des Tokens)
	Status      string      `json:"status"`                 // offen, gelandet, geschlossen
	Erstellt    time.Time   `json:"erstellt"`
	Geaendert   time.Time   `json:"geaendert"`
	Kommentare  []Kommentar `json:"kommentare"`
	Freigaben   []Freigabe  `json:"freigaben"`
	LandungID   string      `json:"landung_id,omitempty"`
}

// RepoEinstellung: Regeln je Repo (GitLab: Approval rules, „Merge nur über MR“).
type RepoEinstellung struct {
	Freigaben int  `json:"freigaben"`  // so viele Freigaben anderer braucht ein MR zum Landen
	NurMitMR  bool `json:"nur_mit_mr"` // saga land nur für Branches mit offenem MR
	// Mails: Empfänger der Benachrichtigungen (main rot, Landung abgelehnt, Deploy).
	Mails []string `json:"mails,omitempty"`
}

// beteiligt: wer den Merge-Request eröffnet oder auf seinen Branch gepusht hat –
// diese Personen können ihn nicht freigeben (unter s.mu).
func (s *Server) beteiligt(m *MergeRequest, person string) bool {
	p := s.pusher[m.Repo+"/"+m.Branch]
	return person == m.Autor || person == m.AutorPerson || slices.Contains(p, person) || len(p) >= maxPusher ||
		slices.ContainsFunc(p, func(x string) bool { return strings.HasPrefix(x, unzugeordnet) })
}

func (s *Server) gueltigeFreigaben(m *MergeRequest, head string) int {
	n := 0
	for _, f := range m.Freigaben {
		if f.SHA == head && !s.beteiligt(m, f.Von) {
			n++
		}
	}
	return n
}

func (s *Server) mrFinden(repo, nr string) *MergeRequest {
	n, _ := strconv.Atoi(nr)
	for _, m := range s.mrs {
		if m.Repo == repo && m.Nr == n {
			return m
		}
	}
	return nil
}

func (s *Server) offenerMR(repo, branch string) *MergeRequest {
	for _, m := range s.mrs {
		if m.Repo == repo && m.Branch == branch && m.Status == "offen" {
			return m
		}
	}
	return nil
}

// landeRegel prüft vor einer Landung die Regeln des Repos (unter s.mu).
func (s *Server) landeRegel(repo, branch, head string, admin bool) string {
	e := s.einstellungen[repo]
	if e == nil || (e.Freigaben == 0 && !e.NurMitMR) || admin {
		return ""
	}
	m := s.offenerMR(repo, branch)
	if m == nil {
		return fmt.Sprintf("%s landet nur über einen Merge-Request – erst anlegen (Leitstand oder saga mr neu)", repo)
	}
	if n := s.gueltigeFreigaben(m, head); n < e.Freigaben {
		return fmt.Sprintf("Merge-Request !%d braucht %d Freigabe(n) für den Stand %s, hat %d", m.Nr, e.Freigaben, short8(head), n)
	}
	return ""
}

// mrGelandet markiert den offenen MR eines gelandeten Branches (unter s.mu).
func (s *Server) mrGelandet(l *Landing) {
	if m := s.offenerMR(l.Repo, l.Branch); m != nil {
		m.Status, m.LandungID, m.Geaendert = "gelandet", l.ID, time.Now()
		s.publish("mr", l.Repo, fmt.Sprintf("Merge-Request !%d (%s) ist gelandet", m.Nr, m.Titel))
	}
}

// ---------- API ----------

func (s *Server) apiMRs(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.repoFromPath(w, r)
	if !ok {
		return
	}
	status := r.URL.Query().Get("status")
	s.mu.Lock()
	out := []MergeRequest{}
	for i := len(s.mrs) - 1; i >= 0; i-- {
		m := s.mrs[i]
		if m.Repo == repo && (status == "" || m.Status == status) {
			out = append(out, *m)
		}
	}
	s.mu.Unlock()
	writeJSON(w, out)
}

func (s *Server) apiMRNeu(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.repoFromPath(w, r)
	if !ok {
		return
	}
	var in struct{ Branch, Titel, Text string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in); err != nil {
		http.Error(w, "JSON mit branch und titel erwartet", 400)
		return
	}
	in.Titel = strings.TrimSpace(in.Titel)
	if !refName.MatchString(in.Branch) || in.Branch == landTarget || in.Titel == "" || len(in.Titel) > 200 {
		http.Error(w, "branch (nicht main) und titel (bis 200 Zeichen) nötig", 422)
		return
	}
	if refs(s.repoDir(repo))["refs/heads/"+in.Branch] == "" {
		http.Error(w, "Branch "+in.Branch+" gibt es nicht – erst pushen", 404)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.offenerMR(repo, in.Branch); m != nil {
		http.Error(w, fmt.Sprintf("für %s gibt es schon den offenen Merge-Request !%d", in.Branch, m.Nr), 409)
		return
	}
	nr := 1
	for _, m := range s.mrs {
		if m.Repo == repo && m.Nr >= nr {
			nr = m.Nr + 1
		}
	}
	jetzt := time.Now()
	m := &MergeRequest{ID: s.newID("m"), Nr: nr, Repo: repo, Branch: in.Branch, Ziel: landTarget, Titel: in.Titel, Text: in.Text,
		Autor: wer(r), AutorPerson: person(r), Status: "offen", Erstellt: jetzt, Geaendert: jetzt, Kommentare: []Kommentar{}, Freigaben: []Freigabe{}}
	s.mrs = append(s.mrs, m)
	s.publish("mr", repo, fmt.Sprintf("%s eröffnet Merge-Request !%d: %s (%s)", m.Autor, m.Nr, m.Titel, m.Branch))
	s.markDirty()
	writeJSON(w, m)
}

// mrAnsicht: MR mit aktuellem Stand, Diff gegen main, Commits, Lauf und Landungen.
func (s *Server) apiMR(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.repoFromPath(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	m := s.mrFinden(repo, r.PathValue("nr"))
	var cp MergeRequest
	if m != nil {
		cp = *m
	}
	s.mu.Unlock()
	if m == nil {
		http.NotFound(w, r)
		return
	}
	dir := s.repoDir(repo)
	head := refs(dir)["refs/heads/"+cp.Branch]
	ziel := refs(dir)["refs/heads/"+cp.Ziel]
	var diff string
	commits := []commitView{}
	if head != "" && ziel != "" {
		out, _ := exec.Command("git", "-C", dir, "diff", "--no-color", "--no-ext-diff", ziel+"..."+head).Output()
		if len(out) > 2<<20 {
			out = append(out[:2<<20], []byte("\n… Diff bei 2 MB gekürzt\n")...)
		}
		diff = string(out)
		log, _ := exec.Command("git", "-C", dir, "log", "--format=%H%x00%an%x00%aI%x00%s", "-n", "100", ziel+".."+head).Output()
		for _, z := range strings.Split(strings.TrimSpace(string(log)), "\n") {
			if f := strings.SplitN(z, "\x00", 4); len(f) == 4 {
				commits = append(commits, commitView{SHA: f[0], Author: f[1], Time: f[2], Subject: f[3]})
			}
		}
	}
	s.mu.Lock()
	var lauf *pipeView
	for i := len(s.order) - 1; i >= 0 && head != ""; i-- {
		if p := s.pipelines[s.order[i]]; p.Repo == repo && p.SHA == head && (p.Ref == cp.Branch || p.Ref == "land/"+cp.Branch) {
			v := pipeView{Pipeline: p, Jobs: []*Job{}}
			for _, jid := range p.JobIDs {
				v.Jobs = append(v.Jobs, s.jobs[jid])
			}
			lauf = &v
			break
		}
	}
	landungen := []*Landing{}
	for i := len(s.landOrder) - 1; i >= 0 && len(landungen) < 10; i-- {
		if l := s.landings[s.landOrder[i]]; l.Repo == repo && l.Branch == cp.Branch && !l.Created.Before(cp.Erstellt) {
			landungen = append(landungen, l)
		}
	}
	e := s.einstellungen[repo]
	brauche := 0
	if e != nil {
		brauche = e.Freigaben
	}
	gueltig := s.gueltigeFreigaben(&cp, head)
	s.mu.Unlock()
	writeJSON(w, map[string]any{"mr": cp, "head": head, "ziel_sha": ziel, "diff": diff, "commits": commits, "lauf": lauf,
		"landungen": landungen, "freigaben_noetig": brauche, "freigaben_gueltig": gueltig})
}

type pipeView struct {
	*Pipeline
	Jobs []*Job `json:"jobs"`
}

func (s *Server) apiMRAktion(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.repoFromPath(w, r)
	if !ok {
		return
	}
	var in struct {
		Text  string `json:"text"`
		Datei string `json:"datei"`
		Zeile int    `json:"zeile"`
		Titel string `json:"titel"`
	}
	json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in)
	// Repo-Sperre wie beim Push: Freigeben und Landen sehen nie einen Stand, dessen
	// Pusher noch nicht eingetragen ist.
	lk := s.repoLock(repo)
	lk.Lock()
	defer lk.Unlock()
	head := ""
	s.mu.Lock()
	m := s.mrFinden(repo, r.PathValue("nr"))
	if m != nil {
		head = refs(s.repoDir(repo))["refs/heads/"+m.Branch]
	}
	if m == nil {
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	wer := wer(r)
	jetzt := time.Now()
	fehler := func(code int, text string) {
		s.mu.Unlock()
		http.Error(w, text, code)
	}
	switch r.PathValue("aktion") {
	case "kommentare":
		in.Text = strings.TrimSpace(in.Text)
		if in.Text == "" || len(in.Text) > 20000 {
			fehler(422, "Text fehlt oder ist länger als 20000 Zeichen")
			return
		}
		m.Kommentare = append(m.Kommentare, Kommentar{ID: s.newID("k"), Von: wer, Text: in.Text, Zeit: jetzt, Datei: in.Datei, Zeile: in.Zeile, SHA: head})
		s.publish("mr", repo, fmt.Sprintf("%s kommentiert !%d", wer, m.Nr))
	case "freigeben":
		if m.Status != "offen" || head == "" {
			fehler(409, "nur offene Merge-Requests lassen sich freigeben")
			return
		}
		// Freigeben können nur Menschen: angemeldet im Browser oder mit einem Token, das
		// einem Benutzer gehört. Maschinen-Tokens zählen nicht als zweite Person.
		ich := person(r)
		if r.Header.Get("X-Saga-Token") != "" && !strings.HasPrefix(ich, "nutzer:") {
			fehler(403, "freigeben können nur Benutzer (im Browser oder mit einem Token mit Besitzer)")
			return
		}
		if s.beteiligt(m, ich) || wer == m.Autor {
			fehler(403, "den eigenen Merge-Request oder eigene Commits kann man nicht freigeben")
			return
		}
		m.Freigaben = slices.DeleteFunc(m.Freigaben, func(f Freigabe) bool { return f.Von == wer || f.Von == ich })
		m.Freigaben = append(m.Freigaben, Freigabe{Von: ich, SHA: head, Zeit: jetzt})
		s.publish("mr", repo, fmt.Sprintf("%s gibt !%d frei (Stand %s)", wer, m.Nr, short8(head)))
	case "zuruecknehmen":
		m.Freigaben = slices.DeleteFunc(m.Freigaben, func(f Freigabe) bool { return f.Von == wer || f.Von == person(r) })
	case "schliessen":
		if m.Status != "offen" {
			fehler(409, "Merge-Request ist nicht offen")
			return
		}
		m.Status = "geschlossen"
		s.publish("mr", repo, fmt.Sprintf("%s schließt !%d", wer, m.Nr))
	case "oeffnen":
		if m.Status != "geschlossen" || s.offenerMR(repo, m.Branch) != nil {
			fehler(409, "lässt sich nicht wieder öffnen")
			return
		}
		m.Status = "offen"
	case "bearbeiten":
		if t := strings.TrimSpace(in.Titel); t != "" && len(t) <= 200 {
			m.Titel = t
		}
		m.Text = in.Text
	case "landen":
		if m.Status != "offen" {
			fehler(409, "nur offene Merge-Requests lassen sich landen")
			return
		}
		s.mu.Unlock()
		l, code, text := s.landungAnlegen(repo, m.Branch, "", wer, hatRolle(r, "admin"))
		if l == nil {
			http.Error(w, text, code)
			return
		}
		s.mu.Lock()
		s.publish("mr", repo, fmt.Sprintf("%s schickt !%d in den Merge-Train (%s)", wer, m.Nr, l.ID))
	default:
		fehler(404, "unbekannte Aktion")
		return
	}
	m.Geaendert = jetzt
	s.markDirty()
	cp := *m
	s.mu.Unlock()
	writeJSON(w, cp)
}

func (s *Server) apiEinstellungen(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.repoFromPath(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method == http.MethodPut {
		if !hatRolle(r, "admin") {
			http.Error(w, "Regeln für main ändert nur admin", http.StatusForbidden)
			return
		}
		var e RepoEinstellung
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&e); err != nil || e.Freigaben < 0 || e.Freigaben > 10 {
			http.Error(w, "freigaben (0–10) und nur_mit_mr erwartet", 422)
			return
		}
		if len(e.Mails) > 20 {
			http.Error(w, "höchstens 20 Mail-Empfänger", 422)
			return
		}
		for _, m := range e.Mails {
			if !mailAdresse(m) {
				http.Error(w, "ungültige Mail-Adresse: "+m, 422)
				return
			}
		}
		s.einstellungen[repo] = &e
		s.publish("repo", repo, fmt.Sprintf("%s: Landen braucht %d Freigabe(n), nur mit MR: %t", wer(r), e.Freigaben, e.NurMitMR))
		s.markDirty()
	}
	e := s.einstellungen[repo]
	if e == nil {
		e = &RepoEinstellung{}
	}
	writeJSON(w, e)
}

// ---------- Befehl: saga mr ----------

func runMR(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Aufruf: saga mr neu|liste -repo r [-branch b] [-titel t] [-text t]")
		os.Exit(2)
	}
	fs := flag.NewFlagSet("mr "+args[0], flag.ExitOnError)
	server := fs.String("server", envOr("SAGA_SERVER", "http://127.0.0.1:7420"), "Adresse des Servers")
	repo := fs.String("repo", "", "Repo")
	branch := fs.String("branch", "", "Branch (Standard: aktueller Git-Branch)")
	titel := fs.String("titel", "", "Titel (Standard: letzte Commit-Nachricht)")
	text := fs.String("text", "", "Beschreibung")
	fs.Parse(args[1:])
	switch args[0] {
	case "neu":
		if *branch == "" {
			*branch, _ = gitTeil("rev-parse", "--abbrev-ref", "HEAD")
		}
		if *titel == "" {
			*titel, _ = gitTeil("log", "-1", "--format=%s")
		}
		b, code, err := apiAufruf(*server, "POST", "/api/repos/"+*repo+"/mrs", map[string]string{"branch": *branch, "titel": *titel, "text": *text})
		if err != nil || code >= 300 {
			fmt.Fprintf(os.Stderr, "Fehler (%d): %v %s\n", code, err, antwortKurz(b))
			os.Exit(1)
		}
		var m MergeRequest
		json.Unmarshal(b, &m)
		fmt.Printf("Merge-Request !%d angelegt: %s (%s → %s)\n", m.Nr, feld(m.Titel), feld(m.Branch), feld(m.Ziel))
	case "liste":
		b, code, err := apiAufruf(*server, "GET", "/api/repos/"+*repo+"/mrs", nil)
		if err != nil || code >= 300 {
			fmt.Fprintf(os.Stderr, "Fehler (%d): %v %s\n", code, err, antwortKurz(b))
			os.Exit(1)
		}
		var l []MergeRequest
		json.Unmarshal(b, &l)
		for _, m := range l {
			// Titel und Branch geben Nutzer ein: nur bereinigt ins Terminal.
			fmt.Printf("!%-4d %-11s %-24s %s\n", m.Nr, feld(m.Status), feld(m.Branch), feld(m.Titel))
		}
	default:
		fmt.Fprintln(os.Stderr, "unbekannt:", args[0])
		os.Exit(2)
	}
}
