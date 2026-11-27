package main

import (
	"bufio"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSMTP: minimaler SMTP-Server auf 127.0.0.1 (ohne STARTTLS – für Loopback erlaubt).
type fakeSMTP struct {
	mu    sync.Mutex
	mails []string
	an    [][]string
}

func startFakeSMTP(t *testing.T) (string, *fakeSMTP) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	f := &fakeSMTP{}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go f.bedienen(c)
		}
	}()
	return l.Addr().String(), f
}

func (f *fakeSMTP) bedienen(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	schreib := func(s string) { c.Write([]byte(s + "\r\n")) }
	schreib("220 fake")
	var an []string
	for {
		zeile, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(zeile))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			schreib("250 fake")
		case strings.HasPrefix(cmd, "MAIL FROM"):
			schreib("250 ok")
		case strings.HasPrefix(cmd, "RCPT TO"):
			an = append(an, strings.Trim(strings.TrimSpace(zeile)[8:], "<> "))
			schreib("250 ok")
		case cmd == "DATA":
			schreib("354 los")
			var b strings.Builder
			for {
				z, err := r.ReadString('\n')
				if err != nil || z == ".\r\n" {
					break
				}
				b.WriteString(z)
			}
			f.mu.Lock()
			f.mails = append(f.mails, b.String())
			f.an = append(f.an, an)
			f.mu.Unlock()
			an = nil
			schreib("250 angenommen")
		case cmd == "QUIT":
			schreib("221 tschüss")
			return
		default:
			schreib("500 unbekannt")
		}
	}
}

func (f *fakeSMTP) anzahl() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.mails)
}

func TestMailAdresse(t *testing.T) {
	for a, ok := range map[string]bool{
		"anna@firma.de": true, "x@y": true, "": false, "Anna <anna@firma.de>": false,
		"a@b.de\r\nBcc: c@d.de": false, "a@b.de, c@d.de": false, "kein-at": false,
	} {
		if mailAdresse(a) != ok {
			t.Errorf("mailAdresse(%q) != %v", a, ok)
		}
	}
}

// Rot auf main und ein Deploy schicken Mails an die Empfänger aus den Regeln.
func TestMailBeiRotUndDeploy(t *testing.T) {
	s, ts, admin := adminServer(t)
	addr, f := startFakeSMTP(t)
	s.mails = make(chan mailAuftrag, 10)
	go s.mailVersand(smtpKonfig{Adresse: addr, Von: "saga@firma.test"})
	t.Cleanup(func() { close(s.mails) })

	neuerRegieRunner(t, ts.URL, "r1", "", map[string]int{"test": 1})
	pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", "default: { image: alpine:3.22 }\ntest: { script: x }\nprod: { stage: deploy, environment: produktion, script: x, when: always }\n")
	if c, b := anfrage(t, "PUT", ts.URL+"/api/repos/app/einstellungen", admin, `{"freigaben":0,"mails":["a@firma.test","b@firma.test"]}`); c != 200 {
		t.Fatalf("Regeln: %d %s", c, b)
	}
	if c, _ := anfrage(t, "PUT", ts.URL+"/api/repos/app/einstellungen", admin, `{"mails":["x@y.de\r\nBcc: boese@z.de"]}`); c != 422 {
		t.Fatalf("Header-Injektion in der Adresse angenommen: %d", c)
	}
	// Zweiter Lauf auf main (Lauf per Hand), jetzt mit Empfängern: test rot, prod läuft trotzdem (when: always).
	if c, b := anfrage(t, "POST", ts.URL+"/api/repos/app/laeufe", admin, `{"ref":"main"}`); c != 200 {
		t.Fatalf("Lauf: %d %s", c, b)
	}
	ende := time.Now().Add(5 * time.Second)
	for f.anzahl() < 2 && time.Now().Before(ende) {
		time.Sleep(50 * time.Millisecond)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	alles := strings.Join(f.mails, "\n---\n")
	if len(f.mails) < 2 || !strings.Contains(alles, "main ist rot") || !strings.Contains(alles, "Deploy auf produktion") {
		t.Fatalf("Mails: %d\n%s", len(f.mails), alles)
	}
	if len(f.an[0]) != 2 || !strings.Contains(alles, "Auto-Submitted: auto-generated") {
		t.Fatalf("Empfänger/Kopf falsch: %v", f.an)
	}
}
