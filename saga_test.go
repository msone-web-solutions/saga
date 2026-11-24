package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid",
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
	s, err := newServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	defer ts.Close()

	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	sha := commitFile(t, work, ".saga.yml", "jobs:\n  test:\n    run:\n      - echo ok\n  lint:\n    run:\n      - echo lint\n", "Erster Stand")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")

	var st stateView
	getJSON(t, ts.URL+"/api/state", &st)
	if len(st.Pipelines) != 1 || st.Pipelines[0].SHA != sha || st.Pipelines[0].Status != "running" {
		t.Fatalf("erwartet einen laufenden Lauf für %s, bekommen %+v", sha, st.Pipelines)
	}
	if len(st.Pipelines[0].Jobs) != 2 || st.Queued != 2 {
		t.Fatalf("erwartet 2 wartende Jobs, bekommen %+v (queued %d)", st.Pipelines[0].Jobs, st.Queued)
	}

	var repos []repoView
	getJSON(t, ts.URL+"/api/repos", &repos)
	if len(repos) != 1 || repos[0].Name != "probe" || repos[0].Commits != 1 || repos[0].Branches[0].SHA != sha {
		t.Fatalf("Repo-Liste falsch: %+v", repos)
	}

	var commits []struct {
		SHA      string `json:"sha"`
		Subject  string `json:"subject"`
		Pipeline *struct {
			Status string `json:"status"`
		} `json:"pipeline"`
	}
	getJSON(t, ts.URL+"/api/repos/probe/commits?ref=main", &commits)
	if len(commits) != 1 || commits[0].Subject != "Erster Stand" || commits[0].Pipeline == nil {
		t.Fatalf("Commit-Liste falsch: %+v", commits)
	}

	resp, err := http.Get(ts.URL + "/api/repos/probe/commits/" + sha)
	if err != nil {
		t.Fatal(err)
	}
	diff, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(diff), "+jobs:") || !strings.Contains(string(diff), "Erster Stand") {
		t.Fatalf("Diff unvollständig:\n%s", diff)
	}
}

// Ein neuer Commit auf demselben Branch überholt den noch laufenden Lauf.
func TestNeuerPushUeberholtAltenLauf(t *testing.T) {
	s, err := newServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	defer ts.Close()

	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, ".saga.yml", "jobs:\n  test:\n    run:\n      - echo ok\n", "Eins")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	commitFile(t, work, "a.txt", "a\n", "Zwei")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")

	var st stateView
	getJSON(t, ts.URL+"/api/state", &st)
	if len(st.Pipelines) != 2 {
		t.Fatalf("erwartet 2 Läufe, bekommen %d", len(st.Pipelines))
	}
	// Neuester zuerst.
	if st.Pipelines[0].Status != "running" || st.Pipelines[1].Status != "superseded" {
		t.Fatalf("erwartet running/superseded, bekommen %s/%s", st.Pipelines[0].Status, st.Pipelines[1].Status)
	}
	if st.Pipelines[1].Jobs[0].Status != "canceled" {
		t.Fatalf("alter Job nicht abgebrochen: %s", st.Pipelines[1].Jobs[0].Status)
	}
}

// Ohne .saga.yml gibt es keinen Job, der Push bleibt aber sichtbar.
func TestPushOhneKonfigurationWirdUebersprungen(t *testing.T) {
	s, err := newServer(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	defer ts.Close()

	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, "a.txt", "a\n", "Ohne Pipeline")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")

	var st stateView
	getJSON(t, ts.URL+"/api/state", &st)
	if len(st.Pipelines) != 1 || st.Pipelines[0].Status != "skipped" || st.Pipelines[0].Note == "" {
		t.Fatalf("erwartet übersprungenen Lauf mit Hinweis, bekommen %+v", st.Pipelines)
	}
}

func TestUngueltigeNamenWerdenAbgelehnt(t *testing.T) {
	s, err := newServer(t.TempDir())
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
			t.Errorf("%s: erwartet Ablehnung, bekommen 200", p)
		}
	}
}

// Pushes über 1 MB schickt git in Häppchen (chunked) – das muss ankommen.
func TestGrosserPushKommtAn(t *testing.T) {
	s, err := newServer(t.TempDir())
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
		t.Fatalf("großer Push nicht angekommen: %+v", repos)
	}
}
