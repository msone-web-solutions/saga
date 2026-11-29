package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// QA #875 (tyr): Saga CI – Vorrang der Pipeline-Dateien, erste Pipeline nach dem
// Import, Schutz aller Pipeline-Namen im Merge-Train und Vergleich „gleiche Tests“.

func ciQARegie(t *testing.T, exit map[string]int) (*Server, *httptest.Server, *regieRunner, string) {
	t.Helper()
	s, ts, work := setup(t)
	r := neuerRegieRunner(t, ts.URL, "r1", "", exit)
	return s, ts, r, work
}

func ciQAPush(t *testing.T, ts *httptest.Server, work, ref string) {
	t.Helper()
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", ref)
}

func ciQAWarteFertig(t *testing.T, s *Server, ref string) *Pipeline {
	t.Helper()
	var p *Pipeline
	warteBis(t, "Lauf "+ref, func() bool {
		p, _ = letzterLauf(s, "probe", ref)
		return p != nil && (p.Status == "success" || p.Status == "failed")
	})
	return p
}

// [K1] Alle drei Dateien: nur .saga-ci.yml zählt.
func TestQASagaCIVorAllenAnderen(t *testing.T) {
	s, ts, r, work := ciQARegie(t, nil)
	commitFile(t, work, ".gitlab-ci.yml", "gl: { image: alpine:3.22, script: echo gl }\n", "GitLab")
	commitFile(t, work, ".saga.yml", "jobs:\n  alt:\n    image: alpine:3.22\n    run: [echo alt]\n", "Alt")
	commitFile(t, work, ".saga-ci.yml", "neu: { image: alpine:3.22, script: echo neu }\n", "Saga CI")
	ciQAPush(t, ts, work, "main")
	if p := ciQAWarteFertig(t, s, "main"); p.Status != "success" {
		t.Fatalf("pipeline: %s", p.Status)
	}
	if n := r.namen(); !slices.Equal(n, []string{"neu"}) {
		t.Fatalf("want only [neu], got %v", n)
	}
}

// [K1/Roadmap] Ohne .saga-ci.yml: .saga.yml vor .gitlab-ci.yml.
func TestQASagaYmlVorGitlab(t *testing.T) {
	s, ts, r, work := ciQARegie(t, nil)
	commitFile(t, work, ".gitlab-ci.yml", "gl: { image: alpine:3.22, script: echo gl }\n", "GitLab")
	commitFile(t, work, ".saga.yml", "jobs:\n  alt:\n    image: alpine:3.22\n    run: [echo alt]\n", "Alt")
	ciQAPush(t, ts, work, "main")
	ciQAWarteFertig(t, s, "main")
	if n := r.namen(); !slices.Equal(n, []string{"alt"}) {
		t.Fatalf("want only [alt], got %v", n)
	}
}

// [K2] Nur .gitlab-ci.yml: läuft wie bisher, inklusive Stufen.
func TestQANurGitlabLaeuftWeiter(t *testing.T) {
	s, ts, r, work := ciQARegie(t, nil)
	commitFile(t, work, ".gitlab-ci.yml", "stages: [build, test]\nb: { stage: build, image: alpine:3.22, script: echo b }\nt: { stage: test, image: alpine:3.22, script: echo t }\n", "GitLab")
	ciQAPush(t, ts, work, "main")
	if p := ciQAWarteFertig(t, s, "main"); p.Status != "success" {
		t.Fatalf("pipeline: %s", p.Status)
	}
	if n := r.namen(); !slices.Equal(n, []string{"b", "t"}) {
		t.Fatalf("want [b t], got %v", n)
	}
}

// [K3] Erste Pipeline durch Admin: getestet mit der Pipeline des Kandidaten; rot → nicht gelandet.
func TestQAErstePipelineAdminRotLandetNicht(t *testing.T) {
	s, ts, r, work := ciQARegie(t, map[string]int{"kaputt": 1})
	chef := tokenDazu(t, s, tokenEintrag{Name: "chef", Rollen: []string{"write", "admin"}, Maschine: true})
	commitFile(t, work, "a.txt", "a", "Import")
	ciQAPush(t, ts, work, "main")
	vorher := strings.TrimSpace(gitOutIn(s.repoDir("probe"), "rev-parse", "main"))
	git(t, work, "checkout", "-q", "-b", "ci")
	commitFile(t, work, ".saga-ci.yml", "kaputt: { image: alpine:3.22, script: 'false' }\n", "rote Pipeline")
	ciQAPush(t, ts, work, "ci")
	l := landeMit(t, ts, chef, "ci")
	if l.Status == "landed" {
		t.Fatalf("failed first pipeline landed: %+v", l)
	}
	if !slices.Contains(r.namen(), "kaputt") {
		t.Fatalf("not tested with the candidate's pipeline: %v", r.namen())
	}
	if now := strings.TrimSpace(gitOutIn(s.repoDir("probe"), "rev-parse", "main")); now != vorher {
		t.Fatalf("main moved: %s → %s", vorher, now)
	}
}

// [K3] Erste Pipeline durch Admin, grün: der Lande-Lauf nutzt die Jobs des Kandidaten.
func TestQAErstePipelineAdminGruenMitKandidatenJobs(t *testing.T) {
	s, ts, r, work := ciQARegie(t, nil)
	chef := tokenDazu(t, s, tokenEintrag{Name: "chef", Rollen: []string{"write", "admin"}, Maschine: true})
	commitFile(t, work, "a.txt", "a", "Import")
	ciQAPush(t, ts, work, "main")
	git(t, work, "checkout", "-q", "-b", "ci")
	commitFile(t, work, ".saga-ci.yml", "erst: { image: alpine:3.22, script: echo ok }\n", "Saga CI")
	ciQAPush(t, ts, work, "ci")
	l := landeMit(t, ts, chef, "ci")
	if l.Status != "landed" {
		t.Fatalf("want landed: %+v", l)
	}
	s.mu.Lock()
	p := s.pipelines[l.PipelineID]
	s.mu.Unlock()
	if p == nil || p.Quelle != "merge_train" {
		t.Fatalf("landing without its own merge train pipeline: %+v", p)
	}
	if !slices.Contains(r.namen(), "erst") {
		t.Fatalf("Jobs: %v", r.namen())
	}
}

// [K3] Nicht-Admin ohne Pipeline auf main: auch eine gewöhnliche Änderung wird abgelehnt, main bleibt.
func TestQAOhnePipelineNichtAdminNormaleAenderung(t *testing.T) {
	s, ts, _, work := ciQARegie(t, nil)
	agent := tokenDazu(t, s, tokenEintrag{Name: "agent", Rollen: []string{"write"}, Maschine: true})
	commitFile(t, work, "a.txt", "a", "Import")
	ciQAPush(t, ts, work, "main")
	vorher := strings.TrimSpace(gitOutIn(s.repoDir("probe"), "rev-parse", "main"))
	git(t, work, "checkout", "-q", "-b", "x")
	commitFile(t, work, "b.txt", "b", "Änderung")
	ciQAPush(t, ts, work, "x")
	l := landeMit(t, ts, agent, "x")
	if l.Status != "rejected" || !strings.Contains(l.Note, "pipeline") {
		t.Fatalf("want rejection: %+v", l)
	}
	if now := strings.TrimSpace(gitOutIn(s.repoDir("probe"), "rev-parse", "main")); now != vorher {
		t.Fatal("main moved")
	}
}

// [K4] main mit .gitlab-ci.yml (geschuetzt) bzw. .saga.yml (geschuetzt): Agent fügt
// .saga-ci.yml hinzu (würde per Vorrang übernehmen) → abgelehnt; Admin → gelandet.
func TestQAUebernahmeDurchSagaCIGesperrt(t *testing.T) {
	basen := map[string]string{
		".gitlab-ci.yml": "protected: [deploy.sh]\nstreng: { image: alpine:3.22, script: echo streng }\n",
		".saga.yml":      "protected: [deploy.sh]\njobs:\n  streng:\n    image: alpine:3.22\n    run: [echo streng]\n",
	}
	for datei, inhalt := range basen {
		t.Run(datei, func(t *testing.T) {
			s, ts, _, work := ciQARegie(t, nil)
			agent := tokenDazu(t, s, tokenEintrag{Name: "agent", Rollen: []string{"write"}, Maschine: true})
			chef := tokenDazu(t, s, tokenEintrag{Name: "chef", Rollen: []string{"write", "admin"}, Maschine: true})
			commitFile(t, work, datei, inhalt, "Pipeline")
			ciQAPush(t, ts, work, "main")
			git(t, work, "checkout", "-q", "-b", "uebernahme")
			commitFile(t, work, ".saga-ci.yml", "locker: { image: alpine:3.22, script: 'true' }\n", "übernehmen")
			ciQAPush(t, ts, work, "uebernahme")
			if l := landeMit(t, ts, agent, "uebernahme"); l.Status != "rejected" || !strings.Contains(l.Note, ".saga-ci.yml") {
				t.Fatalf("agent takes over via .saga-ci.yml: %+v", l)
			}
			if l := landeMit(t, ts, chef, "uebernahme"); l.Status != "landed" {
				t.Fatalf("Admin: %+v", l)
			}
		})
	}
}

// [K4/Z] Agent löscht .saga-ci.yml, .gitlab-ci.yml bleibt (schwächere Pipeline übernähme) → abgelehnt.
func TestQALoeschenDerVorrangdateiGesperrt(t *testing.T) {
	s, ts, _, work := ciQARegie(t, nil)
	agent := tokenDazu(t, s, tokenEintrag{Name: "agent", Rollen: []string{"write"}, Maschine: true})
	commitFile(t, work, ".gitlab-ci.yml", "locker: { image: alpine:3.22, script: 'true' }\n", "alt")
	commitFile(t, work, ".saga-ci.yml", "protected: [deploy.sh]\nstreng: { image: alpine:3.22, script: echo streng }\n", "neu")
	ciQAPush(t, ts, work, "main")
	git(t, work, "checkout", "-q", "-b", "weg")
	git(t, work, "rm", "-q", ".saga-ci.yml")
	git(t, work, "commit", "-q", "-m", "weg")
	ciQAPush(t, ts, work, "weg")
	if l := landeMit(t, ts, agent, "weg"); l.Status != "rejected" || !strings.Contains(l.Note, ".saga-ci.yml") {
		t.Fatalf("deleting the priority file: %+v", l)
	}
}

// [K Roadmap „gleiche Tests“] Ein grüner Push-Lauf mit der eigenen .saga-ci.yml des
// Branches darf für die Landung nicht wiederverwendet werden – getestet wird mit main.
func TestQAPushLaufMitEigenerSagaCIZaehltNicht(t *testing.T) {
	s, ts, r, work := ciQARegie(t, map[string]int{"streng": 1})
	agent := tokenDazu(t, s, tokenEintrag{Name: "agent", Rollen: []string{"write"}, Maschine: true})
	commitFile(t, work, ".gitlab-ci.yml", "streng: { image: alpine:3.22, script: 'false' }\n", "main-Pipeline")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	git(t, work, "checkout", "-q", "-b", "trick")
	commitFile(t, work, ".saga-ci.yml", "locker: { image: alpine:3.22, script: 'true' }\n", "eigene Pipeline")
	ciQAPush(t, ts, work, "trick")
	if p := ciQAWarteFertig(t, s, "trick"); p.Status != "success" {
		t.Fatalf("push pipeline of the branch: %s (%v)", p.Status, r.namen())
	}
	vorher := strings.TrimSpace(gitOutIn(s.repoDir("probe"), "rev-parse", "main"))
	l := landeMit(t, ts, agent, "trick")
	if l.Status == "landed" {
		t.Fatalf("landing reused the push pipeline with its own pipeline: %+v", l)
	}
	if now := strings.TrimSpace(gitOutIn(s.repoDir("probe"), "rev-parse", "main")); now != vorher {
		t.Fatal("main moved")
	}
}

// [K4 laut Auftrag und BETRIEB.md „Danach schützt sie main wie jede andere – ändern darf
// sie nur, wer mit admin-Token landet“]: auch ohne geschuetzt-Feld.
func TestQAPipelineOhneGeschuetztFeldTrotzdemGeschuetzt(t *testing.T) {
	s, ts, _, work := ciQARegie(t, nil)
	agent := tokenDazu(t, s, tokenEintrag{Name: "agent", Rollen: []string{"write"}, Maschine: true})
	commitFile(t, work, ".saga-ci.yml", "streng: { image: alpine:3.22, script: echo streng }\n", "Pipeline")
	ciQAPush(t, ts, work, "main")
	git(t, work, "checkout", "-q", "-b", "aendern")
	commitFile(t, work, ".saga-ci.yml", "locker: { image: alpine:3.22, script: 'true' }\n", "entschärfen")
	ciQAPush(t, ts, work, "aendern")
	if l := landeMit(t, ts, agent, "aendern"); l.Status == "landed" {
		t.Fatalf("agent changed .saga-ci.yml without admin: %+v", l)
	}
}

// [K4/Z, Nach-QA ec6ce23] Ohne geschuetzt: auch include-Dateien der .saga-ci.yml sind
// geschützt; gewöhnliche Änderungen und ähnlich benannte Dateien landen weiter.
func TestQAIncludeGeschuetztNormaleAenderungLandet(t *testing.T) {
	s, ts, _, work := ciQARegie(t, nil)
	agent := tokenDazu(t, s, tokenEintrag{Name: "agent", Rollen: []string{"write"}, Maschine: true})
	commitFile(t, work, ".saga-ci.yml", "include:\n  - local: /ci/tests.yml\nstreng: { image: alpine:3.22, script: echo streng }\n", "Pipeline")
	if err := mkdirAllQA(work + "/ci"); err != nil {
		t.Fatal(err)
	}
	commitFile(t, work, "ci/tests.yml", "inc: { image: alpine:3.22, script: echo inc }\n", "include")
	ciQAPush(t, ts, work, "main")
	faelle := []struct {
		datei string
		ok    bool
	}{{"ci/tests.yml", false}, {"src/app.txt", true}, {"docs/.saga-ci.yml", true}, {".saga-ci.yml.bak", true}}
	for i, f := range faelle {
		git(t, work, "checkout", "-q", "main")
		git(t, work, "pull", "-q", ts.URL+"/git/probe.git", "main")
		b := "fall-" + string(rune('a'+i))
		git(t, work, "checkout", "-q", "-b", b)
		_ = mkdirAllQA(work + "/" + dirQA(f.datei))
		commitFile(t, work, f.datei, "locker: { image: alpine:3.22, script: 'true' }\n", f.datei)
		ciQAPush(t, ts, work, b)
		l := landeMit(t, ts, agent, b)
		if f.ok && l.Status != "landed" {
			t.Errorf("%s should land: %+v", f.datei, l)
		}
		if !f.ok && (l.Status != "rejected" || !strings.Contains(l.Note, f.datei)) {
			t.Errorf("%s should be protected: %+v", f.datei, l)
		}
	}
}

func mkdirAllQA(p string) error { return os.MkdirAll(p, 0o755) }
func dirQA(p string) string     { return filepath.Dir(p) }

// [K5 BETRIEB.md] Kaputte Pipeline auf main: jede Landung wird abgelehnt, auch die eines Admins.
func TestQAKaputtePipelineAufMainLehntAuchAdminAb(t *testing.T) {
	s, ts, _, work := ciQARegie(t, nil)
	chef := tokenDazu(t, s, tokenEintrag{Name: "chef", Rollen: []string{"write", "admin"}, Maschine: true})
	commitFile(t, work, ".saga-ci.yml", "test: [kaputt\n", "kaputt")
	ciQAPush(t, ts, work, "main")
	vorher := strings.TrimSpace(gitOutIn(s.repoDir("probe"), "rev-parse", "main"))
	git(t, work, "checkout", "-q", "-b", "reparatur")
	commitFile(t, work, ".saga-ci.yml", "test: { image: alpine:3.22, script: echo ok }\n", "repariert")
	ciQAPush(t, ts, work, "reparatur")
	if l := landeMit(t, ts, chef, "reparatur"); l.Status == "landed" {
		t.Fatalf("landing despite broken pipeline on main: %+v", l)
	}
	if now := strings.TrimSpace(gitOutIn(s.repoDir("probe"), "rev-parse", "main")); now != vorher {
		t.Fatal("main moved")
	}
}
