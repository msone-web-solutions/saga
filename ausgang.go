package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Schutz gegen SSRF: Webhooks, Spiegel und Import sprechen Adressen an, die ein
// Admin einträgt. Interne Ziele (Loopback, private Netze, Link-Local mit den
// Cloud-Metadaten, CGNAT …) sind gesperrt, außer sie stehen in -intern-ziele
// (z. B. das interne GitLab der Firma). Geprüft wird beim Verbinden – nach der
// Namensauflösung, damit DNS-Rebinding nichts nützt.

// interneZiele: ausdrücklich erlaubte interne Netze (beim Start gesetzt).
var interneZiele []*net.IPNet

var gesperrteNetze = func() []*net.IPNet {
	var n []*net.IPNet
	for _, c := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
		"192.0.0.0/24", "192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/4", "240.0.0.0/4",
		"::/128", "::1/128", "fc00::/7", "fe80::/10", "ff00::/8", "64:ff9b::/96",
	} {
		_, x, _ := net.ParseCIDR(c)
		n = append(n, x)
	}
	return n
}()

func netzListe(s string) ([]*net.IPNet, error) {
	var out []*net.IPNet
	for _, c := range strings.Split(s, ",") {
		if c = strings.TrimSpace(c); c == "" {
			continue
		}
		if !strings.Contains(c, "/") {
			if strings.Contains(c, ":") {
				c += "/128"
			} else {
				c += "/32"
			}
		}
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

// adresseErlaubt: Darf Saga diese Adresse von sich aus ansprechen?
func adresseErlaubt(ip net.IP) bool { return adresseErlaubtMit(ip, interneZiele) }

func adresseErlaubtMit(ip net.IP, erlaubt []*net.IPNet) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	for _, n := range erlaubt {
		if n.Contains(ip) {
			return true
		}
	}
	for _, n := range gesperrteNetze {
		if n.Contains(ip) {
			return false
		}
	}
	return true
}

func pruefeVerbindung(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if !adresseErlaubt(net.ParseIP(host)) {
		return fmt.Errorf("Ziel %s ist intern und nicht in -intern-ziele erlaubt", host)
	}
	return nil
}

// webhookClient: für Webhooks und die GitLab-API beim Import – ohne Proxy aus der
// Umgebung, ohne Weiterleitungen, Ziel beim Verbinden geprüft.
var webhookClient = &http.Client{
	Timeout:       10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport: &http.Transport{
		Proxy:               nil,
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second, Control: pruefeVerbindung}).DialContext,
		TLSHandshakeTimeout: 5 * time.Second,
		MaxIdleConns:        10,
		IdleConnTimeout:     30 * time.Second,
	},
}

// gitZiel prüft das Ziel eines git-Aufrufs (Spiegel, Import) und liefert
// Konfiguration, die git auf genau die geprüfte Adresse festlegt.
func gitZiel(ctx context.Context, roh string) ([][2]string, error) {
	u, err := url.Parse(roh)
	if err != nil {
		return nil, err
	}
	switch u.Scheme {
	case "file":
		if spiegelDateiErlaubt {
			return nil, nil
		}
		return nil, fmt.Errorf("file:// nicht erlaubt")
	case "http", "https", "ssh":
	default:
		return nil, fmt.Errorf("Schema %s nicht erlaubt", u.Scheme)
	}
	host := u.Hostname()
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("%s lässt sich nicht auflösen", host)
	}
	for _, ip := range ips {
		if !adresseErlaubt(ip) {
			return nil, fmt.Errorf("Ziel %s (%s) ist intern und nicht in -intern-ziele erlaubt", host, ip)
		}
	}
	// Kein Proxy (sonst verbände der Proxy, nicht die geprüfte Adresse), keine Weiterleitungen.
	konf := [][2]string{{"http.followRedirects", "false"}, {"http.proxy", ""}, {"protocol.allow", "never"},
		{"protocol.https.allow", "always"}, {"protocol.http.allow", "always"}, {"protocol.ssh.allow", "always"}}
	if u.Scheme == "ssh" {
		// ssh verbindet mit der geprüften Adresse; der Host-Schlüssel gilt weiter für den Namen.
		ip := ips[0].String()
		konf = append(konf, [2]string{"core.sshCommand", "ssh -o HostName=" + ip + " -o HostKeyAlias=" + host})
		if !hostName.MatchString(host) {
			return nil, fmt.Errorf("Host %q ungültig", host)
		}
	}
	if u.Scheme == "http" || u.Scheme == "https" {
		port := u.Port()
		if port == "" {
			port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
		}
		ip := ips[0].String()
		if strings.Contains(ip, ":") {
			ip = "[" + ip + "]"
		}
		// curl verbindet genau mit der geprüften Adresse (kein zweites Auflösen).
		konf = append(konf, [2]string{"http.curloptResolve", host + ":" + port + ":" + ip})
	}
	return konf, nil
}

// ohneProxyUmgebung: git für Spiegel und Import ohne Proxy-Variablen des Servers.
func ohneProxyUmgebung(env []string) []string {
	return slices.DeleteFunc(env, func(e string) bool {
		k, _, _ := strings.Cut(e, "=")
		k = strings.ToLower(k)
		return k == "http_proxy" || k == "https_proxy" || k == "all_proxy" || k == "no_proxy" || k == "git_proxy_command" || k == "git_ssh_command" || k == "git_ssh"
	})
}

// hostName: Erlaubnisliste für Host-Namen, die in core.sshCommand landen.
var hostName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,252}[A-Za-z0-9])?$|^[0-9a-fA-F:.]+$`)

// gitKonfigEnv: Konfiguration für git über GIT_CONFIG_* (nie in der Befehlszeile).
func gitKonfigEnv(paare [][2]string) []string {
	env := []string{"GIT_CONFIG_COUNT=" + strconv.Itoa(len(paare))}
	for i, p := range paare {
		n := strconv.Itoa(i)
		env = append(env, "GIT_CONFIG_KEY_"+n+"="+p[0], "GIT_CONFIG_VALUE_"+n+"="+p[1])
	}
	return env
}
