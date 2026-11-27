package main

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestGlobWieGitLab(t *testing.T) {
	for _, f := range []struct {
		muster, pfad string
		passt        bool
	}{
		{"*.go", "main.go", true},
		{"*.go", "cmd/main.go", false},
		{"**/*.go", "cmd/main.go", true},
		{"**/*.go", "main.go", true},
		{"docs/**/*", "docs/a/b.md", true},
		{"docs/**/*", "src/a.md", false},
		{"docs/*", "docs/a/b.md", false},
		{"Dockerfile", "Dockerfile", true},
		{"{src,lib}/**/*.php", "lib/x/y.php", true},
		{"{src,lib}/**/*.php", "app/x.php", false},
		{"file?.txt", "file1.txt", true},
		{"[ab].txt", "a.txt", true},
		{"[!ab].txt", "a.txt", false},
		{"/README.md", "README.md", true},
		{"a.b", "aXb", false},
	} {
		if got := globPasst(f.muster, f.pfad); got != f.passt {
			t.Errorf("globPasst(%q, %q) = %v, erwartet %v", f.muster, f.pfad, got, f.passt)
		}
	}
}

func TestRulesChangesUndExists(t *testing.T) {
	s, _ := newTestServer(t, t.TempDir())
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	r := neuerRegieRunner(t, ts.URL, "r1", "", nil)
	konf := `
default: { image: alpine:3.22 }
immer: { script: echo i }
doku:
  script: echo d
  rules: [{ changes: ["docs/**/*"] }]
gegen-main:
  script: echo g
  rules: [{ changes: { paths: ["src/**/*"], compare_to: main } }]
php:
  script: echo p
  rules: [{ exists: ["composer.json"] }]
`
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, ".gitlab-ci.yml", konf, "Pipeline")
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "main")
	warteBis(t, "main", func() bool { p, _ := letzterLauf(s, "app", "main"); return p != nil && p.Status == "success" })

	namen := func(ref string) []string {
		_, jobs := letzterLauf(s, "app", ref)
		var n []string
		for k := range jobs {
			n = append(n, k)
		}
		slices.Sort(n)
		return n
	}
	// Neuer Branch: Vergleich unbekannt → changes trifft zu; compare_to main kennt den Unterschied.
	git(t, work, "checkout", "-q", "-b", "agent/a")
	commitFile(t, work, "src/a.txt", "a\n", "src")
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "agent/a")
	warteBis(t, "neuer Branch", func() bool { p, _ := letzterLauf(s, "app", "agent/a"); return p != nil && p.Status == "success" })
	if got := namen("agent/a"); !slices.Equal(got, []string{"doku", "gegen-main", "immer"}) {
		t.Fatalf("neuer Branch: %v", got)
	}
	// Zweiter Push ohne docs/ und ohne src/: nur immer; gegen-main bleibt (src/ unterscheidet sich von main).
	commitFile(t, work, "x.txt", "x\n", "x")
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "agent/a")
	warteBis(t, "zweiter Push", func() bool {
		p, _ := letzterLauf(s, "app", "agent/a")
		return p != nil && p.Status == "success" && len(p.JobIDs) < 3
	})
	if got := namen("agent/a"); !slices.Equal(got, []string{"gegen-main", "immer"}) {
		t.Fatalf("Push ohne docs/: %v", got)
	}
	// Push mit docs/ und composer.json: doku und php dazu.
	commitFile(t, work, "docs/x.md", "d\n", "doku")
	commitFile(t, work, "composer.json", "{}\n", "php")
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "agent/a")
	warteBis(t, "dritter Push", func() bool {
		p, _ := letzterLauf(s, "app", "agent/a")
		return p != nil && p.Status == "success" && len(p.JobIDs) == 4
	})
	if got := namen("agent/a"); !slices.Equal(got, []string{"doku", "gegen-main", "immer", "php"}) {
		t.Fatalf("Push mit docs/ und composer.json: %v", got)
	}
	_ = r
}

// Im Merge-Train zählt für exists auch main: Ein Branch schaltet einen Test aus main
// nicht ab, indem er die Datei löscht, an der der Test hängt.
func TestExistsImZugMitMain(t *testing.T) {
	s, _ := newTestServer(t, t.TempDir())
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, ".gitlab-ci.yml", "default: { image: alpine:3.22 }\nphpunit:\n  script: x\n  rules: [{ exists: [phpunit.xml] }]\n", "Pipeline")
	basis := commitFile(t, work, "phpunit.xml", "<x/>\n", "phpunit")
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "main")
	git(t, work, "rm", "-q", "phpunit.xml")
	git(t, work, "commit", "-q", "-m", "Test weg")
	cand := strings.TrimSpace(git(t, work, "rev-parse", "HEAD"))
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "HEAD:refs/heads/agent/x")
	pl := s.planeLauf("app", cand, basis)
	pl.aend = s.aenderungenFuer("app", cand, basis, pl.konf)
	pl.aend.baumDazu(s.repoDir("app"), basis, pl.konf)
	jobs, _ := pl.konf.auswahl(laufKontext{Repo: "app", Ref: "land/agent/x", SHA: cand, Quelle: "merge_train", Aend: pl.aend}, nil)
	if len(jobs) != 1 {
		t.Fatalf("Test aus main im Zug ausgelassen: %d Jobs", len(jobs))
	}
}

func TestUngueltigeMusterWerdenAbgelehnt(t *testing.T) {
	for _, m := range []string{"[z-a]", "[]"} {
		konf := "x:\n  image: alpine:3.22\n  script: x\n  rules: [{ changes: [\"" + m + "\"] }]\n"
		if _, err := leseKonfig([]byte(konf), "gitlab"); err == nil {
			t.Errorf("Muster %q angenommen", m)
		}
	}
	if _, err := leseKonfig([]byte("x:\n  image: alpine:3.22\n  script: x\n  rules: [{ exists: [\"**/*.go\"] }]\n"), "gitlab"); err != nil {
		t.Errorf("gültiges Muster abgelehnt: %v", err)
	}
}
