package main

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// QA #857 (tyr), Nach-QA: Folgepunkte der ersten Runde.

// Zeitpläne auf Alt-Branches unter tags/ und land/ (vor der Sperre angelegt) werden abgelehnt.
func TestQaZeitplanAufReserviertemAltBranch(t *testing.T) {
	s, ts, _ := adminServer(t)
	pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", "x: { image: alpine:3.22, script: echo x }\n")
	for _, b := range []string{"tags/alt", "land/alt"} {
		git(t, s.repoDir("app"), "update-ref", "refs/heads/"+b, "refs/heads/main")
		if c, body := anfrage(t, "POST", ts.URL+"/api/repos/app/zeitplaene", testToken, `{"ref":"`+b+`","cron":"0 3 * * *"}`); c != 422 {
			t.Errorf("Zeitplan auf %s: %d %s", b, c, body)
		}
	}
	git(t, s.repoDir("app"), "update-ref", "refs/heads/agent/ok", "refs/heads/main")
	if c, body := anfrage(t, "POST", ts.URL+"/api/repos/app/zeitplaene", testToken, `{"ref":"agent/ok","cron":"0 3 * * *"}`); c != 200 {
		t.Errorf("Gegenkontrolle Zeitplan auf agent/ok: %d %s", c, body)
	}
}

// Neue Namen der Sperrliste gelten in jeder Schreibweise, auch für admin.
func TestQaSperrlisteNeueNamen(t *testing.T) {
	for _, n := range []string{"LUA_INIT", "lua_path", "DOTNET_STARTUP_HOOKS", "COREHOST_TRACE", "SBT_OPTS", "ANT_OPTS", "R_PROFILE_USER", "R_ENVIRON", "TCLLIBPATH", "ERL_FLAGS", "ELIXIR_ERL_OPTIONS", "MIX_ENV"} {
		if laufVariablenPruefen("agent/x", map[string]string{n: "x"}, true) == nil {
			t.Errorf("%s nicht gesperrt", n)
		}
	}
	if laufVariablenPruefen("agent/x", map[string]string{"LUAX": "x", "MODUS": "x"}, false) != nil {
		t.Error("harmlose Namen gesperrt")
	}
}

// Die Token-Liste zeigt, ob ein Schreib-Token einer Maschine gehört.
func TestQaTokenListeZeigtMaschine(t *testing.T) {
	_, ts, admin := adminServer(t)
	if c, b := anfrage(t, "POST", ts.URL+"/api/tokens", admin, `{"name":"bot","rollen":["schreiben"],"maschine":true}`); c != 200 {
		t.Fatalf("Token anlegen: %d %s", c, b)
	}
	c, b := anfrage(t, "GET", ts.URL+"/api/tokens", admin, "")
	if c != 200 {
		t.Fatalf("Liste: %d", c)
	}
	var liste []map[string]any
	if err := json.Unmarshal([]byte(b), &liste); err != nil {
		t.Fatal(err)
	}
	for _, e := range liste {
		if e["name"] == "bot" {
			if e["maschine"] != true {
				t.Fatalf("bot ohne maschine in der Liste: %v", e)
			}
			if _, da := e["hash"]; da {
				t.Fatal("Hash in der Liste")
			}
			return
		}
	}
	t.Fatal("bot fehlt in der Liste")
}

// Ein Archiv kann das Prüf-Repo nicht vorbelegen: ein zusätzlicher Eintrag .pruef.git
// (Datei) stört die Prüfung nicht, und nach der Prüfung bleibt kein Prüf-Repo im Ordner.
func TestQaSicherungPruefRepoNichtAusDemArchiv(t *testing.T) {
	data := t.TempDir()
	pushOhneServer(t, data)
	ordner := t.TempDir()
	ziel := filepath.Join(ordner, "s.tar.gz")
	if _, err := sicherungErstellen(data, ziel, false); err != nil {
		t.Fatalf("erstellen: %v", err)
	}
	praepariert := filepath.Join(ordner, "p.tar.gz")
	qaTarAnhaengen(t, ziel, praepariert, ".pruef.git", "kein Repo\n")
	t.Chdir(t.TempDir())
	aus := t.TempDir()
	if _, err := sicherungAuspacken(praepariert, aus); err != nil {
		t.Fatalf("Prüfung mit vorbelegtem .pruef.git: %v", err)
	}
	aus2 := t.TempDir()
	if _, err := sicherungAuspacken(ziel, aus2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(aus2, ".pruef.git")); err == nil {
		t.Fatal("Prüf-Repo liegt im Entpackordner")
	}
}

func qaTarAnhaengen(t *testing.T, von, nach, name, inhalt string) {
	t.Helper()
	f, err := os.Open(von)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	o, err := os.Create(nach)
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	gw := gzip.NewWriter(o)
	tw := tar.NewWriter(gw)
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(tw, tr); err != nil {
			t.Fatal(err)
		}
	}
	tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(inhalt)), Typeflag: tar.TypeReg})
	tw.Write([]byte(inhalt))
	tw.Close()
	gw.Close()
}

// Eine vorhandene Datei mit leerer Prüfsumme im Manifest ist ungültig (nicht nur eine fehlende).
func TestQaSicherungLeerePruefsummeBeiVorhandenerDatei(t *testing.T) {
	ordner := t.TempDir()
	leer := filepath.Join(ordner, "leer.tar.gz")
	tarMitManifest(t, leer, `{"dateien":{"notiz.txt":""},"repos":{}}`)
	mit := filepath.Join(ordner, "mit.tar.gz")
	qaTarAnhaengen(t, leer, mit, "notiz.txt", "x\n")
	if _, err := sicherungAuspacken(mit, t.TempDir()); err == nil {
		t.Fatal("leere Prüfsumme bei vorhandener Datei angenommen")
	}
}
