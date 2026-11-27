package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// QA #863: Fehlversuche je Name und Adresse, persönliche Tokens von LDAP-Benutzern.

func qaAnmelden(t *testing.T, base, ip, name, pw string) int {
	t.Helper()
	req, _ := http.NewRequest("POST", base+"/auth/anmelden", bytes.NewReader([]byte(`{"name":"`+name+`","passwort":"`+pw+`"}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", ip) // Testserver auf Loopback gilt als Proxy
	resp, err := (&http.Client{Transport: http.DefaultTransport}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// Über HTTP: 5 Fehlversuche von A sperren anna nicht für B; verteilt (50) sperrt
// kurz (höchstens 2 Minuten) – auch nach vielen weiteren Versuchen.
func TestQaFehlversucheUeberHTTP(t *testing.T) {
	data := t.TempDir()
	s, err := newTestServer(t, data)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("richtiges-passwort"), bcrypt.MinCost)
	writeNutzer(filepath.Join(data, "nutzer.json"), []nutzer{{Name: "anna", PwHash: string(hash), Handle: zufall(32), Erstellt: time.Now()}})
	ts := newQaHTTP(t, s)

	for i := 0; i < 5; i++ {
		if c := qaAnmelden(t, ts, "203.0.113.1", "anna", "falsch"); c != 401 {
			t.Fatalf("Fehlversuch %d: %d", i, c)
		}
	}
	if c := qaAnmelden(t, ts, "203.0.113.1", "anna", "richtiges-passwort"); c != 429 {
		t.Fatalf("Angreifer-Adresse nach 5 Fehlversuchen nicht gesperrt: %d", c)
	}
	if c := qaAnmelden(t, ts, "198.51.100.7", "ANNA", "falsch"); c != 401 {
		t.Fatalf("anna von anderer Adresse (Großschreibung) gesperrt: %d", c)
	}
	if c := qaAnmelden(t, ts, "198.51.100.7", "anna", "richtiges-passwort"); c != 200 {
		t.Fatalf("anna von anderer Adresse gesperrt: %d", c)
	}
	// Verteilt: je Adresse 2 Versuche, 50 Adressen.
	for i := 0; i < 25; i++ {
		ip := "192.0.2." + strconv.Itoa(i+1)
		qaAnmelden(t, ts, ip, "anna", "falsch")
		qaAnmelden(t, ts, ip, "anna", "falsch")
	}
	if c := qaAnmelden(t, ts, "198.51.100.99", "anna", "richtiges-passwort"); c != 429 {
		t.Fatalf("verteiltes Raten (50) sperrt nicht: %d", c)
	}
	s.konten.mu.Lock()
	f := s.konten.fehler["name:anna"]
	rest := time.Until(f.bis)
	// Weitere Fehlversuche (ohne Prüfung der Sperre) verlängern nicht über 2 Minuten.
	s.konten.mu.Unlock()
	for i := 0; i < 100; i++ {
		s.konten.fehlschlag("name:anna")
	}
	s.konten.mu.Lock()
	rest2 := time.Until(s.konten.fehler["name:anna"].bis)
	s.konten.mu.Unlock()
	if rest <= 0 || rest > 2*time.Minute || rest2 > 2*time.Minute {
		t.Fatalf("Sperre je Name: %v / %v (höchstens 2 min)", rest, rest2)
	}
}

// Persönliches Token eines LDAP-Benutzers, der in Saga keinen Eintrag hat (nie im
// Browser angemeldet): Nach dem Austritt darf es nicht gelten.
func TestQaPersoenlichesTokenLDAPOhneSagaEintrag(t *testing.T) {
	s, ts, c, _ := qaLDAPServer(t)
	tok := tokenDazu(t, s, tokenEintrag{Name: "max-token", Rollen: []string{"lesen"}, Besitzer: "max"})
	qaLDAPSetzen(c, "max", "weg")
	if code, _ := anfrage(t, "GET", ts.URL+"/api/repos", tok, ""); code != 401 {
		t.Fatalf("Token von max nach Austritt aus dem Verzeichnis: %d statt 401", code)
	}
}

// Auch ein Ausfall des Verzeichnisses sperrt das persönliche Token (wie Sitzungen).
func TestQaPersoenlichesTokenLDAPAusfall(t *testing.T) {
	s, ts, c, data := qaLDAPServer(t)
	writeNutzer(filepath.Join(data, "nutzer.json"), []nutzer{{Name: "lena", Quelle: "ldap", Handle: zufall(32), Erstellt: time.Now()}})
	tok := tokenDazu(t, s, tokenEintrag{Name: "lena-token", Rollen: []string{"lesen"}, Besitzer: "lena"})
	qaLDAPSetzen(c, "lena", "ausfall")
	if code, _ := anfrage(t, "GET", ts.URL+"/api/repos", tok, ""); code != 401 {
		t.Fatalf("Token bei Verzeichnis-Ausfall: %d", code)
	}
	qaLDAPSetzen(c, "lena", "drin")
	if code, _ := anfrage(t, "GET", ts.URL+"/api/repos", tok, ""); code != 200 {
		t.Fatalf("Token wieder im Verzeichnis: %d", code)
	}
	// Maschinen-Token ohne Besitzer bleibt unberührt.
	m := tokenDazu(t, s, tokenEintrag{Name: "maschine", Rollen: []string{"lesen"}, Maschine: true})
	qaLDAPSetzen(c, "lena", "weg")
	if code, _ := anfrage(t, "GET", ts.URL+"/api/repos", m, ""); code != 200 {
		t.Fatalf("Maschinen-Token: %d", code)
	}
	if code, b := anfrage(t, "GET", ts.URL+"/git/x.git/info/refs?service=git-upload-pack", tok, ""); code != 401 || strings.Contains(b, "lena") {
		t.Fatalf("git mit Token nach Austritt: %d", code)
	}
}

func newQaHTTP(t *testing.T, s *Server) string {
	t.Helper()
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	return ts.URL
}

// Nach-QA #863: Persönliche Tokens nur für bestehende Benutzer (API und CLI-Prüfung).
func TestQaTokenNurFuerBestehendeBenutzer(t *testing.T) {
	s, ts, admin := adminServer(t)
	writeNutzer(filepath.Join(s.dataDir, "nutzer.json"), []nutzer{{Name: "anna", Handle: zufall(32), Erstellt: time.Now()}})
	if c, _ := anfrage(t, "POST", ts.URL+"/api/tokens", admin, `{"name":"q1","rollen":["lesen"],"besitzer":"niemand"}`); c != 422 {
		t.Errorf("Lese-Token für unbekannten Benutzer: %d statt 422", c)
	}
	if c, _ := anfrage(t, "POST", ts.URL+"/api/tokens", admin, `{"name":"q2","rollen":["lesen"],"besitzer":"anna"}`); c != 200 {
		t.Errorf("Lese-Token für anna: %d statt 200", c)
	}
	if nutzerDa(s.dataDir, "niemand") || !nutzerDa(s.dataDir, "anna") || nutzerDa(s.dataDir, "Anna") {
		t.Error("nutzerDa erkennt Benutzer falsch")
	}
	if nutzerDa(t.TempDir(), "anna") {
		t.Error("nutzerDa ohne nutzer.json: Benutzer gefunden")
	}
}
