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
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// testToken hat alle Rollen; der Standard-HTTP-Client der Tests schickt es mit.
var testToken = neuesToken()

var ohneToken = &http.Client{Transport: http.DefaultTransport}

type mitToken struct{ base http.RoundTripper }

// testScheine: Schein je Job (letzte Vergabe) – die Test-Runner sprechen das
// Protokoll von Hand und bekämen ihn sonst nicht in ihre Meldungen.
var testScheine sync.Map

var runnerJobPfad = regexp.MustCompile(`^/runner/jobs/(j[0-9]+)/`)

func (m mitToken) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if r.Header.Get("Authorization") == "" {
		r.Header.Set("Authorization", "Bearer "+testToken)
	}
	if r.Header.Get("X-Saga-Job") == "" {
		id := r.URL.Query().Get("job")
		if t := runnerJobPfad.FindStringSubmatch(r.URL.Path); t != nil {
			id = t[1]
		}
		if s, ok := testScheine.Load(id); ok {
			r.Header.Set("X-Saga-Job", s.(string))
		}
	}
	return m.base.RoundTrip(r)
}

func TestMain(m *testing.M) {
	// Der Test ruft sich selbst als „saga land“ auf (os.Exit im Befehl).
	if os.Getenv("SAGA_TEST_LAND") == "1" {
		runLand(strings.Fields(os.Getenv("SAGA_TEST_ARGS")))
		os.Exit(0)
	}
	http.DefaultClient = &http.Client{Transport: mitToken{http.DefaultTransport}}
	scheinVergeben = func(id, schein string) { testScheine.Store(id, schein) }
	// Die Tests sprechen Webhook-, Spiegel- und Import-Ziele auf 127.0.0.1 an.
	interneZiele, _ = netzListe("127.0.0.0/8,::1")
	// Nie den echten Schlüssel unter ~/.config/saga lesen oder anlegen.
	schluesselOrdner, _ := os.MkdirTemp("", "saga-test-schluessel-")
	defer os.RemoveAll(schluesselOrdner)
	os.Setenv("SAGA_SECRET_KEY", filepath.Join(schluesselOrdner, "secret.key"))
	stoerungsPause = 20 * time.Millisecond // 20, 40, 80, 160 ms statt Sekunden
	code := m.Run()
	os.RemoveAll(schluesselOrdner)
	os.Exit(code)
}

func newTestServer(t *testing.T, data string) (*Server, error) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(data, "tokens.json")); err != nil {
		if err := writeTokens(filepath.Join(data, "tokens.json"), []tokenEintrag{
			{Name: "test", Rollen: []string{"read", "write", "runner"}, Hash: tokenHash(testToken), Maschine: true},
		}); err != nil {
			t.Fatal(err)
		}
	}
	s, err := newServer(data)
	if err == nil {
		s.repoAnlegenAlle = true // die Tests legen Repos per Push mit dem Schreib-Token an
		t.Cleanup(s.Close)       // letzten Speichervorgang abwarten, bevor das Temp-Verzeichnis weg ist
	}
	return s, err
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(append(os.Environ(), gitAuthEnv(testToken)...), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func getJSON(t *testing.T, url string, v any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("%s: %s", url, resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatal(err)
	}
}

func commitFile(t *testing.T, dir, name, content, msg string) string {
	t.Helper()
	os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", msg)
	return git(t, dir, "rev-parse", "HEAD")
}

type stateView struct {
	Queued    int `json:"queued"`
	Pipelines []struct {
		SHA    string `json:"sha"`
		Status string `json:"status"`
		Note   string `json:"note"`
		Jobs   []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"jobs"`
	} `json:"pipelines"`
}

// Ein Push legt das Repo an, erzeugt einen Lauf mit den Jobs aus .saga.yml,
// und die Lese-API zeigt Commit, Lauf und Diff.
func TestPushErzeugtLaufUndCommitAnsicht(t *testing.T) {
	s, err := newTestServer(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	defer ts.Close()

	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	sha := commitFile(t, work, ".saga.yml", "jobs:\n  test:\n    image: alpine:3.20\n    run:\n      - echo ok\n  lint:\n    image: alpine:3.20\n    run:\n      - echo lint\n", "Erster Stand")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")

	var st stateView
	getJSON(t, ts.URL+"/api/state", &st)
	if len(st.Pipelines) != 1 || st.Pipelines[0].SHA != sha || st.Pipelines[0].Status != "running" {
		t.Fatalf("expected a running pipeline for %s, got %+v", sha, st.Pipelines)
	}
	if len(st.Pipelines[0].Jobs) != 2 || st.Queued != 2 {
		t.Fatalf("expected 2 queued jobs, got %+v (queued %d)", st.Pipelines[0].Jobs, st.Queued)
	}

	var repos []repoView
	getJSON(t, ts.URL+"/api/repos", &repos)
	if len(repos) != 1 || repos[0].Name != "probe" || repos[0].Commits != 1 || repos[0].Branches[0].SHA != sha {
		t.Fatalf("repo list wrong: %+v", repos)
	}

	var commits []struct {
		SHA      string `json:"sha"`
		Subject  string `json:"subject"`
		Pipeline *struct {
			Status string `json:"status"`
		} `json:"pipeline"`
	}
	getJSON(t, ts.URL+"/api/repos/probe/commits?ref=work", &commits)
	if len(commits) != 1 || commits[0].Subject != "Erster Stand" || commits[0].Pipeline == nil {
		t.Fatalf("commit list wrong: %+v", commits)
	}

	resp, err := http.Get(ts.URL + "/api/repos/probe/commits/" + sha)
	if err != nil {
		t.Fatal(err)
	}
	diff, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(diff), "+jobs:") || !strings.Contains(string(diff), "Erster Stand") {
		t.Fatalf("diff incomplete:\n%s", diff)
	}
}

// Ein neuer Commit auf demselben Branch überholt den noch laufenden Lauf.
func TestNeuerPushUeberholtAltenLauf(t *testing.T) {
	s, err := newTestServer(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	defer ts.Close()

	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, ".saga.yml", "jobs:\n  test:\n    image: alpine:3.20\n    run:\n      - echo ok\n", "Eins")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")
	commitFile(t, work, "a.txt", "a\n", "Zwei")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")

	var st stateView
	getJSON(t, ts.URL+"/api/state", &st)
	if len(st.Pipelines) != 2 {
		t.Fatalf("expected 2 pipelines, got %d", len(st.Pipelines))
	}
	// Neuester zuerst.
	if st.Pipelines[0].Status != "running" || st.Pipelines[1].Status != "superseded" {
		t.Fatalf("expected running/superseded, got %s/%s", st.Pipelines[0].Status, st.Pipelines[1].Status)
	}
	if st.Pipelines[1].Jobs[0].Status != "canceled" {
		t.Fatalf("old job not canceled: %s", st.Pipelines[1].Jobs[0].Status)
	}
}

// Ohne .saga.yml gibt es keinen Job, der Push bleibt aber sichtbar.
func TestPushOhneKonfigurationWirdUebersprungen(t *testing.T) {
	s, err := newTestServer(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	defer ts.Close()

	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, "a.txt", "a\n", "Ohne Pipeline")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")

	var st stateView
	getJSON(t, ts.URL+"/api/state", &st)
	if len(st.Pipelines) != 1 || st.Pipelines[0].Status != "skipped" || st.Pipelines[0].Note == "" {
		t.Fatalf("expected skipped pipeline with note, got %+v", st.Pipelines)
	}
}

func TestUngueltigeNamenWerdenAbgelehnt(t *testing.T) {
	s, err := newTestServer(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	defer ts.Close()
	for _, p := range []string{"/git/..git/info/refs", "/api/repos/gibtsnicht/commits", "/api/repos/x/commits/--help"} {
		resp, err := http.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Errorf("%s: expected rejection, got 200", p)
		}
	}
}

// Pushes über 1 MB schickt git in Häppchen (chunked) – das muss ankommen.
func TestGrosserPushKommtAn(t *testing.T) {
	s, err := newTestServer(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	defer ts.Close()

	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	big := make([]byte, 3<<20)
	x := uint32(1)
	for i := range big { // schlecht komprimierbar, damit das Paket groß bleibt
		x = x*1664525 + 1013904223
		big[i] = byte(x >> 24)
	}
	if err := os.WriteFile(filepath.Join(work, "gross.bin"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	sha := commitFile(t, work, "a.txt", "a\n", "Großer Commit")
	git(t, work, "push", "-q", ts.URL+"/git/gross.git", "main")

	var repos []repoView
	getJSON(t, ts.URL+"/api/repos", &repos)
	if len(repos) != 1 || repos[0].Branches[0].SHA != sha {
		t.Fatalf("large push did not arrive: %+v", repos)
	}
}

// fakeRunner verbindet sich wie ein Runner und meldet jeden Job mit dem
// gegebenen Ergebnis und einer Log-Zeile zurück.
func fakeRunner(t *testing.T, base string, exit int) (stop func()) {
	t.Helper()
	resp, err := http.Get(base + "/runner/connect?name=fake&slots=4")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		dec := json.NewDecoder(resp.Body)
		for {
			var m runnerMsg
			if dec.Decode(&m) != nil {
				return
			}
			if m.Type != "job" {
				continue
			}
			post := func(path, body string) {
				if r, err := http.Post(base+"/runner/jobs/"+m.Job.ID+path, "application/json", strings.NewReader(body)); err == nil {
					r.Body.Close()
				}
			}
			a := strconv.Itoa(m.Job.Attempt)
			post("/started", `{"attempt":`+a+`}`)
			post("/log?attempt="+a, "zeile eins\nFEHLER: kaputt\n")
			post("/done", `{"runner":"fake","attempt":`+a+`,"exit":`+strconv.Itoa(exit)+`}`)
		}
	}()
	return func() { resp.Body.Close() }
}

// wait blockiert bis zum Ergebnis und liefert bei Rot das Log-Ende mit.
func TestWaitLiefertErgebnisUndLogEnde(t *testing.T) {
	s, err := newTestServer(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	defer ts.Close()

	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	sha := commitFile(t, work, ".saga.yml", "jobs:\n  test:\n    image: alpine:3.20\n    run:\n      - false\n", "Rot")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")

	done := make(chan waitResult, 1)
	go func() {
		var res waitResult
		getJSON(t, ts.URL+"/api/repos/probe/commits/"+sha[:10]+"/wait?timeout=20", &res)
		done <- res
	}()
	select {
	case <-done:
		t.Fatal("wait returned before the job was done")
	case <-time.After(300 * time.Millisecond):
	}
	defer fakeRunner(t, ts.URL, 1)()
	select {
	case res := <-done:
		if res.Pipeline.Status != "failed" || len(res.Jobs) != 1 || !strings.Contains(res.Jobs[0].LogTail, "FEHLER: kaputt") {
			t.Fatalf("expected failed with log tail, got %+v / %+v", res.Pipeline, res.Jobs)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("wait did not return")
	}

	// Unbekannter Commit: nach kurzer Geduld 404. Ablaufende Wartezeit: timed_out.
	resp, err := http.Get(ts.URL + "/api/repos/probe/commits/0123456789abcdef/wait")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("unknown commit: expected 404, got %s", resp.Status)
	}
}

func TestWaitMeldetUeberholtenLauf(t *testing.T) {
	s, err := newTestServer(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	defer ts.Close()

	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	sha := commitFile(t, work, ".saga.yml", "jobs:\n  test:\n    image: alpine:3.20\n    run:\n      - echo ok\n", "Eins")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")
	done := make(chan waitResult, 1)
	go func() {
		var res waitResult
		getJSON(t, ts.URL+"/api/repos/probe/commits/"+sha+"/wait?timeout=20", &res)
		done <- res
	}()
	time.Sleep(200 * time.Millisecond)
	sha2 := commitFile(t, work, "a.txt", "a\n", "Zwei")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")
	select {
	case res := <-done:
		if res.Pipeline.Status != "superseded" {
			t.Fatalf("expected superseded, got %s", res.Pipeline.Status)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("wait did not return")
	}
	// Wartezeit 1 s auf den noch laufenden zweiten Lauf: timed_out.
	var res waitResult
	getJSON(t, ts.URL+"/api/repos/probe/commits/"+sha2+"/wait?timeout=1", &res)
	if !res.TimedOut || res.Pipeline.Status != "running" {
		t.Fatalf("expected timed_out for a running pipeline, got %+v", res)
	}
}

func TestFehlerzeilenAusDemLog(t *testing.T) {
	log := "  ✓ parse ok\n  \x1b[31m⨯\x1b[0m canonical form with data set \"npm\"\n   FAILED  Tests\\Unit\\PurlTest > canonical\n  Failed asserting that two strings are identical.\n  -'pkg:npm/foo'\n  +'pkg:npm/Foo'\n  at tests/Unit/PurlTest.php:70\n  irgendein Rauschen\n  Tests:    6 failed, 1 skipped, 1416 passed (12808 assertions)\n--- FAIL: TestX (0.01s)\n    saga_test.go:12: kaputt\nresources/js/a.tsx(10,26): error TS2307: Cannot find module '@/routes'\n"
	got := failureLines(log, 60)
	for _, want := range []string{"⨯ canonical form", "FAILED  Tests", "Failed asserting", "-'pkg:npm/foo'", "+'pkg:npm/Foo'", "PurlTest.php:70", "Tests:    6 failed", "--- FAIL: TestX", "saga_test.go:12: kaputt", "error TS2307"} {
		if !strings.Contains(strings.Join(got, "\n"), want) {
			t.Errorf("missing: %q in\n%s", want, strings.Join(got, "\n"))
		}
	}
	if strings.Contains(strings.Join(got, "\n"), "Rauschen") || strings.Contains(strings.Join(got, "\n"), "parse ok") {
		t.Errorf("unremarkable lines must not be included:\n%s", strings.Join(got, "\n"))
	}
}

// Meldet ein abgebrochener früherer Versuch sein Ende erst, nachdem der Job
// neu vergeben wurde, darf das weder das Ergebnis noch die Platzzählung ändern.
func TestNachzueglerEinesAltenVersuchsWirdIgnoriert(t *testing.T) {
	s, err := newTestServer(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	defer ts.Close()
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, ".saga.yml", "jobs:\n  test:\n    image: alpine:3.20\n    run:\n      - echo ok\n", "Eins")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")

	connect := func() (*http.Response, *Job) {
		resp, err := http.Get(ts.URL + "/runner/connect?name=r&slots=1")
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(resp.Body)
		for {
			var m runnerMsg
			if err := dec.Decode(&m); err != nil {
				t.Fatal(err)
			}
			if m.Type == "job" {
				return resp, m.Job
			}
		}
	}
	post := func(path, body string) {
		r, err := http.Post(ts.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
	}
	first, j1 := connect()
	defer first.Body.Close()
	// Derselbe Runner meldet sich neu, die alte Verbindung steht noch.
	second, j2 := connect()
	defer second.Body.Close()
	if j1.ID != j2.ID || j1.Attempt != 1 || j2.Attempt != 2 {
		t.Fatalf("expected the same job as attempt 1 and 2, got %s/%d and %s/%d", j1.ID, j1.Attempt, j2.ID, j2.Attempt)
	}
	post("/runner/jobs/"+j1.ID+"/log?attempt=1", "alter Versuch\n")
	post("/runner/jobs/"+j1.ID+"/done", `{"runner":"r","attempt":1,"exit":1}`)
	var st stateView
	getJSON(t, ts.URL+"/api/state", &st)
	if st.Pipelines[0].Jobs[0].Status != "running" {
		t.Fatalf("straggler finished the job: %s", st.Pipelines[0].Jobs[0].Status)
	}
	s.mu.Lock()
	busy := s.runners["r"].Busy
	s.mu.Unlock()
	if busy != 1 {
		t.Fatalf("slot count corrupted: busy=%d", busy)
	}
	post("/runner/jobs/"+j2.ID+"/done", `{"runner":"r","attempt":2,"exit":0}`)
	getJSON(t, ts.URL+"/api/state", &st)
	if st.Pipelines[0].Status != "success" {
		t.Fatalf("expected success, got %s", st.Pipelines[0].Status)
	}
	if b, _ := os.ReadFile(s.logPath(j1.ID)); strings.Contains(string(b), "alter Versuch") {
		t.Fatal("log of the old attempt was accepted")
	}
}

// Geht der Zustand verloren, holt der Server beim Start die Läufe für alle
// Branch-Stände nach, statt Commits ungeprüft zu lassen.
func TestNeustartHoltFehlendeLaeufeNach(t *testing.T) {
	data := t.TempDir()
	s, err := newTestServer(t, data)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	sha := commitFile(t, work, ".saga.yml", "jobs:\n  test:\n    image: alpine:3.20\n    run:\n      - echo ok\n", "Eins")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")
	ts.Close()
	os.WriteFile(filepath.Join(data, "state.json"), []byte(`{"kaputt`), 0o644)

	s2, err := newTestServer(t, data)
	if err != nil {
		t.Fatal(err)
	}
	ts2 := httptest.NewServer(s2.handler())
	defer ts2.Close()
	var st stateView
	getJSON(t, ts2.URL+"/api/state", &st)
	if len(st.Pipelines) != 1 || st.Pipelines[0].SHA != sha || st.Pipelines[0].Status != "running" {
		t.Fatalf("expected recovered pipeline for %s, got %+v", sha, st.Pipelines)
	}
	if m, _ := filepath.Glob(filepath.Join(data, "state.json.kaputt-*")); len(m) != 1 {
		t.Fatalf("broken state file not kept: %v", m)
	}
}

// Viele gleichzeitige erste Pushes in ein neues Repo: keiner darf ein halb
// eingerichtetes Repo erwischen.
func TestGleichzeitigeErstePushes(t *testing.T) {
	s, err := newTestServer(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	defer ts.Close()
	const n = 8
	dirs := make([]string, n)
	for i := range dirs {
		dirs[i] = t.TempDir()
		git(t, dirs[i], "init", "-q", "-b", "main")
		commitFile(t, dirs[i], "a.txt", strconv.Itoa(i), "Start")
		git(t, dirs[i], "branch", "b"+strconv.Itoa(i))
	}
	errs := make(chan error, n)
	for i := range dirs {
		go func() {
			c := exec.Command("git", "push", "-q", ts.URL+"/git/neu.git", "b"+strconv.Itoa(i))
			c.Dir = dirs[i]
			c.Env = append(os.Environ(), gitAuthEnv(testToken)...)
			out, err := c.CombinedOutput()
			if err != nil {
				err = fmt.Errorf("%v: %s", err, out)
			}
			errs <- err
		}()
	}
	for range dirs {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
}

func TestKennzahlenZaehlenLaeufe(t *testing.T) {
	s, err := newTestServer(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	defer ts.Close()
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, ".saga.yml", "jobs:\n  test:\n    image: alpine:3.20\n    run:\n      - echo ok\n", "Eins")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")
	commitFile(t, work, "a.txt", "a\n", "Zwei")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/work")
	defer fakeRunner(t, ts.URL, 0)()
	var res waitResult
	getJSON(t, ts.URL+"/api/repos/probe/commits/"+git(t, work, "rev-parse", "HEAD")+"/wait?timeout=20", &res)

	var m struct {
		Buckets []struct {
			Pushes int `json:"pushes"`
		} `json:"buckets"`
		Totals map[string]float64 `json:"totals"`
		Heads  []metricHead       `json:"heads"`
		Recent []metricRun        `json:"recent"`
	}
	getJSON(t, ts.URL+"/api/metrics?minutes=60", &m)
	sum := 0
	for _, b := range m.Buckets {
		sum += b.Pushes
	}
	if len(m.Buckets) != 60 || sum != 2 || m.Totals["pushes"] != 2 || m.Totals["success"] != 1 || m.Totals["superseded"] != 1 {
		t.Fatalf("metrics wrong: sum %d, totals %+v", sum, m.Totals)
	}
	if len(m.Heads) != 1 || m.Heads[0].Status != "success" || len(m.Recent) != 2 || m.Recent[0].Message != "Zwei" {
		t.Fatalf("heads or recent pipelines wrong: %+v / %d", m.Heads, len(m.Recent))
	}
}

// Ein Runner von vor der Umstellung auf Englisch (lebt=1, ohne_tags=, alte Pfade)
// verbindet sich weiter und bekommt die Nachrichten mit den alten Feldnamen.
func TestAlterRunnerBekommtAlteFeldnamen(t *testing.T) {
	s, err := newTestServer(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	defer ts.Close()
	defer s.Close()
	resp, err := http.Get(ts.URL + "/runner/connect?name=alt&slots=1&lebt=1&ohne_tags=1&docker=privilegiert")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	zeilen := make(chan string, 16)
	go func() {
		b := make([]byte, 0, 1<<16)
		puffer := make([]byte, 4096)
		for {
			n, err := resp.Body.Read(puffer)
			b = append(b, puffer[:n]...)
			for {
				i := strings.IndexByte(string(b), '\n')
				if i < 0 {
					break
				}
				zeilen <- string(b[:i])
				b = b[i+1:]
			}
			if err != nil {
				close(zeilen)
				return
			}
		}
	}()
	if r, err := http.Post(ts.URL+"/runner/lebt?name=alt", "application/json", nil); err != nil || r.StatusCode != http.StatusNoContent {
		t.Fatalf("old alive path: %v %v", r, err)
	}
	pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", "a: { image: alpine:3.22, script: x }\n")
	ende := time.After(10 * time.Second)
	for {
		select {
		case z, ok := <-zeilen:
			if !ok {
				t.Fatal("connection closed before a job arrived")
			}
			if !strings.Contains(z, `"type":"job"`) {
				continue
			}
			if !strings.Contains(z, `"schein":`) || !strings.Contains(z, `"netz":true`) || strings.Contains(z, `"ticket"`) || strings.Contains(z, `"network"`) {
				t.Fatalf("old runner got new field names: %s", z)
			}
			s.mu.Lock()
			ri := s.runners["alt"]
			ok = ri != nil && ri.herzschlag && ri.OhneTags && ri.Docker == "privileged"
			s.mu.Unlock()
			if !ok {
				t.Fatalf("old runner parameters not understood: %+v", ri)
			}
			return
		case <-ende:
			t.Fatal("no job for the old runner")
		}
	}
}
