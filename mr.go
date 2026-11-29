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
	Von   string    `json:"by"`
	Text  string    `json:"text"`
	Zeit  time.Time `json:"time"`
	Datei string    `json:"file,omitempty"`
	Zeile int       `json:"line,omitempty"`
	SHA   string    `json:"sha,omitempty"` // Stand, auf den sich der Kommentar bezieht
}

type Freigabe struct {
	Von  string    `json:"by"`
	SHA  string    `json:"sha"`
	Zeit time.Time `json:"time"`
}

type MergeRequest struct {
	ID          string      `json:"id"`
	Nr          int         `json:"nr"`
	Repo        string      `json:"repo"`
	Branch      string      `json:"branch"`
	Ziel        string      `json:"target"`
	Titel       string      `json:"title"`
	Text        string      `json:"text,omitempty"`
	Autor       string      `json:"author"`
	AutorPerson string      `json:"author_person,omitempty"` // Mensch hinter dem Autor (Besitzer des Tokens)
	Status      string      `json:"status"`                  // offen, gelandet, geschlossen
	Erstellt    time.Time   `json:"created"`
	Geaendert   time.Time   `json:"updated"`
	Kommentare  []Kommentar `json:"comments"`
	Freigaben   []Freigabe  `json:"approvals"`
	LandungID   string      `json:"landing_id,omitempty"`
}

// RepoEinstellung: Regeln je Repo (GitLab: Approval rules, „Merge nur über MR“).
type RepoEinstellung struct {
	Freigaben int  `json:"approvals"`   // so viele Freigaben anderer braucht ein MR zum Landen
	NurMitMR  bool `json:"mr_required"` // saga land nur für Branches mit offenem MR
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
		if m.Repo == repo && m.Branch == branch && m.Status == "open" {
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
		return fmt.Sprintf("%s lands only through a merge request – create one first (web UI or saga mr new)", repo)
	}
	if n := s.gueltigeFreigaben(m, head); n < e.Freigaben {
		return fmt.Sprintf("merge request !%d needs %d approval(s) for state %s, has %d", m.Nr, e.Freigaben, short8(head), n)
	}
	return ""
}

// mrGelandet markiert den offenen MR eines gelandeten Branches (unter s.mu).
func (s *Server) mrGelandet(l *Landing) {
	if m := s.offenerMR(l.Repo, l.Branch); m != nil {
		m.Status, m.LandungID, m.Geaendert = "landed", l.ID, time.Now()
		s.publish("mr", l.Repo, fmt.Sprintf("merge request !%d (%s) landed", m.Nr, m.Titel))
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
	var in struct {
		Branch string `json:"branch"`
		Titel  string `json:"title"`
		Text   string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in); err != nil {
		http.Error(w, "expected JSON with branch and title", 400)
		return
	}
	in.Titel = strings.TrimSpace(in.Titel)
	if !refName.MatchString(in.Branch) || in.Branch == landTarget || in.Titel == "" || len(in.Titel) > 200 {
		http.Error(w, "branch (not main) and title (up to 200 characters) required", 422)
		return
	}
	if refs(s.repoDir(repo))["refs/heads/"+in.Branch] == "" {
		http.Error(w, "branch "+in.Branch+" does not exist – push it first", 404)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.offenerMR(repo, in.Branch); m != nil {
		http.Error(w, fmt.Sprintf("%s already has the open merge request !%d", in.Branch, m.Nr), 409)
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
		Autor: wer(r), AutorPerson: person(r), Status: "open", Erstellt: jetzt, Geaendert: jetzt, Kommentare: []Kommentar{}, Freigaben: []Freigabe{}}
	s.mrs = append(s.mrs, m)
	s.publish("mr", repo, fmt.Sprintf("%s opens merge request !%d: %s (%s)", m.Autor, m.Nr, m.Titel, m.Branch))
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
			out = append(out[:2<<20], []byte("\n… diff truncated at 2 MB\n")...)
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
	writeJSON(w, map[string]any{"mr": cp, "head": head, "target_sha": ziel, "diff": diff, "commits": commits, "pipeline": lauf,
		"landings": landungen, "approvals_required": brauche, "approvals_valid": gueltig})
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
		Datei string `json:"file"`
		Zeile int    `json:"line"`
		Titel string `json:"title"`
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
	case "comments":
		in.Text = strings.TrimSpace(in.Text)
		if in.Text == "" || len(in.Text) > 20000 {
			fehler(422, "text is missing or longer than 20000 characters")
			return
		}
		m.Kommentare = append(m.Kommentare, Kommentar{ID: s.newID("k"), Von: wer, Text: in.Text, Zeit: jetzt, Datei: in.Datei, Zeile: in.Zeile, SHA: head})
		s.publish("mr", repo, fmt.Sprintf("%s comments on !%d", wer, m.Nr))
	case "approve":
		if m.Status != "open" || head == "" {
			fehler(409, "only open merge requests can be approved")
			return
		}
		// Freigeben können nur Menschen: angemeldet im Browser oder mit einem Token, das
		// einem Benutzer gehört. Maschinen-Tokens zählen nicht als zweite Person.
		ich := person(r)
		if r.Header.Get("X-Saga-Token") != "" && !strings.HasPrefix(ich, "user:") {
			fehler(403, "only users can approve (in the browser or with a token that has an owner)")
			return
		}
		if s.beteiligt(m, ich) || wer == m.Autor {
			fehler(403, "you cannot approve your own merge request or your own commits")
			return
		}
		m.Freigaben = slices.DeleteFunc(m.Freigaben, func(f Freigabe) bool { return f.Von == wer || f.Von == ich })
		m.Freigaben = append(m.Freigaben, Freigabe{Von: ich, SHA: head, Zeit: jetzt})
		s.publish("mr", repo, fmt.Sprintf("%s approves !%d (state %s)", wer, m.Nr, short8(head)))
	case "unapprove":
		m.Freigaben = slices.DeleteFunc(m.Freigaben, func(f Freigabe) bool { return f.Von == wer || f.Von == person(r) })
	case "close":
		if m.Status != "open" {
			fehler(409, "merge request is not open")
			return
		}
		m.Status = "closed"
		s.publish("mr", repo, fmt.Sprintf("%s closes !%d", wer, m.Nr))
	case "reopen":
		if m.Status != "closed" || s.offenerMR(repo, m.Branch) != nil {
			fehler(409, "cannot be reopened")
			return
		}
		m.Status = "open"
	case "edit":
		if t := strings.TrimSpace(in.Titel); t != "" && len(t) <= 200 {
			m.Titel = t
		}
		m.Text = in.Text
	case "land":
		if m.Status != "open" {
			fehler(409, "only open merge requests can be landed")
			return
		}
		s.mu.Unlock()
		l, code, text := s.landungAnlegen(repo, m.Branch, "", wer, hatRolle(r, "admin"))
		if l == nil {
			http.Error(w, text, code)
			return
		}
		s.mu.Lock()
		s.publish("mr", repo, fmt.Sprintf("%s sends !%d to the merge train (%s)", wer, m.Nr, l.ID))
	default:
		fehler(404, "unknown action")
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
			http.Error(w, "only admin changes the rules for main", http.StatusForbidden)
			return
		}
		var e RepoEinstellung
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&e); err != nil || e.Freigaben < 0 || e.Freigaben > 10 {
			http.Error(w, "expected approvals (0–10) and mr_required", 422)
			return
		}
		if len(e.Mails) > 20 {
			http.Error(w, "at most 20 mail recipients", 422)
			return
		}
		for _, m := range e.Mails {
			if !mailAdresse(m) {
				http.Error(w, "invalid mail address: "+m, 422)
				return
			}
		}
		s.einstellungen[repo] = &e
		s.publish("repo", repo, fmt.Sprintf("%s: landing needs %d approval(s), MR required: %t", wer(r), e.Freigaben, e.NurMitMR))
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
		fmt.Fprintln(os.Stderr, "usage: saga mr new|list -repo r [-branch b] [-title t] [-text t]")
		os.Exit(2)
	}
	args[0] = subcommand(args[0])
	fs := flag.NewFlagSet("mr "+args[0], flag.ExitOnError)
	server := fs.String("server", envOr("SAGA_SERVER", "http://127.0.0.1:7420"), "server URL")
	repo := fs.String("repo", "", "repo")
	branch := fs.String("branch", "", "branch (default: current git branch)")
	titel := fs.String("title", "", "title (default: last commit message)")
	text := fs.String("text", "", "description")
	parseFlags(fs, args[1:])
	switch args[0] {
	case "new":
		if *branch == "" {
			*branch, _ = gitTeil("rev-parse", "--abbrev-ref", "HEAD")
		}
		if *titel == "" {
			*titel, _ = gitTeil("log", "-1", "--format=%s")
		}
		b, code, err := apiAufruf(*server, "POST", "/api/repos/"+*repo+"/mrs", map[string]string{"branch": *branch, "title": *titel, "text": *text})
		if err != nil || code >= 300 {
			fmt.Fprintf(os.Stderr, "error (%d): %v %s\n", code, err, antwortKurz(b))
			os.Exit(1)
		}
		var m MergeRequest
		json.Unmarshal(b, &m)
		fmt.Printf("merge request !%d created: %s (%s → %s)\n", m.Nr, feld(m.Titel), feld(m.Branch), feld(m.Ziel))
	case "list":
		b, code, err := apiAufruf(*server, "GET", "/api/repos/"+*repo+"/mrs", nil)
		if err != nil || code >= 300 {
			fmt.Fprintf(os.Stderr, "error (%d): %v %s\n", code, err, antwortKurz(b))
			os.Exit(1)
		}
		var l []MergeRequest
		json.Unmarshal(b, &l)
		for _, m := range l {
			// Titel und Branch geben Nutzer ein: nur bereinigt ins Terminal.
			fmt.Printf("!%-4d %-11s %-24s %s\n", m.Nr, feld(m.Status), feld(m.Branch), feld(m.Titel))
		}
	default:
		fmt.Fprintln(os.Stderr, "unknown subcommand:", args[0])
		os.Exit(2)
	}
}
