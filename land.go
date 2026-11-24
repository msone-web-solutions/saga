package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Merge-Queue: main bekommt nur Stände, die genau so getestet wurden.
//
//  1. saga land <branch> stellt den Branch in die Warteschlange seines Repos.
//  2. Saga merged ihn mit dem aktuellen main (ohne Arbeitskopie, git merge-tree)
//     und testet genau diesen Stand. Ist der Branch schon auf main aufgebaut und
//     sein Lauf grün, entfällt der zweite Lauf (Vorspulen).
//  3. Bei Grün wird main per Compare-and-swap weitergeschoben. Hat sich main
//     inzwischen bewegt, beginnt die Landung von vorn.
//
// Je Repo landet immer nur ein Branch gleichzeitig. Direkte Pushes auf main
// lehnt ein pre-receive-Hook ab; nur die Merge-Queue schreibt main.

type Landing struct {
	ID         string     `json:"id"`
	Repo       string     `json:"repo"`
	Branch     string     `json:"branch"`
	SHA        string     `json:"sha"` // Stand des Branches beim Anmelden
	Target     string     `json:"target"`
	By         string     `json:"by"`
	Status     string     `json:"status"` // wartet, testet, gelandet, rot, konflikt, abgelehnt
	Note       string     `json:"note,omitempty"`
	Base       string     `json:"base,omitempty"`      // main beim Mergen
	Candidate  string     `json:"candidate,omitempty"` // getesteter Stand
	PipelineID string     `json:"pipeline_id,omitempty"`
	Host       bool       `json:"host,omitempty"` // angemeldet von einem Token mit Rolle host
	Attempts   int        `json:"attempts"`
	FastFwd    bool       `json:"fast_forward,omitempty"`
	Created    time.Time  `json:"created"`
	Finished   *time.Time `json:"finished,omitempty"`
}

func (l *Landing) offen() bool { return l.Status == "wartet" || l.Status == "testet" }

const landTarget = "main"

// preReceive sperrt main (und Saga-eigene Refs) für Pushes. Den ersten Push in
// ein leeres Repo lässt er durch, damit es überhaupt ein main gibt.
const preReceive = `#!/bin/sh
# Von Saga angelegt: main ist geschützt und wird nur über die Merge-Queue geschrieben.
null=0000000000000000000000000000000000000000
rc=0
while read old new ref; do
	case "$ref" in
	refs/heads/main)
		if [ "$old" = "$null" ] && [ "$(git config --bool saga.direkt 2>/dev/null)" != "true" ] && ! git rev-parse -q --verify refs/heads/main >/dev/null; then
			continue
		fi
		if [ "$(git config --bool saga.direkt 2>/dev/null)" = "true" ]; then
			continue
		fi
		echo "Saga: main ist geschützt. Branch pushen und landen:" >&2
		echo "Saga:   git push saga HEAD:refs/heads/<branch> && saga land <branch>" >&2
		rc=1 ;;
	refs/heads/*|refs/tags/*) ;;
	*)
		echo "Saga: $ref darf nicht gepusht werden" >&2
		rc=1 ;;
	esac
done
exit $rc
`

func (s *Server) installHook(dir string) error {
	return os.WriteFile(dir+"/hooks/pre-receive", []byte(preReceive), 0o755)
}

// ---------- Server ----------

func (s *Server) apiLand(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.repoFromPath(w, r)
	if !ok {
		return
	}
	var body struct {
		Branch string `json:"branch"`
		SHA    string `json:"sha"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		http.Error(w, "JSON mit branch erwartet", 400)
		return
	}
	if !refName.MatchString(body.Branch) || strings.Contains(body.Branch, "..") || body.Branch == landTarget {
		http.Error(w, "ungültiger Branch", 400)
		return
	}
	if body.SHA != "" && !shaName.MatchString(body.SHA) {
		http.Error(w, "ungültiger Commit", 400)
		return
	}
	head := strings.TrimSpace(gitOutIn(s.repoDir(repo), "rev-parse", "-q", "--verify", "refs/heads/"+body.Branch))
	if head == "" {
		http.Error(w, "Branch "+body.Branch+" gibt es in Saga nicht – erst pushen", 404)
		return
	}
	if body.SHA != "" && !strings.HasPrefix(head, body.SHA) {
		http.Error(w, fmt.Sprintf("Branch %s steht in Saga auf %s, nicht auf %s – erst pushen", body.Branch, head[:8], body.SHA), 409)
		return
	}
	s.mu.Lock()
	for _, id := range s.landOrder {
		if l := s.landings[id]; l.Repo == repo && l.Branch == body.Branch && l.SHA == head && l.offen() {
			b, _ := json.Marshal(l)
			s.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.Write(b) // schon in der Warteschlange
			return
		}
	}
	l := &Landing{ID: s.newID("l"), Repo: repo, Branch: body.Branch, SHA: head, Target: landTarget, By: wer(r), Host: darfHostJobs(r),
		Status: "wartet", Created: time.Now()}
	s.landings[l.ID] = l
	s.landOrder = append(s.landOrder, l.ID)
	s.publish("land", repo, fmt.Sprintf("%s will %s@%s nach %s landen (%s)", l.By, l.Branch, head[:8], landTarget, l.ID))
	s.kickLanding(repo)
	s.markDirty()
	b, _ := json.Marshal(l)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	w.Write(b)
}

// apiLandWait blockiert, bis die Landung entschieden ist (wie saga wait).
func (s *Server) apiLandWait(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	timeout := 900
	if n, err := strconv.Atoi(r.URL.Query().Get("timeout")); err == nil && n >= 0 && n <= 3600 {
		timeout = n
	}
	deadline := time.Now().Add(time.Duration(timeout) * time.Second)
	for {
		s.mu.Lock()
		l := s.landings[id]
		if l == nil {
			s.mu.Unlock()
			http.NotFound(w, r)
			return
		}
		cp := *l
		var p *Pipeline
		if pp := s.pipelines[l.PipelineID]; pp != nil {
			c := *pp
			p = &c
		}
		changed := s.changed
		s.mu.Unlock()
		if !cp.offen() || !time.Now().Before(deadline) {
			writeJSON(w, map[string]any{"landing": cp, "pipeline": p, "timed_out": cp.offen()})
			return
		}
		t := time.NewTimer(min(time.Until(deadline), 10*time.Second))
		select {
		case <-changed:
		case <-t.C:
		case <-r.Context().Done():
			t.Stop()
			return
		}
		t.Stop()
	}
}

func (s *Server) apiLandings(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	out := []*Landing{}
	for i := len(s.landOrder) - 1; i >= 0 && len(out) < 100; i-- {
		c := *s.landings[s.landOrder[i]]
		out = append(out, &c)
	}
	s.mu.Unlock()
	writeJSON(w, out)
}

// kickLanding startet den Landearbeiter des Repos, falls er nicht schon läuft (unter s.mu).
func (s *Server) kickLanding(repo string) {
	if s.landWorkers[repo] {
		return
	}
	s.landWorkers[repo] = true
	go s.landWorker(repo)
}

func gitOutIn(dir string, args ...string) string {
	out, _ := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	return string(out)
}

func (s *Server) finishLanding(l *Landing, status, note string) {
	now := time.Now()
	l.Status, l.Note, l.Finished = status, note, &now
	exec.Command("git", "-C", s.repoDir(l.Repo), "update-ref", "-d", "refs/saga/land/"+l.ID).Run()
	s.publish("land", l.Repo, fmt.Sprintf("Landung %s (%s): %s – %s", l.ID, l.Branch, status, note))
	s.markDirty()
}

// landWorker arbeitet die Warteschlange eines Repos ab, eine Landung nach der anderen.
func (s *Server) landWorker(repo string) {
	for {
		s.mu.Lock()
		var l *Landing
		for _, id := range s.landOrder {
			if c := s.landings[id]; c.Repo == repo && c.offen() {
				l = c
				break
			}
		}
		if l == nil {
			s.landWorkers[repo] = false
			s.mu.Unlock()
			return
		}
		switch l.Status {
		case "wartet":
			s.mu.Unlock()
			s.prepareLanding(l)
		case "testet":
			p := s.pipelines[l.PipelineID]
			if p == nil {
				l.Status = "wartet" // Lauf verloren (Neustart): neu vorbereiten
				s.markDirty()
				s.mu.Unlock()
				continue
			}
			switch p.Status {
			case "running":
				changed := s.changed
				s.mu.Unlock()
				select {
				case <-changed:
				case <-time.After(5 * time.Second):
				}
			case "success":
				s.mu.Unlock()
				s.commitLanding(l, p)
			case "skipped":
				// main bekommt nur getestete Stände – ohne Jobs gibt es nichts, was grün sein könnte.
				s.finishLanding(l, "abgelehnt", "keine Tests ("+p.Note+") – main bekommt nur getestete Stände")
				s.mu.Unlock()
			default: // failed, superseded
				s.finishLanding(l, "rot", fmt.Sprintf("Lauf %s ist %s – main bleibt auf %s", p.ID, p.Status, short8(l.Base)))
				s.mu.Unlock()
			}
		default:
			s.mu.Unlock()
		}
	}
}

func short8(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// prepareLanding baut den Kandidaten und startet dessen Lauf (ohne s.mu).
func (s *Server) prepareLanding(l *Landing) {
	dir := s.repoDir(l.Repo)
	fail := func(status, note string) {
		s.mu.Lock()
		s.finishLanding(l, status, note)
		s.mu.Unlock()
	}
	base := strings.TrimSpace(gitOutIn(dir, "rev-parse", "-q", "--verify", "refs/heads/"+landTarget))
	if base == "" {
		fail("abgelehnt", "kein "+landTarget+" im Repo – der erste Stand von main kommt per Push")
		return
	}
	head := strings.TrimSpace(gitOutIn(dir, "rev-parse", "-q", "--verify", "refs/heads/"+l.Branch))
	if head != l.SHA {
		fail("abgelehnt", fmt.Sprintf("Branch %s wurde seit dem Anmelden verändert (%s → %s) – neu landen", l.Branch, short8(l.SHA), short8(head)))
		return
	}
	if exec.Command("git", "-C", dir, "merge-base", "--is-ancestor", l.SHA, base).Run() == nil {
		fail("abgelehnt", "nichts zu landen: "+l.Branch+" ist schon in "+landTarget)
		return
	}

	cand, ff := "", false
	if exec.Command("git", "-C", dir, "merge-base", "--is-ancestor", base, l.SHA).Run() == nil {
		cand, ff = l.SHA, true // Branch baut auf main auf: Vorspulen möglich
	} else {
		out, err := exec.Command("git", "-C", dir, "merge-tree", "--write-tree", "--name-only", "--messages", base, l.SHA).Output()
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) && ee.ExitCode() == 1 {
				files := []string{}
				for _, f := range lines[1:] {
					if f == "" {
						break
					}
					files = append(files, f)
				}
				fail("konflikt", fmt.Sprintf("Konflikt mit %s@%s in: %s – Branch auf main aktualisieren und neu pushen", landTarget, short8(base), strings.Join(files, ", ")))
				return
			}
			fail("abgelehnt", "merge-tree fehlgeschlagen: "+err.Error())
			return
		}
		tree := lines[0]
		msg := fmt.Sprintf("Merge %s in %s (Saga Merge-Queue, %s)\n\nAngemeldet von %s.\n", l.Branch, landTarget, l.ID, l.By)
		c := exec.Command("git", "-C", dir, "commit-tree", tree, "-p", base, "-p", l.SHA, "-F", "-")
		c.Stdin = strings.NewReader(msg)
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Saga", "GIT_AUTHOR_EMAIL=saga@localhost",
			"GIT_COMMITTER_NAME=Saga", "GIT_COMMITTER_EMAIL=saga@localhost")
		b, err := c.Output()
		if err != nil {
			fail("abgelehnt", "commit-tree fehlgeschlagen: "+err.Error())
			return
		}
		cand = strings.TrimSpace(string(b))
	}
	// Der Kandidat bekommt eine eigene Ref, damit der Runner ihn holen kann.
	exec.Command("git", "-C", dir, "update-ref", "refs/saga/land/"+l.ID, cand).Run()

	s.mu.Lock()
	defer s.mu.Unlock()
	if !l.offen() {
		return
	}
	l.Base, l.Candidate, l.FastFwd = base, cand, ff
	l.Attempts++
	// Vorspulen: Ist genau dieser Stand schon grün oder läuft sein Branch-Lauf noch,
	// wird dessen Ergebnis genommen – kein zweiter Lauf für denselben Stand.
	if ff {
		for i := len(s.order) - 1; i >= 0; i-- {
			p := s.pipelines[s.order[i]]
			if p.Repo != l.Repo || p.SHA != cand || (p.Status != "success" && p.Status != "running") {
				continue
			}
			l.PipelineID, l.Status = p.ID, "testet"
			how := "ist grün"
			if p.Status == "running" {
				how = "wird gerade getestet"
			}
			s.publish("land", l.Repo, fmt.Sprintf("Landung %s: %s baut auf main auf und %s (%s) – spult vor", l.ID, l.Branch, how, p.ID))
			s.markDirty()
			return
		}
	}
	p := s.startRun(l.Repo, "land/"+l.Branch, cand, l.Host)
	l.PipelineID, l.Status = p.ID, "testet"
	how := "Merge mit " + landTarget + "@" + short8(base)
	if ff {
		how = "Vorspulen, Stand noch nicht grün getestet"
	}
	s.publish("land", l.Repo, fmt.Sprintf("Landung %s: %s wird getestet (%s, Lauf %s)", l.ID, l.Branch, how, p.ID))
	s.markDirty()
}

// commitLanding schiebt main weiter – nur wenn main noch auf dem Stand steht, auf dem getestet wurde.
func (s *Server) commitLanding(l *Landing, p *Pipeline) {
	dir := s.repoDir(l.Repo)
	lk := s.repoLock(l.Repo)
	lk.Lock()
	err := exec.Command("git", "-C", dir, "update-ref", "-m", "saga land "+l.ID, "refs/heads/"+landTarget, l.Candidate, l.Base).Run()
	lk.Unlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		if l.Attempts >= 5 {
			s.finishLanding(l, "abgelehnt", "main hat sich fünfmal während des Tests bewegt – später neu landen")
			return
		}
		l.Status = "wartet" // main hat sich bewegt: neu mergen und testen
		s.publish("land", l.Repo, fmt.Sprintf("Landung %s: main hat sich bewegt – neuer Versuch", l.ID))
		s.markDirty()
		return
	}
	now := time.Now()
	msg := strings.TrimSpace(gitOutIn(dir, "log", "-1", "--format=%s", l.Candidate))
	mp := &Pipeline{ID: s.newID("p"), Repo: l.Repo, Ref: landTarget, SHA: l.Candidate, Message: msg, Author: l.By,
		Status: "gelandet", Note: fmt.Sprintf("über die Merge-Queue gelandet (%s), getestet in Lauf %s", l.ID, p.ID),
		Created: now, Finished: &now, JobIDs: []string{}}
	s.pipelines[mp.ID] = mp
	s.order = append(s.order, mp.ID)
	s.finishLanding(l, "gelandet", fmt.Sprintf("main %s → %s", short8(l.Base), short8(l.Candidate)))
}

// ---------- Befehl: saga land ----------

func runLand(args []string) {
	fs := flag.NewFlagSet("land", flag.ExitOnError)
	server := fs.String("server", envOr("SAGA_SERVER", "http://127.0.0.1:7420"), "Adresse des Servers")
	repo := fs.String("repo", "", "Repo-Name (Standard: aus den Remotes)")
	timeout := fs.Int("timeout", 900, "höchstens so viele Sekunden warten")
	noWait := fs.Bool("nicht-warten", false, "nur anmelden, nicht auf das Ergebnis warten")
	fs.Parse(args)

	branch := fs.Arg(0)
	sha := ""
	if branch == "" {
		branch = gitOut("rev-parse", "--abbrev-ref", "HEAD")
		sha = gitOut("rev-parse", "HEAD")
	} else if b := gitOut("rev-parse", "-q", "--verify", "refs/heads/"+branch); b != "" {
		sha = b
	}
	if *repo == "" {
		*repo = repoFromRemotes(*server)
	}
	if branch == "" || branch == "HEAD" || *repo == "" {
		fmt.Fprintln(os.Stderr, "saga land: Branch oder Repo nicht bestimmbar – auf einem Branch aufrufen oder Branch und -repo angeben")
		os.Exit(4)
	}
	tok := clientToken()
	body, _ := json.Marshal(map[string]string{"branch": branch, "sha": sha})
	req, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/repos/%s/land", *server, *repo), strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Fprintln(os.Stderr, "saga land: Server nicht erreichbar:", err)
		os.Exit(4)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		fmt.Fprintf(os.Stderr, "saga land: %s – %s\n", resp.Status, strings.TrimSpace(string(raw)))
		os.Exit(4)
	}
	var l Landing
	json.Unmarshal(raw, &l)
	fmt.Printf("Saga · %s · %s@%s → %s · angemeldet als %s\n", l.Repo, l.Branch, short8(l.SHA), l.Target, l.ID)
	if *noWait {
		return
	}
	resp, err = authGet(fmt.Sprintf("%s/api/landings/%s/wait?timeout=%d", *server, l.ID, *timeout), tok)
	if err != nil {
		fmt.Fprintln(os.Stderr, "saga land: Verbindung verloren:", err)
		os.Exit(4)
	}
	defer resp.Body.Close()
	var res struct {
		Landing  Landing   `json:"landing"`
		Pipeline *Pipeline `json:"pipeline"`
		TimedOut bool      `json:"timed_out"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		fmt.Fprintln(os.Stderr, "saga land: Antwort nicht lesbar")
		os.Exit(4)
	}
	r := res.Landing
	switch {
	case res.TimedOut:
		fmt.Printf("  läuft noch (%s) – Wartezeit abgelaufen\n", r.Status)
		os.Exit(3)
	case r.Status == "gelandet":
		fmt.Printf("  ✓ gelandet: %s\n", r.Note)
	default:
		fmt.Printf("  ✗ %s: %s\n", r.Status, r.Note)
		if r.Status == "rot" && res.Pipeline != nil {
			// Die Fehlerzeilen zeigt saga wait für den getesteten Stand.
			fmt.Printf("\nDetails: saga wait -repo %s %s\n", r.Repo, r.Candidate)
		}
	}
	switch r.Status {
	case "gelandet":
		os.Exit(0)
	case "konflikt":
		os.Exit(5)
	case "rot":
		os.Exit(1)
	default:
		os.Exit(6)
	}
}
