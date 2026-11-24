package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setup(t *testing.T) (*Server, *httptest.Server, string) {
	t.Helper()
	s, err := newTestServer(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	return s, ts, work
}

func status(t *testing.T, c *http.Client, method, url, tok, host string) int {
	t.Helper()
	req, _ := http.NewRequest(method, url, nil)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if host != "" {
		req.Host = host
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode
}

func gitTry(dir string, env []string, args ...string) (string, error) {
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid"), env...)
	out, err := c.CombinedOutput()
	return string(out), err
}

func TestAnmeldungUndRollen(t *testing.T) {
	s, ts, work := setup(t)
	lesen, runner := neuesToken(), neuesToken()
	path := filepath.Join(s.dataDir, "tokens.json")
	list, _ := readTokens(path)
	list = append(list,
		tokenEintrag{Name: "leser", Rollen: []string{"lesen"}, Hash: tokenHash(lesen)},
		tokenEintrag{Name: "runner", Rollen: []string{"runner"}, Hash: tokenHash(runner)})
	writeTokens(path, list)

	if c := status(t, ohneToken, "GET", ts.URL+"/api/state", "", ""); c != 401 {
		t.Errorf("ohne Token: %d statt 401", c)
	}
	if c := status(t, ohneToken, "GET", ts.URL+"/api/state", "saga_falsch", ""); c != 401 {
		t.Errorf("falsches Token: %d statt 401", c)
	}
	if c := status(t, ohneToken, "GET", ts.URL+"/api/state", lesen, ""); c != 200 {
		t.Errorf("Lesetoken auf Lese-API: %d statt 200", c)
	}
	if c := status(t, ohneToken, "GET", ts.URL+"/runner/connect?name=x&slots=1", lesen, ""); c != 403 {
		t.Errorf("Lesetoken als Runner: %d statt 403", c)
	}
	if c := status(t, ohneToken, "GET", ts.URL+"/api/state", runner, ""); c != 403 {
		t.Errorf("Runner-Token auf Lese-API: %d statt 403", c)
	}
	if c := status(t, ohneToken, "POST", ts.URL+"/api/repos/probe/land", runner, ""); c != 403 {
		t.Errorf("Runner-Token beim Landen: %d statt 403", c)
	}
	// DNS-Rebinding: fremder Host-Name wird abgewiesen, auch mit gültigem Token.
	if c := status(t, ohneToken, "GET", ts.URL+"/api/state", testToken, "boese.example:7420"); c != http.StatusMisdirectedRequest {
		t.Errorf("fremder Host: %d statt 421", c)
	}

	commitFile(t, work, "a.txt", "a", "Start")
	// git ohne Token: abgelehnt. Mit Lesetoken: clone ja, push nein.
	if out, err := gitTry(work, nil, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work"); err == nil {
		t.Fatalf("Push ohne Token angenommen: %s", out)
	}
	if out, err := gitTry(work, gitAuthEnv(lesen), "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work"); err == nil {
		t.Fatalf("Push mit Lesetoken angenommen: %s", out)
	}
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")
	if out, err := gitTry(t.TempDir(), gitAuthEnv(lesen), "clone", "-q", ts.URL+"/git/probe.git", "k"); err != nil {
		t.Fatalf("Clone mit Lesetoken: %v %s", err, out)
	}
	// Der Runner holt den Quellstand per git, darf aber nicht pushen.
	sha := git(t, work, "rev-parse", "HEAD")
	rdir := t.TempDir()
	gitTry(rdir, nil, "init", "-q")
	if out, err := gitTry(rdir, gitAuthEnv(runner), "fetch", "-q", "--depth", "1", ts.URL+"/git/probe.git", sha); err != nil {
		t.Fatalf("Runner kann den Quellstand nicht holen: %v %s", err, out)
	}
	if out, err := gitTry(work, gitAuthEnv(runner), "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/runner"); err == nil {
		t.Fatalf("Push mit Runner-Token angenommen: %s", out)
	}

	// Entziehen wirkt sofort.
	list, _ = readTokens(path)
	var rest []tokenEintrag
	for _, e := range list {
		if e.Name != "leser" {
			rest = append(rest, e)
		}
	}
	time.Sleep(10 * time.Millisecond) // andere Änderungszeit der Datei
	writeTokens(path, rest)
	if c := status(t, ohneToken, "GET", ts.URL+"/api/state", lesen, ""); c != 401 {
		t.Errorf("entzogenes Token: %d statt 401", c)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), testToken) {
		t.Error("Token steht im Klartext in tokens.json")
	}
}

func TestMainIstGeschuetzt(t *testing.T) {
	_, ts, work := setup(t)
	commitFile(t, work, "a.txt", "a", "Start")
	// Erster Push darf main anlegen.
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	commitFile(t, work, "a.txt", "b", "Direkt")
	out, err := gitTry(work, gitAuthEnv(testToken), "push", "-q", ts.URL+"/git/probe.git", "main")
	if err == nil || !strings.Contains(out, "main ist geschützt") {
		t.Fatalf("direkter Push auf main nicht abgelehnt: %v %s", err, out)
	}
	if out, err := gitTry(work, gitAuthEnv(testToken), "push", "-q", "--force", ts.URL+"/git/probe.git", ":main"); err == nil {
		t.Fatalf("Löschen von main nicht abgelehnt: %s", out)
	}
	if out, err := gitTry(work, gitAuthEnv(testToken), "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/saga/land/x"); err == nil {
		t.Fatalf("Push auf Saga-Ref nicht abgelehnt: %s", out)
	}
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/feature")
}

func TestJobOhneImageBrauchtFreigabe(t *testing.T) {
	s, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", "jobs:\n  host:\n    run:\n      - echo auf dem Mac\n  kiste:\n    image: alpine:3.20\n    run:\n      - echo ok\n", "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")
	var st stateView
	getJSON(t, ts.URL+"/api/state", &st)
	jobs := map[string]string{}
	for _, j := range st.Pipelines[0].Jobs {
		jobs[j.Name] = j.Status
	}
	if jobs["host"] != "failed" || jobs["kiste"] != "queued" {
		t.Fatalf("erwartet host=failed, kiste=queued, bekommen %v", jobs)
	}
	hostID := ""
	s.mu.Lock()
	for id, j := range s.jobs {
		if j.Name == "host" {
			hostID = id
		}
	}
	s.mu.Unlock()
	if b, _ := os.ReadFile(s.logPath(hostID)); !strings.Contains(string(b), "Abgelehnt: Jobs ohne image") {
		t.Fatalf("Begründung fehlt im Log: %q", b)
	}
	// Mit Freigabe läuft der Host-Job normal an.
	exec.Command("git", "-C", s.repoDir("probe"), "config", "saga.hostjobs", "true").Run()
	commitFile(t, work, "b.txt", "b", "Zwei")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")
	getJSON(t, ts.URL+"/api/state", &st)
	for _, j := range st.Pipelines[0].Jobs {
		if j.Status != "queued" {
			t.Fatalf("nach Freigabe: %s ist %s", j.Name, j.Status)
		}
	}
}

type landRes struct {
	Landing  Landing   `json:"landing"`
	Pipeline *Pipeline `json:"pipeline"`
}

func land(t *testing.T, ts *httptest.Server, branch string) landRes {
	t.Helper()
	resp, err := http.Post(ts.URL+"/api/repos/probe/land", "application/json", strings.NewReader(`{"branch":"`+branch+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	var l Landing
	json.NewDecoder(resp.Body).Decode(&l)
	resp.Body.Close()
	if resp.StatusCode != 202 {
		t.Fatalf("Landen angemeldet mit %s", resp.Status)
	}
	var res landRes
	getJSON(t, ts.URL+"/api/landings/"+l.ID+"/wait?timeout=20", &res)
	return res
}

const gruen = "jobs:\n  test:\n    image: alpine:3.20\n    run:\n      - echo ok\n"

func TestLandenMitMergeUndVorspulen(t *testing.T) {
	s, ts, work := setup(t)
	defer fakeRunner(t, ts.URL, 0)()
	commitFile(t, work, ".saga.yml", gruen, "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")

	// Zwei Agenten zweigen vom selben main ab und ändern verschiedene Dateien.
	git(t, work, "checkout", "-q", "-b", "a")
	commitFile(t, work, "a.txt", "a", "Agent A")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "a")
	git(t, work, "checkout", "-q", "main")
	git(t, work, "checkout", "-q", "-b", "b")
	commitFile(t, work, "b.txt", "b", "Agent B")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "b")

	// a baut auf main auf: Vorspulen. Warten, bis der Branch-Lauf grün ist.
	var w waitResult
	getJSON(t, ts.URL+"/api/repos/probe/commits/"+git(t, work, "rev-parse", "a")+"/wait?timeout=20", &w)
	ra := land(t, ts, "a")
	if ra.Landing.Status != "gelandet" || !ra.Landing.FastFwd {
		t.Fatalf("a: erwartet gelandet per Vorspulen, bekommen %+v", ra.Landing)
	}
	// b muss mit dem neuen main gemergt und als Kombination getestet werden.
	rb := land(t, ts, "b")
	if rb.Landing.Status != "gelandet" || rb.Landing.FastFwd || rb.Pipeline == nil || !strings.HasPrefix(rb.Pipeline.Ref, "land/") {
		t.Fatalf("b: erwartet gelandet per Merge mit eigenem Lauf, bekommen %+v / %+v", rb.Landing, rb.Pipeline)
	}
	dir := s.repoDir("probe")
	mainSHA := strings.TrimSpace(gitOutIn(dir, "rev-parse", "main"))
	if mainSHA != rb.Landing.Candidate {
		t.Fatalf("main steht auf %s, nicht auf dem getesteten Stand %s", mainSHA, rb.Landing.Candidate)
	}
	files := gitOutIn(dir, "ls-tree", "--name-only", "main")
	if !strings.Contains(files, "a.txt") || !strings.Contains(files, "b.txt") {
		t.Fatalf("main enthält nicht beide Änderungen: %s", files)
	}
	if out := gitOutIn(dir, "for-each-ref", "refs/saga/"); strings.TrimSpace(out) != "" {
		t.Fatalf("Hilfs-Refs nicht aufgeräumt: %s", out)
	}
	// Schon gelandet: nichts zu tun.
	rc := land(t, ts, "a")
	if rc.Landing.Status != "abgelehnt" {
		t.Fatalf("erneutes Landen von a: %+v", rc.Landing)
	}
}

func TestLandenRotUndKonflikt(t *testing.T) {
	s, ts, work := setup(t)
	defer fakeRunner(t, ts.URL, 1)() // alles rot
	commitFile(t, work, ".saga.yml", gruen, "Start")
	commitFile(t, work, "x.txt", "basis\n", "Basis")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	before := strings.TrimSpace(gitOutIn(s.repoDir("probe"), "rev-parse", "main"))

	git(t, work, "checkout", "-q", "-b", "rot")
	commitFile(t, work, "r.txt", "r", "Rot")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "rot")
	r := land(t, ts, "rot")
	if r.Landing.Status != "rot" {
		t.Fatalf("erwartet rot, bekommen %+v", r.Landing)
	}
	if now := strings.TrimSpace(gitOutIn(s.repoDir("probe"), "rev-parse", "main")); now != before {
		t.Fatal("main wurde trotz rotem Lauf bewegt")
	}

	// Konflikt: zwei Branches ändern dieselbe Zeile; der zweite landet nicht.
	s.mu.Lock()
	exec.Command("git", "-C", s.repoDir("probe"), "config", "saga.direkt", "true").Run()
	s.mu.Unlock()
	git(t, work, "checkout", "-q", "main")
	git(t, work, "checkout", "-q", "-b", "k")
	commitFile(t, work, "x.txt", "branch\n", "Branch ändert x")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "k")
	git(t, work, "checkout", "-q", "main")
	commitFile(t, work, "x.txt", "main\n", "main ändert x")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main") // erlaubt dank saga.direkt
	r = land(t, ts, "k")
	if r.Landing.Status != "konflikt" || !strings.Contains(r.Landing.Note, "x.txt") {
		t.Fatalf("erwartet Konflikt in x.txt, bekommen %+v", r.Landing)
	}
}

func tokenDazu(t *testing.T, s *Server, e tokenEintrag) string {
	t.Helper()
	tok := neuesToken()
	e.Hash = tokenHash(tok)
	path := filepath.Join(s.dataDir, "tokens.json")
	list, _ := readTokens(path)
	time.Sleep(10 * time.Millisecond)
	writeTokens(path, append(list, e))
	return tok
}

// loki-Fund: Ein Token mit schreiben durfte im freigegebenen Repo Host-Jobs starten.
func TestHostJobBrauchtRolleHost(t *testing.T) {
	s, ts, work := setup(t)
	schreiber := tokenDazu(t, s, tokenEintrag{Name: "agent", Rollen: []string{"schreiben"}})
	commitFile(t, work, ".saga.yml", "jobs:\n  host:\n    run:\n      - id\n", "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")
	exec.Command("git", "-C", s.repoDir("probe"), "config", "saga.hostjobs", "true").Run()

	pushUnd := func(tok, msg string) string {
		commitFile(t, work, msg+".txt", msg, msg)
		if out, err := gitTry(work, gitAuthEnv(tok), "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work"); err != nil {
			t.Fatalf("Push: %v %s", err, out)
		}
		var st stateView
		getJSON(t, ts.URL+"/api/state", &st)
		return st.Pipelines[0].Jobs[0].Status
	}
	if got := pushUnd(schreiber, "agent"); got != "failed" {
		t.Fatalf("Host-Job vom schreiben-Token: %s statt failed", got)
	}
	if got := pushUnd(testToken, "host"); got != "queued" {
		t.Fatalf("Host-Job vom host-Token: %s statt queued", got)
	}
}

// loki-Fund: Ein Branch ohne .saga.yml landete ungetestet auf main.
func TestLandenOhneTestsWirdAbgelehnt(t *testing.T) {
	s, ts, work := setup(t)
	defer fakeRunner(t, ts.URL, 0)()
	commitFile(t, work, "a.txt", "a", "Start ohne Pipeline")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	before := strings.TrimSpace(gitOutIn(s.repoDir("probe"), "rev-parse", "main"))
	git(t, work, "checkout", "-q", "-b", "ungetestet")
	commitFile(t, work, "b.txt", "b", "Ungetestet")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "ungetestet")
	r := land(t, ts, "ungetestet")
	if r.Landing.Status != "abgelehnt" || !strings.Contains(r.Landing.Note, "keine Tests") {
		t.Fatalf("erwartet Ablehnung ohne Tests, bekommen %+v", r.Landing)
	}
	if now := strings.TrimSpace(gitOutIn(s.repoDir("probe"), "rev-parse", "main")); now != before {
		t.Fatal("main wurde ohne Tests bewegt")
	}
}

// loki-Fund: Es gab keine Rechte je Repo.
func TestTokenNurFuerEinRepo(t *testing.T) {
	s, ts, work := setup(t)
	commitFile(t, work, "a.txt", "a", "Start")
	git(t, work, "push", "-q", ts.URL+"/git/erlaubt.git", "HEAD:refs/heads/work")
	git(t, work, "push", "-q", ts.URL+"/git/fremd.git", "HEAD:refs/heads/work")
	tok := tokenDazu(t, s, tokenEintrag{Name: "agent-x", Rollen: []string{"schreiben"}, Repos: []string{"erlaubt"}})

	if out, err := gitTry(work, gitAuthEnv(tok), "push", "-q", ts.URL+"/git/erlaubt.git", "HEAD:refs/heads/x"); err != nil {
		t.Fatalf("Push ins erlaubte Repo: %v %s", err, out)
	}
	if out, err := gitTry(work, gitAuthEnv(tok), "push", "-q", ts.URL+"/git/fremd.git", "HEAD:refs/heads/x"); err == nil {
		t.Fatalf("Push ins fremde Repo angenommen: %s", out)
	}
	if out, err := gitTry(work, gitAuthEnv(tok), "push", "-q", ts.URL+"/git/neu.git", "HEAD:refs/heads/x"); err == nil {
		t.Fatalf("beschränktes Token durfte ein neues Repo anlegen: %s", out)
	}
	for url, want := range map[string]int{
		"/api/repos/erlaubt/commits?ref=work": 200,
		"/api/repos/fremd/commits?ref=work":   403,
		"/api/state":                          403,
		"/api/metrics":                        403,
	} {
		if c := status(t, ohneToken, "GET", ts.URL+url, tok, ""); c != want {
			t.Errorf("%s: %d statt %d", url, c, want)
		}
	}
}

func TestRepoLoeschenBrauchtAdminUndLandetImPapierkorb(t *testing.T) {
	s, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", gruen, "Start")
	git(t, work, "push", "-q", ts.URL+"/git/weg.git", "HEAD:refs/heads/work")
	git(t, work, "push", "-q", ts.URL+"/git/bleibt.git", "HEAD:refs/heads/work")
	admin := tokenDazu(t, s, tokenEintrag{Name: "chef", Rollen: []string{"schreiben", "admin"}})

	if c := status(t, ohneToken, "DELETE", ts.URL+"/api/repos/weg", testToken, ""); c != 403 {
		t.Fatalf("Löschen ohne Rolle admin: %d statt 403", c)
	}
	if c := status(t, ohneToken, "DELETE", ts.URL+"/api/repos/weg", admin, ""); c != 200 {
		t.Fatalf("Löschen mit Rolle admin: %d statt 200", c)
	}
	var repos []repoView
	getJSON(t, ts.URL+"/api/repos", &repos)
	if len(repos) != 1 || repos[0].Name != "bleibt" {
		t.Fatalf("erwartet nur noch bleibt, bekommen %+v", repos)
	}
	var st stateView
	getJSON(t, ts.URL+"/api/state", &st)
	for _, p := range st.Pipelines {
		if p.SHA != "" && st.Queued > 1 {
			t.Fatalf("Jobs des gelöschten Repos warten noch: %d", st.Queued)
		}
	}
	if m, _ := filepath.Glob(filepath.Join(s.dataDir, "papierkorb", "weg-*.git")); len(m) != 1 {
		t.Fatalf("Repo nicht im Papierkorb: %v", m)
	}
}

func TestLeitstandZeigtNurVorhandeneBranches(t *testing.T) {
	_, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", gruen, "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/bleibt")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/kurz")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "--delete", "kurz")
	var m struct {
		Heads []metricHead `json:"heads"`
	}
	getJSON(t, ts.URL+"/api/metrics", &m)
	if len(m.Heads) != 1 || m.Heads[0].Ref != "bleibt" {
		t.Fatalf("erwartet nur bleibt, bekommen %+v", m.Heads)
	}
}
