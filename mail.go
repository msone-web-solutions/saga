package main

import (
	"crypto/tls"
	"fmt"
	"log"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"
)

// Mail-Benachrichtigungen: rot auf main, Landung abgelehnt, Deploy fertig oder rot.
// Empfänger je Repo in den Regeln (admin). Versand über einen SMTP-Server der Firma,
// verschlüsselt per STARTTLS (ohne nur zu einem Server auf diesem Rechner).

type smtpKonfig struct {
	Adresse  string // host:port
	Von      string
	Benutzer string
	Passwort string
}

type mailAuftrag struct {
	an      []string
	betreff string
	text    string
}

// mailAdresse: eine einzelne Adresse ohne Namen, ohne Zeilenumbrüche.
func mailAdresse(a string) bool {
	if a == "" || len(a) > 254 || strings.ContainsAny(a, "\r\n<>,;\"") {
		return false
	}
	p, err := mail.ParseAddress(a)
	return err == nil && p.Address == a && p.Name == ""
}

// mailen reiht eine Benachrichtigung an die Empfänger des Repos ein (unter s.mu).
func (s *Server) mailen(repo, betreff, text string) {
	if s.mails == nil {
		return
	}
	e := s.einstellungen[repo]
	if e == nil || len(e.Mails) == 0 {
		return
	}
	a := mailAuftrag{an: append([]string(nil), e.Mails...), betreff: "[Saga " + repo + "] " + betreff, text: text}
	select {
	case s.mails <- a:
	default: // Warteschlange voll: lieber eine Mail verlieren als den Server blockieren
		log.Printf("Mail %q verworfen: Warteschlange voll", a.betreff)
	}
}

func (s *Server) mailVersand(k smtpKonfig) {
	for a := range s.mails {
		var err error
		for versuch, pause := 0, 2*time.Second; versuch < 3; versuch, pause = versuch+1, pause*4 {
			if err = mailSenden(k, a); err == nil {
				break
			}
			time.Sleep(pause)
		}
		if err != nil {
			log.Printf("Mail %q nicht zugestellt: %v", a.betreff, err)
		}
	}
}

func ohneUmbruch(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}

func mailSenden(k smtpKonfig, a mailAuftrag) error {
	host, _, err := net.SplitHostPort(k.Adresse)
	if err != nil {
		return err
	}
	// Feste Zeitgrenze: Ein hängender Server darf den Versand nicht für immer belegen.
	conn, err := net.DialTimeout("tcp", k.Adresse, 15*time.Second)
	if err != nil {
		return err
	}
	conn.SetDeadline(time.Now().Add(60 * time.Second))
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	lokal := host == "localhost" || net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback()
	if ok, _ := c.Extension("STARTTLS"); ok {
		if err := c.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
			return err
		}
	} else if !lokal {
		return fmt.Errorf("SMTP-Server %s bietet kein STARTTLS – unverschlüsselt sendet Saga nicht", host)
	}
	if k.Benutzer != "" {
		if err := c.Auth(smtp.PlainAuth("", k.Benutzer, k.Passwort, host)); err != nil {
			return err
		}
	}
	if err := c.Mail(k.Von); err != nil {
		return err
	}
	for _, an := range a.an {
		if err := c.Rcpt(an); err != nil {
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	kopf := "From: " + k.Von + "\r\n" +
		"To: " + strings.Join(a.an, ", ") + "\r\n" +
		"Subject: " + mime.QEncoding.Encode("utf-8", ohneUmbruch(a.betreff)) + "\r\n" +
		"Date: " + time.Now().Format(time.RFC1123Z) + "\r\n" +
		"Auto-Submitted: auto-generated\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"Content-Transfer-Encoding: 8bit\r\n\r\n"
	text := strings.ReplaceAll(strings.ReplaceAll(a.text, "\r\n", "\n"), "\n", "\r\n")
	if _, err := w.Write([]byte(kopf + text + "\r\n")); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}
