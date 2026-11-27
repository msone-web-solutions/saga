package main

import (
	"context"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestInterneZieleGesperrt(t *testing.T) {
	firma, _ := netzListe("10.20.0.0/16")
	for _, f := range []struct {
		ip      string
		erlaubt []*net.IPNet
		ok      bool
	}{
		{"127.0.0.1", nil, false},
		{"169.254.169.254", nil, false}, // Cloud-Metadaten
		{"10.1.2.3", nil, false},
		{"192.168.1.1", nil, false},
		{"100.64.0.1", nil, false},
		{"::1", nil, false},
		{"fd00::1", nil, false},
		{"::ffff:127.0.0.1", nil, false},
		{"0.0.0.0", nil, false},
		{"140.82.112.3", nil, true}, // öffentlich
		{"10.20.5.5", firma, true},  // ausdrücklich erlaubt
		{"10.21.5.5", firma, false},
	} {
		if got := adresseErlaubtMit(net.ParseIP(f.ip), f.erlaubt); got != f.ok {
			t.Errorf("%s: %v, erwartet %v", f.ip, got, f.ok)
		}
	}
	if _, err := netzListe("kaputt/99"); err == nil {
		t.Error("ungültiges Netz angenommen")
	}
}

func TestGitKonfigEnv(t *testing.T) {
	env := gitKonfigEnv([][2]string{{"a.b", "1"}, {"c.d", "x y"}})
	want := []string{"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=a.b", "GIT_CONFIG_VALUE_0=1", "GIT_CONFIG_KEY_1=c.d", "GIT_CONFIG_VALUE_1=x y"}
	for i := range want {
		if env[i] != want[i] {
			t.Fatalf("%v", env)
		}
	}
}

// Import über HTTP: git verbindet mit genau der geprüften Adresse (curloptResolve);
// interne Ziele außerhalb von -intern-ziele werden abgelehnt.
func TestImportUeberHTTPUndInternGesperrt(t *testing.T) {
	_, ts, admin := adminServer(t)
	pushKonfig(t, ts.URL, "quelle", "main", ".gitlab-ci.yml", "a: { image: alpine:3.22, script: x }\n")
	auftrag := `{"name":"kopie","url":"` + ts.URL + `/git/quelle.git","token":"` + admin + `","benutzer":"x"}`
	if c, b := anfrage(t, "POST", ts.URL+"/api/import", admin, auftrag); c != 200 {
		t.Fatalf("Import über HTTP: %d %s", c, b)
	}
	for _, ziel := range []string{"http://169.254.169.254/latest", "https://10.0.0.1/a.git", "ssh://192.168.1.10/a.git"} {
		if _, err := gitZiel(context.Background(), ziel); err == nil {
			t.Errorf("%s: internes Ziel angenommen", ziel)
		}
		if c, _ := anfrage(t, "POST", ts.URL+"/api/repos/quelle/anbindung/spiegel", admin, `{"url":"`+ziel+`"}`); c != 422 {
			t.Errorf("Spiegel auf %s: %d statt 422", ziel, c)
		}
	}
}

// Wer von einer Adresse aus ein fremdes Konto falsch anmeldet, sperrt es nicht für andere Adressen.
func TestFehlversucheSperrenKeinFremdesKonto(t *testing.T) {
	a := &anmeldeDienst{fehler: map[string]*fehlversuch{}}
	angreifer := []string{"ip:1.1.1.1", "nameip:anna|1.1.1.1", "name:anna"}
	for i := 0; i < 10; i++ {
		a.fehlschlag(angreifer...)
	}
	if a.gesperrt(angreifer...) == 0 {
		t.Fatal("Angreifer-Adresse nicht gesperrt")
	}
	if d := a.gesperrt("ip:2.2.2.2", "nameip:anna|2.2.2.2", "name:anna"); d != 0 {
		t.Fatalf("anna von anderer Adresse gesperrt: %v", d)
	}
	// Verteilt: 50 Fehlversuche je Name sperren kurz, höchstens 2 Minuten.
	for i := 0; i < 50; i++ {
		ip := "10.0.0." + strconv.Itoa(i)
		a.fehlschlag("ip:"+ip, "nameip:anna|"+ip, "name:anna")
	}
	if d := a.gesperrt("name:anna"); d == 0 || d > 2*time.Minute {
		t.Fatalf("verteiltes Raten: Sperre %v", d)
	}
}

// Persönliches Token eines Verzeichnis-Benutzers: gilt nicht mehr nach dem Austritt.
func TestPersoenlichesTokenEndetMitLDAPAustritt(t *testing.T) {
	_, ts, c, data := qaLDAPServer(t)
	writeNutzer(filepath.Join(data, "nutzer.json"), []nutzer{{Name: "lena", Quelle: "ldap", Handle: zufall(32), Erstellt: time.Now()}})
	tok := neuesToken()
	l, _ := readTokens(filepath.Join(data, "tokens.json"))
	writeTokens(filepath.Join(data, "tokens.json"), append(l, tokenEintrag{Name: "lena-token", Rollen: []string{"lesen"}, Hash: tokenHash(tok), Besitzer: "lena"}))
	setze := func(ok bool) {
		c.mu.Lock()
		c.gemerkt = map[string]ldapMerker{"lena": {ok, time.Now()}}
		c.mu.Unlock()
	}
	setze(true)
	if code, _ := anfrage(t, "GET", ts.URL+"/api/repos", tok, ""); code != 200 {
		t.Fatalf("Token im Verzeichnis: %d", code)
	}
	setze(false)
	if code, _ := anfrage(t, "GET", ts.URL+"/api/repos", tok, ""); code != 401 {
		t.Fatalf("Token nach Austritt: %d", code)
	}
}

func TestAusgangSperreEnthaeltZusatz(t *testing.T) {
	alt := ausgangZusatz
	t.Cleanup(func() { ausgangZusatz = alt })
	ausgangZusatz = []string{"9.9.9.0/24", "1.1.1.1/32", "1.1.1.1/32"}
	s := ausgangSperre()
	if !strings.Contains(s, "9.9.9.0/24") || strings.Count(s, "1.1.1.1/32") != 1 {
		t.Fatalf("Sperre: %q", s)
	}
	for _, f := range strings.Fields(s) {
		if ip := net.ParseIP(f); ip != nil && !adresseErlaubtMit(ip, nil) {
			t.Fatalf("private Adresse in der Zusatzliste (die sperrt der Proxy ohnehin): %s", f)
		}
	}
}

// Ein persönliches Token, dessen Benutzer es nicht mehr gibt, gilt nicht.
func TestPersoenlichesTokenOhneBenutzer(t *testing.T) {
	_, ts, _, data := qaLDAPServer(t)
	tok := neuesToken()
	l, _ := readTokens(filepath.Join(data, "tokens.json"))
	writeTokens(filepath.Join(data, "tokens.json"), append(l, tokenEintrag{Name: "weg-token", Rollen: []string{"lesen"}, Hash: tokenHash(tok), Besitzer: "gibtsnicht"}))
	if code, _ := anfrage(t, "GET", ts.URL+"/api/repos", tok, ""); code != 401 {
		t.Fatalf("Token ohne Benutzer: %d", code)
	}
}

func TestGitOhneProxyUmgebung(t *testing.T) {
	env := ohneProxyUmgebung([]string{"PATH=/bin", "HTTPS_PROXY=http://p:1", "http_proxy=x", "GIT_SSH_COMMAND=evil", "HOME=/h"})
	if strings.Join(env, " ") != "PATH=/bin HOME=/h" {
		t.Fatalf("%v", env)
	}
}
