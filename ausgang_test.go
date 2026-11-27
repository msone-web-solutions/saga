package main

import (
	"context"
	"net"
	"testing"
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
