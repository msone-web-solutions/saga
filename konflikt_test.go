package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Wer nach einem Konflikt nachbessert, erbt die Wartezeit – aber nur nach Konflikt,
// nur bei zügiger Nachbesserung und nicht unbegrenzt.
func TestErbeSeitNurNachFrischemKonflikt(t *testing.T) {
	s, _, _ := setup(t)
	jetzt := time.Now()
	fertig := func(d time.Duration) *time.Time { f := jetzt.Add(-d); return &f }
	s.mu.Lock()
	defer s.mu.Unlock()
	add := func(id, branch, status string, seit time.Time, fin *time.Time) {
		s.landings[id] = &Landing{ID: id, Repo: "probe", Branch: branch, Status: status, Created: seit, Seit: seit, Finished: fin}
		s.landOrder = append(s.landOrder, id)
	}
	alt := jetzt.Add(-10 * time.Minute)
	add("l1", "k", "konflikt", alt, fertig(time.Minute))
	add("l2", "r", "rot", alt, fertig(time.Minute))
	add("l3", "spaet", "konflikt", alt, fertig(2*time.Hour))
	add("l4", "ewig", "konflikt", jetzt.Add(-3*time.Hour), fertig(time.Minute))
	add("l5", "zweimal", "konflikt", alt, fertig(5*time.Minute))
	add("l6", "zweimal", "gelandet", jetzt.Add(-time.Minute), fertig(0))

	for branch, want := range map[string]time.Time{"k": alt, "r": jetzt, "spaet": jetzt, "ewig": jetzt, "zweimal": jetzt, "neu": jetzt} {
		if got, _ := s.erbeSeit("probe", branch, jetzt); !got.Equal(want) {
			t.Errorf("%s: Seit %v, erwartet %v", branch, got, want)
		}
	}
	if got, _ := s.erbeSeit("anderes", "k", jetzt); !got.Equal(jetzt) {
		t.Errorf("anderes Repo darf nichts erben: %v", got)
	}
}

// Heiße Stelle: k verliert gegen a, bessert nach und meldet neu an. Inzwischen
// testet schon die jüngere Landung d vorn im Zug. k muss trotzdem zuerst landen,
// sonst verliert an einer umkämpften Stelle immer wieder derselbe Agent.
func TestNachbesserungFaehrtVorJuengerenLandungen(t *testing.T) {
	s, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", gruen, "Start")
	commitFile(t, work, "x.txt", "basis\n", "Basis")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	for _, b := range []string{"a", "k"} {
		git(t, work, "checkout", "-q", "-b", b, "main")
		commitFile(t, work, "x.txt", b+"\n", "Agent "+b+" ändert x")
		git(t, work, "push", "-q", ts.URL+"/git/probe.git", b)
	}
	g := steuerRunner(t, ts.URL, func(j *Job) int { return 0 })
	anmelden(t, ts, "a")
	anmelden(t, ts, "k")
	warteAuf(t, "a gelandet, k Konflikt", func() bool {
		g.freigeben(t, ts.URL)
		m := landungen(t, ts)
		return m["a"].Status == "gelandet" && m["k"].Status == "konflikt"
	})
	ersteK := landungen(t, ts)["k"]

	// Die jüngere Landung d (andere Datei) besetzt den Platz vorn und testet.
	git(t, work, "checkout", "-q", "-b", "d", "main")
	commitFile(t, work, "d.txt", "d\n", "Agent d")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "d")
	anmelden(t, ts, "d")
	warteAuf(t, "d testet", func() bool { return landungen(t, ts)["d"].Status == "testet" })

	// k bessert nach: main mergen, Konflikt zugunsten von k lösen, neu anmelden.
	git(t, work, "checkout", "-q", "k")
	git(t, work, "fetch", "-q", ts.URL+"/git/probe.git", "main")
	if _, err := gitTry(work, nil, "merge", "-q", "--no-edit", "FETCH_HEAD"); err == nil {
		t.Fatal("Merge hätte kollidieren sollen")
	}
	commitFile(t, work, "x.txt", "k\n", "Konflikt gelöst")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "k")
	anmelden(t, ts, "k")

	warteAuf(t, "k vorn, d hinter k neu gebaut", func() bool {
		m := landungen(t, ts)
		return m["k"].Status == "testet" && m["d"].Status == "testet" && m["d"].Base == m["k"].Candidate
	})
	if m := landungen(t, ts); !m["k"].Seit.Equal(ersteK.seit()) {
		t.Fatalf("k hat die Wartezeit nicht geerbt: %v statt %v", m["k"].Seit, ersteK.seit())
	}
	warteAuf(t, "k und d gelandet", func() bool {
		g.freigeben(t, ts.URL)
		m := landungen(t, ts)
		return m["k"].Status == "gelandet" && m["d"].Status == "gelandet"
	})
	dir := s.repoDir("probe")
	if x := gitOutIn(dir, "show", "main:x.txt"); x != "k\n" {
		t.Fatalf("x.txt auf main: %q", x)
	}
	// Reihenfolge auf main: erst k, dann d (d wurde auf k gebaut).
	m := landungen(t, ts)
	if m["d"].Base != m["k"].Candidate || strings.TrimSpace(gitOutIn(dir, "rev-parse", "main")) != m["d"].Candidate {
		t.Fatalf("erwartet main = d auf k: k=%s d-Basis=%s", short8(m["k"].Candidate), short8(m["d"].Base))
	}
}

// saga land holt main bei Konflikt selbst herein, lässt die Konfliktstellen im
// Arbeitsordner stehen und nennt die Dateien. Nach dem Auflösen landet der Branch.
func TestLandZiehtMainNachUndNenntKonflikte(t *testing.T) {
	s, ts, work := setup(t)
	defer fakeRunner(t, ts.URL, 0)()
	url := ts.URL + "/git/probe.git"
	commitFile(t, work, ".saga.yml", gruen, "Start")
	commitFile(t, work, "x.txt", "basis\n", "Basis")
	git(t, work, "push", "-q", url, "main")
	git(t, work, "remote", "add", "saga", url)
	git(t, work, "checkout", "-q", "-b", "a", "main")
	commitFile(t, work, "x.txt", "a\n", "a ändert x")
	git(t, work, "push", "-q", "saga", "a")
	if r := land(t, ts, "a"); r.Landing.Status != "gelandet" {
		t.Fatalf("a: %+v", r.Landing)
	}
	git(t, work, "checkout", "-q", "-b", "k", "main")
	commitFile(t, work, "x.txt", "k\n", "k ändert x")
	git(t, work, "push", "-q", "saga", "k")

	sagaLand := func() (string, int) {
		c := exec.Command(os.Args[0])
		c.Dir = work
		c.Env = append(os.Environ(), "SAGA_TEST_LAND=1", "SAGA_TEST_ARGS=-server "+ts.URL+" -timeout 20", "SAGA_TOKEN="+testToken,
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid")
		out, _ := c.CombinedOutput()
		return string(out), c.ProcessState.ExitCode()
	}
	out, code := sagaLand()
	if code != 5 || !strings.Contains(out, "Konflikt beim Mergen") || !strings.Contains(out, "x.txt") {
		t.Fatalf("erwartet Exit 5 mit Konfliktliste, bekommen %d:\n%s", code, out)
	}
	if _, err := gitTry(work, nil, "rev-parse", "-q", "--verify", "MERGE_HEAD"); err != nil {
		t.Fatal("Arbeitsordner steht nicht im Merge")
	}
	if !strings.Contains(out, "git push saga k") {
		t.Fatalf("Anleitung ohne Push:\n%s", out)
	}
	commitFile(t, work, "x.txt", "a und k\n", "Konflikt gelöst")
	git(t, work, "push", "-q", "saga", "k")
	out, code = sagaLand()
	if code != 0 || !strings.Contains(out, "gelandet") {
		t.Fatalf("nach dem Auflösen erwartet gelandet, bekommen %d:\n%s", code, out)
	}
	if x := gitOutIn(s.repoDir("probe"), "show", "main:x.txt"); x != "a und k\n" {
		t.Fatalf("x.txt auf main: %q", x)
	}
}

// Ungesicherte Änderungen im Arbeitsordner: saga land rührt nichts an.
func TestLandZiehtNichtNachBeiUngesichertenAenderungen(t *testing.T) {
	_, ts, work := setup(t)
	defer fakeRunner(t, ts.URL, 0)()
	url := ts.URL + "/git/probe.git"
	commitFile(t, work, ".saga.yml", gruen, "Start")
	commitFile(t, work, "x.txt", "basis\n", "Basis")
	git(t, work, "push", "-q", url, "main")
	git(t, work, "remote", "add", "saga", url)
	git(t, work, "checkout", "-q", "-b", "a", "main")
	commitFile(t, work, "x.txt", "a\n", "a ändert x")
	git(t, work, "push", "-q", "saga", "a")
	land(t, ts, "a")
	git(t, work, "checkout", "-q", "-b", "k", "main")
	commitFile(t, work, "x.txt", "k\n", "k ändert x")
	git(t, work, "push", "-q", "saga", "k")
	os.WriteFile(work+"/x.txt", []byte("halb fertig\n"), 0o644)

	c := exec.Command(os.Args[0])
	c.Dir = work
	c.Env = append(os.Environ(), "SAGA_TEST_LAND=1", "SAGA_TEST_ARGS=-server "+ts.URL+" -timeout 20", "SAGA_TOKEN="+testToken)
	out, _ := c.CombinedOutput()
	if c.ProcessState.ExitCode() != 5 || !strings.Contains(string(out), "übersprungen") {
		t.Fatalf("erwartet Exit 5 ohne Nachziehen:\n%s", out)
	}
	if b, _ := os.ReadFile(work + "/x.txt"); string(b) != "halb fertig\n" {
		t.Fatalf("Arbeitsordner verändert: %q", b)
	}
}

// merge=union aus main: Zwei Agenten hängen an dieselbe Liste an – kein Konflikt.
// Ein Branch, der sich die Regel selbst setzt, bekommt sie nicht.
func TestUnionAusMainLoestAnhaengeKonflikte(t *testing.T) {
	s, ts, work := setup(t)
	defer fakeRunner(t, ts.URL, 0)()
	url := ts.URL + "/git/probe.git"
	commitFile(t, work, ".saga.yml", gruen, "Start")
	commitFile(t, work, ".gitattributes", "CHANGELOG merge=union\n", "Union für CHANGELOG")
	commitFile(t, work, "CHANGELOG", "eins\n", "Liste")
	commitFile(t, work, "andere.txt", "eins\n", "Liste ohne Regel")
	git(t, work, "push", "-q", url, "main")
	for _, b := range []string{"a", "b"} {
		git(t, work, "checkout", "-q", "-b", b, "main")
		commitFile(t, work, "CHANGELOG", "eins\n"+b+"\n", b+" hängt an")
		git(t, work, "push", "-q", url, b)
	}
	if r := land(t, ts, "a"); r.Landing.Status != "gelandet" {
		t.Fatalf("a: %+v", r.Landing)
	}
	if r := land(t, ts, "b"); r.Landing.Status != "gelandet" {
		t.Fatalf("b trotz merge=union nicht gelandet: %+v", r.Landing)
	}
	if x := gitOutIn(s.repoDir("probe"), "show", "main:CHANGELOG"); x != "eins\na\nb\n" {
		t.Fatalf("CHANGELOG auf main: %q", x)
	}
	// c setzt sich union für andere.txt selbst – gilt nicht, weil die Regel aus main kommt.
	for _, b := range []string{"c", "e"} {
		git(t, work, "checkout", "-q", "-b", b, "main")
		if b == "c" {
			commitFile(t, work, ".gitattributes", "CHANGELOG merge=union\nandere.txt merge=union\n", "c lockert")
		}
		commitFile(t, work, "andere.txt", "eins\n"+b+"\n", b+" hängt an")
		git(t, work, "push", "-q", url, b)
	}
	if r := land(t, ts, "e"); r.Landing.Status != "gelandet" {
		t.Fatalf("e: %+v", r.Landing)
	}
	if r := land(t, ts, "c"); r.Landing.Status != "konflikt" {
		t.Fatalf("c hätte mit seiner eigenen Regel nicht durchkommen dürfen: %+v", r.Landing)
	}
}

// Vorfahrt: Während k nach einem verlorenen Konflikt an x.txt nachbessert, hält die
// jüngere Landung d an x.txt still – e an einer anderen Datei landet ungestört.
// Ohne die Ruhe bewegte sich main an x.txt, und k kollidierte erneut.
func TestVorfahrtHaeltJuengereAnDerselbenDatei(t *testing.T) {
	s, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", gruen, "Start")
	commitFile(t, work, "x.txt", "eins\nzwei\ndrei\nvier\nfünf\nsechs\n", "Basis")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	for _, b := range []string{"a", "k"} {
		git(t, work, "checkout", "-q", "-b", b, "main")
		commitFile(t, work, "x.txt", b+"\nzwei\ndrei\nvier\nfünf\nsechs\n", b+" ändert x")
		git(t, work, "push", "-q", ts.URL+"/git/probe.git", b)
	}
	g := steuerRunner(t, ts.URL, func(j *Job) int { return 0 })
	anmelden(t, ts, "a")
	anmelden(t, ts, "k")
	warteAuf(t, "a gelandet, k Konflikt", func() bool {
		g.freigeben(t, ts.URL)
		m := landungen(t, ts)
		return m["a"].Status == "gelandet" && m["k"].Status == "konflikt"
	})
	if m := landungen(t, ts); len(m["k"].KonfliktDateien) != 1 || m["k"].KonfliktDateien[0] != "x.txt" {
		t.Fatalf("Konfliktdateien von k: %v", m["k"].KonfliktDateien)
	}

	// d ändert x.txt an anderer Stelle (kein Textkonflikt), e eine andere Datei.
	git(t, work, "checkout", "-q", "-b", "d", "main")
	git(t, work, "fetch", "-q", ts.URL+"/git/probe.git", "main")
	git(t, work, "reset", "-q", "--hard", "FETCH_HEAD")
	commitFile(t, work, "x.txt", "a\nzwei\ndrei\nvier\nfünf\nd\n", "d ändert x unten")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "d")
	git(t, work, "checkout", "-q", "-b", "e", "FETCH_HEAD")
	commitFile(t, work, "e.txt", "e\n", "e")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "e")
	anmelden(t, ts, "d")
	anmelden(t, ts, "e")
	warteAuf(t, "e gelandet, d hält still", func() bool {
		g.freigeben(t, ts.URL)
		m := landungen(t, ts)
		return m["e"].Status == "gelandet" && m["d"].Status == "wartet" && strings.Contains(m["d"].Note, "Vorfahrt für k")
	})

	// k bessert nach und landet; danach darf d.
	git(t, work, "checkout", "-q", "k")
	git(t, work, "fetch", "-q", ts.URL+"/git/probe.git", "main")
	gitTry(work, nil, "merge", "-q", "--no-edit", "FETCH_HEAD")
	commitFile(t, work, "x.txt", "a und k\nzwei\ndrei\nvier\nfünf\nsechs\n", "Konflikt gelöst")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "k")
	anmelden(t, ts, "k")
	warteAuf(t, "k und d gelandet", func() bool {
		g.freigeben(t, ts.URL)
		m := landungen(t, ts)
		return m["k"].Status == "gelandet" && m["d"].Status == "gelandet"
	})
	if x := gitOutIn(s.repoDir("probe"), "show", "main:x.txt"); x != "a und k\nzwei\ndrei\nvier\nfünf\nd\n" {
		t.Fatalf("x.txt auf main: %q", x)
	}
}
