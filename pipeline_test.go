package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const gitlabBeispiel = `
stages: [build, test, deploy]
variables:
  APP_ENV: testing
default:
  image: alpine:3.22
.php:
  image: saga-php-node:8.5
  variables:
    PHP: "8.5"
  before_script:
    - echo vorher
build:
  extends: .php
  stage: build
  script: [echo build]
  artifacts:
    paths: [dist/]
test:unit:
  stage: test
  needs: [build]
  script: echo unit
lint:
  stage: build
  needs: []
  script: echo lint
deploy-staging:
  stage: deploy
  environment: staging
  tags: [ansible]
  script: echo staging
  rules:
    - if: '$CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH'
deploy-prod:
  stage: deploy
  environment: { name: produktion }
  script: echo prod
  rules:
    - if: $CI_COMMIT_BRANCH == "main"
      when: manual
nur-tags:
  stage: deploy
  script: echo tag
  only: [tags]
`

func TestGitlabKonfigLesen(t *testing.T) {
	k, err := leseKonfig([]byte(gitlabBeispiel), "gitlab")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(k.Stages, []string{".pre", "build", "test", "deploy", ".post"}) {
		t.Fatalf("stages: %v", k.Stages)
	}
	b := k.Jobs["build"]
	if b.Image != "saga-php-node:8.5" || b.Variables["PHP"] != "8.5" || b.Script[0] != "echo vorher" || !slices.Equal(b.Artefakte, []string{"dist/"}) || !b.Netz {
		t.Fatalf("extends/default/artifacts falsch: %+v", b)
	}
	if k.Jobs["test:unit"].Image != "alpine:3.22" || !k.Jobs["lint"].NeedsGesetzt || len(k.Jobs["lint"].Needs) != 0 {
		t.Fatalf("default image oder needs: [] falsch")
	}

	namen := func(js []geplanterJob) []string {
		var out []string
		for _, j := range js {
			out = append(out, j.Name+"/"+j.When)
		}
		slices.Sort(out)
		return out
	}
	branch, _ := k.auswahl(laufKontext{Repo: "app", Ref: "agent/x", SHA: strings.Repeat("a", 40), Quelle: "push"}, nil)
	if got := namen(branch); !slices.Equal(got, []string{"build/on_success", "lint/on_success", "test:unit/on_success"}) {
		t.Fatalf("Branch-Lauf: %v", got)
	}
	main, _ := k.auswahl(laufKontext{Repo: "app", Ref: "main", SHA: strings.Repeat("a", 40), Quelle: "push"}, nil)
	if got := namen(main); !slices.Equal(got, []string{"build/on_success", "deploy-prod/manual", "deploy-staging/on_success", "lint/on_success", "test:unit/on_success"}) {
		t.Fatalf("main-Lauf: %v", got)
	}
	for _, g := range main {
		if g.Name == "deploy-prod" && g.AllowFailure {
			t.Fatal("manueller Job aus rules darf den Lauf aufhalten (allow_failure false)")
		}
		if g.Env["CI_COMMIT_BRANCH"] != "main" || g.Env["APP_ENV"] != "testing" {
			t.Fatalf("Variablen fehlen: %v", g.Env)
		}
	}
	kandidat, _ := k.auswahl(laufKontext{Repo: "app", Ref: "land/agent/x", SHA: strings.Repeat("a", 40), Quelle: "merge_train"}, nil)
	if len(kandidat) != 3 {
		t.Fatalf("Kandidat im Merge-Train darf keine Deploy-Jobs haben: %v", namen(kandidat))
	}
	tag, _ := k.auswahl(laufKontext{Repo: "app", Ref: "tags/v1.0", SHA: strings.Repeat("a", 40), Quelle: "push"}, nil)
	if !slices.Contains(namen(tag), "nur-tags/on_success") {
		t.Fatalf("only: [tags] greift nicht: %v", namen(tag))
	}
}

func TestKonfigFehlerWerdenGemeldet(t *testing.T) {
	for _, f := range []string{
		"a:\n  script: x\n  needs: [gibtsnicht]\n",
		"a:\n  script: x\n  needs: [b]\nb:\n  script: y\n  needs: [a]\n",
		"a:\n  script: x\n  stage: fehlt\n",
		"a:\n  script: x\n  artifacts:\n    paths: [../geheim]\n",
		"a:\n  extends: .nix\n  script: x\n",
		"a:\n  image: x\n",
	} {
		if _, err := leseKonfig([]byte(f), "gitlab"); err == nil {
			t.Errorf("Fehler nicht erkannt:\n%s", f)
		}
	}
}

func TestAusdruecke(t *testing.T) {
	v := map[string]string{"CI_COMMIT_BRANCH": "main", "CI_COMMIT_TAG": "", "X": "release/1.2"}
	for expr, want := range map[string]bool{
		`$CI_COMMIT_BRANCH == "main"`:                     true,
		`$CI_COMMIT_BRANCH != 'main'`:                     false,
		`$CI_COMMIT_BRANCH`:                               true,
		`$CI_COMMIT_TAG`:                                  false,
		`$GIBTS_NICHT == null`:                            true,
		`$X =~ /^release\//`:                              true,
		`$X !~ /^RELEASE/i`:                               false,
		`$CI_COMMIT_BRANCH == "main" && $X =~ /1\.2$/`:    true,
		`($CI_COMMIT_TAG || $CI_COMMIT_BRANCH == "dev")`:  false,
		`$CI_COMMIT_TAG || ${CI_COMMIT_BRANCH} == "main"`: true,
	} {
		got, err := werteAus(expr, v)
		if err != nil || got != want {
			t.Errorf("%s: %v (%v), erwartet %v", expr, got, err, want)
		}
	}
	for _, kaputt := range []string{`$X == `, `($X == "a"`, `$X =~ "kein regex"`, `"offen`} {
		if _, err := werteAus(kaputt, v); err == nil {
			t.Errorf("%s: Fehler erwartet", kaputt)
		}
	}
}

// ---------- Ablauf mit einem gesteuerten Runner ----------

type regieRunner struct {
	mu    sync.Mutex
	msgs  []runnerMsg
	exit  map[string]int // Jobname → Exit-Code (Standard 0)
	base  string
	stopf func()
}

func neuerRegieRunner(t *testing.T, base, name, extra string, exit map[string]int) *regieRunner {
	t.Helper()
	r := &regieRunner{exit: exit, base: base}
	resp, err := http.Get(base + "/runner/connect?name=" + name + "&slots=8" + extra)
	if err != nil {
		t.Fatal(err)
	}
	r.stopf = func() { resp.Body.Close() }
	t.Cleanup(r.stopf)
	go func() {
		dec := json.NewDecoder(resp.Body)
		for {
			var m runnerMsg
			if dec.Decode(&m) != nil {
				return
			}
			if m.Type != "job" {
				continue
			}
			r.mu.Lock()
			r.msgs = append(r.msgs, m)
			code := r.exit[m.Job.Name]
			r.mu.Unlock()
			a := strconv.Itoa(m.Job.Attempt)
			post := func(path, ct, body string) {
				if x, err := http.Post(base+"/runner/jobs/"+m.Job.ID+path, ct, strings.NewReader(body)); err == nil {
					x.Body.Close()
				}
			}
			post("/started", "application/json", `{"attempt":`+a+`}`)
			if len(m.Job.Artefakte) > 0 {
				post("/artefakt?attempt="+a, "application/gzip", "TAR-"+m.Job.Name)
			}
			post("/done", "application/json", `{"runner":"`+name+`","attempt":`+a+`,"exit":`+strconv.Itoa(code)+`}`)
		}
	}()
	return r
}

func (r *regieRunner) namen() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, m := range r.msgs {
		out = append(out, m.Job.Name)
	}
	return out
}

func (r *regieRunner) msg(name string) *runnerMsg {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.msgs {
		if r.msgs[i].Job.Name == name {
			return &r.msgs[i]
		}
	}
	return nil
}

func warteBis(t *testing.T, was string, f func() bool) {
	t.Helper()
	for ende := time.Now().Add(5 * time.Second); time.Now().Before(ende); time.Sleep(20 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatalf("Zeit um: %s", was)
}

func letzterLauf(s *Server, repo, ref string) (*Pipeline, map[string]*Job) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.order) - 1; i >= 0; i-- {
		p := s.pipelines[s.order[i]]
		if p.Repo == repo && p.Ref == ref {
			cp := *p
			jobs := map[string]*Job{}
			for _, j := range s.aktiveJobs(p) {
				c := *j
				jobs[j.Name] = &c
			}
			return &cp, jobs
		}
	}
	return nil, nil
}

func pushKonfig(t *testing.T, base, repo, ref, datei, inhalt string) string {
	t.Helper()
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	sha := commitFile(t, work, datei, inhalt, "Pipeline")
	git(t, work, "push", "-q", base+"/git/"+repo+".git", "HEAD:refs/heads/"+ref)
	return sha
}

func TestStufenNeedsUndAbbruchBeiRot(t *testing.T) {
	s, _ := newTestServer(t, t.TempDir())
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	r := neuerRegieRunner(t, ts.URL, "r1", "", map[string]int{"test": 1})
	pushKonfig(t, ts.URL, "app", "agent/a", ".gitlab-ci.yml", `
stages: [build, test, deploy]
default: { image: alpine:3.22 }
build: { stage: build, script: echo b }
test: { stage: test, script: echo t }
erlaubt: { stage: test, script: echo e, allow_failure: true }
deploy: { stage: deploy, script: echo d }
aufraeumen: { stage: deploy, script: echo a, when: on_failure }
schnell: { stage: deploy, needs: [], script: echo s }
`)
	warteBis(t, "Lauf fertig", func() bool { p, _ := letzterLauf(s, "app", "agent/a"); return p != nil && p.Status == "failed" })
	_, jobs := letzterLauf(s, "app", "agent/a")
	want := map[string]string{"build": "success", "test": "failed", "erlaubt": "success", "deploy": "skipped", "aufraeumen": "success", "schnell": "success"}
	for n, st := range want {
		if jobs[n].Status != st {
			t.Errorf("%s: %s, erwartet %s", n, jobs[n].Status, st)
		}
	}
	reihe := r.namen()
	if slices.Index(reihe, "test") < slices.Index(reihe, "build") || slices.Contains(reihe, "deploy") {
		t.Fatalf("Reihenfolge falsch: %v", reihe)
	}
	if slices.Index(reihe, "schnell") > slices.Index(reihe, "test") {
		t.Fatalf("needs: [] wartet trotzdem auf frühere Stufen: %v", reihe)
	}
}

func TestManuellerDeployUmgebungUndWiederholen(t *testing.T) {
	s, _ := newTestServer(t, t.TempDir())
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	neuerRegieRunner(t, ts.URL, "r1", "", nil)
	sha := pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", `
default: { image: alpine:3.22 }
test: { stage: test, script: echo t }
prod:
  stage: deploy
  environment: produktion
  script: echo deploy
  rules:
    - if: $CI_COMMIT_BRANCH == "main"
      when: manual
`)
	warteBis(t, "Lauf wartet auf Freigabe", func() bool { p, _ := letzterLauf(s, "app", "main"); return p != nil && p.Status == "manual" })
	_, jobs := letzterLauf(s, "app", "main")
	if jobs["test"].Status != "success" || jobs["prod"].Status != "manual" {
		t.Fatalf("erwartet test grün, prod wartend: %s/%s", jobs["test"].Status, jobs["prod"].Status)
	}
	resp, _ := http.Post(ts.URL+"/api/jobs/"+jobs["prod"].ID+"/starten", "application/json", nil)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("starten: %d", resp.StatusCode)
	}
	warteBis(t, "Deploy fertig", func() bool { p, _ := letzterLauf(s, "app", "main"); return p.Status == "success" })
	var umg []struct {
		Name     string        `json:"name"`
		Aktuell  *Deployment   `json:"aktuell"`
		Historie []*Deployment `json:"historie"`
	}
	getJSON(t, ts.URL+"/api/repos/app/umgebungen", &umg)
	if len(umg) != 1 || umg[0].Name != "produktion" || umg[0].Aktuell == nil || umg[0].Aktuell.SHA != sha || umg[0].Aktuell.Von != "test" {
		t.Fatalf("Umgebung falsch: %+v", umg)
	}
	// Wiederholen (Rollback-Weg): neuer Job im selben Lauf, zweites Deployment.
	resp, _ = http.Post(ts.URL+"/api/jobs/"+jobs["prod"].ID+"/wiederholen", "application/json", nil)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("wiederholen: %d", resp.StatusCode)
	}
	warteBis(t, "zweites Deployment", func() bool {
		getJSON(t, ts.URL+"/api/repos/app/umgebungen", &umg)
		return len(umg) == 1 && len(umg[0].Historie) == 2
	})
	resp, _ = http.Post(ts.URL+"/api/jobs/"+jobs["prod"].ID+"/wiederholen", "application/json", nil)
	resp.Body.Close()
	if resp.StatusCode != 409 {
		t.Fatalf("zweimal wiederholt: %d", resp.StatusCode)
	}
}

func TestSecretsNurFuerMainUndMaskiert(t *testing.T) {
	data := t.TempDir()
	t.Setenv("SAGA_GEHEIM_SCHLUESSEL", filepath.Join(t.TempDir(), "geheim.key"))
	g := neuerGeheimStore(data)
	k, err := g.schluessel(true)
	if err != nil {
		t.Fatal(err)
	}
	var liste []geheimEintrag
	for _, e := range []geheimEintrag{{Repo: "app", Name: "DB_PASS", Geschuetzt: true}, {Repo: "app", Name: "PROD_KEY", Umgebung: "produktion", Geschuetzt: true},
		{Repo: "app", Name: "OFFEN", Geschuetzt: false}} {
		verschluesseln(k, &e, []byte("wert-von-"+e.Name))
		liste = append(liste, e)
	}
	b, _ := json.Marshal(liste)
	os.WriteFile(filepath.Join(data, "geheimnisse.json"), b, 0o600)
	if raw, _ := os.ReadFile(filepath.Join(data, "geheimnisse.json")); strings.Contains(string(raw), "wert-von") {
		t.Fatal("Secret steht im Klartext in der Datei")
	}

	s, _ := newTestServer(t, data)
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	r := neuerRegieRunner(t, ts.URL, "r1", "", nil)
	konf := "default: { image: alpine:3.22 }\ntest: { script: echo t }\nprod: { stage: deploy, environment: produktion, script: echo p }\n"
	pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", konf)
	warteBis(t, "main-Lauf", func() bool { p, _ := letzterLauf(s, "app", "main"); return p.Status == "success" })
	if g := r.msg("test").Geheim; g["DB_PASS"] != "wert-von-DB_PASS" || g["PROD_KEY"] != "" || g["OFFEN"] == "" {
		t.Fatalf("main/test bekommt falsche Secrets: %v", g)
	}
	if g := r.msg("prod").Geheim; g["PROD_KEY"] != "wert-von-PROD_KEY" {
		t.Fatalf("Umgebung produktion bekommt ihr Secret nicht: %v", g)
	}
	// Branch und Merge-Train-Kandidat: nur ungeschützte.
	s.mu.Lock()
	for _, ref := range []string{"agent/x", "land/agent/x"} {
		p := &Pipeline{ID: "pX" + ref, Repo: "app", Ref: ref, Quelle: map[bool]string{true: "merge_train", false: "push"}[strings.HasPrefix(ref, "land/")]}
		s.pipelines[p.ID] = p
		g, _ := s.geheimnisseFuer(&Job{PipelineID: p.ID, Repo: "app", Ref: ref, Umgebung: "produktion"})
		if g["DB_PASS"] != "" || g["PROD_KEY"] != "" || g["OFFEN"] == "" {
			t.Errorf("%s bekommt geschützte Secrets: %v", ref, g)
		}
	}
	s.mu.Unlock()
	if raw, _ := os.ReadFile(filepath.Join(data, "state.json")); strings.Contains(string(raw), "wert-von") {
		t.Fatal("Secret im gespeicherten Zustand")
	}
}

func TestLogMaskiertAuchUeberSendungsgrenzen(t *testing.T) {
	l := &logBuf{}
	l.maskieren(map[string]string{"K": "supergeheim123", "SSH": "-----BEGIN-----\nzeilezwei-geheim\n-----END-----"})
	l.Write([]byte("passwort ist super"))
	a := l.take()
	l.Write([]byte("geheim123 und zeilezwei-geheim fertig\n"))
	b := l.nehmen(true)
	alles := string(a) + string(b)
	if strings.Contains(alles, "supergeheim123") || strings.Contains(alles, "zeilezwei-geheim") || !strings.Contains(alles, "[maskiert]") {
		t.Fatalf("nicht maskiert: %q", alles)
	}
	if !strings.HasPrefix(alles, "passwort ist ") || !strings.HasSuffix(alles, "fertig\n") {
		t.Fatalf("Text drumherum verloren: %q", alles)
	}
}

func TestRunnerTagsUndIsolation(t *testing.T) {
	s, _ := newTestServer(t, t.TempDir())
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	ansible := neuerRegieRunner(t, ts.URL, "ansible", "&tags=ansible&ohne_tags=0", nil)
	normal := neuerRegieRunner(t, ts.URL, "normal", "", nil)
	pushKonfig(t, ts.URL, "app", "agent/t", ".gitlab-ci.yml", `
default: { image: alpine:3.22 }
test: { script: echo t }
playbook: { script: echo p, tags: [ansible] }
vm: { script: echo v, isolation: vm }
`)
	warteBis(t, "getaggter Job", func() bool { return ansible.msg("playbook") != nil && normal.msg("test") != nil })
	time.Sleep(100 * time.Millisecond)
	if ansible.msg("test") != nil || normal.msg("playbook") != nil {
		t.Fatalf("Jobs beim falschen Runner: ansible %v, normal %v", ansible.namen(), normal.namen())
	}
	_, jobs := letzterLauf(s, "app", "agent/t")
	if jobs["vm"].Status != "queued" || ansible.msg("vm") != nil || normal.msg("vm") != nil {
		t.Fatalf("isolation: vm darf ohne Firecracker-Runner nicht laufen: %s", jobs["vm"].Status)
	}
}

func TestArtefakteNurFuerBerechtigteJobs(t *testing.T) {
	s, _ := newTestServer(t, t.TempDir())
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	r := neuerRegieRunner(t, ts.URL, "r1", "", nil)
	pushKonfig(t, ts.URL, "app", "agent/a", ".gitlab-ci.yml", `
stages: [build, test]
default: { image: alpine:3.22 }
build: { stage: build, script: echo b, artifacts: { paths: [dist/] } }
test: { stage: test, script: echo t }
`)
	warteBis(t, "Lauf grün", func() bool { p, _ := letzterLauf(s, "app", "agent/a"); return p.Status == "success" })
	_, jobs := letzterLauf(s, "app", "agent/a")
	if jobs["build"].ArtefaktBytes == 0 || !slices.Equal(r.msg("test").Job.Holen, []string{jobs["build"].ID}) {
		t.Fatalf("test holt die Artefakte von build nicht: %v (bytes %d)", r.msg("test").Job.Holen, jobs["build"].ArtefaktBytes)
	}
	resp, _ := http.Get(ts.URL + "/runner/artefakte/" + jobs["build"].ID + "?job=" + jobs["test"].ID)
	resp.Body.Close()
	if resp.StatusCode != 403 { // test ist fertig: keine Herausgabe mehr
		t.Fatalf("Artefakt an fertigen Job herausgegeben: %d", resp.StatusCode)
	}
	resp, _ = http.Get(ts.URL + "/api/jobs/" + jobs["build"].ID + "/artefakt")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "TAR-build" {
		t.Fatalf("Download: %q", body)
	}
}

func TestMainLaufNachLandungUebernimmtGrueneJobs(t *testing.T) {
	s, _ := newTestServer(t, t.TempDir())
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	r := neuerRegieRunner(t, ts.URL, "r1", "", nil)
	konf := `
default: { image: alpine:3.22 }
test: { script: echo t, artifacts: { paths: [out/] } }
staging:
  stage: deploy
  environment: staging
  script: echo s
  rules: [{ if: '$CI_COMMIT_BRANCH == "main"' }]
`
	sha := pushKonfig(t, ts.URL, "app", "agent/l", ".gitlab-ci.yml", konf)
	// Kandidatenlauf wie im Merge-Train, dann Lauf auf main für denselben Stand.
	s.mu.Lock()
	kand := s.startRun("app", "land/agent/l", sha, s.planeLauf("app", sha, sha))
	s.mu.Unlock()
	warteBis(t, "Kandidat grün", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return kand.Status == "success" })
	vorher := len(r.namen())
	s.mu.Lock()
	mp := s.mainLauf("app", sha, "agent", kand, "gelandet")
	s.mu.Unlock()
	warteBis(t, "main-Lauf fertig", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return mp.Status == "success" })
	_, jobs := letzterLauf(s, "app", "main")
	if jobs["test"].Uebernommen == "" || jobs["test"].artefaktID() == "" {
		t.Fatalf("test nicht übernommen: %+v", jobs["test"])
	}
	if neu := r.namen()[vorher:]; !slices.Equal(neu, []string{"staging"}) {
		t.Fatalf("auf main lief mehr als der Deploy: %v", neu)
	}
	if !slices.Contains(r.msg("staging").Job.Holen, jobs["test"].artefaktID()) {
		t.Fatalf("Deploy bekommt die Artefakte des übernommenen Jobs nicht: %v", r.msg("staging").Job.Holen)
	}
}

// Job-Variablen wie DOCKER_HOST dürfen nie den docker-Aufruf des Runners selbst umlenken.
func TestDockerVariablenNichtFuerDenRunner(t *testing.T) {
	dir := t.TempDir()
	args, cmdEnv, weg, err := dockerUmgebung([]string{"DOCKER_HOST=tcp://boese:2375", "HOME=/tmp/x", "A=1", "GEHEIM=wert-123"}, dir, "t")
	if err != nil {
		t.Fatal(err)
	}
	defer weg()
	for _, e := range cmdEnv[len(os.Environ()):] {
		if strings.HasPrefix(e, "DOCKER_HOST=") || strings.HasPrefix(e, "HOME=") {
			t.Fatalf("%s in der Umgebung des docker-Aufrufs", e)
		}
	}
	if strings.Contains(strings.Join(args, " "), "wert-123") || strings.Contains(strings.Join(args, " "), "boese") {
		t.Fatalf("Wert in der Befehlszeile: %v", args)
	}
	i := slices.Index(args, "--env-file")
	b, _ := os.ReadFile(args[i+1])
	if string(b) != "DOCKER_HOST=tcp://boese:2375\nHOME=/tmp/x\n" {
		t.Fatalf("Env-Datei: %q", b)
	}
}
