package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
)

// QA #863: SSRF-Schutz für Webhooks, Spiegel und Import.

// qaOhneInterneZiele: wie ein Server ohne -intern-ziele (die Suite erlaubt sonst Loopback).
func qaOhneInterneZiele(t *testing.T) {
	alt := interneZiele
	interneZiele = nil
	t.Cleanup(func() { interneZiele = alt })
}

func TestQaInterneAdressenTabelle(t *testing.T) {
	for ip, ok := range map[string]bool{
		"127.0.0.1": false, "127.255.255.254": false, "0.0.0.0": false, "10.255.255.255": false,
		"172.16.0.1": false, "172.31.255.255": false, "192.168.0.1": false, "169.254.169.254": false,
		"100.64.0.1": false, "100.127.255.255": false, "198.18.0.1": false, "224.0.0.1": false,
		"255.255.255.255": false, "192.0.0.170": false,
		"::": false, "::1": false, "fc00::1": false, "fd12:3456::1": false, "fe80::1": false, "ff02::1": false,
		"::ffff:169.254.169.254": false, "::ffff:10.0.0.1": false, "64:ff9b::a9fe:a9fe": false,
		// öffentlich
		"8.8.8.8": true, "172.32.0.1": true, "100.128.0.1": true, "2606:4700:4700::1111": true,
	} {
		if got := adresseErlaubtMit(net.ParseIP(ip), nil); got != ok {
			t.Errorf("%s: erlaubt=%v, erwartet %v", ip, got, ok)
		}
	}
	if adresseErlaubtMit(nil, nil) {
		t.Error("nil-Adresse erlaubt")
	}
}

// Ohne -intern-ziele: Webhook, Spiegel und Import auf Loopback werden abgelehnt,
// auch über einen Namen (localhost); die Zustellung prüft beim Verbinden.
func TestQaSSRFOhneInterneZiele(t *testing.T) {
	_, ts, admin := adminServer(t)
	pushKonfig(t, ts.URL, "quelle", "main", ".gitlab-ci.yml", "a: { image: alpine:3.22, script: x }\n")
	var treffer atomic.Int32
	ziel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { treffer.Add(1) }))
	t.Cleanup(ziel.Close)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(ziel.URL, "http://"))
	qaOhneInterneZiele(t)

	for _, u := range []string{"https://127.0.0.1:" + port + "/x", "https://localhost:" + port + "/x", "https://169.254.169.254/latest/meta-data", "https://[::1]:" + port + "/x"} {
		if c, b := anfrage(t, "POST", ts.URL+"/api/repos/quelle/anbindung/webhooks", admin, `{"url":"`+u+`"}`); c != 422 {
			t.Errorf("Webhook auf %s: %d %s", u, c, b)
		}
		if c, b := anfrage(t, "POST", ts.URL+"/api/repos/quelle/anbindung/spiegel", admin, `{"url":"`+u+`"}`); c != 422 {
			t.Errorf("Spiegel auf %s: %d %s", u, c, b)
		}
	}
	auftrag := `{"name":"kopie","url":"` + ts.URL + `/git/quelle.git","token":"` + admin + `","benutzer":"x"}`
	if c, b := anfrage(t, "POST", ts.URL+"/api/import", admin, auftrag); c == 200 {
		t.Fatalf("Import von Loopback ohne -intern-ziele angenommen: %s", b)
	}
	// Zustellung: Verbindung zu Loopback scheitert beim Verbinden (DNS-Rebinding nützt nichts).
	resp, err := webhookClient.Get(ziel.URL)
	if err == nil {
		resp.Body.Close()
		t.Fatal("webhookClient verbindet zu 127.0.0.1")
	}
	if treffer.Load() != 0 {
		t.Fatalf("Ziel wurde %d-mal erreicht", treffer.Load())
	}
	// Mit -intern-ziele für genau dieses Netz geht es wieder.
	interneZiele, _ = netzListe("127.0.0.1")
	resp, err = webhookClient.Get(ziel.URL)
	if err != nil {
		t.Fatalf("mit -intern-ziele 127.0.0.1: %v", err)
	}
	resp.Body.Close()
	webhookClient.CloseIdleConnections() // sonst nutzt der Client die offene Verbindung weiter
	interneZiele, _ = netzListe("127.0.0.2/32")
	if resp, err := webhookClient.Get(ziel.URL); err == nil {
		resp.Body.Close()
		t.Fatal("-intern-ziele 127.0.0.2 erlaubt 127.0.0.1")
	}
}

// git hält sich an die geprüfte Adresse (http.curloptResolve): Ein Name, der sonst
// gar nicht auflöst, landet bei genau der festgelegten Adresse; Weiterleitungen folgt git nicht.
func TestQaGitZielFestgenagelt(t *testing.T) {
	var pfade atomic.Value
	pfade.Store("")
	ziel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pfade.Store(pfade.Load().(string) + r.Host + r.URL.Path + "\n")
		if strings.HasPrefix(r.URL.Path, "/umleiten") {
			http.Redirect(w, r, "http://127.0.0.1:1/woanders", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(ziel.Close)
	u, _ := url.Parse(ziel.URL)
	name := "saga-qa-rebind.invalid:" + u.Port()
	konf := [][2]string{{"http.followRedirects", "false"}, {"http.curloptResolve", name + ":127.0.0.1"}}
	c := exec.Command("git", "ls-remote", "http://"+name+"/umleiten/x.git")
	c.Env = append(append(c.Environ(), "GIT_TERMINAL_PROMPT=0"), gitKonfigEnv(konf)...)
	c.CombinedOutput()
	if got := pfade.Load().(string); !strings.Contains(got, "saga-qa-rebind.invalid") {
		t.Fatalf("git hat curloptResolve nicht beachtet: %q", got)
	}
	if got := pfade.Load().(string); strings.Contains(got, "/woanders") {
		t.Fatalf("git ist der Weiterleitung gefolgt: %q", got)
	}
	// gitZiel nagelt http(s) fest, nicht ssh; file:// und fremde Schemata sind gesperrt.
	k, err := gitZiel(context.Background(), ziel.URL+"/x.git")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(gitKonfigEnv(k), " "), "http.curloptResolve") {
		t.Fatalf("keine Festlegung: %v", k)
	}
	for _, roh := range []string{"file:///etc/passwd", "ext::sh -c id", "git://127.0.0.1/x", "ftp://example.org/x"} {
		if _, err := gitZiel(context.Background(), roh); err == nil && !spiegelDateiErlaubt {
			t.Errorf("%s angenommen", roh)
		}
	}
}

// Nach-QA #863: Import auf ein internes Ziel scheitert schon an der Eingabe (422),
// ohne dass ein Repo-Ordner entsteht – auch über ssh, IPv4-in-IPv6 und Oktal-Schreibweise.
func TestQaImportInternesZielGibt422(t *testing.T) {
	s, ts, admin := adminServer(t)
	qaOhneInterneZiele(t)
	for _, u := range []string{
		"https://169.254.169.254/latest/meta-data",
		"ssh://git@169.254.169.254/x.git",
		"https://[::ffff:169.254.169.254]/x",
		"https://0251.0376.0251.0376/x",
		"https://localhost/x",
	} {
		if c, b := anfrage(t, "POST", ts.URL+"/api/import", admin, `{"name":"imp","url":"`+u+`"}`); c != 422 {
			t.Errorf("Import von %s: %d %s", u, c, b)
		}
	}
	if _, err := os.Stat(s.repoDir("imp")); err == nil {
		t.Fatal("Repo-Ordner trotz Ablehnung angelegt")
	}
}

// ssh-Host in core.sshCommand: nur Namen und Adressen, keine Shell-Zeichen.
func TestQaSSHHostErlaubnisliste(t *testing.T) {
	for h, ok := range map[string]bool{
		"git.example.com": true, "a": true, "10.0.0.1": true, "2001:db8::1": true,
		"a&b": false, "a(b)": false, "a<b": false, "a|b": false, "-oProxyCommand=x": false,
		"a b": false, "a;b": false, "": false, "a\nb": false,
	} {
		if hostName.MatchString(h) != ok {
			t.Errorf("hostName(%q) = %v, erwartet %v", h, !ok, ok)
		}
	}
}
