package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestIncludeLokal(t *testing.T) {
	dateien := map[string]string{
		"ci/basis.yml":  "include: ci/tief.yml\nvariables: { A: basis, B: basis }\ntest: { image: alpine:3.22, script: echo basis, stage: test }\n",
		"ci/tief.yml":   "stages: [build, test]\nbuild: { image: alpine:3.22, script: echo b, stage: build }\n",
		"ci/kaputt.yml": "x: [",
	}
	holen := func(p string) ([]byte, error) {
		if v, ok := dateien[p]; ok {
			return []byte(v), nil
		}
		return nil, errors.New("fehlt")
	}
	k, err := leseKonfigMit([]byte("include:\n  - local: /ci/basis.yml\n  - remote: https://example.invalid/x.yml\nvariables: { B: haupt }\ntest: { script: echo haupt }\n"), "gitlab", holen)
	if err != nil {
		t.Fatal(err)
	}
	if k.Jobs["build"] == nil || k.Jobs["test"].Script[0] != "echo haupt" || k.Jobs["test"].Image != "alpine:3.22" {
		t.Fatalf("include nicht gemischt: %+v", k.Jobs["test"])
	}
	if k.Variables["A"] != "basis" || k.Variables["B"] != "haupt" || !slices.Equal(k.Dateien, []string{"ci/basis.yml", "ci/tief.yml"}) {
		t.Fatalf("Variablen/Dateien falsch: %v %v", k.Variables, k.Dateien)
	}
	if !strings.Contains(strings.Join(k.Hinweise, "|"), "remote") {
		t.Fatalf("remote ohne Hinweis: %v", k.Hinweise)
	}
	for _, f := range []string{"include: ci/fehlt.yml\na: { script: x }\n", "include: ../geheim.yml\na: { script: x }\n", "include: ci/kaputt.yml\na: { script: x }\n", "include: 'ci/*.yml'\na: { script: x }\n"} {
		if _, err := leseKonfigMit([]byte(f), "gitlab", holen); err == nil {
			t.Errorf("Fehler nicht erkannt: %s", f)
		}
	}
}

func TestServicesLesen(t *testing.T) {
	k, err := leseKonfig([]byte(`
services: [redis:7-alpine]
a:
  image: alpine:3.22
  script: x
b:
  image: alpine:3.22
  script: x
  services:
    - name: bitnami/mysql:8.4
      alias: db
      variables: { MYSQL_ROOT_PASSWORD: geheim }
    - docker:27-dind
`), "gitlab")
	if err != nil {
		t.Fatal(err)
	}
	if a := k.Jobs["a"].Dienste; len(a) != 1 || !slices.Equal(a[0].Alias, []string{"redis"}) {
		t.Fatalf("Standard-services: %+v", a)
	}
	b := k.Jobs["b"].Dienste
	if len(b) != 2 || !slices.Equal(b[0].Alias, []string{"db", "bitnami__mysql", "bitnami-mysql"}) || b[0].Variablen["MYSQL_ROOT_PASSWORD"] != "geheim" || b[1].Alias[0] != "docker" {
		t.Fatalf("services: %+v", b)
	}
}

func TestCron(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	at := func(s string) time.Time { x, _ := time.ParseInLocation("2006-01-02 15:04", s, berlin); return x }
	c, err := parseCron("30 3 * * 1-5")
	if err != nil {
		t.Fatal(err)
	}
	if !c.passt(at("2026-11-26 03:30")) || c.passt(at("2026-11-28 03:30")) || c.passt(at("2026-11-26 03:31")) {
		t.Fatal("Werktags 3:30 falsch")
	}
	if n := c.naechster(at("2026-11-27 04:00")); !n.Equal(at("2026-11-30 03:30")) {
		t.Fatalf("nächster: %v", n)
	}
	c, _ = parseCron("*/15 * 1 * 0")
	if !c.passt(at("2026-11-01 10:45")) || !c.passt(at("2026-11-29 10:15")) || c.passt(at("2026-11-30 10:15")) {
		t.Fatal("Tag ODER Wochentag falsch")
	}
	for _, f := range []string{"* * *", "61 * * * *", "* * * * 8", "5-1 * * * *", "*/0 * * * *"} {
		if _, err := parseCron(f); err == nil {
			t.Errorf("%q: Fehler erwartet", f)
		}
	}
}

func TestZeitplanUndLaufPerHand(t *testing.T) {
	s, ts, admin := adminServer(t)
	r := neuerRegieRunner(t, ts.URL, "r1", "", nil)
	pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", `
default: { image: alpine:3.22 }
test: { script: echo t }
nachts:
  script: echo nacht
  rules: [{ if: '$CI_PIPELINE_SOURCE == "schedule"' }]
`)
	warteBis(t, "Push-Lauf", func() bool { p, _ := letzterLauf(s, "app", "main"); return p.Status == "success" })
	if slices.Contains(r.namen(), "nachts") {
		t.Fatal("Zeitplan-Job lief beim Push")
	}
	// Variablen für Läufe auf main (vertraut, mit Secrets) setzt nur admin; vordefinierte
	// und von Werkzeugen ausgewertete Namen niemand.
	for _, body := range []string{`{"ref":"main","cron":"0 3 * * *","variablen":{"MODUS":"voll"}}`} {
		if c, _ := anfrage(t, "POST", ts.URL+"/api/repos/app/zeitplaene", testToken, body); c != 403 {
			t.Fatalf("Zeitplan mit Variablen auf main ohne admin: %d", c)
		}
		if c, _ := anfrage(t, "POST", ts.URL+"/api/repos/app/laeufe", testToken, body); c != 403 {
			t.Fatalf("Lauf per Hand mit Variablen auf main ohne admin: %d", c)
		}
	}
	for _, name := range []string{"CI_PIPELINE_SOURCE", "NODE_OPTIONS", "GIT_SSH_COMMAND", "ANSIBLE_SSH_ARGS", "BASH_ENV", "LD_PRELOAD", "PATH"} {
		if c, _ := anfrage(t, "POST", ts.URL+"/api/repos/app/laeufe", admin, `{"ref":"main","variablen":{"`+name+`":"x"}}`); c != 403 {
			t.Fatalf("gesperrte Variable %s angenommen: %d", name, c)
		}
	}
	c, b := anfrage(t, "POST", ts.URL+"/api/repos/app/zeitplaene", admin, `{"ref":"main","cron":"0 3 * * *","variablen":{"MODUS":"voll"}}`)
	var z Zeitplan
	json.Unmarshal([]byte(b), &z)
	if c != 200 || z.ID == "" {
		t.Fatalf("Zeitplan anlegen: %d %s", c, b)
	}
	resp, _ := http.Post(ts.URL+"/api/repos/app/zeitplaene", "application/json", strings.NewReader(`{"ref":"main","cron":"99 * * * *"}`))
	resp.Body.Close()
	if resp.StatusCode != 422 {
		t.Fatalf("falscher cron angenommen: %d", resp.StatusCode)
	}
	drei, _ := time.ParseInLocation("2006-01-02 15:04", "2026-11-27 03:00", time.Local)
	s.zeitplaeneAusfuehren(drei)
	s.zeitplaeneAusfuehren(drei) // dieselbe Minute zählt nur einmal
	warteBis(t, "Zeitplan-Lauf", func() bool {
		p, _ := letzterLauf(s, "app", "main")
		return p.Quelle == "schedule" && p.Status == "success"
	})
	if n := r.namen(); strings.Count(strings.Join(n, ","), "nachts") != 1 || r.msg("nachts").Job.Env["MODUS"] != "voll" {
		t.Fatalf("Zeitplan-Lauf falsch: %v", n)
	}
	if c, b := anfrage(t, "POST", ts.URL+"/api/repos/app/laeufe", admin, `{"ref":"main","variablen":{"X":"1"}}`); c != 200 {
		t.Fatalf("Lauf per Hand: %d %s", c, b)
	}
	warteBis(t, "Lauf per Hand", func() bool { p, _ := letzterLauf(s, "app", "main"); return p.Quelle == "web" && p.Status == "success" })
	resp, _ = http.Post(ts.URL+"/api/repos/app/laeufe", "application/json", strings.NewReader(`{"ref":"gibtsnicht"}`))
	resp.Body.Close()
	if resp.StatusCode != 422 {
		t.Fatalf("Lauf auf fehlendem Branch: %d", resp.StatusCode)
	}
}

func TestDockerRunnerNurFuerMain(t *testing.T) {
	s, _ := newTestServer(t, t.TempDir())
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	bau := neuerRegieRunner(t, ts.URL, "bau", "&tags=docker&ohne_tags=0&docker=socket", nil)
	konf := "default: { image: alpine:3.22 }\nimage-bauen: { script: docker build ., tags: [docker] }\n"
	pushKonfig(t, ts.URL, "app", "agent/x", ".gitlab-ci.yml", konf)
	time.Sleep(300 * time.Millisecond)
	if bau.msg("image-bauen") != nil {
		t.Fatal("Branch-Job bekam Docker-Zugang")
	}
	pushKonfig(t, ts.URL, "app2", "main", ".gitlab-ci.yml", konf)
	warteBis(t, "main-Job auf Docker-Runner", func() bool { return bau.msg("image-bauen") != nil })
	if !bau.msg("image-bauen").Job.Vertraut {
		t.Fatal("main-Job nicht als vertraut markiert")
	}
}
