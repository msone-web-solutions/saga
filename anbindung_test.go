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
	t.Setenv("SAGA_GEHEIM_SCHLUESSEL", filepath.Join(t.TempDir(), "geheim.key"))
	s, _ := newTestServer(t, data)
	admin := neuesToken()
	l, _ := readTokens(data + "/tokens.json")
	writeTokens(data+"/tokens.json", append(l, tokenEintrag{Name: "admin", Rollen: []string{"schreiben", "admin"}, Hash: tokenHash(admin), Maschine: true}))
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
		empfangen = append(empfangen, r.Header.Get("X-Saga-Ereignis"))
		sig, body, zeit = r.Header.Get("X-Saga-Signatur"), string(b), r.Header.Get("X-Saga-Zeit")
		mu.Unlock()
	}))
	t.Cleanup(ziel.Close)
	pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", "a: { image: alpine:3.22, script: x }\n")
	if c, _ := anfrage(t, "POST", ts.URL+"/api/repos/app/anbindung/webhooks", testToken, `{"url":"`+ziel.URL+`"}`); c != 403 {
		t.Fatalf("Webhook ohne admin: %d", c)
	}
	if c, _ := anfrage(t, "POST", ts.URL+"/api/repos/app/anbindung/webhooks", admin, `{"url":"https://nutzer:pw@example.invalid/x"}`); c != 422 {
		t.Fatalf("Zugangsdaten in der URL erlaubt: %d", c)
	}
	c, b := anfrage(t, "POST", ts.URL+"/api/repos/app/anbindung/webhooks", admin, `{"url":"`+ziel.URL+`","ereignisse":["push"]}`)
	if c != 200 {
		t.Fatalf("Webhook anlegen: %d %s", c, b)
	}
	var antwort struct {
		Schluessel string `json:"schluessel"`
	}
	json.Unmarshal([]byte(b), &antwort)
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, "x.txt", "x\n", "Branch")
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "HEAD:refs/heads/agent/w")
	warteBis(t, "Webhook zugestellt", func() bool { mu.Lock(); defer mu.Unlock(); return len(empfangen) > 0 })
	mu.Lock()
	mac := hmac.New(sha256.New, []byte(antwort.Schluessel))
	mac.Write([]byte(zeit + "." + body))
	if sig != "sha256="+hex.EncodeToString(mac.Sum(nil)) || !strings.Contains(body, `"ereignis":"push"`) {
		t.Fatalf("Signatur oder Inhalt falsch: %s %s", sig, body)
	}
	for _, e := range empfangen {
		if e != "push" {
			t.Fatalf("Ereignis %q trotz Filter zugestellt", e)
		}
	}
	mu.Unlock()
	if raw, _ := exec.Command("cat", filepath.Join(s.dataDir, "state.json")).Output(); strings.Contains(string(raw), antwort.Schluessel) {
		t.Fatal("Webhook-Schlüssel im Klartext gespeichert")
	}
}

func TestSpiegelUndImport(t *testing.T) {
	spiegelDateiErlaubt = true
	t.Cleanup(func() { spiegelDateiErlaubt = false })
	s, ts, admin := adminServer(t)
	pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", "a: { image: alpine:3.22, script: x }\n")
	ziel := t.TempDir() + "/spiegel.git"
	exec.Command("git", "init", "-q", "--bare", ziel).Run()
	if c, b := anfrage(t, "POST", ts.URL+"/api/repos/app/anbindung/spiegel", admin, `{"url":"file://`+ziel+`"}`); c != 200 {
		t.Fatalf("Spiegel: %d %s", c, b)
	}
	haupt := refs(s.repoDir("app"))["refs/heads/main"]
	warteBis(t, "Spiegel geschoben", func() bool { return refs(ziel)["refs/heads/main"] == haupt })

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
	auftrag := `{"name":"importiert","url":"file://` + ziel + `","token":"tok-123456","gitlab_api":"` + gitlab.URL + `","gitlab_projekt":"gruppe/app"}`
	if c, _ := anfrage(t, "POST", ts.URL+"/api/import", testToken, auftrag); c != 403 {
		t.Fatalf("Import ohne admin: %d", c)
	}
	c, b := anfrage(t, "POST", ts.URL+"/api/import", admin, auftrag)
	if c != 200 || !strings.Contains(b, `"variablen":2`) {
		t.Fatalf("Import: %d %s", c, b)
	}
	if refs(s.repoDir("importiert"))["refs/heads/main"] != haupt {
		t.Fatal("main nicht importiert")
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
		t.Fatalf("Variablen falsch übernommen: %+v", eintraege)
	}
	// Import startet keine Läufe, auch nicht nach einem Neustart.
	time.Sleep(100 * time.Millisecond)
	p, _ := letzterLauf(s, "importiert", "main")
	if p == nil || p.Status != "skipped" || p.Quelle != "import" {
		t.Fatalf("Importierter Stand: %+v", p)
	}
	if c, _ := anfrage(t, "POST", ts.URL+"/api/import", admin, auftrag); c != 409 {
		t.Fatalf("doppelter Import: %d", c)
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
	warteBis(t, "erster Lauf", func() bool { p, _ := letzterLauf(s, "app", "agent/x"); return p.Status == "success" })
	_, alt := letzterLauf(s, "app", "agent/x")
	commitFile(t, work, ".gitlab-ci.yml", k+"# zwei\n", "zwei")
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "HEAD:refs/heads/agent/x")
	warteBis(t, "zweiter Lauf", func() bool {
		p, _ := letzterLauf(s, "app", "agent/x")
		return p.Status == "success" && p.ID != alt["a"].PipelineID
	})
	_, neu := letzterLauf(s, "app", "agent/x")
	if alt["a"].ArtefakteBis == nil || alt["a"].ArtefakteBis.Sub(time.Now()) > 61*time.Minute {
		t.Fatalf("expire_in nicht übernommen: %v", alt["a"].ArtefakteBis)
	}
	s.mu.Lock()
	n := s.artefakteVerfallen(time.Now().Add(2 * time.Hour))
	weg, bleibt := s.jobs[alt["a"].ID].ArtefakteWeg, s.jobs[neu["a"].ID].ArtefaktBytes > 0
	s.mu.Unlock()
	if n != 1 || !weg || !bleibt {
		t.Fatalf("Verfall falsch: %d gelöscht, alt weg %v, neuester bleibt %v", n, weg, bleibt)
	}
}

func TestTokenAPI(t *testing.T) {
	_, ts, admin := adminServer(t)
	if c, _ := anfrage(t, "POST", ts.URL+"/api/tokens", testToken, `{"name":"r1","rollen":["runner"]}`); c != 403 {
		t.Fatalf("Token ohne admin: %d", c)
	}
	c, b := anfrage(t, "POST", ts.URL+"/api/tokens", admin, `{"name":"r1","rollen":["runner"]}`)
	if c != 200 {
		t.Fatalf("anlegen: %d %s", c, b)
	}
	var neu struct{ Token string }
	json.Unmarshal([]byte(b), &neu)
	if c, _ := anfrage(t, "POST", ts.URL+"/runner/lebt?name=x", neu.Token, ""); c == 401 || c == 403 {
		t.Fatalf("neues Runner-Token gilt nicht: %d", c)
	}
	if c, _ := anfrage(t, "GET", ts.URL+"/api/tokens", admin, ""); c != 200 {
		t.Fatalf("Liste: %d", c)
	}
	if c, _ := anfrage(t, "DELETE", ts.URL+"/api/tokens?name=r1", admin, ""); c != 204 {
		t.Fatalf("entziehen: %d", c)
	}
	if c, _ := anfrage(t, "GET", ts.URL+"/api/repos", neu.Token, ""); c != 401 {
		t.Fatalf("entzogenes Token gilt noch: %d", c)
	}
}
