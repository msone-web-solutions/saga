package main

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Funde aus dem Audit vom 27.11.2026 (heimdall, loki) – jeder Test hält einen Weg zu.

// Vertraut ist nur, was in main liegt: Ein Branch namens tags/… und ein Tag auf
// ungelandetem Code bekommen weder geschützte Secrets noch Docker-Zugang.
func TestTagsUndTagsBranchSindNichtVonSelbstVertraut(t *testing.T) {
	s, ts, _ := adminServer(t)
	r := neuerRegieRunner(t, ts.URL, "r1", "", nil)
	konf := "x: { image: alpine:3.22, script: echo x }\n"
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, ".gitlab-ci.yml", konf, "Pipeline")
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "main")
	warteBis(t, "main-Lauf", func() bool { p, _ := letzterLauf(s, "app", "main"); return p != nil && p.Status == "success" })

	// Branch tags/v9: der Hook lehnt ab.
	git(t, work, "checkout", "-q", "-b", "boese")
	commitFile(t, work, "boese.txt", "x\n", "nicht gelandet")
	c := exec.Command("git", "-C", work, "push", "-q", ts.URL+"/git/app.git", "HEAD:refs/heads/tags/v9")
	c.Env = append(os.Environ(), gitAuthEnv(testToken)...)
	if out, err := c.CombinedOutput(); err == nil || !strings.Contains(string(out), "reserviert") {
		t.Fatalf("Branch tags/v9 angenommen: %v %s", err, out)
	}
	// Tag auf ungelandetem Commit: läuft, aber nicht vertraut.
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "HEAD:refs/tags/v9")
	warteBis(t, "Tag-Lauf", func() bool { p, _ := letzterLauf(s, "app", "tags/v9"); return p != nil && p.Status == "success" })
	p, jobs := letzterLauf(s, "app", "tags/v9")
	if !p.Unvertraut || jobs["x"].Vertraut {
		t.Fatalf("Tag auf ungelandetem Code gilt als vertraut: %+v", p)
	}
	// Tag auf einem Commit in main: vertraut.
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "main:refs/tags/v1")
	warteBis(t, "Tag-Lauf v1", func() bool { p, _ := letzterLauf(s, "app", "tags/v1"); return p != nil && p.Status == "success" })
	if p, jobs := letzterLauf(s, "app", "tags/v1"); p.Unvertraut || !jobs["x"].Vertraut {
		t.Fatalf("Tag auf main gilt nicht als vertraut: %+v", p)
	}
	_ = r
	// Lauf per Hand auf einem reservierten Namen gibt es nicht.
	if c, _ := anfrage(t, "POST", ts.URL+"/api/repos/app/laeufe", testToken, `{"ref":"tags/v9"}`); c != 422 {
		t.Fatalf("Lauf per Hand auf tags/v9: %d", c)
	}
}

// Meldungen zu einem Job nimmt der Server nur mit dem Schein der Vergabe an; ein
// Runner-Name lässt sich mit einem anderen Token nicht übernehmen.
func TestRunnerMeldungenBrauchenDenSchein(t *testing.T) {
	data := t.TempDir()
	s, _ := newTestServer(t, data)
	zweites := neuesToken()
	l, _ := readTokens(data + "/tokens.json")
	writeTokens(data+"/tokens.json", append(l, tokenEintrag{Name: "runner-fremd", Rollen: []string{"runner"}, Hash: tokenHash(zweites)},
		tokenEintrag{Name: "runner-branch", Rollen: []string{"runner"}, Hash: tokenHash(zweites + "b"), NurBranches: true}))
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close)
	ts := srv.URL
	g := steuerRunner(t, ts, func(*Job) int { return 0 })
	pushKonfig(t, ts, "app", "agent/a", ".gitlab-ci.yml", "x: { image: alpine:3.22, script: echo x }\n")
	var job *Job
	warteBis(t, "Job vergeben", func() bool {
		g.mu.Lock()
		defer g.mu.Unlock()
		for _, j := range g.jobs {
			job = j
		}
		return job != nil
	})
	melden := func(pfad, body, schein string) int {
		req, _ := http.NewRequest("POST", ts+"/runner/jobs/"+job.ID+pfad, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+zweites)
		req.Header.Set("X-Saga-Job", schein)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	melden("/log?attempt=1", "gefälscht\n", "falsch")
	melden("/done", `{"runner":"zug","attempt":1,"exit":0}`, "falsch")
	time.Sleep(100 * time.Millisecond)
	if p, jobs := letzterLauf(s, "app", "agent/a"); p.Status != "running" || jobs["x"].Status != "running" {
		t.Fatalf("fremder Runner hat den Job beendet: %s", jobs["x"].Status)
	}
	if b, _ := os.ReadFile(s.logPath(job.ID)); strings.Contains(string(b), "gefälscht") {
		t.Fatal("fremder Runner hat ins Log geschrieben")
	}
	// Name „zug“ mit anderem Token: abgelehnt.
	req, _ := http.NewRequest("GET", ts+"/runner/connect?name=zug&slots=1", nil)
	req.Header.Set("Authorization", "Bearer "+zweites)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("Runner-Name mit fremdem Token übernommen: %d", resp.StatusCode)
	}
	g.freigeben(t, ts)
	warteBis(t, "Lauf fertig", func() bool { p, _ := letzterLauf(s, "app", "agent/a"); return p.Status == "success" })
}

// Runner mit einem Token „nur Branches“ bekommen keine vertrauten Jobs.
func TestRunnerTokenNurBranches(t *testing.T) {
	s, _ := newTestServer(t, t.TempDir())
	s.mu.Lock()
	p := &Pipeline{ID: "p1", Repo: "app", Ref: "main", Quelle: "push"}
	s.pipelines[p.ID] = p
	j := &Job{PipelineID: "p1", Repo: "app", Ref: "main"}
	zweig := &Job{PipelineID: "p2", Repo: "app", Ref: "agent/x"}
	s.pipelines["p2"] = &Pipeline{ID: "p2", Repo: "app", Ref: "agent/x", Quelle: "push"}
	ri := &RunnerInfo{Name: "b", OhneTags: true, NurBranches: true, Executor: "container"}
	mainOK, zweigOK := s.passt(j, ri), s.passt(zweig, ri)
	s.mu.Unlock()
	if mainOK || !zweigOK {
		t.Fatal("Runner mit Token nur-branches: main-Job angenommen oder Branch-Job abgelehnt")
	}
}

// Ein gelöschtes Repo hinterlässt nichts, was ein neues Repo gleichen Namens erbt.
func TestRepoLoeschenNimmtAllesMit(t *testing.T) {
	s, ts, admin := adminServer(t)
	pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", "x: { image: alpine:3.22, script: echo x }\n")
	k, err := s.geheimnisse.schluessel(true)
	if err != nil {
		t.Fatal(err)
	}
	e := geheimEintrag{Repo: "app", Name: "DB_PASS", Geschuetzt: true}
	verschluesseln(k, &e, []byte("geheim"))
	anderes := geheimEintrag{Repo: "anderes", Name: "BLEIBT", Geschuetzt: true}
	verschluesseln(k, &anderes, []byte("bleibt"))
	s.geheimnisse.setzen(e)
	s.geheimnisse.setzen(anderes)
	if c, b := anfrage(t, "POST", ts.URL+"/api/repos/app/zeitplaene", admin, `{"ref":"main","cron":"0 3 * * *"}`); c != 200 {
		t.Fatalf("Zeitplan: %d %s", c, b)
	}
	anfrage(t, "PUT", ts.URL+"/api/repos/app/einstellungen", admin, `{"freigaben":1}`)
	if c, b := anfrage(t, "DELETE", ts.URL+"/api/repos/app", admin, ""); c != 200 {
		t.Fatalf("Löschen: %d %s", c, b)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.zeitplaene) != 0 || s.einstellungen["app"] != nil {
		t.Fatal("Zeitpläne oder Regeln überleben das Löschen")
	}
	rest := s.geheimnisse.lies()
	if len(rest) != 1 || rest[0].Repo != "anderes" {
		t.Fatalf("Secrets nach dem Löschen: %+v", rest)
	}
}

// Viele extends in der Breite dürfen den Server nicht lahmlegen.
func TestExtendsInDerBreiteBleibtSchnell(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 10; i++ {
		b.WriteString(".v" + string(rune('a'+i)) + ":\n  image: alpine:3.22\n")
		if i < 9 {
			n := ".v" + string(rune('a'+i+1))
			b.WriteString("  extends: [" + strings.TrimSuffix(strings.Repeat(n+", ", 10), ", ") + "]\n")
		}
	}
	b.WriteString("job:\n  extends: .va\n  script: echo x\n")
	fertig := make(chan error, 1)
	go func() { _, err := leseKonfig([]byte(b.String()), "gitlab"); fertig <- err }()
	select {
	case err := <-fertig:
		if err != nil {
			t.Fatalf("Datei abgelehnt: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("extends-Auflösung braucht zu lange")
	}
}

func TestLaufVariablenUndKlartext(t *testing.T) {
	if laufVariablenPruefen("agent/x", map[string]string{"MODUS": "voll"}, false) != nil {
		t.Error("harmlose Variable auf einem Branch abgelehnt")
	}
	if laufVariablenPruefen("main", map[string]string{"MODUS": "voll"}, false) == nil {
		t.Error("Variable auf main ohne admin angenommen")
	}
	for _, n := range []string{"CI", "CI_COMMIT_BRANCH", "SAGA_REF", "node_options", "GIT_CONFIG_COUNT", "ANSIBLE_SSH_ARGS", "PERL5OPT", "PYTHONSTARTUP", "HTTPS_PROXY", "DOCKER_HOST"} {
		if laufVariablenPruefen("agent/x", map[string]string{n: "x"}, true) == nil {
			t.Errorf("%s angenommen", n)
		}
	}
	if !klartextMitToken("http://gitlab.firma.de/a.git", "t") || klartextMitToken("https://gitlab.firma.de/a.git", "t") ||
		klartextMitToken("http://gitlab.firma.de/a.git", "") || klartextMitToken("http://127.0.0.1:3000/a.git", "t") {
		t.Error("klartextMitToken falsch")
	}
	if nurHost("https://chat.firma.de/hooks/geheimer-pfad") != "https://chat.firma.de/…" {
		t.Error("nurHost zeigt den Pfad")
	}
}

// Eine Sicherung mit leerer Prüfsumme oder fremdem Repo-Namen im Manifest ist ungültig.
func TestSicherungManifestWirdGeprueft(t *testing.T) {
	ordner := t.TempDir()
	for m, grund := range map[string]string{
		`{"dateien":{"manifest.json":""},"repos":{}}`: "Prüfsumme",
		`{"dateien":{},"repos":{"../../boese":"x"}}`:  "ungültiger Repo-Name",
	} {
		var mf map[string]any
		if json.Unmarshal([]byte(m), &mf) != nil {
			t.Fatal("Testdaten kaputt")
		}
		archiv := filepath.Join(ordner, "s.tar.gz")
		tarMitManifest(t, archiv, m)
		if _, err := sicherungAuspacken(archiv, t.TempDir()); err == nil || !strings.Contains(err.Error(), grund) {
			t.Errorf("Manifest %s: erwartet Fehler mit %q, bekommen %v", m, grund, err)
		}
	}
}

func tarMitManifest(t *testing.T, pfad, manifest string) {
	t.Helper()
	f, err := os.Create(pfad)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "manifest.json", Mode: 0o600, Size: int64(len(manifest)), Typeflag: tar.TypeReg})
	tw.Write([]byte(manifest))
	tw.Close()
	gz.Close()
	f.Close()
}

// Neue Repos per Push legt nur admin an – der erste Push setzt main direkt und läuft vertraut.
func TestRepoAnlegenPerPushNurAdmin(t *testing.T) {
	s, ts, admin := adminServer(t)
	s.repoAnlegenAlle = false
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, ".gitlab-ci.yml", "x: { image: alpine:3.22, script: echo x }\n", "Pipeline")
	c := exec.Command("git", "-C", work, "push", "-q", ts.URL+"/git/neu.git", "main")
	c.Env = append(os.Environ(), gitAuthEnv(testToken)...)
	if out, err := c.CombinedOutput(); err == nil {
		t.Fatalf("Repo ohne admin per Push angelegt: %s", out)
	}
	if _, err := os.Stat(s.repoDir("neu")); err == nil {
		t.Fatal("Repo-Ordner trotz Ablehnung angelegt")
	}
	c = exec.Command("git", "-C", work, "push", "-q", ts.URL+"/git/neu.git", "main")
	c.Env = append(os.Environ(), gitAuthEnv(admin)...)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("admin legt Repo nicht an: %v %s", err, out)
	}
}

// Tokens mit Schreibrecht sind entweder persönlich (Besitzer) oder ausdrücklich Maschine.
func TestSchreibTokenBrauchtBesitzerOderMaschine(t *testing.T) {
	s, ts, admin := adminServer(t)
	writeNutzer(filepath.Join(s.dataDir, "nutzer.json"), []nutzer{{Name: "anna", Handle: zufall(32), Erstellt: time.Now()}})
	if c, _ := anfrage(t, "POST", ts.URL+"/api/tokens", admin, `{"name":"x0","rollen":["schreiben"],"besitzer":"gibtsnicht"}`); c != 422 {
		t.Errorf("Token für unbekannten Benutzer: %d", c)
	}
	for body, want := range map[string]int{
		`{"name":"x1","rollen":["schreiben"]}`:                                   422,
		`{"name":"x2","rollen":["schreiben"],"besitzer":"anna","maschine":true}`: 422,
		`{"name":"x3","rollen":["schreiben"],"besitzer":"anna"}`:                 200,
		`{"name":"x4","rollen":["schreiben"],"maschine":true}`:                   200,
		`{"name":"x5","rollen":["runner"],"nur_branches":true}`:                  200,
	} {
		if c, b := anfrage(t, "POST", ts.URL+"/api/tokens", admin, body); c != want {
			t.Errorf("%s: %d statt %d (%s)", body, c, want, b)
		}
	}
}

// Kandidaten bekommen wie Branches einen Wegwerf-Cache, nie den von main.
func TestCacheJeKandidat(t *testing.T) {
	p := &pool{prefix: "saga-r-"}
	main := p.cacheVolume("app", cacheArt(&Job{Ref: "main"}))
	a := p.cacheVolume("app", cacheArt(&Job{Ref: "land/agent/a"}))
	b := p.cacheVolume("app", cacheArt(&Job{Ref: "land/agent/b"}))
	zweig := p.cacheVolume("app", cacheArt(&Job{Ref: "agent/a"}))
	if main == "" || a != "" || b != "" || zweig != "" {
		t.Fatalf("Caches: main=%q a=%q b=%q branch=%q", main, a, b, zweig)
	}
}

// Secrets gehen nie an Begleit-Container – auch nicht mit Präfix CI_ oder gleichnamig zu einer Job-Variable.
func TestSecretsNichtAnDienste(t *testing.T) {
	env := []string{"CI_COMMIT_SHA=abc", "DB_HOST=mysql", "CI_REGISTRY_PASSWORD=geheim", "DB_PASS=geheim2", "SAGA_REF=main"}
	jobEnv := map[string]string{"CI_COMMIT_SHA": "abc", "DB_HOST": "mysql", "DB_PASS": "x"}
	geheim := map[string]string{"CI_REGISTRY_PASSWORD": "geheim", "DB_PASS": "geheim2"}
	got := strings.Join(dienstUmgebung(env, jobEnv, geheim), " ")
	if strings.Contains(got, "geheim") || !strings.Contains(got, "DB_HOST=mysql") || !strings.Contains(got, "CI_COMMIT_SHA=abc") {
		t.Fatalf("Dienst-Umgebung: %s", got)
	}
}

// Ein gelöschter Branch mit offenem Merge-Request behält seine Pusher: sonst könnte man
// löschen, jemand anderen neu pushen lassen und dann selbst freigeben.
func TestPusherBleibtBeiOffenemMR(t *testing.T) {
	s, _ := newTestServer(t, t.TempDir())
	s.mu.Lock()
	s.pusher = map[string][]string{"app/agent/a": {"nutzer:anna"}, "app/agent/b": {"nutzer:anna"}}
	s.mrs = append(s.mrs, &MergeRequest{Repo: "app", Branch: "agent/a", Status: "offen"})
	s.mu.Unlock()
	s.nachPush("app", map[string]string{"refs/heads/agent/a": "1", "refs/heads/agent/b": "2"}, map[string]string{}, "")
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pusher["app/agent/a"]) != 1 || s.pusher["app/agent/b"] != nil {
		t.Fatalf("Pusher nach Löschen: %v", s.pusher)
	}
	m := s.mrs[len(s.mrs)-1]
	if !s.beteiligt(m, "nutzer:anna") {
		t.Fatal("anna gilt nicht mehr als beteiligt")
	}
}

// LDAP: Nur eine Antwort „gibt es nicht“ zählt als weg – nicht ein Ausfall.
func TestLDAPAusfallIstKeinAustritt(t *testing.T) {
	c := &ldapKonfig{URL: "ldaps://127.0.0.1:1"} // nicht erreichbar
	if c.berechtigt("anna") || c.sicherWeg("anna") {
		t.Fatal("Ausfall als Austritt gemerkt")
	}
	c.gemerkt = map[string]ldapMerker{"bob": {false, time.Now()}}
	if !c.sicherWeg("bob") {
		t.Fatal("gemerkter Austritt nicht erkannt")
	}
}

// Den ersten Stand von main pusht nur admin – auch in ein bestehendes Repo ohne main.
func TestErsterMainPushNurAdmin(t *testing.T) {
	s, ts, admin := adminServer(t)
	s.repoAnlegenAlle = false
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "master")
	commitFile(t, work, ".gitlab-ci.yml", "x: { image: alpine:3.22, script: echo x }\n", "Pipeline")
	push := func(tok, ziel string) error {
		c := exec.Command("git", "-C", work, "push", "-q", ts.URL+"/git/imp.git", ziel)
		c.Env = append(os.Environ(), gitAuthEnv(tok)...)
		_, err := c.CombinedOutput()
		return err
	}
	if err := push(admin, "master"); err != nil { // Repo wie nach einem Import: ohne main
		t.Fatalf("admin legt Repo an: %v", err)
	}
	if push(testToken, "master:main") == nil {
		t.Fatal("erster main-Push ohne admin angenommen")
	}
	if err := push(admin, "master:main"); err != nil {
		t.Fatalf("erster main-Push mit admin: %v", err)
	}
}

// Ein Schreib-Token ohne Zuordnung sperrt Freigaben für Branches, auf die es gepusht hat.
func TestUnzugeordnetesTokenSperrtFreigaben(t *testing.T) {
	s, _ := newTestServer(t, t.TempDir())
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pusher = map[string][]string{"app/agent/a": {unzugeordnet + "altes-token"}}
	m := &MergeRequest{Repo: "app", Branch: "agent/a", Autor: "x"}
	if !s.beteiligt(m, "nutzer:anna") {
		t.Fatal("Push mit unzugeordnetem Token sperrt Freigaben nicht")
	}
}

// Die Prüfung einer Sicherung läuft auch außerhalb eines git-Repos (der Dienst läuft in /).
func TestSicherungPruefenAusserhalbEinesRepos(t *testing.T) {
	data := t.TempDir()
	pushOhneServer(t, data)
	ziel := filepath.Join(t.TempDir(), "s.tar.gz")
	if _, err := sicherungErstellen(data, ziel, false); err != nil {
		t.Fatalf("erstellen: %v", err)
	}
	t.Chdir(t.TempDir())
	if _, err := sicherungAuspacken(ziel, t.TempDir()); err != nil {
		t.Fatalf("prüfen außerhalb eines Repos: %v", err)
	}
}

func pushOhneServer(t *testing.T, data string) {
	t.Helper()
	repo := filepath.Join(data, "repos", "app.git")
	os.MkdirAll(filepath.Dir(repo), 0o755)
	git(t, data, "init", "-q", "--bare", "-b", "main", repo)
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, "a.txt", "a\n", "eins")
	git(t, work, "push", "-q", repo, "main")
}
