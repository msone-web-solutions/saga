package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestSicherungUndWiederherstellung(t *testing.T) {
	data := t.TempDir()
	s, _ := newTestServer(t, data)
	ts := httptest.NewServer(s.handler())
	r := neuerRegieRunner(t, ts.URL, "r1", "", nil)
	sha := pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", "a: { image: alpine:3.22, script: x, artifacts: { paths: [o/] } }\n")
	warteBis(t, "Lauf", func() bool { p, _ := letzterLauf(s, "app", "main"); return p.Status == "success" })
	anfrage(t, "POST", ts.URL+"/api/repos/app/mrs", testToken, `{"branch":"main","titel":"x"}`) // abgelehnt (main), egal
	r.stopf()
	ts.Close()
	s.Close()

	ziel := filepath.Join(t.TempDir(), "s.tar.gz")
	m, err := sicherungErstellen(data, ziel, true)
	if err != nil || len(m.Repos) != 1 {
		t.Fatalf("erstellen: %v %+v", err, m)
	}
	if _, err := sicherungAuspacken(ziel, t.TempDir()); err != nil {
		t.Fatalf("prüfen: %v", err)
	}
	// Beschädigte Sicherung wird erkannt.
	kaputt := filepath.Join(t.TempDir(), "k.tar.gz")
	b, _ := os.ReadFile(ziel)
	b[len(b)/2] ^= 0xff
	os.WriteFile(kaputt, b, 0o600)
	if _, err := sicherungAuspacken(kaputt, t.TempDir()); err == nil {
		t.Fatal("beschädigte Sicherung nicht erkannt")
	}
	neu := filepath.Join(t.TempDir(), "neu")
	if _, err := sicherungZurueckspielen(ziel, data); err == nil {
		t.Fatal("Zurückspielen in vollen Ordner erlaubt")
	}
	if _, err := sicherungZurueckspielen(ziel, neu); err != nil {
		t.Fatalf("zurückspielen: %v", err)
	}
	s2, err := newServer(neu)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s2.Close)
	if refs(s2.repoDir("app"))["refs/heads/main"] != sha {
		t.Fatal("main nach dem Zurückspielen falsch")
	}
	p, jobs := letzterLauf(s2, "app", "main")
	if p == nil || p.Status != "success" || jobs["a"].ArtefaktBytes == 0 {
		t.Fatalf("Zustand nach dem Zurückspielen: %+v", p)
	}
	if _, err := os.Stat(s2.artefaktPfad(jobs["a"].ID)); err != nil {
		t.Fatal("Artefakt fehlt nach dem Zurückspielen")
	}
	if _, err := os.Stat(filepath.Join(neu, "repos", "app.git", "hooks", "pre-receive")); err != nil {
		t.Fatal("Schutz-Hook fehlt nach dem Start")
	}
}
