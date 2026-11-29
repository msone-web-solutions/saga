package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSicherungUndWiederherstellung(t *testing.T) {
	data := t.TempDir()
	s, _ := newTestServer(t, data)
	ts := httptest.NewServer(s.handler())
	r := neuerRegieRunner(t, ts.URL, "r1", "", nil)
	sha := pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", "a: { image: alpine:3.22, script: x, artifacts: { paths: [o/] } }\n")
	warteBis(t, "Lauf", func() bool { p, _ := letzterLauf(s, "app", "main"); return p.Status == "success" })
	anfrage(t, "POST", ts.URL+"/api/repos/app/mrs", testToken, `{"branch":"main","title":"x"}`) // abgelehnt (main), egal
	r.stopf()
	ts.Close()
	s.Close()

	ziel := filepath.Join(t.TempDir(), "s.tar.gz")
	m, err := sicherungErstellen(data, ziel, true)
	if err != nil || len(m.Repos) != 1 {
		t.Fatalf("create: %v %+v", err, m)
	}
	if _, err := sicherungAuspacken(ziel, t.TempDir()); err != nil {
		t.Fatalf("verify: %v", err)
	}
	// Beschädigte Sicherung wird erkannt.
	kaputt := filepath.Join(t.TempDir(), "k.tar.gz")
	b, _ := os.ReadFile(ziel)
	b[len(b)/2] ^= 0xff
	os.WriteFile(kaputt, b, 0o600)
	if _, err := sicherungAuspacken(kaputt, t.TempDir()); err == nil {
		t.Fatal("corrupt backup not detected")
	}
	neu := filepath.Join(t.TempDir(), "neu")
	if _, err := sicherungZurueckspielen(ziel, data); err == nil {
		t.Fatal("restore into non-empty directory allowed")
	}
	if _, err := sicherungZurueckspielen(ziel, neu); err != nil {
		t.Fatalf("restore: %v", err)
	}
	s2, err := newServer(neu)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s2.Close)
	if refs(s2.repoDir("app"))["refs/heads/main"] != sha {
		t.Fatal("main wrong after restore")
	}
	p, jobs := letzterLauf(s2, "app", "main")
	if p == nil || p.Status != "success" || jobs["a"].ArtefaktBytes == 0 {
		t.Fatalf("state after restore: %+v", p)
	}
	if _, err := os.Stat(s2.artefaktPfad(jobs["a"].ID)); err != nil {
		t.Fatal("artifact missing after restore")
	}
	if _, err := os.Stat(filepath.Join(neu, "repos", "app.git", "hooks", "pre-receive")); err != nil {
		t.Fatal("protection hook missing after start")
	}
}

// altSicherung baut ein Archiv wie vor der Umstellung auf Englisch: alte Dateinamen
// (nutzer.json, geheimnisse.json), alte Schlüssel im Manifest ("erstellt", "dateien")
// und in den Dateien.
func altSicherung(t *testing.T, pfad string, dateien map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	summen := ""
	for name, inhalt := range dateien {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(inhalt)), Typeflag: tar.TypeReg})
		tw.Write([]byte(inhalt))
		h := sha256.Sum256([]byte(inhalt))
		if summen != "" {
			summen += ","
		}
		summen += `"` + name + `":"` + hex.EncodeToString(h[:]) + `"`
	}
	manifest := `{"version":1,"erstellt":"2026-11-01T10:00:00Z","repos":{},"dateien":{` + summen + `}}`
	tw.WriteHeader(&tar.Header{Name: "manifest.json", Mode: 0o600, Size: int64(len(manifest)), Typeflag: tar.TypeReg})
	tw.Write([]byte(manifest))
	tw.Close()
	gw.Close()
	if err := os.WriteFile(pfad, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Eine Sicherung von vor der Umstellung lässt sich prüfen und zurückspielen; danach
// gelten Benutzer und Tokens mit ihren alten Schlüsseln und Rollen weiter.
func TestSicherungAltesFormat(t *testing.T) {
	archiv := filepath.Join(t.TempDir(), "alt.tar.gz")
	altSicherung(t, archiv, map[string]string{
		"nutzer.json":       `[{"name":"anna","admin":true,"erstellt":"2026-10-01T10:00:00Z","pw_hash":"x","pw_stand":2,"handle":"h","quelle":"","passkeys":[]}]`,
		"tokens.json":       `[{"name":"anna-token","rollen":["lesen","schreiben"],"besitzer":"anna","hash":"abc","erstellt":"2026-10-01T10:00:00Z"}]`,
		"geheimnisse.json":  `[{"repo":"app","name":"DB_PASS","umgebung":"produktion","geschuetzt":true,"wert":"eA==","geaendert":"2026-10-01T10:00:00Z"}]`,
		"papierkorb/x.json": `{}`,
	})
	m, err := sicherungAuspacken(archiv, t.TempDir())
	if err != nil {
		t.Fatalf("verify old backup: %v", err)
	}
	if len(m.Dateien) != 4 || m.Erstellt.IsZero() {
		t.Fatalf("old manifest not read: %+v", m)
	}
	data := filepath.Join(t.TempDir(), "neu")
	if _, err := sicherungZurueckspielen(archiv, data); err != nil {
		t.Fatalf("restore old backup: %v", err)
	}
	l, err := readNutzer(filepath.Join(data, "users.json"))
	if err != nil || len(l) != 1 || l[0].Name != "anna" || !l[0].Admin || l[0].PwStand != 2 || l[0].Erstellt.IsZero() {
		t.Fatalf("users after restore: %v %+v", err, l)
	}
	if _, err := os.Stat(filepath.Join(data, "nutzer.json")); !os.IsNotExist(err) {
		t.Errorf("nutzer.json not renamed to users.json: %v", err)
	}
	toks, err := readTokens(filepath.Join(data, "tokens.json"))
	if err != nil || len(toks) != 1 || !slices.Equal(toks[0].Rollen, []string{"read", "write"}) || toks[0].Besitzer != "anna" {
		t.Fatalf("tokens after restore: %v %+v", err, toks)
	}
	g := neuerGeheimStore(data)
	if l := g.lies(); len(l) != 1 || l[0].Umgebung != "produktion" || !l[0].Geschuetzt || l[0].Wert != "eA==" {
		t.Fatalf("secrets after restore: %+v", l)
	}
	if _, err := os.Stat(filepath.Join(data, "papierkorb", "x.json")); err != nil {
		t.Errorf("old trash folder not restored: %v", err)
	}
}

// Eine Sicherung eines noch nicht umgestellten Datenordners nimmt die alten Dateien mit.
func TestSicherungAlterDatenordner(t *testing.T) {
	data := t.TempDir()
	os.WriteFile(filepath.Join(data, "nutzer.json"), []byte("[]\n"), 0o600)
	os.WriteFile(filepath.Join(data, "geheimnisse.json"), []byte("[]\n"), 0o600)
	os.MkdirAll(filepath.Join(data, "papierkorb"), 0o700)
	os.WriteFile(filepath.Join(data, "papierkorb", "weg.txt"), []byte("x"), 0o600)
	m, err := sicherungErstellen(data, filepath.Join(t.TempDir(), "s.tar.gz"), true)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"nutzer.json", "geheimnisse.json", "papierkorb/weg.txt"} {
		if _, ok := m.Dateien[d]; !ok {
			t.Errorf("%s missing from backup: %v", d, m.Dateien)
		}
	}
}

// Schlüssel der Secrets: SAGA_SECRET_KEY vor SAGA_GEHEIM_SCHLUESSEL; im Ordner
// secret.key, die alte geheim.key nur, solange es secret.key nicht gibt.
func TestGeheimSchluesselPfad(t *testing.T) {
	alt := filepath.Join(t.TempDir(), "alt.key")
	neu := filepath.Join(t.TempDir(), "neu.key")
	t.Setenv("SAGA_GEHEIM_SCHLUESSEL", alt)
	t.Setenv("SAGA_SECRET_KEY", "")
	if p := standardSchluessel(); p != alt {
		t.Errorf("old env var ignored: %s", p)
	}
	t.Setenv("SAGA_SECRET_KEY", neu)
	if p := standardSchluessel(); p != neu {
		t.Errorf("new env var does not win: %s", p)
	}
	ordner := t.TempDir()
	if p := schluesselDatei(ordner); p != filepath.Join(ordner, "secret.key") {
		t.Errorf("default without files: %s", p)
	}
	os.WriteFile(filepath.Join(ordner, "geheim.key"), []byte("x\n"), 0o600)
	if p := schluesselDatei(ordner); p != filepath.Join(ordner, "geheim.key") {
		t.Errorf("existing geheim.key not used: %s", p)
	}
	os.WriteFile(filepath.Join(ordner, "secret.key"), []byte("x\n"), 0o600)
	if p := schluesselDatei(ordner); p != filepath.Join(ordner, "secret.key") {
		t.Errorf("secret.key does not win: %s", p)
	}
}
