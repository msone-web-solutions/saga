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
	"path"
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
//     inzwischen bewegt, wird der Kandidat neu gebaut.
//
// Mehrere Landungen fahren als Merge-Train: gestaffelte Kandidaten testen
// gleichzeitig (siehe landWorker). Direkte Pushes auf main lehnt ein
// pre-receive-Hook ab; nur die Merge-Queue schreibt main.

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
	Attempts   int        `json:"attempts"`
	FastFwd    bool       `json:"fast_forward,omitempty"`
	Admin      bool       `json:"admin,omitempty"` // angemeldet mit admin-Token: darf geschützte Pfade ändern
	Created    time.Time  `json:"created"`
	Finished   *time.Time `json:"finished,omitempty"`

	vorgeprueft string // main, gegen das zuletzt auf Konflikte vorgeprüft wurde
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
	# Auf dem Mac ist refs/heads/Main dieselbe Datei wie refs/heads/main: Schreibweise egal.
	case "$(printf %s "$ref" | tr '[:upper:]' '[:lower:]')" in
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
	refs/heads/land/*)
		echo "Saga: Branches unter land/ sind für die Merge-Queue reserviert" >&2
		rc=1 ;;
	refs/tags/main|refs/tags/heads/*|refs/tags/refs/*|refs/tags/land/*)
		echo "Saga: Tag $ref würde mit einem Branch verwechselt – anderen Namen wählen" >&2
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
	// Ein einzelner Push darf die Platte nicht füllen.
	exec.Command("git", "-C", dir, "config", "receive.maxInputSize", "500m").Run()
	return os.WriteFile(dir+"/hooks/pre-receive", []byte(preReceive), 0o755)
}

// ---------- Server ----------

func (s *Server) apiLand(w http.ResponseWriter, r *http.Request) {
	// Nur JSON: Ein Formular von einer fremden Seite (CSRF) kann diesen Typ nicht ohne Vorabprüfung senden.
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "Content-Type application/json erwartet", http.StatusUnsupportedMediaType)
		return
	}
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
	l := &Landing{ID: s.newID("l"), Repo: repo, Branch: body.Branch, SHA: head, Target: landTarget, By: wer(r),
		Status: "wartet", Created: time.Now(), Admin: hatRolle(r, "admin")}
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

// zugTiefe begrenzt, wie viele Kandidaten gleichzeitig getestet werden. Fällt ein
// Kandidat durch, werden die dahinter neu gebaut – zu viele auf Vorrat wären vergeudet.
const zugTiefe = 8

// landWorker fährt den Merge-Train eines Repos: Jede Landung bekommt einen
// Kandidaten, der auf dem Kandidaten davor aufbaut (main + A, main + A + B, …).
// Alle testen gleichzeitig. Der vorderste landet, sobald er grün ist und main
// noch auf seiner Basis steht; die dahinter sind dann schon fertig getestet.
// Fällt einer durch, fliegt nur er raus, und alle dahinter werden neu gebaut.
func (s *Server) landWorker(repo string) {
	for {
		s.mu.Lock()
		var zug []*Landing
		for _, id := range s.landOrder {
			if l := s.landings[id]; l.Repo == repo && l.offen() {
				zug = append(zug, l)
			}
		}
		if len(zug) == 0 {
			s.landWorkers[repo] = false
			s.mu.Unlock()
			return
		}
		changed := s.changed
		s.mu.Unlock()

		if !s.zugSchritt(repo, zug) {
			select {
			case <-changed:
			case <-time.After(5 * time.Second):
			}
		}
	}
}

func short8(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// laufGueltig: Der Lauf eines Kandidaten zählt noch (er läuft oder ist entschieden).
func laufGueltig(p *Pipeline) bool {
	return p != nil && p.Status != "superseded"
}

// abbrechenLauf beendet einen Kandidatenlauf, der nicht mehr gebraucht wird (unter s.mu).
// Branch-Läufe (beim Vorspulen mitbenutzt) bleiben unberührt.
func (s *Server) abbrechenLauf(p *Pipeline, grund string) {
	if p == nil || p.Status != "running" || !strings.HasPrefix(p.Ref, "land/") {
		return
	}
	now := time.Now()
	for _, jid := range p.JobIDs {
		s.cancelJob(s.jobs[jid])
	}
	p.Status, p.Finished = "superseded", &now
	s.publish("pipeline", p.Repo, fmt.Sprintf("Lauf %s abgebrochen: %s", p.ID, grund))
}

// zugSchritt entscheidet über den vordersten Wagen und baut den Rest des Zuges
// (neu) auf. Rückgabe: ob sich etwas getan hat.
func (s *Server) zugSchritt(repo string, zug []*Landing) bool {
	dir := s.repoDir(repo)
	main := strings.TrimSpace(gitOutIn(dir, "rev-parse", "-q", "--verify", "refs/heads/"+landTarget))

	// 1. Der vorderste Wagen: landen, aussortieren oder warten.
	kopf := zug[0]
	s.mu.Lock()
	p := s.pipelines[kopf.PipelineID]
	if kopf.Status == "testet" && kopf.Base == main && p != nil {
		switch p.Status {
		case "success":
			s.mu.Unlock()
			return s.commitLanding(kopf, p, len(zug)-1)
		case "skipped":
			s.finishLanding(kopf, "abgelehnt", "keine Tests ("+p.Note+") – main bekommt nur getestete Stände")
			s.mu.Unlock()
			return true
		case "failed":
			s.finishLanding(kopf, "rot", fmt.Sprintf("Lauf %s ist rot – main bleibt auf %s", p.ID, short8(main)))
			s.mu.Unlock()
			return true
		}
	}
	s.mu.Unlock()

	// 2. Den Zug von vorn prüfen: Jeder Wagen muss auf dem davor aufbauen.
	spitze, gebaut := main, false
	for i, l := range zug {
		if i >= zugTiefe {
			break
		}
		s.mu.Lock()
		p := s.pipelines[l.PipelineID]
		passt := l.Status == "testet" && l.Base == spitze && laufGueltig(p)
		if passt {
			spitze = l.Candidate
			s.mu.Unlock()
			continue
		}
		if l.Status == "testet" { // Basis hat sich geändert: alter Lauf ist wertlos
			s.abbrechenLauf(p, fmt.Sprintf("Basis von %s hat sich geändert", l.Branch))
			l.Status, l.PipelineID = "wartet", ""
			s.markDirty()
		}
		s.mu.Unlock()
		neu, ok := s.baueWagen(l, spitze, main)
		if ok {
			spitze = neu
		}
		s.mu.Lock()
		// Fortschritt nur, wenn gebaut oder entschieden – ein Wagen, der auf seinen
		// Vorgänger wartet, darf die Schleife nicht im Leerlauf drehen lassen.
		gebaut = gebaut || ok || !l.offen()
		s.mu.Unlock()
	}
	// 3. Wagen hinter der Zugtiefe: Kollidieren sie schon mit main, erfährt der Agent
	// das sofort – nicht erst, wenn sie nach vorn aufgerückt sind.
	for _, l := range zug[min(len(zug), zugTiefe):] {
		s.mu.Lock()
		pruefen := l.Status == "wartet" && l.vorgeprueft != main
		l.vorgeprueft = main
		s.mu.Unlock()
		if !pruefen {
			continue
		}
		if files, ok := konflikt(dir, main, l.SHA); ok {
			s.mu.Lock()
			if l.offen() {
				s.finishLanding(l, "konflikt", fmt.Sprintf("Konflikt mit %s@%s in: %s – Branch auf main aktualisieren und neu pushen", landTarget, short8(main), strings.Join(files, ", ")))
				gebaut = true
			}
			s.mu.Unlock()
		}
	}
	return gebaut
}

// konfliktMit sagt, ob sich sha nicht konfliktfrei auf basis mergen lässt.
func konfliktMit(dir, basis, sha string) bool {
	_, ok := konflikt(dir, basis, sha)
	return ok
}

// konflikt liefert die Dateien, in denen sich sha nicht auf basis mergen lässt.
func konflikt(dir, basis, sha string) ([]string, bool) {
	if exec.Command("git", "-C", dir, "merge-base", "--is-ancestor", basis, sha).Run() == nil {
		return nil, false
	}
	out, err := exec.Command("git", "-C", dir, "merge-tree", "--write-tree", "--name-only", "--no-messages", basis, sha).Output()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 1 {
		return nil, false
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	return lines[1:], true
}

// baueWagen erzeugt den Kandidaten einer Landung auf basis und startet seinen Lauf.
// ok=false: Die Landung ist erledigt (Konflikt, abgelehnt) oder wartet auf ihre Vorgänger.
func (s *Server) baueWagen(l *Landing, basis, main string) (string, bool) {
	dir := s.repoDir(l.Repo)
	fail := func(status, note string) (string, bool) {
		s.mu.Lock()
		s.finishLanding(l, status, note)
		s.mu.Unlock()
		return "", false
	}
	if main == "" {
		return fail("abgelehnt", "kein "+landTarget+" im Repo – der erste Stand von main kommt per Push")
	}
	if head := strings.TrimSpace(gitOutIn(dir, "rev-parse", "-q", "--verify", "refs/heads/"+l.Branch)); head != l.SHA {
		return fail("abgelehnt", fmt.Sprintf("Branch %s wurde seit dem Anmelden verändert (%s → %s) – neu landen", l.Branch, short8(l.SHA), short8(head)))
	}
	if l.Candidate != "" && exec.Command("git", "-C", dir, "merge-base", "--is-ancestor", l.Candidate, main).Run() == nil {
		// main wurde schon auf diesen Kandidaten geschoben, gespeichert wurde es nicht mehr (Absturz).
		s.mu.Lock()
		s.gelandet(l, l.PipelineID, "nach Neustart erkannt")
		s.mu.Unlock()
		return "", false
	}
	if exec.Command("git", "-C", dir, "merge-base", "--is-ancestor", l.SHA, main).Run() == nil {
		return fail("abgelehnt", "nichts zu landen: "+l.Branch+" ist schon in "+landTarget)
	}

	cand, ff := "", false
	if exec.Command("git", "-C", dir, "merge-base", "--is-ancestor", basis, l.SHA).Run() == nil {
		cand, ff = l.SHA, true // baut auf der Basis auf: Vorspulen
	} else {
		out, err := exec.Command("git", "-C", dir, "merge-tree", "--write-tree", "--name-only", "--messages", basis, l.SHA).Output()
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
				if basis != main && !konfliktMit(dir, main, l.SHA) {
					// Konflikt nur mit einem Wagen davor: warten, bis der entschieden ist.
					s.mu.Lock()
					if l.Note == "" {
						l.Note = "wartet: Konflikt mit einem Vorgänger im Zug (" + strings.Join(files, ", ") + ")"
						s.markDirty()
					}
					s.mu.Unlock()
					return "", false
				}
				return fail("konflikt", fmt.Sprintf("Konflikt mit %s@%s in: %s – Branch auf main aktualisieren und neu pushen", landTarget, short8(main), strings.Join(files, ", ")))
			}
			return fail("abgelehnt", "merge-tree fehlgeschlagen: "+err.Error())
		}
		msg := fmt.Sprintf("Merge %s in %s (Saga Merge-Train, %s)\n\nAngemeldet von %s.\n", l.Branch, landTarget, l.ID, l.By)
		c := exec.Command("git", "-C", dir, "commit-tree", lines[0], "-p", basis, "-p", l.SHA, "-F", "-")
		c.Stdin = strings.NewReader(msg)
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Saga", "GIT_AUTHOR_EMAIL=saga@localhost",
			"GIT_COMMITTER_NAME=Saga", "GIT_COMMITTER_EMAIL=saga@localhost")
		b, err := c.Output()
		if err != nil {
			return fail("abgelehnt", "commit-tree fehlgeschlagen: "+err.Error())
		}
		cand = strings.TrimSpace(string(b))
	}
	// Der Kandidat bekommt eine eigene Ref, damit der Runner ihn holen kann.
	exec.Command("git", "-C", dir, "update-ref", "refs/saga/land/"+l.ID, cand).Run()
	// Die Tests kommen aus der Basis (main oder dem Kandidaten davor), nicht aus dem
	// Branch: Wer landen will, kann sie nicht entschärfen. Ändert ein Vorgänger im Zug
	// die Pipeline, testen die Wagen dahinter schon mit der neuen – so wie main sie
	// nach dessen Landung hat. Nur ohne .saga.yml in der Basis zählt die des Kandidaten.
	// Ohne .saga.yml in der Basis gibt es keine geschützte Pipeline – und ein Kandidat,
	// der sie löscht, nähme allen späteren Landungen die Tests.
	if exec.Command("git", "-C", dir, "cat-file", "-e", basis+":.saga.yml").Run() != nil {
		return fail("abgelehnt", "main hat keine .saga.yml – die Pipeline kommt einmalig per saga.direkt auf main, danach wird gelandet")
	}
	if exec.Command("git", "-C", dir, "cat-file", "-e", cand+":.saga.yml").Run() != nil {
		return fail("abgelehnt", ".saga.yml wird gelöscht – main bliebe ohne Tests")
	}
	cfgVon := basis
	plan := s.planeLauf(l.Repo, cand, cfgVon)
	// Geschützte Pfade (aus der Pipeline von main): Tests, Pipeline, Deploy-Skripte –
	// ein Agent soll sie nicht selbst entschärfen können. Ändern darf sie nur, wer mit
	// admin-Token landet.
	if len(plan.cfg.Geschuetzt) > 0 && !l.Admin {
		geaendert := strings.Split(strings.TrimSpace(gitOutIn(dir, "diff", "--name-only", "--no-renames", basis, cand)), "\n")
		if treffer := geschuetzteTreffer(append(plan.cfg.Geschuetzt, ".saga.yml"), geaendert); len(treffer) > 0 {
			return fail("abgelehnt", "ändert geschützte Pfade ("+strings.Join(treffer, ", ")+") – das darf nur, wer mit admin-Token landet")
		}
	}
	gleicheTests := exec.Command("git", "-C", dir, "diff", "--quiet", basis, cand, "--", ".saga.yml").Run() == nil

	s.mu.Lock()
	defer s.mu.Unlock()
	if !l.offen() {
		return "", false
	}
	l.Base, l.Candidate, l.FastFwd, l.Note = basis, cand, ff, ""
	l.Attempts++
	platz := "vorn im Zug"
	if basis != main {
		platz = "hinter einem Vorgänger"
	}
	// Ist genau dieser Stand schon grün oder läuft sein Lauf noch, wird er mitbenutzt –
	// aber nur, wenn dort dieselbe Pipeline lief (Tests aus der Basis, nicht aus dem Branch).
	for i := len(s.order) - 1; gleicheTests && i >= 0; i-- {
		p := s.pipelines[s.order[i]]
		if p.Repo == l.Repo && p.SHA == cand && (p.Status == "success" || p.Status == "running") {
			l.PipelineID, l.Status = p.ID, "testet"
			s.publish("land", l.Repo, fmt.Sprintf("Landung %s: %s %s, Stand schon getestet (%s, %s)", l.ID, l.Branch, platz, p.ID, laufName(p.Status)))
			s.markDirty()
			return cand, true
		}
	}
	p := s.startRun(l.Repo, "land/"+l.Branch, cand, plan)
	l.PipelineID, l.Status = p.ID, "testet"
	s.publish("land", l.Repo, fmt.Sprintf("Landung %s: %s %s wird getestet (Lauf %s)", l.ID, l.Branch, platz, p.ID))
	s.markDirty()
	return cand, true
}

func laufName(st string) string {
	if st == "running" {
		return "läuft"
	}
	return "grün"
}

// commitLanding schiebt main weiter – nur wenn main noch auf der Basis steht, auf der getestet wurde.
func (s *Server) commitLanding(l *Landing, p *Pipeline, dahinter int) bool {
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
			return true
		}
		l.Status, l.PipelineID = "wartet", "" // main hat sich bewegt: neu bauen
		s.publish("land", l.Repo, fmt.Sprintf("Landung %s: main hat sich bewegt – neuer Versuch", l.ID))
		s.markDirty()
		return true
	}
	note := ""
	if dahinter > 0 {
		note = fmt.Sprintf("%d weitere im Zug", dahinter)
	}
	s.gelandet(l, p.ID, note)
	return true
}

// gelandet hält eine Landung als gelandet fest und legt den Stand von main als
// Eintrag an (unter s.mu).
func (s *Server) gelandet(l *Landing, laufID, zusatz string) {
	now := time.Now()
	msg := strings.TrimSpace(gitOutIn(s.repoDir(l.Repo), "log", "-1", "--format=%s", l.Candidate))
	mp := &Pipeline{ID: s.newID("p"), Repo: l.Repo, Ref: landTarget, SHA: l.Candidate, Message: msg, Author: l.By,
		Status: "gelandet", Note: fmt.Sprintf("über die Merge-Queue gelandet (%s), getestet in Lauf %s", l.ID, laufID),
		Created: now, Finished: &now, JobIDs: []string{}}
	s.pipelines[mp.ID] = mp
	s.order = append(s.order, mp.ID)
	note := fmt.Sprintf("main %s → %s", short8(l.Base), short8(l.Candidate))
	if zusatz != "" {
		note += " · " + zusatz
	}
	s.finishLanding(l, "gelandet", note)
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
	warteBody, warteStatus, err := warteAbruf("saga land", func(rest int) string {
		return fmt.Sprintf("%s/api/landings/%s/wait?timeout=%d", *server, l.ID, rest)
	}, *timeout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "saga land: Server nicht erreichbar (%v) – die Landung %s läuft dort weiter; Stand später mit saga land prüfen\n", err, l.ID)
		os.Exit(4)
	}
	var res struct {
		Landing  Landing   `json:"landing"`
		Pipeline *Pipeline `json:"pipeline"`
		TimedOut bool      `json:"timed_out"`
	}
	if err := json.Unmarshal(warteBody, &res); err != nil || warteStatus != 200 {
		fmt.Fprintln(os.Stderr, "saga land: Antwort nicht lesbar")
		os.Exit(4)
	}
	r := res.Landing
	switch {
	case res.TimedOut:
		fmt.Printf("  läuft noch (%s) – Wartezeit abgelaufen\n", r.Status)
		os.Exit(3)
	case r.Status == "gelandet":
		fmt.Printf("  ✓ gelandet: %s\n", ohneSteuerzeichen(r.Note))
	default:
		fmt.Printf("  ✗ %s: %s\n", r.Status, ohneSteuerzeichen(r.Note))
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

// geschuetzteTreffer liefert die geänderten Dateien, die unter einen geschützten
// Pfad fallen: genauer Name, Ordner (mit oder ohne / am Ende) oder Muster wie *.sh.
func geschuetzteTreffer(geschuetzt, geaendert []string) []string {
	var treffer []string
	for _, f := range geaendert {
		for _, g := range geschuetzt {
			g = strings.TrimPrefix(g, "./")
			ordner := strings.TrimSuffix(g, "/") + "/"
			ok, _ := path.Match(g, f)
			if f == g || strings.HasPrefix(f, ordner) || ok {
				treffer = append(treffer, f)
				break
			}
		}
	}
	if len(treffer) > 5 {
		treffer = append(treffer[:5], fmt.Sprintf("… %d weitere", len(treffer)-5))
	}
	return treffer
}
