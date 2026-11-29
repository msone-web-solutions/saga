package main

// QA #880 (tyr): saga land mit einem auf ein Repo beschränkten Token – Ergebnis und
// Exit-Codes wie mit vollem Token, keine Landungen fremder Repos lesbar, verständliche
// Meldung ohne Steuerzeichen, wenn das Warten scheitert.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"unicode/utf8"
)

// qaSagaLand ruft den Testbinary als „saga land“ auf (TestMain) und trennt stdout/stderr.
func qaSagaLand(t *testing.T, dir, tok string, args ...string) (int, string, string) {
	t.Helper()
	c := exec.Command(os.Args[0])
	c.Dir = dir
	c.Env = append(os.Environ(), "SAGA_TEST_LAND=1", "SAGA_TEST_ARGS="+strings.Join(args, " "), "SAGA_TOKEN="+tok,
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid")
	var so, se bytes.Buffer
	c.Stdout, c.Stderr = &so, &se
	c.Run()
	return c.ProcessState.ExitCode(), so.String(), se.String()
}

// qaLandRepo: Repo probe mit grüner Pipeline auf main und Saga-Remote im Arbeitsordner.
func qaLandRepo(t *testing.T, ts *httptest.Server, work string) {
	t.Helper()
	commitFile(t, work, ".saga.yml", gruen, "Start")
	commitFile(t, work, "x.txt", "basis\n", "Basis")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	git(t, work, "remote", "add", "saga", ts.URL+"/git/probe.git")
}

func qaRepoToken(t *testing.T, s *Server) string {
	return tokenDazu(t, s, tokenEintrag{Name: "agent-qa", Rollen: []string{"schreiben"}, Repos: []string{"probe"}, Maschine: true})
}

func TestQaSagaLandExitCodesMitRepoToken(t *testing.T) {
	for _, art := range []string{"repo-token", "voll"} {
		tokenFuer := func(s *Server) string {
			if art == "voll" {
				return testToken
			}
			return qaRepoToken(t, s)
		}
		t.Run(art+"/gelandet", func(t *testing.T) {
			s, ts, work := setup(t)
			defer fakeRunner(t, ts.URL, 0)()
			qaLandRepo(t, ts, work)
			tok := tokenFuer(s)
			git(t, work, "checkout", "-q", "-b", "agent/g")
			commitFile(t, work, "g.txt", "g\n", "g")
			git(t, work, "push", "-q", "saga", "agent/g")
			code, out, errOut := qaSagaLand(t, work, tok, "-server", ts.URL, "-timeout", "20", "agent/g")
			if code != 0 || !strings.Contains(out, "✓ gelandet") {
				t.Fatalf("Exit %d statt 0\n%s\n%s", code, out, errOut)
			}
			// abgelehnt: derselbe Branch ist schon in main.
			code, out, errOut = qaSagaLand(t, work, tok, "-server", ts.URL, "-timeout", "20", "agent/g")
			if code != 6 || !strings.Contains(out, "✗ abgelehnt") {
				t.Fatalf("erneut landen: Exit %d statt 6\n%s\n%s", code, out, errOut)
			}
		})
		t.Run(art+"/rot", func(t *testing.T) {
			s, ts, work := setup(t)
			defer fakeRunner(t, ts.URL, 1)()
			qaLandRepo(t, ts, work)
			tok := tokenFuer(s)
			git(t, work, "checkout", "-q", "-b", "agent/r")
			commitFile(t, work, "r.txt", "r\n", "r")
			git(t, work, "push", "-q", "saga", "agent/r")
			code, out, errOut := qaSagaLand(t, work, tok, "-server", ts.URL, "-timeout", "20", "agent/r")
			if code != 1 || !strings.Contains(out, "✗ rot") || !strings.Contains(out, "saga wait -repo probe") {
				t.Fatalf("Exit %d statt 1\n%s\n%s", code, out, errOut)
			}
		})
		for _, nachziehen := range []string{"false", "true"} {
			t.Run(art+"/konflikt-nachziehen-"+nachziehen, func(t *testing.T) {
				s, ts, work := setup(t)
				defer fakeRunner(t, ts.URL, 0)()
				qaLandRepo(t, ts, work)
				tok := tokenFuer(s)
				s.mu.Lock()
				exec.Command("git", "-C", s.repoDir("probe"), "config", "saga.direkt", "true").Run()
				s.mu.Unlock()
				git(t, work, "checkout", "-q", "-b", "agent/k")
				commitFile(t, work, "x.txt", "branch\n", "Branch ändert x")
				git(t, work, "push", "-q", "saga", "agent/k")
				git(t, work, "checkout", "-q", "main")
				commitFile(t, work, "x.txt", "main\n", "main ändert x")
				git(t, work, "push", "-q", "saga", "main")
				git(t, work, "checkout", "-q", "agent/k")
				code, out, errOut := qaSagaLand(t, work, tok, "-server", ts.URL, "-timeout", "20", "-nachziehen="+nachziehen, "agent/k")
				if code != 5 || !strings.Contains(out, "konflikt") {
					t.Fatalf("Exit %d statt 5\n%s\n%s", code, out, errOut)
				}
			})
		}
		t.Run(art+"/zeit-abgelaufen", func(t *testing.T) {
			s, ts, work := setup(t) // kein Runner: die Landung bleibt offen
			qaLandRepo(t, ts, work)
			tok := tokenFuer(s)
			git(t, work, "checkout", "-q", "-b", "agent/t")
			commitFile(t, work, "t.txt", "t\n", "t")
			git(t, work, "push", "-q", "saga", "agent/t")
			code, out, errOut := qaSagaLand(t, work, tok, "-server", ts.URL, "-timeout", "1", "agent/t")
			if code != 3 || !strings.Contains(out, "läuft noch") {
				t.Fatalf("Exit %d statt 3\n%s\n%s", code, out, errOut)
			}
		})
	}
}

// qaRaw schickt die Anfrage mit genau diesem Pfad (inkl. %2F, .., //), ohne Redirects.
func qaRaw(t *testing.T, base, pfad, tok string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", base+"/", nil)
	req.URL.Opaque = pfad
	req.Header.Set("Authorization", "Bearer "+tok)
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp.StatusCode, string(b)
}

func TestQaLandungFremderReposNichtLesbar(t *testing.T) {
	s, ts, work := setup(t)
	defer fakeRunner(t, ts.URL, 0)()
	commitFile(t, work, ".saga.yml", gruen, "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	git(t, work, "push", "-q", ts.URL+"/git/fremd.git", "main")
	git(t, work, "checkout", "-q", "-b", "geheimer-zweig")
	commitFile(t, work, "f.txt", "f\n", "f")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "geheimer-zweig")
	git(t, work, "push", "-q", ts.URL+"/git/fremd.git", "geheimer-zweig")
	rA := land(t, ts, "geheimer-zweig") // land() nutzt probe
	// Landung in fremd über die API mit vollem Token.
	resp, err := http.Post(ts.URL+"/api/repos/fremd/land", "application/json", strings.NewReader(`{"branch":"geheimer-zweig"}`))
	if err != nil {
		t.Fatal(err)
	}
	var lB Landing
	json.NewDecoder(resp.Body).Decode(&lB)
	resp.Body.Close()
	var rB landRes
	getJSON(t, ts.URL+"/api/landings/"+lB.ID+"/wait?timeout=20", &rB)
	idA, idB := rA.Landing.ID, rB.Landing.ID
	if idA == "" || idB == "" || rB.Landing.Repo != "fremd" {
		t.Fatalf("Landungen nicht angelegt: %+v / %+v", rA.Landing, rB.Landing)
	}
	tokA := qaRepoToken(t, s)

	// Erlaubt: eigene Landung unter dem eigenen Repo.
	if c, b := qaRaw(t, ts.URL, "/api/repos/probe/landings/"+idA+"/wait?timeout=0", tokA); c != 200 || !strings.Contains(b, `"repo":"probe"`) {
		t.Fatalf("eigene Landung: %d %s", c, b)
	}
	// Unbekannte und fremde Landung unter dem eigenen Repo: gleiche Antwort (kein Orakel).
	cU, bU := qaRaw(t, ts.URL, "/api/repos/probe/landings/l999999/wait?timeout=0", tokA)
	cF, bF := qaRaw(t, ts.URL, "/api/repos/probe/landings/"+idB+"/wait?timeout=0", tokA)
	if cF != 404 || cU != cF || bU != bF {
		t.Errorf("fremde Landung unter eigenem Repo: %d %q, unbekannte: %d %q", cF, bF, cU, bU)
	}
	gesperrt := []string{
		"/api/repos/fremd/landings/" + idB + "/wait?timeout=0",
		"/api/landings/" + idB + "/wait?timeout=0",
		"/api/landings/" + idA + "/wait?timeout=0",
		"/api/landings",
		"/api/repos/probe%2F..%2Ffremd/landings/" + idB + "/wait?timeout=0",
		"/api/repos/probe/../fremd/landings/" + idB + "/wait?timeout=0",
		"/api/repos/probe/%2e%2e/fremd/landings/" + idB + "/wait?timeout=0",
		"/api/repos/probe/landings/../../fremd/landings/" + idB + "/wait?timeout=0",
		"/api/repos/probe/landings/" + idB + "%2F/wait?timeout=0",
		"/api/repos/probe/landings/" + idB + "/wait/?timeout=0",
		"/api/repos/PROBE/landings/" + idB + "/wait?timeout=0",
		"/api/repos/fremd%00/landings/" + idB + "/wait?timeout=0",
		"//api/repos/fremd/landings/" + idB + "/wait?timeout=0",
		"/api/repos/%66remd/landings/" + idB + "/wait?timeout=0",
		"/api/repos/probe/landings/%6c" + idB[1:] + "/wait?timeout=0",
		"/api/repos/probe//landings/" + idB + "/wait?timeout=0",
	}
	for _, p := range gesperrt {
		c, b := qaRaw(t, ts.URL, p, tokA)
		// 200 mit HTML ist die Oberfläche (SPA), Weiterleitungen nennen nur den Pfad –
		// gesperrt heißt: kein Landungs-JSON.
		if strings.Contains(b, `"landing"`) || strings.Contains(b, `"repo":"fremd"`) || strings.Contains(b, "geheimer-zweig") {
			t.Errorf("%s mit Repo-Token für probe: %d %s", p, c, b)
		}
		if c >= 300 && c < 400 {
			// Weiterleitung nachgehen wie ein Client – darf ebenfalls nichts liefern.
			if c2, b2 := qaGetFollow(t, ts.URL+p, tokA); strings.Contains(b2, `"landing"`) || strings.Contains(b2, `"repo":"fremd"`) {
				t.Errorf("%s nach Weiterleitung: %d %s", p, c2, b2)
			}
		}
	}

	// Volles Token: alte Route unverändert, auch die Liste; neue Route nur passend zum Repo.
	for _, id := range []string{idA, idB} {
		var r landRes
		getJSON(t, ts.URL+"/api/landings/"+id+"/wait?timeout=0", &r)
		if r.Landing.ID != id || r.Landing.Status != "gelandet" {
			t.Errorf("alte Route mit vollem Token für %s: %+v", id, r.Landing)
		}
	}
	var liste []Landing
	getJSON(t, ts.URL+"/api/landings", &liste)
	if len(liste) < 2 {
		t.Errorf("Liste mit vollem Token: %d Einträge", len(liste))
	}
	if c, _ := qaRaw(t, ts.URL, "/api/repos/fremd/landings/"+idB+"/wait?timeout=0", testToken); c != 200 {
		t.Errorf("neue Route, volles Token, passendes Repo: %d", c)
	}
	if c, _ := qaRaw(t, ts.URL, "/api/repos/fremd/landings/"+idA+"/wait?timeout=0", testToken); c != 404 {
		t.Errorf("neue Route, volles Token, falsches Repo: %d", c)
	}
	// Ohne Token gar nichts.
	if c, _ := qaRaw(t, ts.URL, "/api/repos/probe/landings/"+idA+"/wait?timeout=0", ""); c != 401 {
		t.Errorf("ohne Token: %d", c)
	}
	// Nur-Lese-Token für probe: darf das Ergebnis sehen (GET).
	tokL := tokenDazu(t, s, tokenEintrag{Name: "leser-qa", Rollen: []string{"lesen"}, Repos: []string{"probe"}, Maschine: true})
	if c, _ := qaRaw(t, ts.URL, "/api/repos/probe/landings/"+idA+"/wait?timeout=0", tokL); c != 200 {
		t.Errorf("Lese-Token für probe: %d", c)
	}
}

func qaGetFollow(t *testing.T, url, tok string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := ohneToken.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp.StatusCode, string(b)
}

// Gefälschter Server: Anmelden klappt, das Warten liefert die Testantwort.
func qaFakeLandServer(t *testing.T, warte http.HandlerFunc) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/api/repos/probe/land" {
			w.WriteHeader(202)
			io.WriteString(w, `{"id":"l7","repo":"probe","branch":"agent/x","sha":"0123456789abcdef","target":"main","status":"wartet"}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/wait") {
			warte(w, r)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts
}

func qaSauber(t *testing.T, was, s string) {
	t.Helper()
	if !utf8.ValidString(s) {
		t.Errorf("%s: kein gültiges UTF-8: %q", was, s)
	}
	for _, c := range s {
		if (c < 0x20 && c != '\n' && c != '\t') || c == 0x7f || (c >= 0x80 && c < 0xa0) || (c >= 0x202a && c <= 0x202e) || (c >= 0x2066 && c <= 0x2069) {
			t.Errorf("%s: Steuerzeichen %U in %q", was, c, s)
			return
		}
	}
}

func TestQaSagaLandMeldetKaputteAntwortVerstaendlich(t *testing.T) {
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, "a.txt", "a\n", "a")
	git(t, work, "branch", "agent/x")

	lang := strings.Repeat("ä", 150) // 300 Byte: Schnitt bei 200 mitten im Zeichen?
	faelle := []struct {
		name   string
		h      http.HandlerFunc
		status string
	}{
		{"403-mit-escapes", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "Token \x1b]52;c;ZWNobyBoYWNr\x07\x1b[31mverboten\x1b[0m\r‮abc\x00", 403)
		}, "HTTP 403"},
		{"404-html-lang", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(404)
			io.WriteString(w, "<html>"+lang+"</html>")
		}, "HTTP 404"},
		{"200-falsches-json", func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `["kein","objekt"]`)
		}, "HTTP 200"},
		{"502-dauerhaft", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "\x1b[2Jbad gateway", 502)
		}, "502"},
		{"200-kein-json", func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, "<html>Wartungsseite\x1b[2J</html>")
		}, "200"},
	}
	for _, f := range faelle {
		t.Run(f.name, func(t *testing.T) {
			ts := qaFakeLandServer(t, f.h)
			code, out, errOut := qaSagaLand(t, work, "saga_qa_unecht", "-server", ts.URL, "-repo", "probe", "-timeout", "2", "agent/x")
			if code != 4 {
				t.Errorf("Exit %d statt 4\n%s\n%s", code, out, errOut)
			}
			if !strings.Contains(errOut, f.status) || !strings.Contains(errOut, "l7") {
				t.Errorf("Meldung ohne %q oder Landungs-ID: %q", f.status, errOut)
			}
			t.Logf("stderr: %q", errOut)
			qaSauber(t, "stderr", errOut)
			qaSauber(t, "stdout", out)
		})
	}

	t.Run("server-weg", func(t *testing.T) {
		// Anmelden klappt, danach ist der Server weg: Verbindung gekappt, Port zu.
		ln := httptest.NewUnstartedServer(nil)
		zu := make(chan struct{}, 1)
		ln.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" {
				w.WriteHeader(202)
				io.WriteString(w, `{"id":"l7","repo":"probe","branch":"agent/x","sha":"0123456789abcdef","target":"main","status":"wartet"}`)
				return
			}
			if hj, ok := w.(http.Hijacker); ok {
				c, _, _ := hj.Hijack()
				c.Close()
			}
			select {
			case zu <- struct{}{}:
			default:
			}
		})
		ln.Start()
		t.Cleanup(ln.Close)
		go func() { <-zu; ln.Listener.Close() }()
		code, out, errOut := qaSagaLand(t, work, "saga_qa_unecht", "-server", ln.URL, "-repo", "probe", "-timeout", "3", "agent/x")
		t.Logf("stderr: %q", errOut)
		if code != 4 || !strings.Contains(errOut, "nicht erreichbar") || !strings.Contains(errOut, "l7") {
			t.Errorf("Exit %d\n%s\n%s", code, out, errOut)
		}
		qaSauber(t, "stderr", errOut)
	})
}
