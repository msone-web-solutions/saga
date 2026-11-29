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
	req, _ := http.NewRequest("POST", base+"/auth/login", bytes.NewReader([]byte(`{"name":"`+name+`","password":"`+pw+`"}`)))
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
	writeNutzer(filepath.Join(data, "users.json"), []nutzer{{Name: "anna", PwHash: string(hash), Handle: zufall(32), Erstellt: time.Now()}})
	ts := newQaHTTP(t, s)

	for i := 0; i < 5; i++ {
		if c := qaAnmelden(t, ts, "203.0.113.1", "anna", "falsch"); c != 401 {
			t.Fatalf("failed attempt %d: %d", i, c)
		}
	}
	if c := qaAnmelden(t, ts, "203.0.113.1", "anna", "richtiges-passwort"); c != 429 {
		t.Fatalf("attacker address not blocked after 5 failed attempts: %d", c)
	}
	if c := qaAnmelden(t, ts, "198.51.100.7", "ANNA", "falsch"); c != 401 {
		t.Fatalf("anna from another address (upper case) blocked: %d", c)
	}
	if c := qaAnmelden(t, ts, "198.51.100.7", "anna", "richtiges-passwort"); c != 200 {
		t.Fatalf("anna from another address blocked: %d", c)
	}
	// Verteilt: je Adresse 2 Versuche, 50 Adressen.
	for i := 0; i < 25; i++ {
		ip := "192.0.2." + strconv.Itoa(i+1)
		qaAnmelden(t, ts, ip, "anna", "falsch")
		qaAnmelden(t, ts, ip, "anna", "falsch")
	}
	if c := qaAnmelden(t, ts, "198.51.100.99", "anna", "richtiges-passwort"); c != 429 {
		t.Fatalf("distributed guessing (50) does not block: %d", c)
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
		t.Fatalf("block per name: %v / %v (at most 2 min)", rest, rest2)
	}
}

// Persönliches Token eines LDAP-Benutzers, der in Saga keinen Eintrag hat (nie im
// Browser angemeldet): Nach dem Austritt darf es nicht gelten.
func TestQaPersoenlichesTokenLDAPOhneSagaEintrag(t *testing.T) {
	s, ts, c, _ := qaLDAPServer(t)
	tok := tokenDazu(t, s, tokenEintrag{Name: "max-token", Rollen: []string{"read"}, Besitzer: "max"})
	qaLDAPSetzen(c, "max", "weg")
	if code, _ := anfrage(t, "GET", ts.URL+"/api/repos", tok, ""); code != 401 {
		t.Fatalf("token of max after leaving the directory: %d instead of 401", code)
	}
}

// Auch ein Ausfall des Verzeichnisses sperrt das persönliche Token (wie Sitzungen).
func TestQaPersoenlichesTokenLDAPAusfall(t *testing.T) {
	s, ts, c, data := qaLDAPServer(t)
	writeNutzer(filepath.Join(data, "users.json"), []nutzer{{Name: "lena", Quelle: "ldap", Handle: zufall(32), Erstellt: time.Now()}})
	tok := tokenDazu(t, s, tokenEintrag{Name: "lena-token", Rollen: []string{"read"}, Besitzer: "lena"})
	qaLDAPSetzen(c, "lena", "ausfall")
	if code, _ := anfrage(t, "GET", ts.URL+"/api/repos", tok, ""); code != 401 {
		t.Fatalf("token during directory outage: %d", code)
	}
	qaLDAPSetzen(c, "lena", "drin")
	if code, _ := anfrage(t, "GET", ts.URL+"/api/repos", tok, ""); code != 200 {
		t.Fatalf("token back in the directory: %d", code)
	}
	// Maschinen-Token ohne Besitzer bleibt unberührt.
	m := tokenDazu(t, s, tokenEintrag{Name: "machine", Rollen: []string{"read"}, Maschine: true})
	qaLDAPSetzen(c, "lena", "weg")
	if code, _ := anfrage(t, "GET", ts.URL+"/api/repos", m, ""); code != 200 {
		t.Fatalf("machine token: %d", code)
	}
	if code, b := anfrage(t, "GET", ts.URL+"/git/x.git/info/refs?service=git-upload-pack", tok, ""); code != 401 || strings.Contains(b, "lena") {
		t.Fatalf("git with token after leaving: %d", code)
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
	writeNutzer(filepath.Join(s.dataDir, "users.json"), []nutzer{{Name: "anna", Handle: zufall(32), Erstellt: time.Now()}})
	if c, _ := anfrage(t, "POST", ts.URL+"/api/tokens", admin, `{"name":"q1","roles":["read"],"owner":"niemand"}`); c != 422 {
		t.Errorf("read token for unknown user: %d instead of 422", c)
	}
	if c, _ := anfrage(t, "POST", ts.URL+"/api/tokens", admin, `{"name":"q2","roles":["read"],"owner":"anna"}`); c != 200 {
		t.Errorf("read token for anna: %d instead of 200", c)
	}
	if nutzerDa(s.dataDir, "niemand") || !nutzerDa(s.dataDir, "anna") || nutzerDa(s.dataDir, "Anna") {
		t.Error("nutzerDa detects users wrongly")
	}
	if nutzerDa(t.TempDir(), "anna") {
		t.Error("nutzerDa without users.json: user found")
	}
}
