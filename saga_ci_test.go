package main

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// Saga CI: .saga-ci.yml (GitLab-Format) geht vor .saga.yml und .gitlab-ci.yml.
func TestSagaCIHatVorrang(t *testing.T) {
	s, _ := newTestServer(t, t.TempDir())
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	r := neuerRegieRunner(t, ts.URL, "r1", "", nil)
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, ".gitlab-ci.yml", "alt: { image: alpine:3.22, script: echo alt }\n", "GitLab")
	commitFile(t, work, ".saga-ci.yml", "neu: { image: alpine:3.22, script: echo neu }\n", "Saga CI")
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "main")
	warteBis(t, "Lauf", func() bool { p, _ := letzterLauf(s, "app", "main"); return p != nil && p.Status == "success" })
	if n := r.namen(); !slices.Contains(n, "neu") || slices.Contains(n, "alt") {
		t.Fatalf("erwartet nur den Job aus .saga-ci.yml, bekommen %v", n)
	}
}

// Nach dem Import hat main keine Pipeline: Die erste .saga-ci.yml landet nur ein Admin,
// getestet mit der Pipeline des Kandidaten. Danach schützt sie main wie jede andere.
func TestErstePipelineLandetNurAdmin(t *testing.T) {
	s, ts, work := setup(t)
	defer fakeRunner(t, ts.URL, 0)()
	agent := tokenDazu(t, s, tokenEintrag{Name: "agent", Rollen: []string{"schreiben"}, Maschine: true})
	chef := tokenDazu(t, s, tokenEintrag{Name: "chef", Rollen: []string{"schreiben", "admin"}, Maschine: true})
	commitFile(t, work, "a.txt", "a", "Import ohne Pipeline")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	git(t, work, "checkout", "-q", "-b", "ci")
	commitFile(t, work, ".saga-ci.yml", "test: { image: alpine:3.22, script: echo ok }\n", "Saga CI")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "ci")
	if l := landeMit(t, ts, agent, "ci"); l.Status != "abgelehnt" || !strings.Contains(l.Note, "Admin") {
		t.Fatalf("erste Pipeline ohne admin: %+v", l)
	}
	if l := landeMit(t, ts, chef, "ci"); l.Status != "gelandet" {
		t.Fatalf("erste Pipeline mit admin: %+v", l)
	}
	if !strings.Contains(gitOutIn(s.repoDir("probe"), "show", "main:.saga-ci.yml"), "test:") {
		t.Fatal(".saga-ci.yml ist nicht auf main")
	}
	// Ab jetzt ist die Pipeline geschützt – auch ohne „geschuetzt:“, wie bei einer aus
	// GitLab umbenannten Datei: ein Agent ändert sie nicht, auch nicht über
	// eine zusätzliche .gitlab-ci.yml oder .saga.yml.
	for i, datei := range []string{".saga-ci.yml", ".gitlab-ci.yml", ".saga.yml"} {
		git(t, work, "checkout", "-q", "main")
		git(t, work, "pull", "-q", ts.URL+"/git/probe.git", "main")
		b := "aendern-" + string(rune('a'+i))
		git(t, work, "checkout", "-q", "-b", b)
		commitFile(t, work, datei, "locker: { image: alpine:3.22, script: 'true' }\n", "Pipeline ändern")
		git(t, work, "push", "-q", ts.URL+"/git/probe.git", b)
		if l := landeMit(t, ts, agent, b); l.Status != "abgelehnt" || !strings.Contains(l.Note, "geschützte") {
			t.Fatalf("%s durch Agent geändert: %+v", datei, l)
		}
	}
}

// Eine rote erste Pipeline landet auch mit admin-Token nicht.
func TestErstePipelineRotLandetNicht(t *testing.T) {
	s, ts, work := setup(t)
	defer fakeRunner(t, ts.URL, 1)()
	chef := tokenDazu(t, s, tokenEintrag{Name: "chef", Rollen: []string{"schreiben", "admin"}, Maschine: true})
	commitFile(t, work, "a.txt", "a", "Import ohne Pipeline")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	vorher := strings.TrimSpace(gitOutIn(s.repoDir("probe"), "rev-parse", "main"))
	git(t, work, "checkout", "-q", "-b", "ci")
	commitFile(t, work, ".saga-ci.yml", "test: { image: alpine:3.22, script: 'exit 1' }\n", "Saga CI rot")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "ci")
	if l := landeMit(t, ts, chef, "ci"); l.Status != "rot" {
		t.Fatalf("rote erste Pipeline: %+v", l)
	}
	if nachher := strings.TrimSpace(gitOutIn(s.repoDir("probe"), "rev-parse", "main")); nachher != vorher {
		t.Fatal("main wurde mit roter Pipeline bewegt")
	}
}
