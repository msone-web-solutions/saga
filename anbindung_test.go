package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func adminServer(t *testing.T) (*Server, *httptest.Server, string) {
	t.Helper()
	data := t.TempDir()
	t.Setenv("SAGA_SECRET_KEY", filepath.Join(t.TempDir(), "secret.key"))
	s, _ := newTestServer(t, data)
	admin := neuesToken()
	l, _ := readTokens(data + "/tokens.json")
	writeTokens(data+"/tokens.json", append(l, tokenEintrag{Name: "admin", Rollen: []string{"write", "admin"}, Hash: tokenHash(admin), Maschine: true}))
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	return s, ts, admin
}

func TestWebhookSigniertUndNurAdmin(t *testing.T) {
	s, ts, admin := adminServer(t)
	var mu sync.Mutex
	var empfangen []string
	var sig, body, zeit string
	ziel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		empfangen = append(empfangen, r.Header.Get("X-Saga-Event"))
		sig, body, zeit = r.Header.Get("X-Saga-Signature"), string(b), r.Header.Get("X-Saga-Time")
		mu.Unlock()
	}))
	t.Cleanup(ziel.Close)
	pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", "a: { image: alpine:3.22, script: x }\n")
	if c, _ := anfrage(t, "POST", ts.URL+"/api/repos/app/integrations/webhooks", testToken, `{"url":"`+ziel.URL+`"}`); c != 403 {
		t.Fatalf("webhook without admin: %d", c)
	}
	if c, _ := anfrage(t, "POST", ts.URL+"/api/repos/app/integrations/webhooks", admin, `{"url":"https://nutzer:pw@example.invalid/x"}`); c != 422 {
		t.Fatalf("credentials in the URL allowed: %d", c)
	}
	c, b := anfrage(t, "POST", ts.URL+"/api/repos/app/integrations/webhooks", admin, `{"url":"`+ziel.URL+`","events":["push"]}`)
	if c != 200 {
		t.Fatalf("create webhook: %d %s", c, b)
	}
	var antwort struct {
		Schluessel string `json:"key"`
	}
	json.Unmarshal([]byte(b), &antwort)
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, "x.txt", "x\n", "Branch")
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "HEAD:refs/heads/agent/w")
	warteBis(t, "webhook delivered", func() bool { mu.Lock(); defer mu.Unlock(); return len(empfangen) > 0 })
	mu.Lock()
	mac := hmac.New(sha256.New, []byte(antwort.Schluessel))
	mac.Write([]byte(zeit + "." + body))
	if sig != "sha256="+hex.EncodeToString(mac.Sum(nil)) || !strings.Contains(body, `"event":"push"`) {
		t.Fatalf("signature or body wrong: %s %s", sig, body)
	}
	for _, e := range empfangen {
		if e != "push" {
			t.Fatalf("event %q delivered despite filter", e)
		}
	}
	mu.Unlock()
	if raw, _ := exec.Command("cat", filepath.Join(s.dataDir, "state.json")).Output(); strings.Contains(string(raw), antwort.Schluessel) {
		t.Fatal("webhook key stored in plain text")
	}
}

func TestSpiegelUndImport(t *testing.T) {
	spiegelDateiErlaubt = true
	t.Cleanup(func() { spiegelDateiErlaubt = false })
	s, ts, admin := adminServer(t)
	pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", "a: { image: alpine:3.22, script: x }\n")
	ziel := t.TempDir() + "/spiegel.git"
	exec.Command("git", "init", "-q", "--bare", ziel).Run()
	if c, b := anfrage(t, "POST", ts.URL+"/api/repos/app/integrations/mirrors", admin, `{"url":"file://`+ziel+`"}`); c != 200 {
		t.Fatalf("mirror: %d %s", c, b)
	}
	haupt := refs(s.repoDir("app"))["refs/heads/main"]
	warteBis(t, "mirror pushed", func() bool { return refs(ziel)["refs/heads/main"] == haupt })

	// Fake-GitLab für die CI-Variablen
	gitlab := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "tok-123456" || r.URL.Path != "/api/v4/projects/gruppe/app/variables" {
			http.Error(w, "nein "+r.URL.Path, 401)
			return
		}
		w.Write([]byte(`[{"key":"DB_PASS","value":"pw-aus-gitlab","protected":true,"environment_scope":"produktion","variable_type":"env_var"},
			{"key":"KUBECONFIG","value":"inhalt","protected":false,"environment_scope":"*","variable_type":"file"}]`))
	}))
	t.Cleanup(gitlab.Close)
	auftrag := `{"name":"importiert","url":"file://` + ziel + `","token":"tok-123456","gitlab_api":"` + gitlab.URL + `","gitlab_project":"gruppe/app"}`
	if c, _ := anfrage(t, "POST", ts.URL+"/api/import", testToken, auftrag); c != 403 {
		t.Fatalf("import without admin: %d", c)
	}
	c, b := anfrage(t, "POST", ts.URL+"/api/import", admin, auftrag)
	if c != 200 || !strings.Contains(b, `"variables":2`) {
		t.Fatalf("import: %d %s", c, b)
	}
	if refs(s.repoDir("importiert"))["refs/heads/main"] != haupt {
		t.Fatal("main not imported")
	}
	s.mu.Lock()
	g, _ := s.geheimnisseFuer(&Job{PipelineID: "x", Repo: "importiert", Ref: "main", Umgebung: "produktion"})
	s.mu.Unlock()
	_ = g
	var eintraege []geheimEintrag
	for _, e := range s.geheimnisse.lies() {
		if e.Repo == "importiert" {
			eintraege = append(eintraege, e)
		}
	}
	if len(eintraege) != 2 || eintraege[0].Umgebung != "produktion" || !eintraege[0].Geschuetzt {
		t.Fatalf("variables imported wrongly: %+v", eintraege)
	}
	// Import startet keine Läufe, auch nicht nach einem Neustart.
	time.Sleep(100 * time.Millisecond)
	p, _ := letzterLauf(s, "importiert", "main")
	if p == nil || p.Status != "skipped" || p.Quelle != "import" {
		t.Fatalf("imported state: %+v", p)
	}
	if c, _ := anfrage(t, "POST", ts.URL+"/api/import", admin, auftrag); c != 409 {
		t.Fatalf("duplicate import: %d", c)
	}
}

func TestArtefakteVerfallen(t *testing.T) {
	s, _ := newTestServer(t, t.TempDir())
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	neuerRegieRunner(t, ts.URL, "r1", "", nil)
	k := "a: { image: alpine:3.22, script: x, artifacts: { paths: [o/], expire_in: 1 hour } }\n"
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, ".gitlab-ci.yml", k, "eins")
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "HEAD:refs/heads/agent/x")
	warteBis(t, "first pipeline", func() bool { p, _ := letzterLauf(s, "app", "agent/x"); return p.Status == "success" })
	_, alt := letzterLauf(s, "app", "agent/x")
	commitFile(t, work, ".gitlab-ci.yml", k+"# zwei\n", "zwei")
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "HEAD:refs/heads/agent/x")
	warteBis(t, "second pipeline", func() bool {
		p, _ := letzterLauf(s, "app", "agent/x")
		return p.Status == "success" && p.ID != alt["a"].PipelineID
	})
	_, neu := letzterLauf(s, "app", "agent/x")
	if alt["a"].ArtefakteBis == nil || alt["a"].ArtefakteBis.Sub(time.Now()) > 61*time.Minute {
		t.Fatalf("expire_in not applied: %v", alt["a"].ArtefakteBis)
	}
	s.mu.Lock()
	n := s.artefakteVerfallen(time.Now().Add(2 * time.Hour))
	weg, bleibt := s.jobs[alt["a"].ID].ArtefakteWeg, s.jobs[neu["a"].ID].ArtefaktBytes > 0
	s.mu.Unlock()
	if n != 1 || !weg || !bleibt {
		t.Fatalf("expiry wrong: %d deleted, old gone %v, newest kept %v", n, weg, bleibt)
	}
}

func TestTokenAPI(t *testing.T) {
	_, ts, admin := adminServer(t)
	if c, _ := anfrage(t, "POST", ts.URL+"/api/tokens", testToken, `{"name":"r1","roles":["runner"]}`); c != 403 {
		t.Fatalf("token without admin: %d", c)
	}
	c, b := anfrage(t, "POST", ts.URL+"/api/tokens", admin, `{"name":"r1","roles":["runner"]}`)
	if c != 200 {
		t.Fatalf("create: %d %s", c, b)
	}
	var neu struct{ Token string }
	json.Unmarshal([]byte(b), &neu)
	if c, _ := anfrage(t, "POST", ts.URL+"/runner/alive?name=x", neu.Token, ""); c == 401 || c == 403 {
		t.Fatalf("new runner token not valid: %d", c)
	}
	if c, _ := anfrage(t, "GET", ts.URL+"/api/tokens", admin, ""); c != 200 {
		t.Fatalf("list: %d", c)
	}
	if c, _ := anfrage(t, "DELETE", ts.URL+"/api/tokens?name=r1", admin, ""); c != 204 {
		t.Fatalf("revoke: %d", c)
	}
	if c, _ := anfrage(t, "GET", ts.URL+"/api/repos", neu.Token, ""); c != 401 {
		t.Fatalf("revoked token still valid: %d", c)
	}
}
