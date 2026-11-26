package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// browser ist ein Client ohne Token, mit Cookies – wie die Weboberfläche.
type browser struct {
	t    *testing.T
	base string
	c    *http.Client
	csrf string
}

func neuerBrowser(t *testing.T, base string) *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{t: t, base: base, c: &http.Client{Jar: jar, Transport: http.DefaultTransport}}
}

func (b *browser) tun(methode, pfad string, daten any, kopf map[string]string) (int, map[string]any, http.Header) {
	b.t.Helper()
	var body io.Reader
	if daten != nil {
		j, _ := json.Marshal(daten)
		body = bytes.NewReader(j)
	}
	req, _ := http.NewRequest(methode, b.base+pfad, body)
	if daten != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if b.csrf != "" {
		req.Header.Set("X-Saga-CSRF", b.csrf)
	}
	for k, v := range kopf {
		req.Header.Set(k, v)
	}
	resp, err := b.c.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	json.Unmarshal(raw, &m)
	if m != nil {
		if c, ok := m["csrf"].(string); ok {
			b.csrf = c
		}
	}
	return resp.StatusCode, m, resp.Header
}

// testKonto legt einen Benutzer mit Einrichtungsschlüssel an und gibt den Schlüssel zurück.
func testKonto(t *testing.T, data, name string) string {
	t.Helper()
	k := zufall(32)
	l, _ := readNutzer(filepath.Join(data, "nutzer.json"))
	l = append(l, nutzer{Name: name, Erstellt: time.Now(), Handle: zufall(32), EinrichtSHA: sha(k), EinrichtBis: time.Now().Add(time.Hour)})
	if err := writeNutzer(filepath.Join(data, "nutzer.json"), l); err != nil {
		t.Fatal(err)
	}
	return k
}

func testOberflaeche(t *testing.T) (string, string) {
	t.Helper()
	data := t.TempDir()
	s, err := newTestServer(t, data)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	return ts.URL, data
}

func TestOberflaecheOhneAnmeldungNurHuelle(t *testing.T) {
	base, _ := testOberflaeche(t)
	b := neuerBrowser(t, base)
	for _, p := range []string{"/", "/repos/x", "/anmelden"} {
		code, _, h := b.tun("GET", p, nil, nil)
		if code != 200 || !strings.Contains(h.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Fatalf("%s: %d, CSP %q", p, code, h.Get("Content-Security-Policy"))
		}
	}
	code, _, h := b.tun("GET", "/api/repos", nil, nil)
	if code != 401 || h.Get("WWW-Authenticate") != "" {
		t.Fatalf("API ohne Sitzung: %d, Basic-Aufforderung %q (würde im Browser einen Dialog öffnen)", code, h.Get("WWW-Authenticate"))
	}
	if code, _, _ := b.tun("GET", "/auth/ich", nil, nil); code != 401 {
		t.Fatalf("/auth/ich ohne Sitzung: %d", code)
	}
}

func TestEinrichtenAnmeldenUndCSRF(t *testing.T) {
	base, data := testOberflaeche(t)
	k := testKonto(t, data, "marcel")
	b := neuerBrowser(t, base)

	if code, _, _ := b.tun("POST", "/auth/einrichten", map[string]string{"schluessel": k, "passwort": "kurz"}, nil); code != 422 {
		t.Fatalf("zu kurzes Passwort angenommen: %d", code)
	}
	code, m, _ := b.tun("POST", "/auth/einrichten", map[string]string{"schluessel": k, "passwort": "ein-langes-passwort"}, nil)
	if code != 200 || m["user"].(map[string]any)["name"] != "marcel" {
		t.Fatalf("einrichten: %d %v", code, m)
	}
	// Der Link gilt nur einmal.
	if code, _, _ := neuerBrowser(t, base).tun("POST", "/auth/einrichten", map[string]string{"schluessel": k, "passwort": "noch-ein-passwort"}, nil); code != 401 {
		t.Fatalf("Einrichtungslink zweimal benutzbar: %d", code)
	}
	if code, _, _ := b.tun("GET", "/api/repos", nil, nil); code != 200 {
		t.Fatalf("API mit Sitzung: %d", code)
	}
	// Schreibender API-Aufruf ohne CSRF-Token: abgelehnt, mit Token: zur API durchgelassen.
	csrf := b.csrf
	b.csrf = ""
	if code, _, _ := b.tun("POST", "/api/repos/x/land", map[string]string{"branch": "a"}, nil); code != 403 {
		t.Fatalf("POST ohne CSRF: %d", code)
	}
	b.csrf = csrf
	if code, _, _ := b.tun("POST", "/api/repos/x/land", map[string]string{"branch": "a"}, nil); code == 403 || code == 401 {
		t.Fatalf("POST mit CSRF abgewiesen: %d", code)
	}
	// Runner- und Git-Pfade nie mit einer Browser-Sitzung.
	if code, _, _ := b.tun("GET", "/runner/connect?name=x&slots=1", nil, nil); code != 403 {
		t.Fatalf("Runner mit Sitzung: %d", code)
	}
	if code, _, _ := b.tun("GET", "/git/x.git/info/refs?service=git-upload-pack", nil, nil); code != 403 {
		t.Fatalf("Git mit Sitzung: %d", code)
	}
	// Fremder Ursprung beim Anmelden.
	if code, _, _ := neuerBrowser(t, base).tun("POST", "/auth/anmelden", map[string]string{"name": "marcel", "passwort": "ein-langes-passwort"},
		map[string]string{"Origin": "https://boese.example"}); code != 403 {
		t.Fatalf("Anmeldung von fremdem Ursprung: %d", code)
	}
	// Abmelden beendet die Sitzung.
	if code, _, _ := b.tun("POST", "/auth/abmelden", nil, nil); code != 204 {
		t.Fatalf("abmelden: %d", code)
	}
	if code, _, _ := b.tun("GET", "/api/repos", nil, nil); code != 401 {
		t.Fatalf("API nach Abmelden: %d", code)
	}
}

func TestPasswortwechselBeendetAndereSitzungen(t *testing.T) {
	base, data := testOberflaeche(t)
	k := testKonto(t, data, "anna")
	a := neuerBrowser(t, base)
	a.tun("POST", "/auth/einrichten", map[string]string{"schluessel": k, "passwort": "erstes-passwort-1"}, nil)
	b := neuerBrowser(t, base)
	if code, _, _ := b.tun("POST", "/auth/anmelden", map[string]string{"name": "anna", "passwort": "erstes-passwort-1"}, nil); code != 200 {
		t.Fatalf("zweite Anmeldung: %d", code)
	}
	if code, _, _ := a.tun("POST", "/auth/passwort", map[string]string{"alt": "erstes-passwort-1", "neu": "zweites-passwort-2"}, nil); code != 204 {
		t.Fatalf("Passwort ändern: %d", code)
	}
	if code, _, _ := a.tun("GET", "/api/repos", nil, nil); code != 200 {
		t.Fatalf("eigene Sitzung nach Wechsel: %d", code)
	}
	if code, _, _ := b.tun("GET", "/api/repos", nil, nil); code != 401 {
		t.Fatalf("andere Sitzung lebt nach Passwortwechsel weiter: %d", code)
	}
	if code, _, _ := neuerBrowser(t, base).tun("POST", "/auth/anmelden", map[string]string{"name": "anna", "passwort": "erstes-passwort-1"}, nil); code != 401 {
		t.Fatalf("altes Passwort gilt noch: %d", code)
	}
}

func TestFehlversucheSperren(t *testing.T) {
	base, data := testOberflaeche(t)
	k := testKonto(t, data, "bob")
	neuerBrowser(t, base).tun("POST", "/auth/einrichten", map[string]string{"schluessel": k, "passwort": "richtiges-passwort"}, nil)
	b := neuerBrowser(t, base)
	for i := 0; i < 5; i++ {
		if code, _, _ := b.tun("POST", "/auth/anmelden", map[string]string{"name": "bob", "passwort": "falsch"}, nil); code != 401 {
			t.Fatalf("Fehlversuch %d: %d", i+1, code)
		}
	}
	if code, _, _ := b.tun("POST", "/auth/anmelden", map[string]string{"name": "bob", "passwort": "richtiges-passwort"}, nil); code != 429 {
		t.Fatalf("nach 5 Fehlversuchen nicht gesperrt: %d", code)
	}
	// Unbekannte Namen verraten sich nicht.
	_, m, _ := neuerBrowser(t, base).tun("POST", "/auth/anmelden", map[string]string{"name": "gibtsnicht", "passwort": "egal-egal-egal"}, nil)
	if m["fehler"] != "Benutzername oder Passwort stimmt nicht." {
		t.Fatalf("Meldung für unbekannten Namen: %v", m)
	}
}

func TestSitzungUeberstehtNeustartUndEndetMitLoeschen(t *testing.T) {
	data := t.TempDir()
	s1, _ := newTestServer(t, data)
	ts1 := httptest.NewServer(s1.handler())
	k := testKonto(t, data, "carla")
	b := neuerBrowser(t, ts1.URL)
	b.tun("POST", "/auth/einrichten", map[string]string{"schluessel": k, "passwort": "carlas-passwort-1"}, nil)
	ts1.Close()
	s1.Close()

	s2, _ := newServer(data)
	t.Cleanup(s2.Close)
	ts2 := httptest.NewServer(s2.handler())
	defer ts2.Close()
	u1, _ := http.NewRequest("GET", ts1.URL, nil)
	b2 := neuerBrowser(t, ts2.URL)
	u2, _ := http.NewRequest("GET", ts2.URL, nil)
	b2.c.Jar.SetCookies(u2.URL, b.c.Jar.Cookies(u1.URL))
	if code, _, _ := b2.tun("GET", "/api/repos", nil, nil); code != 200 {
		t.Fatalf("Sitzung nach Neustart: %d", code)
	}
	writeNutzer(filepath.Join(data, "nutzer.json"), nil) // Benutzer gelöscht (wie saga nutzer loeschen)
	time.Sleep(10 * time.Millisecond)
	if code, _, _ := b2.tun("GET", "/api/repos", nil, nil); code != 401 {
		t.Fatalf("Sitzung eines gelöschten Benutzers gilt noch: %d", code)
	}
}

// Beim Herunterfahren schließt der Server s.halt – der Kanal muss existieren,
// sonst endet jeder Neustart mit „close of nil channel“, bevor der Zustand gespeichert ist.
func TestHerunterfahrenOhnePanik(t *testing.T) {
	s, err := newTestServer(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if s.halt == nil {
		t.Fatal("halt ist nil")
	}
	s.haltOnce.Do(func() { close(s.halt) })
}
