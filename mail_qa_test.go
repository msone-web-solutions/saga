package main

import (
	"bufio"
	"net"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// QA #863: Mail-Benachrichtigungen – Landung abgelehnt/rot/Konflikt, Regeln nur admin,
// STARTTLS Pflicht, keine Kopfzeilen-Injektion.

func qaWarteMails(f *fakeSMTP, n int) []string {
	for ende := time.Now().Add(5 * time.Second); time.Now().Before(ende); time.Sleep(20 * time.Millisecond) {
		if f.anzahl() >= n {
			break
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.mails...)
}

func TestQaMailBeiLandung(t *testing.T) {
	s, ts, work := setup(t)
	defer fakeRunner(t, ts.URL, 1)() // alles rot
	addr, f := startFakeSMTP(t)
	commitFile(t, work, ".saga.yml", gruen, "Start")
	commitFile(t, work, "x.txt", "basis\n", "Basis")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	warteBis(t, "main-Lauf", func() bool { p, _ := letzterLauf(s, "probe", "main"); return p != nil && p.Status == "failed" })
	s.mu.Lock()
	s.mails = make(chan mailAuftrag, 20)
	s.einstellungen["probe"] = &RepoEinstellung{Mails: []string{"team@firma.test"}}
	s.mu.Unlock()
	go s.mailVersand(smtpKonfig{Adresse: addr, Von: "saga@firma.test"})

	// Rot im Merge-Train: Mail zur Landung, aber kein „main ist rot“ (Kandidat ist nicht main).
	git(t, work, "checkout", "-q", "-b", "rot")
	commitFile(t, work, "r.txt", "r", "Rot")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "rot")
	if r := land(t, ts, "rot"); r.Landing.Status != "rot" {
		t.Fatalf("erwartet rot: %+v", r.Landing)
	}
	mails := qaWarteMails(f, 1)
	if len(mails) != 1 || !strings.Contains(mails[0], "Landung von rot") || strings.Contains(mails[0], "main ist rot") {
		t.Fatalf("Mails nach roter Landung: %q", mails)
	}
	// Abgelehnt: Branch löscht die Pipeline-Datei.
	git(t, work, "checkout", "-q", "main")
	git(t, work, "checkout", "-q", "-b", "weg")
	git(t, work, "rm", "-q", ".saga.yml")
	git(t, work, "commit", "-q", "-m", "Pipeline weg")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "weg")
	if r := land(t, ts, "weg"); r.Landing.Status != "abgelehnt" {
		t.Fatalf("erwartet abgelehnt: %+v", r.Landing)
	}
	mails = qaWarteMails(f, 2)
	if len(mails) != 2 || !strings.Contains(mails[1], "abgelehnt") {
		t.Fatalf("Mail zur abgelehnten Landung fehlt: %q", mails)
	}
	// Konflikt.
	exec.Command("git", "-C", s.repoDir("probe"), "config", "saga.direkt", "true").Run()
	git(t, work, "checkout", "-q", "main")
	git(t, work, "checkout", "-q", "-b", "k")
	commitFile(t, work, "x.txt", "branch\n", "Branch ändert x")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "k")
	git(t, work, "checkout", "-q", "main")
	commitFile(t, work, "x.txt", "main\n", "main ändert x")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	if r := land(t, ts, "k"); r.Landing.Status != "konflikt" {
		t.Fatalf("erwartet Konflikt: %+v", r.Landing)
	}
	mails = qaWarteMails(f, 4) // Konflikt + main rot (direkter Push)
	alles := strings.Join(mails, "\n---\n")
	if !strings.Contains(alles, "konflikt") || !strings.Contains(alles, "main ist rot") {
		t.Fatalf("Mails Konflikt/main rot: %q", mails)
	}
}

func TestQaMailRegelnNurAdminUndGueltig(t *testing.T) {
	_, ts, admin := adminServer(t)
	pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", "a: { image: alpine:3.22, script: x }\n")
	if c, _ := anfrage(t, "PUT", ts.URL+"/api/repos/app/einstellungen", testToken, `{"freigaben":0,"mails":["a@firma.test"]}`); c != 403 {
		t.Fatalf("Regeln ohne admin: %d", c)
	}
	viele := make([]string, 21)
	for i := range viele {
		viele[i] = `"a` + string(rune('a'+i)) + `@f.de"`
	}
	for _, body := range []string{
		`{"mails":["a@b.de\nBcc: c@d.de"]}`, `{"mails":["a@b.de\rBcc: c@d.de"]}`, `{"mails":["<a@b.de>"]}`,
		`{"mails":["a@b.de c@d.de"]}`, `{"mails":[""]}`, `{"mails":[` + strings.Join(viele, ",") + `]}`,
	} {
		if c, b := anfrage(t, "PUT", ts.URL+"/api/repos/app/einstellungen", admin, body); c != 422 {
			t.Errorf("%s: %d %s", body, c, b)
		}
	}
	if c, b := anfrage(t, "PUT", ts.URL+"/api/repos/app/einstellungen", admin, `{"freigaben":1,"mails":["a@firma.test"]}`); c != 200 {
		t.Fatalf("gültig: %d %s", c, b)
	}
	if _, b := anfrage(t, "GET", ts.URL+"/api/repos/app/einstellungen", admin, ""); !strings.Contains(b, "a@firma.test") {
		t.Fatalf("Empfänger nicht gespeichert: %s", b)
	}
}

// Kopfzeilen bleiben sauber, auch wenn Betreff oder Text Zeilenumbrüche und Punkte enthalten.
func TestQaMailKopfOhneInjektion(t *testing.T) {
	addr, f := startFakeSMTP(t)
	err := mailSenden(smtpKonfig{Adresse: addr, Von: "saga@firma.test"}, mailAuftrag{
		an: []string{"a@firma.test"}, betreff: "Deploy auf prod\r\nBcc: boese@z.test", text: "Zeile 1\n.\nZeile 3\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	m := qaWarteMails(f, 1)
	if len(m) != 1 {
		t.Fatalf("keine Mail")
	}
	kopf, rumpf, _ := strings.Cut(m[0], "\r\n\r\n")
	for _, z := range strings.Split(kopf, "\r\n") {
		if strings.HasPrefix(strings.ToLower(z), "bcc:") {
			t.Fatalf("eingeschleuste Kopfzeile: %q", kopf)
		}
	}
	if !strings.Contains(rumpf, "Zeile 3") {
		t.Fatalf("Text nach dem Punkt abgeschnitten: %q", rumpf)
	}
	if f.an[0][0] != "a@firma.test" || len(f.an[0]) != 1 {
		t.Fatalf("Empfänger: %v", f.an)
	}
}

// fakeTLS: bietet STARTTLS an, kann es aber nicht (Handshake bricht ab) – Saga darf
// dann nicht unverschlüsselt weitersenden.
func qaSMTPOhneOderKaputtTLS(t *testing.T, netzAdresse string, bieteTLS bool) (string, *atomic.Int32) {
	t.Helper()
	l, err := net.Listen("tcp", netzAdresse)
	if err != nil {
		t.Skipf("kein Listener auf %s: %v", netzAdresse, err)
	}
	t.Cleanup(func() { l.Close() })
	var daten atomic.Int32
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				c.Write([]byte("220 fake\r\n"))
				for {
					z, err := r.ReadString('\n')
					if err != nil {
						return
					}
					cmd := strings.ToUpper(strings.TrimSpace(z))
					switch {
					case strings.HasPrefix(cmd, "EHLO"):
						if bieteTLS {
							c.Write([]byte("250-fake\r\n250-AUTH PLAIN\r\n250 STARTTLS\r\n"))
						} else {
							c.Write([]byte("250-fake\r\n250 AUTH PLAIN\r\n"))
						}
					case cmd == "STARTTLS":
						c.Write([]byte("220 los\r\n"))
						c.Write([]byte("kein TLS\r\n"))
						return
					case cmd == "DATA", strings.HasPrefix(cmd, "MAIL"), strings.HasPrefix(cmd, "AUTH"):
						daten.Add(1)
						c.Write([]byte("250 ok\r\n"))
					case cmd == "QUIT":
						return
					default:
						c.Write([]byte("250 ok\r\n"))
					}
				}
			}(c)
		}
	}()
	return l.Addr().String(), &daten
}

func TestQaMailSTARTTLSPflicht(t *testing.T) {
	auftrag := mailAuftrag{an: []string{"a@firma.test"}, betreff: "x", text: "x"}
	// Nicht lokal (Name „localhost.“ zählt nicht als localhost), ohne STARTTLS: kein Versand, keine Anmeldung.
	addr, daten := qaSMTPOhneOderKaputtTLS(t, "127.0.0.1:0", false)
	_, port, _ := net.SplitHostPort(addr)
	if err := mailSenden(smtpKonfig{Adresse: "localhost.:" + port, Von: "saga@firma.test"}, auftrag); err == nil || daten.Load() != 0 {
		t.Fatalf("ohne STARTTLS gesendet: err=%v, Befehle=%d", err, daten.Load())
	}
	// Gegenstück: localhost ohne STARTTLS darf senden (der Fake bricht bei DATA ab, MAIL kam an).
	mailSenden(smtpKonfig{Adresse: "localhost:" + port, Von: "saga@firma.test"}, auftrag)
	if daten.Load() == 0 {
		t.Fatal("localhost ohne STARTTLS: nichts gesendet")
	}
	// STARTTLS angeboten, Handshake scheitert: auch auf localhost kein Rückfall auf Klartext.
	addr, daten = qaSMTPOhneOderKaputtTLS(t, "127.0.0.1:0", true)
	_, port, _ = net.SplitHostPort(addr)
	if err := mailSenden(smtpKonfig{Adresse: "localhost:" + port, Von: "saga@firma.test", Benutzer: "u", Passwort: "p"}, auftrag); err == nil || daten.Load() != 0 {
		t.Fatalf("nach gescheitertem STARTTLS gesendet: err=%v, Befehle=%d", err, daten.Load())
	}
}
