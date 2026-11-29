package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
		tokenEintrag{Name: "leser", Rollen: []string{"read"}, Hash: tokenHash(lesen)},
		tokenEintrag{Name: "runner", Rollen: []string{"runner"}, Hash: tokenHash(runner)})
	writeTokens(path, list)

	if c := status(t, ohneToken, "GET", ts.URL+"/api/state", "", ""); c != 401 {
		t.Errorf("without token: %d instead of 401", c)
	}
	if c := status(t, ohneToken, "GET", ts.URL+"/api/state", "saga_falsch", ""); c != 401 {
		t.Errorf("wrong token: %d instead of 401", c)
	}
	if c := status(t, ohneToken, "GET", ts.URL+"/api/state", lesen, ""); c != 200 {
		t.Errorf("read token on read API: %d instead of 200", c)
	}
	if c := status(t, ohneToken, "GET", ts.URL+"/runner/connect?name=x&slots=1", lesen, ""); c != 403 {
		t.Errorf("read token as runner: %d instead of 403", c)
	}
	if c := status(t, ohneToken, "GET", ts.URL+"/api/state", runner, ""); c != 403 {
		t.Errorf("runner token on read API: %d instead of 403", c)
	}
	if c := status(t, ohneToken, "POST", ts.URL+"/api/repos/probe/land", runner, ""); c != 403 {
		t.Errorf("runner token when landing: %d instead of 403", c)
	}
	// DNS-Rebinding: fremder Host-Name wird abgewiesen, auch mit gültigem Token.
	if c := status(t, ohneToken, "GET", ts.URL+"/api/state", testToken, "boese.example:7420"); c != http.StatusMisdirectedRequest {
		t.Errorf("foreign host: %d instead of 421", c)
	}

	commitFile(t, work, "a.txt", "a", "Start")
	// git ohne Token: abgelehnt. Mit Lesetoken: clone ja, push nein.
	if out, err := gitTry(work, nil, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work"); err == nil {
		t.Fatalf("push without token accepted: %s", out)
	}
	if out, err := gitTry(work, gitAuthEnv(lesen), "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work"); err == nil {
		t.Fatalf("push with read token accepted: %s", out)
	}
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")
	if out, err := gitTry(t.TempDir(), gitAuthEnv(lesen), "clone", "-q", ts.URL+"/git/probe.git", "k"); err != nil {
		t.Fatalf("clone with read token: %v %s", err, out)
	}
	// Der Runner holt den Quellstand per git, darf aber nicht pushen.
	sha := git(t, work, "rev-parse", "HEAD")
	rdir := t.TempDir()
	gitTry(rdir, nil, "init", "-q")
	if out, err := gitTry(rdir, gitAuthEnv(runner), "fetch", "-q", "--depth", "1", ts.URL+"/git/probe.git", sha); err != nil {
		t.Fatalf("runner cannot fetch the source: %v %s", err, out)
	}
	if out, err := gitTry(work, gitAuthEnv(runner), "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/runner"); err == nil {
		t.Fatalf("push with runner token accepted: %s", out)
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
		t.Errorf("revoked token: %d instead of 401", c)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), testToken) {
		t.Error("token is in plain text in tokens.json")
	}
}

func TestMainIstGeschuetzt(t *testing.T) {
	_, ts, work := setup(t)
	commitFile(t, work, "a.txt", "a", "Start")
	// Erster Push darf main anlegen.
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	commitFile(t, work, "a.txt", "b", "Direkt")
	out, err := gitTry(work, gitAuthEnv(testToken), "push", "-q", ts.URL+"/git/probe.git", "main")
	if err == nil || !strings.Contains(out, "main is protected") {
		t.Fatalf("direct push to main not rejected: %v %s", err, out)
	}
	if out, err := gitTry(work, gitAuthEnv(testToken), "push", "-q", "--force", ts.URL+"/git/probe.git", ":main"); err == nil {
		t.Fatalf("deleting main not rejected: %s", out)
	}
	if out, err := gitTry(work, gitAuthEnv(testToken), "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/saga/land/x"); err == nil {
		t.Fatalf("push to Saga ref not rejected: %s", out)
	}
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/feature")
}

func TestJobOhneImageWirdAbgelehnt(t *testing.T) {
	s, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", "jobs:\n  host:\n    run:\n      - id\n  kiste:\n    image: alpine:3.20\n    run:\n      - echo ok\n", "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")
	var st stateView
	getJSON(t, ts.URL+"/api/state", &st)
	jobs := map[string]string{}
	for _, j := range st.Pipelines[0].Jobs {
		jobs[j.Name] = j.Status
	}
	if jobs["host"] != "failed" || jobs["kiste"] != "queued" {
		t.Fatalf("want host=failed, kiste=queued, got %v", jobs)
	}
	// Auch eine alte Freigabe im Repo ändert nichts mehr.
	exec.Command("git", "-C", s.repoDir("probe"), "config", "saga.hostjobs", "true").Run()
	commitFile(t, work, "b.txt", "b", "Zwei")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")
	getJSON(t, ts.URL+"/api/state", &st)
	for _, j := range st.Pipelines[0].Jobs {
		if j.Name == "host" && j.Status != "failed" {
			t.Fatalf("job without image despite old permission: %s", j.Status)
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
		t.Fatalf("landing requested with %s", resp.Status)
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
	if ra.Landing.Status != "landed" || !ra.Landing.FastFwd {
		t.Fatalf("a: want landed by fast-forward, got %+v", ra.Landing)
	}
	// b muss mit dem neuen main gemergt und als Kombination getestet werden.
	rb := land(t, ts, "b")
	if rb.Landing.Status != "landed" || rb.Landing.FastFwd || rb.Pipeline == nil || !strings.HasPrefix(rb.Pipeline.Ref, "land/") {
		t.Fatalf("b: want landed by merge with its own pipeline, got %+v / %+v", rb.Landing, rb.Pipeline)
	}
	dir := s.repoDir("probe")
	mainSHA := strings.TrimSpace(gitOutIn(dir, "rev-parse", "main"))
	if mainSHA != rb.Landing.Candidate {
		t.Fatalf("main is at %s, not at the tested state %s", mainSHA, rb.Landing.Candidate)
	}
	files := gitOutIn(dir, "ls-tree", "--name-only", "main")
	if !strings.Contains(files, "a.txt") || !strings.Contains(files, "b.txt") {
		t.Fatalf("main does not contain both changes: %s", files)
	}
	if out := gitOutIn(dir, "for-each-ref", "refs/saga/"); strings.TrimSpace(out) != "" {
		t.Fatalf("helper refs not cleaned up: %s", out)
	}
	// Schon gelandet: nichts zu tun.
	rc := land(t, ts, "a")
	if rc.Landing.Status != "rejected" {
		t.Fatalf("landing a again: %+v", rc.Landing)
	}
}

func TestLandenRotUndKonflikt(t *testing.T) {
	s, ts, work := setup(t)
	defer fakeRunner(t, ts.URL, 1)() // alles rot
	commitFile(t, work, ".saga.yml", gruen, "Start")
	commitFile(t, work, "x.txt", "basis\n", "Basis")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	before := strings.TrimSpace(gitOutIn(s.repoDir("probe"), "rev-parse", "main"))

	git(t, work, "checkout", "-q", "-b", "failed")
	commitFile(t, work, "r.txt", "r", "Rot")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "failed")
	r := land(t, ts, "failed")
	if r.Landing.Status != "failed" {
		t.Fatalf("want failed, got %+v", r.Landing)
	}
	if now := strings.TrimSpace(gitOutIn(s.repoDir("probe"), "rev-parse", "main")); now != before {
		t.Fatal("main moved despite a failed pipeline")
	}

	// Konflikt: zwei Branches ändern dieselbe Zeile; der zweite landet nicht.
	s.mu.Lock()
	exec.Command("git", "-C", s.repoDir("probe"), "config", "saga.direkt", "true").Run() // alter Name saga.direkt gilt weiter
	s.mu.Unlock()
	git(t, work, "checkout", "-q", "main")
	git(t, work, "checkout", "-q", "-b", "k")
	commitFile(t, work, "x.txt", "branch\n", "Branch ändert x")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "k")
	git(t, work, "checkout", "-q", "main")
	commitFile(t, work, "x.txt", "main\n", "main ändert x")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main") // erlaubt dank saga.direkt
	r = land(t, ts, "k")
	if r.Landing.Status != "conflict" || !strings.Contains(r.Landing.Note, "x.txt") {
		t.Fatalf("want conflict in x.txt, got %+v", r.Landing)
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
	if r.Landing.Status != "rejected" || !strings.Contains(r.Landing.Note, "pipeline") {
		t.Fatalf("want rejection without tests, got %+v", r.Landing)
	}
	if now := strings.TrimSpace(gitOutIn(s.repoDir("probe"), "rev-parse", "main")); now != before {
		t.Fatal("main moved without tests")
	}
}

// loki-Fund: Es gab keine Rechte je Repo.
func TestTokenNurFuerEinRepo(t *testing.T) {
	s, ts, work := setup(t)
	commitFile(t, work, "a.txt", "a", "Start")
	git(t, work, "push", "-q", ts.URL+"/git/erlaubt.git", "HEAD:refs/heads/work")
	git(t, work, "push", "-q", ts.URL+"/git/fremd.git", "HEAD:refs/heads/work")
	tok := tokenDazu(t, s, tokenEintrag{Name: "agent-x", Rollen: []string{"write"}, Repos: []string{"erlaubt"}})

	if out, err := gitTry(work, gitAuthEnv(tok), "push", "-q", ts.URL+"/git/erlaubt.git", "HEAD:refs/heads/x"); err != nil {
		t.Fatalf("push to allowed repo: %v %s", err, out)
	}
	if out, err := gitTry(work, gitAuthEnv(tok), "push", "-q", ts.URL+"/git/fremd.git", "HEAD:refs/heads/x"); err == nil {
		t.Fatalf("push to foreign repo accepted: %s", out)
	}
	if out, err := gitTry(work, gitAuthEnv(tok), "push", "-q", ts.URL+"/git/neu.git", "HEAD:refs/heads/x"); err == nil {
		t.Fatalf("restricted token was allowed to create a new repo: %s", out)
	}
	for url, want := range map[string]int{
		"/api/repos/erlaubt/commits?ref=work": 200,
		"/api/repos/fremd/commits?ref=work":   403,
		"/api/state":                          403,
		"/api/metrics":                        403,
	} {
		if c := status(t, ohneToken, "GET", ts.URL+url, tok, ""); c != want {
			t.Errorf("%s: %d instead of %d", url, c, want)
		}
	}
}

func TestRepoLoeschenBrauchtAdminUndLandetImPapierkorb(t *testing.T) {
	s, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", gruen, "Start")
	git(t, work, "push", "-q", ts.URL+"/git/weg.git", "HEAD:refs/heads/work")
	git(t, work, "push", "-q", ts.URL+"/git/bleibt.git", "HEAD:refs/heads/work")
	admin := tokenDazu(t, s, tokenEintrag{Name: "chef", Rollen: []string{"write", "admin"}})

	if c := status(t, ohneToken, "DELETE", ts.URL+"/api/repos/weg", testToken, ""); c != 403 {
		t.Fatalf("delete without role admin: %d instead of 403", c)
	}
	if c := status(t, ohneToken, "DELETE", ts.URL+"/api/repos/weg", admin, ""); c != 200 {
		t.Fatalf("delete with role admin: %d instead of 200", c)
	}
	var repos []repoView
	getJSON(t, ts.URL+"/api/repos", &repos)
	if len(repos) != 1 || repos[0].Name != "bleibt" {
		t.Fatalf("want only bleibt left, got %+v", repos)
	}
	var st stateView
	getJSON(t, ts.URL+"/api/state", &st)
	for _, p := range st.Pipelines {
		if p.SHA != "" && st.Queued > 1 {
			t.Fatalf("jobs of the deleted repo are still waiting: %d", st.Queued)
		}
	}
	if m, _ := filepath.Glob(filepath.Join(s.dataDir, "trash", "weg-*.git")); len(m) != 1 {
		t.Fatalf("repo not in trash: %v", m)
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
		t.Fatalf("want only bleibt, got %+v", m.Heads)
	}
}

// gesteuerterRunner hält alle Jobs fest, bis der Test sie freigibt; urteil
// entscheidet je Job über grün (0) oder rot (1).
type gesteuerterRunner struct {
	mu     sync.Mutex
	jobs   map[string]*Job
	urteil func(j *Job) int
}

func steuerRunner(t *testing.T, base string, urteil func(j *Job) int) *gesteuerterRunner {
	t.Helper()
	g := &gesteuerterRunner{jobs: map[string]*Job{}, urteil: urteil}
	resp, err := http.Get(base + "/runner/connect?name=zug&slots=32")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	go func() {
		dec := json.NewDecoder(resp.Body)
		for {
			var m runnerMsg
			if dec.Decode(&m) != nil {
				return
			}
			if m.Type == "job" {
				g.mu.Lock()
				g.jobs[m.Job.ID] = m.Job
				g.mu.Unlock()
				a := strconv.Itoa(m.Job.Attempt)
				if r, err := http.Post(base+"/runner/jobs/"+m.Job.ID+"/started", "application/json", strings.NewReader(`{"attempt":`+a+`}`)); err == nil {
					r.Body.Close()
				}
			}
		}
	}()
	return g
}

// freigeben meldet alle festgehaltenen Jobs als fertig.
func (g *gesteuerterRunner) freigeben(t *testing.T, base string) {
	g.mu.Lock()
	jobs := g.jobs
	g.jobs = map[string]*Job{}
	g.mu.Unlock()
	for _, j := range jobs {
		body := fmt.Sprintf(`{"runner":"zug","attempt":%d,"exit":%d}`, j.Attempt, g.urteil(j))
		if r, err := http.Post(base+"/runner/jobs/"+j.ID+"/done", "application/json", strings.NewReader(body)); err == nil {
			r.Body.Close()
		}
	}
}

func landungen(t *testing.T, ts *httptest.Server) map[string]Landing {
	var list []Landing
	getJSON(t, ts.URL+"/api/landings", &list)
	m := map[string]Landing{}
	for _, l := range list {
		if _, schon := m[l.Branch]; !schon { // neueste zuerst
			m[l.Branch] = l
		}
	}
	return m
}

func warteAuf(t *testing.T, was string, ok func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if ok() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out: %s", was)
}

func anmelden(t *testing.T, ts *httptest.Server, branch string) {
	t.Helper()
	anmeldenMit(t, ts, testToken, branch)
}

// anmeldenMit meldet eine Landung mit einem bestimmten Token an (Pipeline-Änderungen
// landet nur admin).
func anmeldenMit(t *testing.T, ts *httptest.Server, tok, branch string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/repos/probe/land", strings.NewReader(`{"branch":"`+branch+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 202 {
		t.Fatalf("requesting landing of %s: %s", branch, resp.Status)
	}
}

// Merge-Train: drei Landungen testen gleichzeitig auf gestaffelten Kandidaten.
// Fällt der mittlere durch, landen die anderen beiden trotzdem, ohne dass der
// rote Stand je auf main war.
func TestMergeTrainTestetGleichzeitigUndSortiertRotAus(t *testing.T) {
	s, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", gruen, "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	for _, b := range []string{"a", "b", "c"} {
		git(t, work, "checkout", "-q", "-b", b, "main")
		commitFile(t, work, b+".txt", b, "Agent "+b)
		git(t, work, "push", "-q", ts.URL+"/git/probe.git", b)
	}
	bSHA := git(t, work, "rev-parse", "b")
	// Alles, was b enthält, ist rot (wie ein echter Fehler in b).
	g := steuerRunner(t, ts.URL, func(j *Job) int {
		if exec.Command("git", "-C", s.repoDir("probe"), "merge-base", "--is-ancestor", bSHA, j.SHA).Run() == nil {
			return 1
		}
		return 0
	})
	for _, b := range []string{"a", "b", "c"} {
		anmelden(t, ts, b)
	}

	// Alle drei Wagen testen gleichzeitig, jeder auf dem davor.
	warteAuf(t, "drei Wagen im Test", func() bool {
		m := landungen(t, ts)
		return m["a"].Status == "testing" && m["b"].Status == "testing" && m["c"].Status == "testing"
	})
	m := landungen(t, ts)
	if m["b"].Base != m["a"].Candidate || m["c"].Base != m["b"].Candidate {
		t.Fatalf("train cars not stacked: a=%s b-base=%s b=%s c-base=%s", short8(m["a"].Candidate), short8(m["b"].Base), short8(m["b"].Candidate), short8(m["c"].Base))
	}

	// Runde 1: a grün und landet; b rot fliegt raus; c (auf b gebaut) wird neu auf a gebaut.
	warteAuf(t, "a landed, b failed", func() bool {
		g.freigeben(t, ts.URL)
		m := landungen(t, ts)
		return m["a"].Status == "landed" && m["b"].Status == "failed"
	})
	warteAuf(t, "c landed", func() bool {
		g.freigeben(t, ts.URL)
		return landungen(t, ts)["c"].Status == "landed"
	})
	files := gitOutIn(s.repoDir("probe"), "ls-tree", "--name-only", "main")
	if !strings.Contains(files, "a.txt") || !strings.Contains(files, "c.txt") || strings.Contains(files, "b.txt") {
		t.Fatalf("main should contain a and c, but not b: %s", files)
	}
	if exec.Command("git", "-C", s.repoDir("probe"), "merge-base", "--is-ancestor", bSHA, "main").Run() == nil {
		t.Fatal("the failed state b landed on main")
	}
}

// mimir/Fable: Auf dem Mac ist refs/heads/MAIN dieselbe Datei wie refs/heads/main.
func TestMainSchutzUnabhaengigVonSchreibweise(t *testing.T) {
	_, ts, work := setup(t)
	commitFile(t, work, "a.txt", "a", "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	commitFile(t, work, "a.txt", "b", "Vorbei am Schutz?")
	for _, ziel := range []string{"HEAD:refs/heads/MAIN", "HEAD:refs/heads/Main", "HEAD:refs/heads/land/x"} {
		if out, err := gitTry(work, gitAuthEnv(testToken), "push", "-q", ts.URL+"/git/probe.git", ziel); err == nil {
			t.Errorf("%s was accepted: %s", ziel, out)
		}
	}
}

// Fable: Ein Branch darf seine eigenen Tests nicht entschärfen, um grün zu landen.
func TestLandungNimmtTestsAusMain(t *testing.T) {
	s, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", "jobs:\n  streng:\n    image: alpine:3.20\n    run:\n      - echo streng\n", "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	git(t, work, "checkout", "-q", "-b", "schummeln")
	commitFile(t, work, ".saga.yml", "jobs:\n  locker:\n    image: alpine:3.20\n    run:\n      - true\n", "Tests entschärft")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "schummeln")
	g := steuerRunner(t, ts.URL, func(j *Job) int {
		if j.Name == "streng" {
			return 1 // die echten Tests schlagen fehl
		}
		return 0
	})
	// Ein Agent darf die Pipeline gar nicht ändern; selbst mit admin-Token zählen die Tests aus main.
	if l := land(t, ts, "schummeln"); l.Landing.Status != "rejected" {
		t.Fatalf("agent changes the pipeline: %+v", l.Landing)
	}
	chef := tokenDazu(t, s, tokenEintrag{Name: "chef", Rollen: []string{"write", "admin"}, Maschine: true})
	anmeldenMit(t, ts, chef, "schummeln")
	warteAuf(t, "landing decided", func() bool {
		g.freigeben(t, ts.URL)
		st := landungen(t, ts)["schummeln"].Status
		return st != "" && st != "waiting" && st != "testing"
	})
	if l := landungen(t, ts)["schummeln"]; l.Status != "failed" {
		t.Fatalf("want failed with the tests from main, got %+v", l)
	}
	if strings.Contains(gitOutIn(s.repoDir("probe"), "show", "main:.saga.yml"), "locker") {
		t.Fatal("weakened tests landed on main")
	}
}

// Fable: Lande-Jobs gehen vor Branch-Läufen an freie Plätze.
func TestLandeJobsHabenVorrang(t *testing.T) {
	s, ts, _ := setup(t)
	s.mu.Lock()
	jetzt := time.Now()
	for _, j := range []*Job{
		{ID: "j901", Repo: "probe", Ref: "work", SHA: strings.Repeat("a", 40), Name: "branch", Image: "alpine", Status: "queued", Queued: jetzt},
		{ID: "j902", Repo: "probe", Ref: "land/a", SHA: strings.Repeat("b", 40), Name: "land", Image: "alpine", Status: "queued", Queued: jetzt},
	} {
		s.jobs[j.ID] = j
		s.jobOrder = append(s.jobOrder, j.ID) // der Branch-Job steht vorn
	}
	s.mu.Unlock()
	resp, err := http.Get(ts.URL + "/runner/connect?name=eng&slots=1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(resp.Body)
	for {
		var m runnerMsg
		if err := dec.Decode(&m); err != nil {
			t.Fatal(err)
		}
		if m.Type == "job" {
			if m.Job.Ref != "land/a" {
				t.Fatalf("first job is %s (%s), want the landing job", m.Job.Name, m.Job.Ref)
			}
			return
		}
	}
}

// Fable: Von einem Job kommt nie eine Fertig-Meldung – der Platz darf nicht ewig belegt bleiben.
func TestVerschollenerJobWirdRot(t *testing.T) {
	s, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", gruen, "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")
	g := steuerRunner(t, ts.URL, func(*Job) int { return 0 }) // nimmt an, meldet nie fertig
	_ = g
	warteAuf(t, "job running", func() bool {
		var st stateView
		getJSON(t, ts.URL+"/api/state", &st)
		return st.Pipelines[0].Jobs[0].Status == "running"
	})
	s.pruefeVerschollene(time.Now().Add(10 * time.Minute)) // noch in der Frist
	var st stateView
	getJSON(t, ts.URL+"/api/state", &st)
	if st.Pipelines[0].Jobs[0].Status != "running" {
		t.Fatal("job finished before the deadline")
	}
	s.pruefeVerschollene(time.Now().Add(40 * time.Minute))
	getJSON(t, ts.URL+"/api/state", &st)
	if st.Pipelines[0].Jobs[0].Status != "failed" || st.Pipelines[0].Status != "failed" {
		t.Fatalf("lost job not failed: %+v", st.Pipelines[0])
	}
	s.mu.Lock()
	busy := s.runners["zug"].Busy
	s.mu.Unlock()
	if busy != 0 {
		t.Fatalf("slot not released: busy=%d", busy)
	}
}

// Fable: Absturz zwischen dem Tausch auf main und dem Speichern – die Landung
// darf danach nicht als „nichts zu landen“ abgelehnt werden.
func TestGelandetNachAbsturzErkannt(t *testing.T) {
	s, ts, work := setup(t)
	defer fakeRunner(t, ts.URL, 0)()
	commitFile(t, work, ".saga.yml", gruen, "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	git(t, work, "checkout", "-q", "-b", "a")
	commitFile(t, work, "a.txt", "a", "a")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "a")
	git(t, work, "checkout", "-q", "main")
	git(t, work, "checkout", "-q", "-b", "b")
	commitFile(t, work, "b.txt", "b", "b")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "b")
	if r := land(t, ts, "a"); r.Landing.Status != "landed" {
		t.Fatalf("a: %+v", r.Landing)
	}
	r := land(t, ts, "b")
	if r.Landing.Status != "landed" {
		t.Fatalf("b: %+v", r.Landing)
	}
	// Zustand wie nach dem Absturz: main steht auf dem Kandidaten, die Landung gilt als offen.
	s.mu.Lock()
	l := s.landings[r.Landing.ID]
	l.Status, l.Finished, l.Note = "waiting", nil, ""
	s.kickLanding("probe")
	s.mu.Unlock()
	warteAuf(t, "landing decided", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return !l.offen()
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	if l.Status != "landed" || !strings.Contains(l.Note, "after restart") {
		t.Fatalf("want landed (detected after restart), got %s: %s", l.Status, l.Note)
	}
}

// Fable H1: Ändert ein Vorgänger im Zug die Pipeline, testet der Wagen dahinter
// schon mit der neuen – so wie main sie nach dessen Landung hat.
func TestZugTestetMitPipelineDesVorgaengers(t *testing.T) {
	s, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", gruen, "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	git(t, work, "checkout", "-q", "-b", "a")
	commitFile(t, work, ".saga.yml", gruen+"  neu:\n    image: alpine:3.20\n    run:\n      - echo neu\n", "A verschärft die Pipeline")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "a")
	git(t, work, "checkout", "-q", "main")
	git(t, work, "checkout", "-q", "-b", "b")
	commitFile(t, work, "b.txt", "b", "B")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "b")
	g := steuerRunner(t, ts.URL, func(j *Job) int {
		if j.Name == "neu" {
			return 1 // die neue Prüfung schlägt bei B an
		}
		return 0
	})
	chef := tokenDazu(t, s, tokenEintrag{Name: "chef", Rollen: []string{"write", "admin"}, Maschine: true})
	anmeldenMit(t, ts, chef, "a") // A ändert die Pipeline: nur mit admin
	anmelden(t, ts, "b")
	warteAuf(t, "beide entschieden", func() bool {
		g.freigeben(t, ts.URL)
		m := landungen(t, ts)
		return m["a"].Status == "landed" && (m["b"].Status == "failed" || m["b"].Status == "landed")
	})
	if st := landungen(t, ts)["b"].Status; st != "failed" {
		t.Fatalf("B must be tested with A's pipeline and fail, is %s", st)
	}
	_ = s
}

// Fable M6: Pusht ein Agent seinen Branch neu, ist die offene Landung des alten Stands erledigt.
func TestNeuerPushBeendetOffeneLandung(t *testing.T) {
	_, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", gruen, "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	git(t, work, "checkout", "-q", "-b", "x")
	commitFile(t, work, "x.txt", "1", "Stand 1")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "x")
	steuerRunner(t, ts.URL, func(*Job) int { return 0 }) // hält alles fest
	anmelden(t, ts, "x")
	warteAuf(t, "landing being tested", func() bool { return landungen(t, ts)["x"].Status == "testing" })
	commitFile(t, work, "x.txt", "2", "Stand 2")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "x")
	l := landungen(t, ts)["x"]
	if l.Status != "rejected" || !strings.Contains(l.Note, "pushed again") {
		t.Fatalf("old landing not finished: %+v", l)
	}
}

// Fable H4: Ein Job mit Endlos-Ausgabe darf die Platte nicht füllen.
func TestLogWirdGedeckelt(t *testing.T) {
	s, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", gruen, "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")
	g := steuerRunner(t, ts.URL, func(*Job) int { return 0 })
	var job *Job
	warteAuf(t, "Job vergeben", func() bool {
		g.mu.Lock()
		defer g.mu.Unlock()
		for _, j := range g.jobs {
			job = j
		}
		return job != nil
	})
	brocken := strings.Repeat("x", 3<<20)
	for i := 0; i < 4; i++ { // 12 MB Ausgabe
		r, err := http.Post(fmt.Sprintf("%s/runner/jobs/%s/log?attempt=%d", ts.URL, job.ID, job.Attempt), "text/plain", strings.NewReader(brocken))
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
	}
	fi, err := os.Stat(s.logPath(job.ID))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() > maxLog+200 {
		t.Fatalf("log is %d bytes, allowed are %d", fi.Size(), maxLog)
	}
}

// Fable H5: Eine Störung beim Runner (Docker weg) ist kein rotes Testergebnis.
func TestStoerungWirdNeuEingereiht(t *testing.T) {
	_, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", gruen, "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")
	versuche := 0
	g := steuerRunner(t, ts.URL, func(j *Job) int {
		versuche++
		return exitStoerung
	})
	warteAuf(t, "all attempts, then failed", func() bool {
		g.freigeben(t, ts.URL)
		var st stateView
		getJSON(t, ts.URL+"/api/state", &st)
		return st.Pipelines[0].Status == "failed"
	})
	if versuche != maxStoerungen {
		t.Fatalf("want %d attempts, got %d", maxStoerungen, versuche)
	}
}

// Fable M11 und Niedrig: Lesen legt kein Repo an; Image-Namen sind keine docker-Optionen; Zeitgrenzen sind gedeckelt.
func TestEinreihenPrueftEingaben(t *testing.T) {
	s, ts, work := setup(t)
	if c := status(t, http.DefaultClient, "GET", ts.URL+"/git/gibtsnicht.git/info/refs?service=git-upload-pack", "", ""); c != 404 {
		t.Fatalf("reading a missing repo: %d instead of 404", c)
	}
	if _, err := os.Stat(s.repoDir("gibtsnicht")); err == nil {
		t.Fatal("reading created the repo")
	}
	commitFile(t, work, ".saga.yml", "jobs:\n  boese:\n    image: \"--privileged\"\n    run:\n      - id\n  lang:\n    image: alpine:3.20\n    timeout: 999999\n    run:\n      - true\n", "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		switch j.Name {
		case "boese":
			if j.Status != "failed" {
				t.Errorf("image accepted as docker option: %s", j.Status)
			}
		case "lang":
			if j.Timeout != maxTimeout {
				t.Errorf("timeout not capped: %d", j.Timeout)
			}
		}
	}
}

// Fable H6: Alte Läufe werden aufgeräumt, der letzte je Branch bleibt.
func TestAufraeumenBehaeltLetztenJeBranch(t *testing.T) {
	s, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", gruen, "Start")
	for i := 0; i < 6; i++ {
		commitFile(t, work, "n.txt", strconv.Itoa(i), "Stand "+strconv.Itoa(i))
		git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")
	}
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/anders")
	s.aufraeumen(2)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.order) != 4 { // letzter je Branch (2) + 2 weitere
		t.Fatalf("want 4 pipelines, left %d", len(s.order))
	}
	for _, id := range s.jobOrder {
		if j := s.jobs[id]; j == nil || (j.Status != "queued" && j.Status != "running") {
			t.Fatalf("scheduler list contains finished or missing job %s", id)
		}
	}
}
