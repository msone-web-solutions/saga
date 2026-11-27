package main

import (
	"os/exec"
	"slices"
	"testing"
	"time"
)

// QA #863: rules:changes/exists – Fälle, in denen der Unterschied unbekannt ist
// (Tag, Lauf per Hand, Zeitplan), Merge-Train gegen main und compare_to-Randfälle.

const qaChangesKonf = `
default: { image: alpine:3.22 }
immer: { script: echo i }
doku:
  script: echo d
  rules: [{ changes: ["docs/**/*"] }]
php:
  script: echo p
  rules: [{ exists: ["**/composer.json"] }]
`

func qaJobNamen(s *Server, repo, ref string) []string {
	_, jobs := letzterLauf(s, repo, ref)
	var n []string
	for k := range jobs {
		n = append(n, k)
	}
	slices.Sort(n)
	return n
}

// Tag (auch versetzt), Lauf per Hand und Zeitplan: changes trifft immer zu, exists sieht den Baum.
func TestQaChangesTagPerHandZeitplan(t *testing.T) {
	s, ts, admin := adminServer(t)
	neuerRegieRunner(t, ts.URL, "r1", "", nil)
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, ".gitlab-ci.yml", qaChangesKonf, "Pipeline")
	commitFile(t, work, "sub/composer.json", "{}\n", "php")
	commitFile(t, work, "docs/a.md", "a\n", "doku")
	a := git(t, work, "rev-parse", "HEAD")
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "main")
	warteBis(t, "erster Lauf", func() bool { p, _ := letzterLauf(s, "app", "main"); return p != nil && p.Status == "success" })
	if got := qaJobNamen(s, "app", "main"); !slices.Equal(got, []string{"doku", "immer", "php"}) {
		t.Fatalf("erster Push auf main: %v", got)
	}
	// Zweiter Push auf main ohne docs/: doku fällt weg (Vergleich mit dem Stand vor dem Push).
	exec.Command("git", "-C", s.repoDir("app"), "config", "saga.direkt", "true").Run()
	b := commitFile(t, work, "y.txt", "y\n", "ohne doku")
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "main")
	warteBis(t, "zweiter Lauf", func() bool {
		p, _ := letzterLauf(s, "app", "main")
		return p != nil && p.SHA == b && p.Status == "success"
	})
	if got := qaJobNamen(s, "app", "main"); !slices.Equal(got, []string{"immer", "php"}) {
		t.Fatalf("Push ohne docs/: %v", got)
	}
	// Tag neu auf a, dann versetzt auf b (a..b ohne docs/): changes gilt trotzdem.
	git(t, work, "push", "-q", ts.URL+"/git/app.git", a+":refs/tags/v1")
	warteBis(t, "Tag-Lauf a", func() bool {
		p, _ := letzterLauf(s, "app", "tags/v1")
		return p != nil && p.SHA == a && p.Status == "success"
	})
	git(t, work, "push", "-q", "-f", ts.URL+"/git/app.git", b+":refs/tags/v1")
	warteBis(t, "Tag-Lauf b", func() bool {
		p, _ := letzterLauf(s, "app", "tags/v1")
		return p != nil && p.SHA == b && p.Status == "success"
	})
	if got := qaJobNamen(s, "app", "tags/v1"); !slices.Equal(got, []string{"doku", "immer", "php"}) {
		t.Fatalf("versetzter Tag: %v", got)
	}
	// Lauf per Hand auf main (b): changes zutreffend, exists findet sub/composer.json.
	if c, body := anfrage(t, "POST", ts.URL+"/api/repos/app/laeufe", admin, `{"ref":"main"}`); c != 200 {
		t.Fatalf("Lauf per Hand: %d %s", c, body)
	}
	warteBis(t, "Lauf per Hand", func() bool {
		p, _ := letzterLauf(s, "app", "main")
		return p != nil && p.Quelle == "web" && p.Status == "success"
	})
	if got := qaJobNamen(s, "app", "main"); !slices.Equal(got, []string{"doku", "immer", "php"}) {
		t.Fatalf("Lauf per Hand: %v", got)
	}
	// Zeitplan auf main.
	if c, body := anfrage(t, "POST", ts.URL+"/api/repos/app/zeitplaene", admin, `{"ref":"main","cron":"0 3 * * *"}`); c != 200 {
		t.Fatalf("Zeitplan: %d %s", c, body)
	}
	drei, _ := time.ParseInLocation("2006-01-02 15:04", "2026-11-27 03:00", time.Local)
	s.zeitplaeneAusfuehren(drei)
	warteBis(t, "Zeitplan-Lauf", func() bool {
		p, _ := letzterLauf(s, "app", "main")
		return p != nil && p.Quelle == "schedule" && p.Status == "success"
	})
	if got := qaJobNamen(s, "app", "main"); !slices.Equal(got, []string{"doku", "immer", "php"}) {
		t.Fatalf("Zeitplan: %v", got)
	}
}

// Merge-Train: Der Kandidat vergleicht mit main. Ein grüner Push-Lauf, der doku
// mangels Änderung seit dem vorigen Push ausgelassen hat, wird nicht übernommen.
func TestQaChangesMergeTrainGegenMain(t *testing.T) {
	s, ts, work := setup(t)
	defer fakeRunner(t, ts.URL, 0)()
	commitFile(t, work, ".gitlab-ci.yml", qaChangesKonf, "Pipeline")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	git(t, work, "checkout", "-q", "-b", "b")
	commitFile(t, work, "docs/x.md", "x\n", "doku")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "b")
	kopf := commitFile(t, work, "y.txt", "y\n", "ohne doku")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "b")
	var push *Pipeline
	warteBis(t, "Push-Lauf", func() bool {
		push, _ = letzterLauf(s, "probe", "b")
		return push != nil && push.SHA == kopf && push.Status == "success"
	})
	if got := qaJobNamen(s, "probe", "b"); slices.Contains(got, "doku") {
		t.Fatalf("zweiter Push ohne docs/ hat doku: %v", got)
	}
	r := land(t, ts, "b")
	if r.Landing.Status != "gelandet" {
		t.Fatalf("Landung: %+v", r.Landing)
	}
	if r.Landing.PipelineID == push.ID {
		t.Fatalf("Landung hat den Push-Lauf %s übernommen, obwohl die Pipeline changes nutzt", push.ID)
	}
	if got := qaJobNamen(s, "probe", "land/b"); !slices.Contains(got, "doku") {
		t.Fatalf("Kandidat gegen main ohne doku: %v", got)
	}
}

// compare_to: ungültige Refs lehnt die Konfiguration ab; eine unbekannte Ref lässt den Job laufen.
func TestQaCompareToRandfaelle(t *testing.T) {
	for _, ref := range []string{"-main", "main..x", "--output=/tmp/x"} {
		konf := "a:\n  image: alpine\n  script: x\n  rules: [{ changes: { paths: [\"x\"], compare_to: \"" + ref + "\" } }]\n"
		if _, err := leseKonfig([]byte(konf), "gitlab"); err == nil {
			t.Errorf("compare_to %q angenommen", ref)
		}
	}
	for _, konf := range []string{
		"a:\n  image: alpine\n  script: x\n  rules: [{ changes: [] }]\n",
		"a:\n  image: alpine\n  script: x\n  rules: [{ changes: { compare_to: main } }]\n",
		"a:\n  image: alpine\n  script: x\n  rules: [{ exists: [] }]\n",
	} {
		if _, err := leseKonfig([]byte(konf), "gitlab"); err == nil {
			t.Errorf("leere Muster angenommen: %s", konf)
		}
	}
	a := aenderungen{bekannt: true, dateien: []string{"x.txt"}, vergleich: map[string][]string{"main": {"x.txt"}}}
	if !a.changesPasst(regel{Changes: []string{"src/**/*"}, CompareTo: "gibtsnicht"}) {
		t.Error("unbekannte compare_to-Ref: Job fällt still weg")
	}
	if a.changesPasst(regel{Changes: []string{"src/**/*"}, CompareTo: "main"}) {
		t.Error("compare_to main ohne passende Datei trifft zu")
	}
	if a.changesPasst(regel{Changes: []string{"src/**/*"}}) {
		t.Error("bekannter Unterschied ohne passende Datei trifft zu")
	}
	if !(aenderungen{}).changesPasst(regel{Changes: []string{"src/**/*"}}) {
		t.Error("unbekannter Unterschied trifft nicht zu")
	}
}

// exists im Merge-Train: Ein Branch, der die Datei löscht, an der ein Test aus main
// per exists hängt, schaltet den Test nicht ab – weder per Vorspulen (Kandidat =
// Branch-Stand, dessen grüner Push-Lauf den Test nicht hatte) noch per Merge.
func TestQaExistsImZugMitGeloeschterDatei(t *testing.T) {
	for _, vorspulen := range []bool{true, false} {
		name := map[bool]string{true: "vorspulen", false: "merge"}[vorspulen]
		t.Run(name, func(t *testing.T) {
			s, ts, work := setup(t)
			defer fakeRunner(t, ts.URL, 0)()
			konf := "default: { image: alpine:3.22 }\nimmer: { script: echo i }\nphp:\n  script: echo p\n  rules: [{ exists: [\"composer.json\"] }]\n"
			commitFile(t, work, ".gitlab-ci.yml", konf, "Pipeline")
			commitFile(t, work, "composer.json", "{}\n", "php")
			git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
			warteBis(t, "main", func() bool { p, _ := letzterLauf(s, "probe", "main"); return p != nil && p.Status == "success" })
			if !vorspulen {
				exec.Command("git", "-C", s.repoDir("probe"), "config", "saga.direkt", "true").Run()
				commitFile(t, work, "m.txt", "m\n", "main weiter")
				git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
				git(t, work, "checkout", "-q", "-b", "weg", "HEAD~1")
			} else {
				git(t, work, "checkout", "-q", "-b", "weg")
			}
			git(t, work, "rm", "-q", "composer.json")
			git(t, work, "commit", "-q", "-m", "composer.json weg")
			kopf := git(t, work, "rev-parse", "HEAD")
			git(t, work, "push", "-q", ts.URL+"/git/probe.git", "weg")
			warteBis(t, "Push-Lauf", func() bool {
				p, _ := letzterLauf(s, "probe", "weg")
				return p != nil && p.SHA == kopf && p.Status == "success"
			})
			r := land(t, ts, "weg")
			if r.Landing.Status != "gelandet" {
				t.Fatalf("Landung: %+v", r.Landing)
			}
			s.mu.Lock()
			p := s.pipelines[r.Landing.PipelineID]
			var namen []string
			for _, j := range s.aktiveJobs(p) {
				namen = append(namen, j.Name)
			}
			s.mu.Unlock()
			if !slices.Contains(namen, "php") {
				t.Fatalf("Landung getestet mit Lauf %s (%s, Quelle %s) ohne php: %v", p.ID, p.Ref, p.Quelle, namen)
			}
		})
	}
}
