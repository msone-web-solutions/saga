package main

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Konfliktlawine: Ein Wagen hinter der Zugtiefe, der schon mit main kollidiert,
// bekommt sein „konflikt“ sofort – nicht erst, wenn er nach vorn aufgerückt ist.
func TestKonfliktHinterDerZugtiefeSofort(t *testing.T) {
	s, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", gruen, "Start")
	commitFile(t, work, "heiss.txt", "alt\n", "heiße Datei")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	// C ändert die heiße Zeile auf dem alten Stand.
	git(t, work, "checkout", "-q", "-b", "c")
	commitFile(t, work, "heiss.txt", "von c\n", "C")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "c")
	// main bekommt eine andere Fassung derselben Zeile (Notschalter, wie ein früherer Landeerfolg).
	git(t, work, "checkout", "-q", "main")
	exec.Command("git", "-C", s.repoDir("probe"), "config", "saga.direkt", "true").Run()
	commitFile(t, work, "heiss.txt", "von main\n", "main")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	exec.Command("git", "-C", s.repoDir("probe"), "config", "--unset", "saga.direkt").Run()
	for i := 1; i <= zugTiefe+1; i++ {
		git(t, work, "checkout", "-q", "-b", fmt.Sprintf("b%d", i), "main")
		commitFile(t, work, fmt.Sprintf("b%d.txt", i), "b", "B")
		git(t, work, "push", "-q", ts.URL+"/git/probe.git", fmt.Sprintf("b%d", i))
	}
	// Der Runner hält alle Jobs fest: Vorn im Zug entscheidet sich nichts.
	steuerRunner(t, ts.URL, func(j *Job) int { return 0 })
	for i := 1; i <= zugTiefe+1; i++ {
		anmelden(t, ts, fmt.Sprintf("b%d", i))
	}
	anmelden(t, ts, "c")
	warteAuf(t, "C sofort als Konflikt erkannt", func() bool {
		return landungen(t, ts)["c"].Status == "konflikt"
	})
	if n := landungen(t, ts)["c"].Note; !strings.Contains(n, "heiss.txt") {
		t.Fatalf("Hinweis nennt die Datei nicht: %q", n)
	}
	if st := landungen(t, ts)["b1"].Status; st != "testet" {
		t.Fatalf("vorn im Zug darf sich nichts entschieden haben, b1 ist %s", st)
	}
}

// loki F6b: Ein Kandidat, der .saga.yml löscht, nähme allen späteren Landungen die Tests.
func TestLandungDarfPipelineNichtLoeschen(t *testing.T) {
	_, ts, work := setup(t)
	defer fakeRunner(t, ts.URL, 0)()
	commitFile(t, work, ".saga.yml", gruen, "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	git(t, work, "checkout", "-q", "-b", "weg")
	git(t, work, "rm", "-q", ".saga.yml")
	git(t, work, "commit", "-qm", "Pipeline weg")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "weg")
	r := land(t, ts, "weg")
	if r.Landing.Status != "abgelehnt" || !strings.Contains(r.Landing.Note, "gelöscht") {
		t.Fatalf("erwartet Ablehnung, bekommen %s: %s", r.Landing.Status, r.Landing.Note)
	}
}

// loki F7: Ein Tag „main“ würde bei git fetch/pull mit dem Branch verwechselt.
func TestTagMainGesperrt(t *testing.T) {
	_, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", gruen, "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	for _, tag := range []string{"main", "MAIN", "land/x", "heads/main"} {
		git(t, work, "tag", "-f", tag)
		c := exec.Command("git", "push", "-q", ts.URL+"/git/probe.git", "refs/tags/"+tag)
		c.Dir = work
		c.Env = append(os.Environ(), gitAuthEnv(testToken)...)
		if out, err := c.CombinedOutput(); err == nil {
			t.Fatalf("Tag %s wurde angenommen", tag)
		} else if !strings.Contains(string(out), "verwechselt") {
			t.Fatalf("Tag %s: unerwartete Meldung %s", tag, out)
		}
	}
	git(t, work, "tag", "v1.0")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "refs/tags/v1.0")
}

// loki F4/F5: Keine Registry-Hosts (Daemon fragt sonst den Mac an), keine Saga-internen Images.
func TestImageErlaubt(t *testing.T) {
	ja := []string{"alpine:3.22", "golang:1.27-trixie", "library/node:26", "bitnami/redis:7", "saga-php:8.5", "saga-php-node:8.5", "alpine@sha256:abc"}
	nein := []string{"", "-v", "host.docker.internal:7423/loki/beweis:1", "localhost/x", "localhost:5000/x", "ghcr.io/a/b", "127.0.0.1:7420/x",
		"saga-prep:abc", "saga-ausgang:3", "saga-irgendwas"}
	for _, i := range ja {
		if !imageErlaubt(i) {
			t.Errorf("%s sollte erlaubt sein", i)
		}
	}
	for _, i := range nein {
		if imageErlaubt(i) {
			t.Errorf("%s sollte abgelehnt werden", i)
		}
	}
}

// loki F11: Escape-Sequenzen aus Job-Logs dürfen nicht ins Terminal oder in den Kontext eines Agenten.
func TestOhneSteuerzeichen(t *testing.T) {
	faelle := map[string]string{
		"rot \x1b[31mfehler\x1b[0m":                              "rot fehler",
		"a\x1b]52;c;SGFsbG8=\x07b":                               "ab",
		"\x1b]8;;https://boese.invalid\x1b\\klick\x1b]8;;\x1b\\": "klick",
		"zeile1\rueberschrieben":                                 "zeile1\nueberschrieben",
		"tab\tbleibt\nneu":                                       "tab\tbleibt\nneu",
		"bidi\u202everdreht\u202c":                               "bidiverdreht",
		"glocke\x07weg\x00":                                      "glockeweg",
		"offen \x1b]0;titel ohne ende":                           "offen ",
	}
	for in, want := range faelle {
		if got := ohneSteuerzeichen(in); got != want {
			t.Errorf("ohneSteuerzeichen(%q) = %q, erwartet %q", in, got, want)
		}
	}
}

// ymir F2: Ein eingefrorener Runner (Verbindung offen, keine Antwort) wird erkannt
// und seine Jobs gehen zurück in die Warteschlange.
func TestEingefrorenerRunnerWirdGetrennt(t *testing.T) {
	s, ts, _ := setup(t)
	s.mu.Lock()
	s.stille = 300 * time.Millisecond
	s.mu.Unlock()
	resp, err := http.Get(ts.URL + "/runner/connect?name=eis&slots=2&lebt=1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() // liest nie und antwortet nie auf Pings
	warteAuf(t, "Runner eis gilt als weg", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.runners["eis"] == nil
	})
}

// Ein Runner, der auf Pings antwortet, bleibt verbunden.
func TestAntwortenderRunnerBleibt(t *testing.T) {
	s, ts, _ := setup(t)
	s.mu.Lock()
	s.stille = 300 * time.Millisecond
	s.mu.Unlock()
	resp, err := http.Get(ts.URL + "/runner/connect?name=wach&slots=2&lebt=1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	ende := time.Now().Add(time.Second)
	for time.Now().Before(ende) {
		if r, err := http.Post(ts.URL+"/runner/lebt?name=wach", "", nil); err == nil {
			r.Body.Close()
		}
		time.Sleep(50 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runners["wach"] == nil {
		t.Fatal("antwortender Runner wurde getrennt")
	}
}

// loki F8: zu viele Jobs oder Setup-Dateien werden nicht eingereiht.
func TestGrenzenJeLauf(t *testing.T) {
	_, ts, work := setup(t)
	var b strings.Builder
	b.WriteString("jobs:\n")
	for i := 0; i <= maxJobs; i++ {
		fmt.Fprintf(&b, "  j%d:\n    image: alpine:3.22\n    run: [\"true\"]\n", i)
	}
	commitFile(t, work, ".saga.yml", b.String(), "zu viele Jobs")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/viel")
	var st stateView
	warteAuf(t, "Lauf übersprungen", func() bool {
		getJSON(t, ts.URL+"/api/state", &st)
		return len(st.Pipelines) > 0
	})
	if p := st.Pipelines[0]; p.Status != "skipped" || !strings.Contains(p.Note, "höchstens") {
		t.Fatalf("erwartet übersprungen wegen zu vieler Jobs, ist %s: %s", p.Status, p.Note)
	}
}
