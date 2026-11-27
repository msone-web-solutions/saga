package main

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// QA #857 (tyr): Gegenproben zur Härtung nach dem Audit vom 27.11. – nur über HTTP und git,
// damit dieselben Tests auch auf dem Stand vor der Härtung laufen.

func qaPush(t *testing.T, work, tok string, args ...string) (string, error) {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", work, "push", "-q"}, args...)...)
	c.Env = append(os.Environ(), gitAuthEnv(tok)...)
	out, err := c.CombinedOutput()
	return string(out), err
}

// Branches unter tags/ sind in jeder Schreibweise gesperrt.
func TestQaTagsBranchInJederSchreibweiseGesperrt(t *testing.T) {
	_, ts := qaServer(t)
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, "a.txt", "a\n", "a")
	for _, ziel := range []string{"refs/heads/tags/x", "refs/heads/Tags/x", "refs/heads/TAGS/v1"} {
		if out, err := qaPush(t, work, testToken, ts.URL+"/git/app.git", "HEAD:"+ziel); err == nil || !strings.Contains(out, "reserviert") {
			t.Errorf("%s angenommen: %v %s", ziel, err, out)
		}
	}
}

// Repo löschen nimmt Webhooks und Spiegel mit; ein neues Repo gleichen Namens erbt nichts.
func TestQaRepoLoeschenNimmtWebhooksUndSpiegelMit(t *testing.T) {
	spiegelDateiErlaubt = true
	t.Cleanup(func() { spiegelDateiErlaubt = false })
	s, ts, admin := adminServer(t)
	ziel := httptest.NewServer(nil)
	t.Cleanup(ziel.Close)
	pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", "x: { image: alpine:3.22, script: echo x }\n")
	pushKonfig(t, ts.URL, "anderes", "main", ".gitlab-ci.yml", "x: { image: alpine:3.22, script: echo x }\n")
	spiegel := filepath.Join(t.TempDir(), "spiegel.git")
	exec.Command("git", "init", "-q", "--bare", spiegel).Run()
	for _, repo := range []string{"app", "anderes"} {
		if c, b := anfrage(t, "POST", ts.URL+"/api/repos/"+repo+"/anbindung/webhooks", admin, `{"url":"`+ziel.URL+`/h"}`); c != 200 {
			t.Fatalf("Webhook %s: %d %s", repo, c, b)
		}
		if c, b := anfrage(t, "POST", ts.URL+"/api/repos/"+repo+"/anbindung/spiegel", admin, `{"url":"file://`+spiegel+`"}`); c != 200 {
			t.Fatalf("Spiegel %s: %d %s", repo, c, b)
		}
	}
	if c, b := anfrage(t, "DELETE", ts.URL+"/api/repos/app", admin, ""); c != 200 {
		t.Fatalf("Löschen: %d %s", c, b)
	}
	s.mu.Lock()
	wh, sp := 0, 0
	for _, h := range s.webhooks {
		if h.Repo == "app" {
			t.Errorf("Webhook von app überlebt: %s", h.ID)
		}
		wh++
	}
	for _, x := range s.spiegel {
		if x.Repo == "app" {
			t.Errorf("Spiegel von app überlebt: %s", x.ID)
		}
		sp++
	}
	s.mu.Unlock()
	if wh != 1 || sp != 1 {
		t.Fatalf("anderes Repo verliert seine Anbindungen: %d Webhooks, %d Spiegel", wh, sp)
	}
	pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", "x: { image: alpine:3.22, script: echo x }\n")
	for _, art := range []string{"webhooks", "spiegel"} {
		if c, b := anfrage(t, "GET", ts.URL+"/api/repos/app/anbindung/"+art, admin, ""); c != 200 || strings.Contains(b, `"repo":"app"`) {
			t.Fatalf("neues Repo app erbt %s: %d %s", art, c, b)
		}
	}
}

// Variablen: gesperrte Namen auch klein geschrieben und im Zeitplan auf Branches;
// ein Zeitplan ohne Variablen auf main bleibt für Schreiber erlaubt.
func TestQaLaufVariablenRandfaelle(t *testing.T) {
	_, ts, admin := adminServer(t)
	pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", "x: { image: alpine:3.22, script: echo x }\n")
	pushKonfig(t, ts.URL, "app", "agent/z", ".gitlab-ci.yml", "x: { image: alpine:3.22, script: echo x }\n")
	for _, name := range []string{"bash_env", "Node_Options", "git_config_count", "https_proxy", "ld_preload"} {
		if c, _ := anfrage(t, "POST", ts.URL+"/api/repos/app/laeufe", admin, `{"ref":"main","variablen":{"`+name+`":"x"}}`); c != 403 {
			t.Errorf("admin: gesperrte Variable %s auf main angenommen: %d", name, c)
		}
		if c, _ := anfrage(t, "POST", ts.URL+"/api/repos/app/zeitplaene", testToken, `{"ref":"agent/z","cron":"0 3 * * *","variablen":{"`+name+`":"x"}}`); c != 403 {
			t.Errorf("Zeitplan auf Branch mit %s angenommen: %d", name, c)
		}
	}
	if c, b := anfrage(t, "POST", ts.URL+"/api/repos/app/zeitplaene", testToken, `{"ref":"main","cron":"0 3 * * *"}`); c != 200 {
		t.Fatalf("Zeitplan ohne Variablen auf main für Schreiber: %d %s", c, b)
	}
	if c, b := anfrage(t, "POST", ts.URL+"/api/repos/app/zeitplaene", testToken, `{"ref":"agent/z","cron":"0 3 * * *","variablen":{"MODUS":"voll"}}`); c != 200 {
		t.Fatalf("harmlose Variable im Zeitplan auf Branch: %d %s", c, b)
	}
}

func qaServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	s, err := newTestServer(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	return s, ts
}
