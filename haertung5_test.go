package main

import "testing"

// Dauerlast: /api/repos zählt Commits nur neu, wenn sich Branches bewegt haben.
func TestCommitZahlZwischengespeichert(t *testing.T) {
	s, ts, work := setup(t)
	commitFile(t, work, ".saga.yml", gruen, "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	zahl := func() int {
		var repos []repoView
		getJSON(t, ts.URL+"/api/repos", &repos)
		for _, r := range repos {
			if r.Name == "probe" {
				return r.Commits
			}
		}
		t.Fatal("Repo probe fehlt")
		return 0
	}
	if n := zahl(); n != 1 {
		t.Fatalf("erwartet 1 Commit, bekommen %d", n)
	}
	// Zwischenspeicher manipulieren: Solange die Branches stehen, gilt er.
	s.zahlMu.Lock()
	e := s.zahlen["probe"]
	e.n = 42
	s.zahlen["probe"] = e
	s.zahlMu.Unlock()
	if n := zahl(); n != 42 {
		t.Fatalf("Zwischenspeicher nicht benutzt: %d", n)
	}
	// Neuer Branch-Stand: neu zählen.
	commitFile(t, work, "a.txt", "a", "A")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "HEAD:refs/heads/a")
	if n := zahl(); n != 2 {
		t.Fatalf("nach Push erwartet 2 Commits, bekommen %d", n)
	}
}
