package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"sort"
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
	// Seit: seit wann diese Änderung landen will. Kam die letzte Landung desselben
	// Branches mit Konflikt zurück und wird nachgebessert neu angemeldet, erbt sie den
	// Zeitpunkt – und fährt damit vor jüngeren Landungen (siehe ordneZug).
	Seit time.Time `json:"since,omitempty"`
	// KonfliktDateien: Bei Status konflikt die Dateien, an denen es kollidierte. Für sie
	// hat die Änderung kurz Vorfahrt (siehe vorfahrt), solange der Agent nachbessert.
	KonfliktDateien []string `json:"conflict_files,omitempty"`
	// Verloren: wie oft diese Änderung schon mit Konflikt zurückkam (erbt wie Seit).
	Verloren int `json:"lost,omitempty"`

	vorgeprueft string   // main, gegen das zuletzt auf Konflikte vorgeprüft wurde
	dateien     []string // vom Branch geänderte Dateien (seit der Abzweigung von main)
}

func (l *Landing) offen() bool { return l.Status == "waiting" || l.Status == "testing" }

func (l *Landing) seit() time.Time {
	if l.Seit.IsZero() {
		return l.Created
	}
	return l.Seit
}

// Vorrang nach Konflikt gilt nur, wenn zügig nachgebessert wird, und nicht ewig.
const (
	nachbesserFrist   = time.Hour
	vorrangHoechstens = 2 * time.Hour
)

// vorfahrtAb: Vorfahrt schon nach dem ersten verlorenen Konflikt. Gemessen (4 Agenten,
// eine heiße Zeile): ab dem zweiten Verlust steht die Stelle genauso still, nur später –
// mehr Anläufe, weniger Durchsatz. Ab dem ersten: fair, höchstens 4 Anläufe.
const vorfahrtAb = 1

// vorfahrtFrist: So lange halten jüngere Landungen still, die an den Dateien eines
// verlorenen Konflikts ändern – Zeit für den Agenten, nachzubessern und neu anzumelden.
// Ohne diese Ruhe bewegt sich main an der heißen Stelle schon wieder, während er
// nachbessert, und er kollidiert erneut; Vorrang im Zug allein hilft dagegen nicht.
const vorfahrtFrist = 3 * time.Minute

// vorfahrt liefert die ältere Änderung, der l gerade Vorfahrt lassen muss: Sie kam an
// Dateien, die l auch ändert, mit Konflikt zurück, wird nachgebessert und ist noch nicht
// neu angemeldet (unter s.mu).
func (s *Server) vorfahrt(l *Landing, jetzt time.Time) *Landing {
	if len(l.dateien) == 0 {
		return nil
	}
	gesehen := map[string]bool{}
	for i, n := len(s.landOrder)-1, 0; i >= 0 && n < 500; i, n = i-1, n+1 {
		v := s.landings[s.landOrder[i]]
		if v.Repo != l.Repo || gesehen[v.Branch] {
			continue
		}
		gesehen[v.Branch] = true // nur die jüngste Landung je Branch zählt
		if v.Branch == l.Branch || v.Status != "conflict" || v.Verloren < vorfahrtAb || v.Finished == nil || jetzt.Sub(*v.Finished) >= vorfahrtFrist ||
			!v.seit().Before(l.seit()) {
			continue
		}
		for _, f := range v.KonfliktDateien {
			for _, g := range l.dateien {
				if f == g {
					return v
				}
			}
		}
	}
	return nil
}

// konfliktZurueck beendet eine Landung mit Konflikt gegen main (unter s.mu).
func (s *Server) konfliktZurueck(l *Landing, main string, files []string) {
	l.KonfliktDateien = files
	l.Verloren++
	s.finishLanding(l, "conflict", fmt.Sprintf("conflict with %s@%s in: %s – update the branch from main and push again", landTarget, short8(main), strings.Join(files, ", ")))
}

// erbeSeit sucht die letzte Landung desselben Branches: Endete sie mit Konflikt
// und ist das nicht lange her, setzt die neue Landung deren Wartezeit fort (unter s.mu).
func (s *Server) erbeSeit(repo, branch string, jetzt time.Time) (time.Time, int) {
	for i := len(s.landOrder) - 1; i >= 0; i-- {
		v := s.landings[s.landOrder[i]]
		if v.Repo != repo || v.Branch != branch || v.offen() {
			continue
		}
		if v.Status == "conflict" && v.Finished != nil && jetzt.Sub(*v.Finished) < nachbesserFrist && jetzt.Sub(v.seit()) < vorrangHoechstens {
			return v.seit(), v.Verloren
		}
		break
	}
	return jetzt, 0
}

// ordneZug sortiert die offenen Landungen eines Repos nach Wartezeit: Wer nach einem
// Konflikt nachgebessert hat, fährt vor jüngeren Änderungen. Ohne das verliert an einer
// heiß umkämpften Stelle immer wieder derselbe Agent – während er nachbessert, belegt ein
// anderer den Platz vorn, und er kollidiert erneut. Ein Wagen, dessen Lauf auf dem
// aktuellen main schon grün ist, bleibt vorn: Er landet in diesem Schritt (unter s.mu).
func (s *Server) ordneZug(zug []*Landing, main string) {
	fertig := func(l *Landing) bool {
		p := s.pipelines[l.PipelineID]
		return l.Status == "testing" && l.Base == main && p != nil && p.Status == "success"
	}
	sort.SliceStable(zug, func(i, j int) bool {
		fi, fj := fertig(zug[i]), fertig(zug[j])
		if fi != fj {
			return fi
		}
		return zug[i].seit().Before(zug[j].seit())
	})
}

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
		# Erster Push in ein Repo ohne main: nur admin (SAGA_ADMIN setzt der Server) –
		# sonst landete ungeprüfter Code direkt auf main und liefe als vertraut.
		if [ "$old" = "$null" ] && ! git rev-parse -q --verify refs/heads/main >/dev/null; then
			if [ "${SAGA_ADMIN:-}" = "1" ]; then
				continue
			fi
			echo "Saga: main does not exist yet – an admin pushes the first state of main" >&2
			rc=1
			continue
		fi
		# saga.direct (früher saga.direkt): main direkt beschreibbar.
		if [ "$(git config --bool saga.direct 2>/dev/null)" = "true" ] || [ "$(git config --bool saga.direkt 2>/dev/null)" = "true" ]; then
			continue
		fi
		echo "Saga: main is protected. Push a branch and land it:" >&2
		echo "Saga:   git push saga HEAD:refs/heads/<branch> && saga land <branch>" >&2
		rc=1 ;;
	refs/heads/land/*)
		echo "Saga: branches under land/ are reserved for the merge train" >&2
		rc=1 ;;
	refs/heads/tags/*)
		echo "Saga: branches under tags/ are reserved (would be confused with tags)" >&2
		rc=1 ;;
	refs/tags/main|refs/tags/heads/*|refs/tags/refs/*|refs/tags/land/*)
		echo "Saga: tag $ref would be confused with a branch – choose another name" >&2
		rc=1 ;;
	refs/heads/*|refs/tags/*) ;;
	*)
		echo "Saga: $ref may not be pushed" >&2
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
		http.Error(w, "expected Content-Type application/json", http.StatusUnsupportedMediaType)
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
		http.Error(w, "expected JSON with branch", 400)
		return
	}
	if !refName.MatchString(body.Branch) || strings.Contains(body.Branch, "..") || body.Branch == landTarget {
		http.Error(w, "invalid branch", 400)
		return
	}
	if body.SHA != "" && !shaName.MatchString(body.SHA) {
		http.Error(w, "invalid commit", 400)
		return
	}
	lk := s.repoLock(repo)
	lk.Lock()
	l, code, text := s.landungAnlegen(repo, body.Branch, body.SHA, wer(r), hatRolle(r, "admin"))
	lk.Unlock()
	if l == nil {
		http.Error(w, text, code)
		return
	}
	s.mu.Lock()
	b, _ := json.Marshal(l)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code) // 202 neu angemeldet, 200 schon in der Warteschlange
	w.Write(b)
}

// landungAnlegen meldet einen Branch für den Merge-Train an (ohne s.mu). Bei Fehler:
// nil, HTTP-Code und Meldung.
func (s *Server) landungAnlegen(repo, branch, sha, wer string, admin bool) (*Landing, int, string) {
	head := strings.TrimSpace(gitOutIn(s.repoDir(repo), "rev-parse", "-q", "--verify", "refs/heads/"+branch))
	if head == "" {
		return nil, 404, "branch " + branch + " does not exist in Saga – push it first"
	}
	if sha != "" && !strings.HasPrefix(head, sha) {
		return nil, 409, fmt.Sprintf("branch %s is at %s in Saga, not at %s – push first", branch, head[:8], sha)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.landOrder {
		if l := s.landings[id]; l.Repo == repo && l.Branch == branch && l.SHA == head && l.offen() {
			return l, 200, "" // schon in der Warteschlange
		}
	}
	if grund := s.landeRegel(repo, branch, head, admin); grund != "" {
		return nil, 403, grund
	}
	jetzt := time.Now()
	l := &Landing{ID: s.newID("l"), Repo: repo, Branch: branch, SHA: head, Target: landTarget, By: wer,
		Status: "waiting", Created: jetzt, Admin: admin}
	l.Seit, l.Verloren = s.erbeSeit(repo, branch, jetzt)
	s.landings[l.ID] = l
	s.landOrder = append(s.landOrder, l.ID)
	s.publish("land", repo, fmt.Sprintf("%s wants to land %s@%s on %s (%s)", l.By, l.Branch, head[:8], landTarget, l.ID))
	s.kickLanding(repo)
	s.markDirty()
	return l, http.StatusAccepted, ""
}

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
		// Unter /api/repos/{repo}/… nur Landungen dieses Repos – sonst läse ein auf ein
		// Repo beschränktes Token Landungen fremder Repos.
		if l == nil || (r.PathValue("repo") != "" && l.Repo != r.PathValue("repo")) {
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
	s.publish("land", l.Repo, fmt.Sprintf("landing %s (%s): %s – %s", l.ID, l.Branch, status, note))
	if status != "landed" {
		s.mailen(l.Repo, fmt.Sprintf("landing of %s: %s", l.Branch, status),
			fmt.Sprintf("The landing of %s (%s, started by %s) is %s.\n\n%s\n", l.Branch, short8(l.SHA), l.By, status, note))
	}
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
	s.publish("pipeline", p.Repo, fmt.Sprintf("pipeline %s canceled: %s", p.ID, grund))
}

// zugSchritt entscheidet über den vordersten Wagen und baut den Rest des Zuges
// (neu) auf. Rückgabe: ob sich etwas getan hat.
func (s *Server) zugSchritt(repo string, zug []*Landing) bool {
	dir := s.repoDir(repo)
	main := strings.TrimSpace(gitOutIn(dir, "rev-parse", "-q", "--verify", "refs/heads/"+landTarget))

	for _, l := range zug {
		s.mu.Lock()
		fehlt := l.dateien == nil
		s.mu.Unlock()
		if fehlt && main != "" {
			d := strings.Fields(gitOutIn(dir, "diff", "--name-only", "--no-renames", main+"..."+l.SHA))
			s.mu.Lock()
			l.dateien = append([]string{}, d...)
			s.mu.Unlock()
		}
	}
	jetzt := time.Now()

	// 1. Der vorderste Wagen: landen, aussortieren oder warten.
	s.mu.Lock()
	s.ordneZug(zug, main)
	kopf := zug[0]
	p := s.pipelines[kopf.PipelineID]
	if kopf.Status == "testing" && kopf.Base == main && p != nil && s.vorfahrt(kopf, jetzt) == nil {
		switch p.Status {
		case "success":
			s.mu.Unlock()
			return s.commitLanding(kopf, p, len(zug)-1)
		case "skipped":
			s.finishLanding(kopf, "rejected", "no tests ("+p.Note+") – main only gets tested states")
			s.mu.Unlock()
			return true
		case "failed":
			s.finishLanding(kopf, "failed", fmt.Sprintf("pipeline %s failed – main stays at %s", p.ID, short8(main)))
			s.mu.Unlock()
			return true
		case "manual":
			s.finishLanding(kopf, "rejected", fmt.Sprintf("pipeline %s is waiting for a manual job – the merge train only allows jobs that need no manual start (use rules for main)", p.ID))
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
		if v := s.vorfahrt(l, jetzt); v != nil {
			if l.Status == "testing" {
				s.abbrechenLauf(p, fmt.Sprintf("%s has priority", v.Branch))
				l.Status, l.PipelineID = "waiting", ""
			}
			if note := fmt.Sprintf("waiting: priority for %s, which is fixing %s", v.Branch, strings.Join(v.KonfliktDateien, ", ")); l.Note != note {
				l.Note = note
				s.markDirty()
			}
			s.mu.Unlock()
			continue
		}
		passt := l.Status == "testing" && l.Base == spitze && laufGueltig(p)
		if passt {
			spitze = l.Candidate
			s.mu.Unlock()
			continue
		}
		if l.Status == "testing" { // Basis hat sich geändert: alter Lauf ist wertlos
			s.abbrechenLauf(p, fmt.Sprintf("base of %s changed", l.Branch))
			l.Status, l.PipelineID = "waiting", ""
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
		pruefen := l.Status == "waiting" && l.vorgeprueft != main
		l.vorgeprueft = main
		s.mu.Unlock()
		if !pruefen {
			continue
		}
		if files, ok := konflikt(dir, main, l.SHA); ok {
			s.mu.Lock()
			if l.offen() {
				s.konfliktZurueck(l, main, files)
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
// Merge-Regeln (.gitattributes, z. B. merge=union für Listen) gelten aus der Basis,
// nicht aus dem Branch – wie die Tests: Wer landen will, kann sie nicht lockern.
func konflikt(dir, basis, sha string) ([]string, bool) {
	if exec.Command("git", "-C", dir, "merge-base", "--is-ancestor", basis, sha).Run() == nil {
		return nil, false
	}
	out, err := exec.Command("git", "--attr-source="+basis, "-C", dir, "merge-tree", "--write-tree", "--name-only", "--no-messages", basis, sha).Output()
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
		return fail("rejected", "no "+landTarget+" in the repo – the first state of main comes by push")
	}
	if head := strings.TrimSpace(gitOutIn(dir, "rev-parse", "-q", "--verify", "refs/heads/"+l.Branch)); head != l.SHA {
		return fail("rejected", fmt.Sprintf("branch %s changed since the landing was requested (%s → %s) – land again", l.Branch, short8(l.SHA), short8(head)))
	}
	if l.Candidate != "" && exec.Command("git", "-C", dir, "merge-base", "--is-ancestor", l.Candidate, main).Run() == nil {
		// main wurde schon auf diesen Kandidaten geschoben, gespeichert wurde es nicht mehr (Absturz).
		s.mu.Lock()
		s.gelandet(l, l.PipelineID, "detected after restart")
		s.mu.Unlock()
		return "", false
	}
	if exec.Command("git", "-C", dir, "merge-base", "--is-ancestor", l.SHA, main).Run() == nil {
		return fail("rejected", "nothing to land: "+l.Branch+" is already in "+landTarget)
	}

	cand, ff := "", false
	if exec.Command("git", "-C", dir, "merge-base", "--is-ancestor", basis, l.SHA).Run() == nil {
		cand, ff = l.SHA, true // baut auf der Basis auf: Vorspulen
	} else {
		out, err := exec.Command("git", "--attr-source="+basis, "-C", dir, "merge-tree", "--write-tree", "--name-only", "--messages", basis, l.SHA).Output()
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
						l.Note = "waiting: conflict with a landing ahead in the train (" + strings.Join(files, ", ") + ")"
						s.markDirty()
					}
					s.mu.Unlock()
					return "", false
				}
				s.mu.Lock()
				s.konfliktZurueck(l, main, files)
				s.mu.Unlock()
				return "", false
			}
			return fail("rejected", "merge-tree failed: "+err.Error())
		}
		msg := fmt.Sprintf("Merge %s into %s (Saga merge train, %s)\n\nRequested by %s.\n", l.Branch, landTarget, l.ID, l.By)
		c := exec.Command("git", "-C", dir, "commit-tree", lines[0], "-p", basis, "-p", l.SHA, "-F", "-")
		c.Stdin = strings.NewReader(msg)
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Saga", "GIT_AUTHOR_EMAIL=saga@localhost",
			"GIT_COMMITTER_NAME=Saga", "GIT_COMMITTER_EMAIL=saga@localhost")
		b, err := c.Output()
		if err != nil {
			return fail("rejected", "commit-tree failed: "+err.Error())
		}
		cand = strings.TrimSpace(string(b))
	}
	// Der Kandidat bekommt eine eigene Ref, damit der Runner ihn holen kann.
	exec.Command("git", "-C", dir, "update-ref", "refs/saga/land/"+l.ID, cand).Run()
	// Die Tests kommen aus der Basis (main oder dem Kandidaten davor), nicht aus dem
	// Branch: Wer landen will, kann sie nicht entschärfen. Ändert ein Vorgänger im Zug
	// die Pipeline, testen die Wagen dahinter schon mit der neuen – so wie main sie
	// nach dessen Landung hat.
	// Ohne Pipeline-Datei in der Basis gibt es keine geschützte Pipeline – und ein Kandidat,
	// der sie löscht, nähme allen späteren Landungen die Tests.
	hatPipeline := func(rev string) bool {
		for _, d := range pipelineDateien {
			if exec.Command("git", "-C", dir, "cat-file", "-e", rev+":"+d.name).Run() == nil {
				return true
			}
		}
		return false
	}
	cfgVon := basis
	if !hatPipeline(basis) {
		// Erste Pipeline für main (z. B. nach dem Import): nur ein Admin darf sie landen.
		// Getestet wird dann mit der Pipeline des Kandidaten selbst – sie muss grün sein.
		if !l.Admin || !hatPipeline(cand) {
			return fail("rejected", "main has no pipeline yet – an admin lands the first .saga-ci.yml (saga land with an admin token)")
		}
		cfgVon = cand
	} else if !hatPipeline(cand) {
		return fail("rejected", "the pipeline file is deleted – main would be left without tests")
	}
	plan := s.planeLauf(l.Repo, cand, cfgVon)
	plan.aend = s.aenderungenFuer(l.Repo, cand, basis, plan.konf)
	// exists im Zug: Dateien aus main zählen mit – sonst schaltete ein Branch einen
	// Test aus main ab, indem er die Datei löscht, an der der Test hängt.
	plan.aend.baumDazu(s.repoDir(l.Repo), basis, plan.konf)
	// Geschützte Pfade (aus der Pipeline von main): Tests, Pipeline, Deploy-Skripte –
	// ein Agent soll sie nicht selbst entschärfen können. Ändern darf sie nur, wer mit
	// admin-Token landet.
	// Die Pipeline selbst (alle Pipeline-Dateien und ihre includes) ist immer geschützt,
	// auch ohne „geschuetzt:“ – sonst entschärfte ein Agent die Tests von main einfach.
	if plan.konf != nil && !l.Admin {
		geaendert := strings.Split(strings.TrimSpace(gitOutIn(dir, "diff", "--name-only", "--no-renames", basis, cand)), "\n")
		if treffer := geschuetzteTreffer(append(append(plan.konf.Geschuetzt, pipelineNamen()...), plan.konf.Dateien...), geaendert); len(treffer) > 0 {
			return fail("rejected", "changes protected paths ("+strings.Join(treffer, ", ")+") – only allowed when landing with an admin token")
		}
	}
	pipelinePfade := append([]string{"diff", "--quiet", basis, cand, "--"}, pipelineNamen()...)
	if plan.konf != nil {
		pipelinePfade = append(pipelinePfade, plan.konf.Dateien...)
	}
	gleicheTests := exec.Command("git", append([]string{"-C", dir}, pipelinePfade...)...).Run() == nil
	// Push-Läufe haben changes gegen den vorigen Push ausgewertet, nicht gegen main –
	// dann könnten Tests fehlen: nur Läufe aus dem Merge-Train übernehmen.
	// Gleiches gilt für exists: Der Push-Lauf kannte die Dateien aus main nicht.
	nurZug := plan.konf != nil && (plan.konf.nutztChanges() || plan.konf.brauchtBaum())

	s.mu.Lock()
	defer s.mu.Unlock()
	if !l.offen() {
		return "", false
	}
	l.Base, l.Candidate, l.FastFwd, l.Note = basis, cand, ff, ""
	l.Attempts++
	platz := "at the front of the train"
	if basis != main {
		platz = "behind another landing"
	}
	// Ist genau dieser Stand schon grün oder läuft sein Lauf noch, wird er mitbenutzt –
	// aber nur, wenn dort dieselbe Pipeline lief (Tests aus der Basis, nicht aus dem Branch).
	for i := len(s.order) - 1; gleicheTests && i >= 0; i-- {
		p := s.pipelines[s.order[i]]
		// Nur Läufe aus Push oder Merge-Train ohne eigene Variablen: Ein Lauf per Hand
		// könnte Tests über Variablen abgewählt haben.
		if p.Repo == l.Repo && p.SHA == cand && (p.Status == "success" || p.Status == "running") &&
			(p.Quelle == "merge_train" || p.Quelle == "push" && !nurZug) && len(p.Variablen) == 0 && !p.Unvertraut {
			l.PipelineID, l.Status = p.ID, "testing"
			s.publish("land", l.Repo, fmt.Sprintf("landing %s: %s %s, state already tested (%s, %s)", l.ID, l.Branch, platz, p.ID, laufName(p.Status)))
			s.markDirty()
			return cand, true
		}
	}
	p := s.startRun(l.Repo, "land/"+l.Branch, cand, plan)
	l.PipelineID, l.Status = p.ID, "testing"
	s.publish("land", l.Repo, fmt.Sprintf("landing %s: %s %s is being tested (pipeline %s)", l.ID, l.Branch, platz, p.ID))
	s.markDirty()
	return cand, true
}

func laufName(st string) string {
	if st == "running" {
		return "running"
	}
	return "passed"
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
			s.finishLanding(l, "rejected", "main moved five times during the test – land again later")
			return true
		}
		l.Status, l.PipelineID = "waiting", "" // main hat sich bewegt: neu bauen
		s.publish("land", l.Repo, fmt.Sprintf("landing %s: main moved – retrying", l.ID))
		s.markDirty()
		return true
	}
	note := ""
	if dahinter > 0 {
		note = fmt.Sprintf("%d more in the train", dahinter)
	}
	s.gelandet(l, p.ID, note)
	return true
}

// gelandet hält eine Landung als gelandet fest und legt den Stand von main als
// Eintrag an (unter s.mu).
func (s *Server) gelandet(l *Landing, laufID, zusatz string) {
	s.mainLauf(l.Repo, l.Candidate, l.By, s.pipelines[laufID], fmt.Sprintf("landed through the merge train (%s), tested in pipeline %s", l.ID, laufID))
	note := fmt.Sprintf("main %s → %s", short8(l.Base), short8(l.Candidate))
	if zusatz != "" {
		note += " · " + zusatz
	}
	s.finishLanding(l, "landed", note)
	s.mrGelandet(l)
}

// ---------- Befehl: saga land ----------

func runLand(args []string) {
	fs := flag.NewFlagSet("land", flag.ExitOnError)
	server := fs.String("server", envOr("SAGA_SERVER", "http://127.0.0.1:7420"), "server URL")
	repo := fs.String("repo", "", "repo name (default: from the git remotes)")
	timeout := fs.Int("timeout", 900, "wait at most this many seconds")
	noWait := fs.Bool("no-wait", false, "only request the landing, do not wait for the result")
	nachziehen := fs.Bool("sync", true, "on conflict merge main into the branch; if that is clean, push and land again")
	parseFlags(fs, args)

	branch := fs.Arg(0)
	aktuell := gitOut("rev-parse", "--abbrev-ref", "HEAD")
	if branch == "" {
		branch = aktuell
	}
	if *repo == "" {
		*repo = repoFromRemotes(*server)
	}
	if branch == "" || branch == "HEAD" || *repo == "" {
		fmt.Fprintln(os.Stderr, "saga land: cannot determine branch or repo – run it on a branch or pass the branch and -repo")
		os.Exit(4)
	}
	for runde := 1; ; runde++ {
		code := landeEinmal(*server, *repo, branch, *timeout, *noWait)
		// Nachziehen nur im eigenen, sauberen Arbeitsordner auf genau diesem Branch.
		if code != 5 || !*nachziehen || branch != aktuell || runde > 3 {
			os.Exit(code)
		}
		remote := sagaRemote(*server, *repo)
		if remote == "" || gitOut("status", "--porcelain", "--untracked-files=no") != "" {
			fmt.Printf("  sync skipped (no Saga remote or uncommitted changes) – merge main yourself and land again\n")
			os.Exit(code)
		}
		fmt.Printf("  ↻ fetching %s from %s and merging it into %s\n", landTarget, remote, branch)
		if out, err := gitTeil("fetch", "-q", remote, landTarget); err != nil {
			fmt.Fprintf(os.Stderr, "saga land: fetching %s failed: %s\n", landTarget, out)
			os.Exit(code)
		}
		if _, err := gitTeil("merge", "--no-edit", "-m", "Merge "+landTarget+" into "+branch+" (saga land)", "FETCH_HEAD"); err != nil {
			offen := gitOut("diff", "--name-only", "--diff-filter=U")
			if offen == "" {
				gitTeil("merge", "--abort")
				fmt.Fprintln(os.Stderr, "saga land: merge failed – merge main yourself and land again")
				os.Exit(code)
			}
			fmt.Printf("\n  conflicts merging %s in these files:\n", landTarget)
			for _, f := range strings.Split(offen, "\n") {
				fmt.Printf("    %s\n", f)
			}
			fmt.Printf("\n  resolve the conflicts, then: git add <files> && git commit --no-edit && git push %s %s && saga land\n", remote, branch)
			os.Exit(5)
		}
		if out, err := gitTeil("push", "-q", remote, "HEAD:refs/heads/"+branch); err != nil {
			fmt.Fprintf(os.Stderr, "saga land: pushing %s failed: %s\n", branch, out)
			os.Exit(4)
		}
		fmt.Printf("  ↻ merged cleanly and pushed – landing again\n")
	}
}

// gitTeil führt git im Arbeitsordner aus und liefert die Ausgabe für Meldungen.
func gitTeil(args ...string) (string, error) {
	c := exec.Command("git", args...)
	c.Env = append(os.Environ(), gitAuthEnv(clientToken())...) // Holen und Pushen mit dem Saga-Token
	out, err := c.CombinedOutput()
	return ohneSteuerzeichen(strings.TrimSpace(string(out))), err
}

// sagaRemote liefert den Namen des Remotes, das auf dieses Saga-Repo zeigt.
func sagaRemote(server, repo string) string {
	fallback := ""
	for _, line := range strings.Split(gitOut("remote", "-v"), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || f[2] != "(fetch)" {
			continue
		}
		if m := remoteRepo.FindStringSubmatch(f[1]); m != nil && m[1] == repo {
			if strings.HasPrefix(f[1], server) {
				return f[0]
			}
			if fallback == "" {
				fallback = f[0]
			}
		}
	}
	return fallback
}

// landeEinmal meldet den Branch an, wartet auf die Entscheidung und liefert den Exit-Code.
func landeEinmal(server, repo, branch string, timeout int, noWait bool) int {
	sha := gitOut("rev-parse", "-q", "--verify", "refs/heads/"+branch)
	tok := clientToken()
	body, _ := json.Marshal(map[string]string{"branch": branch, "sha": sha})
	req, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/repos/%s/land", server, repo), strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Fprintln(os.Stderr, "saga land: server not reachable:", err)
		return 4
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		fmt.Fprintf(os.Stderr, "saga land: HTTP %d – %s\n", resp.StatusCode, antwortKurz(raw))
		return 4
	}
	var l Landing
	json.Unmarshal(raw, &l)
	fmt.Printf("Saga · %s · %s@%s → %s · queued as %s\n", feld(l.Repo), feld(l.Branch), feld(short8(l.SHA)), feld(l.Target), feld(l.ID))
	if noWait {
		return 0
	}
	warteBody, warteStatus, err := warteAbruf("saga land", func(rest int) string {
		return fmt.Sprintf("%s/api/repos/%s/landings/%s/wait?timeout=%d", server, url.PathEscape(l.Repo), l.ID, rest)
	}, timeout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "saga land: server not reachable (%v) – landing %s continues there; check later with saga land\n", err, l.ID)
		return 4
	}
	var res struct {
		Landing  Landing   `json:"landing"`
		Pipeline *Pipeline `json:"pipeline"`
		TimedOut bool      `json:"timed_out"`
	}
	if err := json.Unmarshal(warteBody, &res); err != nil || warteStatus != 200 || res.Landing.ID == "" {
		hinweis := ""
		if warteStatus == 200 || warteStatus == 404 {
			hinweis = " – probably an older server: update the server first, then the clients"
		}
		fmt.Fprintf(os.Stderr, "saga land: cannot read the result (HTTP %d: %s)%s – landing %s continues\n",
			warteStatus, antwortKurz(warteBody), hinweis, l.ID)
		return 4
	}
	r := res.Landing
	switch {
	case res.TimedOut:
		fmt.Printf("  still running (%s) – timed out\n", feld(r.Status))
		return 3
	case r.Status == "landed":
		fmt.Printf("  ✓ landed: %s\n", ohneSteuerzeichen(r.Note))
	default:
		fmt.Printf("  ✗ %s: %s\n", feld(r.Status), ohneSteuerzeichen(r.Note))
		if r.Status == "failed" && res.Pipeline != nil {
			// Die Fehlerzeilen zeigt saga wait für den getesteten Stand.
			fmt.Printf("\nDetails: saga wait -repo %s %s\n", feld(r.Repo), feld(r.Candidate))
		}
	}
	switch r.Status {
	case "landed":
		return 0
	case "conflict":
		return 5
	case "failed":
		return 1
	default:
		return 6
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
		treffer = append(treffer[:5], fmt.Sprintf("… %d more", len(treffer)-5))
	}
	return treffer
}

// antwortKurz: Antwort des Servers für eine Fehlermeldung im Terminal – höchstens 200
// Zeichen, eine Zeile, ohne Steuerzeichen (eine Antwort könnte sonst Escape-Sequenzen
// ins Terminal schreiben, etwa die Zwischenablage setzen).
func antwortKurz(b []byte) string {
	s := strings.Join(strings.Fields(ohneSteuerzeichen(string(b))), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

// feld: ein einzelner Wert aus einer Antwort des Servers (Repo, Branch, Status, ID)
// für die Ausgabe im Terminal – bereinigt wie antwortKurz.
func feld(s string) string { return antwortKurz([]byte(s)) }
