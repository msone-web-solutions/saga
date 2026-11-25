package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const gruenGeschuetzt = "geschuetzt: [tests/, deploy.sh]\n" + gruen

// landeMit meldet eine Landung mit einem bestimmten Token an und wartet auf das Ergebnis.
func landeMit(t *testing.T, ts *httptest.Server, tok, branch string) Landing {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/repos/probe/land", strings.NewReader(`{"branch":"`+branch+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	var l Landing
	json.NewDecoder(resp.Body).Decode(&l)
	resp.Body.Close()
	var res landRes
	warteAuf(t, "Landung "+branch+" entschieden", func() bool {
		getJSON(t, ts.URL+"/api/landings/"+l.ID+"/wait?timeout=1", &res)
		return !res.Landing.offen()
	})
	return res.Landing
}

// loki F6: Ein Agent darf geschützte Pfade (Tests, Pipeline, Deploy) nicht selbst
// entschärfen – nur, wer mit admin-Token landet.
func TestGeschuetztePfade(t *testing.T) {
	s, ts, work := setup(t)
	defer fakeRunner(t, ts.URL, 0)()
	agent := tokenDazu(t, s, tokenEintrag{Name: "agent", Rollen: []string{"schreiben"}})
	chef := tokenDazu(t, s, tokenEintrag{Name: "chef", Rollen: []string{"schreiben", "admin"}})
	commitFile(t, work, ".saga.yml", gruenGeschuetzt, "Start")
	os.MkdirAll(filepath.Join(work, "tests"), 0o755)
	commitFile(t, work, "tests/a_test.sh", "exit 1\n", "Test")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")

	faelle := []struct {
		branch, datei string
		geschuetzt    bool
	}{
		{"test-weg", "tests/a_test.sh", true},
		{"pipeline", ".saga.yml", true},
		{"deploy", "deploy.sh", true},
		{"code", "src/app.txt", false},
		{"testsuite", "testsuite.txt", false}, // nur Präfix des Namens, nicht der Ordner
	}
	for _, f := range faelle {
		git(t, work, "checkout", "-q", "-b", f.branch, "main")
		os.MkdirAll(filepath.Dir(filepath.Join(work, f.datei)), 0o755)
		inhalt := "exit 0\n"
		if f.datei == ".saga.yml" {
			inhalt = gruenGeschuetzt + "  neu:\n    image: alpine:3.22\n    run: [\"true\"]\n"
		}
		commitFile(t, work, f.datei, inhalt, f.branch)
		git(t, work, "push", "-q", ts.URL+"/git/probe.git", f.branch)
		l := landeMit(t, ts, agent, f.branch)
		if f.geschuetzt && (l.Status != "abgelehnt" || !strings.Contains(l.Note, "geschützte Pfade")) {
			t.Errorf("%s: Agent durfte geschützten Pfad ändern: %s %s", f.branch, l.Status, l.Note)
		}
		if !f.geschuetzt && l.Status != "gelandet" {
			t.Errorf("%s: sollte landen, ist %s %s", f.branch, l.Status, l.Note)
		}
	}
	// Mit admin-Token geht es.
	if l := landeMit(t, ts, chef, "test-weg"); l.Status != "gelandet" {
		t.Errorf("admin darf geschützte Pfade landen, ist %s %s", l.Status, l.Note)
	}
}

func TestGeschuetzteTreffer(t *testing.T) {
	got := geschuetzteTreffer([]string{"tests/", "deploy.sh", "*.lock", "./ci"}, []string{"tests/x", "testsuite", "deploy.sh", "a.lock", "ci/run", "src/deploy.sh"})
	want := "tests/x,deploy.sh,a.lock,ci/run"
	if strings.Join(got, ",") != want {
		t.Fatalf("bekommen %v, erwartet %s", got, want)
	}
}

// loki F13: Landen nur mit JSON – ein Formular einer fremden Seite kann das nicht ohne Vorabprüfung.
func TestLandenNurMitJSON(t *testing.T) {
	_, ts, _ := setup(t)
	resp, err := http.Post(ts.URL+"/api/repos/probe/land", "text/plain", strings.NewReader(`{"branch":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("erwartet 415, bekommen %d", resp.StatusCode)
	}
}

// loki F12: Pfadtricks hinter .git/ kommen nicht bis git-http-backend.
func TestGitPfadtricks(t *testing.T) {
	_, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", gruen, "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	for _, p := range []string{"/git/probe.git/%2e%2e/fremd.git/info/refs", "/git/probe.git/../fremd.git/HEAD"} {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+p, nil)
		req.URL.Opaque = p // keine Vereinfachung durch den Client
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Errorf("%s: erwartet 404, bekommen %d", p, resp.StatusCode)
		}
	}
}

// ymir F4: Nach einem harten Absturz (state.json hängt hinterher) werden keine
// Nummern und Ereignisse doppelt vergeben.
func TestIDsSpringenNachNeustart(t *testing.T) {
	dir := t.TempDir()
	s, err := newTestServer(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	vorher := s.newID("p")
	seq := s.seq
	s.markDirty()
	s.mu.Unlock()
	s.Close()
	s2, err := newTestServer(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	s2.mu.Lock()
	defer s2.mu.Unlock()
	if n := s2.newID("p"); n <= vorher || len(n) < len("p1000") {
		t.Fatalf("Nummer nach Neustart %s, vorher %s – muss vorspringen", n, vorher)
	}
	if s2.seq < seq+idSprung {
		t.Fatalf("Ereignisnummer nach Neustart %d, vorher %d", s2.seq, seq)
	}
}

// ymir F5: saga land/wait warten nach einem kurzen Verbindungsverlust weiter.
func TestWarteAbrufWiederholt(t *testing.T) {
	versuche := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		versuche++
		if versuche < 3 {
			http.Error(w, "Neustart", 502)
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer ts.Close()
	t0 := time.Now()
	body, status, err := warteAbruf("test", func(rest int) string { return ts.URL }, 20)
	if err != nil || status != 200 || string(body) != `{"ok":true}` {
		t.Fatalf("bekommen %q %d %v", body, status, err)
	}
	if versuche != 3 || time.Since(t0) > 10*time.Second {
		t.Fatalf("%d Versuche in %s", versuche, time.Since(t0))
	}
	// 4xx wird nicht wiederholt.
	ts404 := httptest.NewServer(http.NotFoundHandler())
	defer ts404.Close()
	if _, status, err := warteAbruf("test", func(int) string { return ts404.URL }, 5); err != nil || status != 404 {
		t.Fatalf("404 sollte sofort zurückkommen: %d %v", status, err)
	}
}
