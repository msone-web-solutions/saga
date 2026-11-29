package main

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-ldap/ldap/v3"
)

// LDAP-Anmeldung: Benutzer der Firma melden sich mit ihrem Verzeichnis-Passwort an.
// Saga sucht den Eintrag (mit Dienstkonto oder anonym), prüft optional die Gruppe
// und bindet dann als dieser Benutzer. Beim ersten Erfolg entsteht ein lokaler
// Benutzer (Quelle ldap) – für Sitzungen, Passkeys und SSH-Schlüssel. Das Passwort
// speichert Saga nie.

type ldapKonfig struct {
	URL      string // ldaps://ldap.firma.de oder ldap://… mit StartTLS
	Basis    string // ou=people,dc=firma,dc=de
	Filter   string // (uid=%s)
	BindDN   string // Dienstkonto zum Suchen (leer: anonym)
	BindPW   string
	Gruppe   string // DN einer Gruppe, deren Mitglied man sein muss (memberOf)
	StartTLS bool
	CAs      *x509.CertPool // eigene CA der Firma (leer: System)

	mu      sync.Mutex
	gemerkt map[string]ldapMerker
	ausfall time.Time // letzter Verbindungsfehler
}

func (c *ldapKonfig) verbinden() (*ldap.Conn, error) {
	conn, err := ldap.DialURL(c.URL, ldap.DialWithTLSConfig(&tls.Config{MinVersion: tls.VersionTLS12, RootCAs: c.CAs}))
	if err != nil {
		return nil, err
	}
	conn.SetTimeout(10 * time.Second)
	if c.StartTLS {
		u, _ := url.Parse(c.URL)
		if err := conn.StartTLS(&tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12, RootCAs: c.CAs}); err != nil {
			conn.Close()
			return nil, err
		}
	}
	return conn, nil
}

// pruefen meldet true, wenn name/passwort im Verzeichnis stimmen (und die Gruppe passt).
func (c *ldapKonfig) pruefen(name, passwort string) (bool, error) {
	// Leeres Passwort hieße „unauthentifizierter Bind“ – manche Server melden dann Erfolg.
	if passwort == "" || !repoName.MatchString(name) {
		return false, nil
	}
	conn, err := c.verbinden()
	if err != nil {
		return false, err
	}
	defer conn.Close()
	if c.BindDN != "" {
		if err := conn.Bind(c.BindDN, c.BindPW); err != nil {
			return false, fmt.Errorf("service account: %v", err)
		}
	}
	e, err := c.eintrag(conn, name)
	if err != nil || e == nil {
		return false, err
	}
	if err := conn.Bind(e.DN, passwort); err != nil {
		if ldap.IsErrorWithCode(err, ldap.LDAPResultInvalidCredentials) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// eintrag sucht den Benutzer und prüft die Gruppe; nil = nicht (mehr) berechtigt.
func (c *ldapKonfig) eintrag(conn *ldap.Conn, name string) (*ldap.Entry, error) {
	filter := strings.ReplaceAll(c.Filter, "%s", ldap.EscapeFilter(name))
	res, err := conn.Search(ldap.NewSearchRequest(c.Basis, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 2, 10, false,
		filter, []string{"dn", "memberOf"}, nil))
	if err != nil {
		return nil, err
	}
	if len(res.Entries) != 1 {
		return nil, nil
	}
	e := res.Entries[0]
	if c.Gruppe != "" {
		drin := false
		for _, g := range e.GetAttributeValues("memberOf") {
			drin = drin || strings.EqualFold(g, c.Gruppe)
		}
		if !drin {
			// Ohne memberOf-Overlay: in der Gruppe nach dem Mitglied suchen.
			gr, err := conn.Search(ldap.NewSearchRequest(c.Gruppe, ldap.ScopeBaseObject, ldap.NeverDerefAliases, 1, 10, false,
				fmt.Sprintf("(|(member=%s)(uniqueMember=%s)(memberUid=%s))", ldap.EscapeFilter(e.DN), ldap.EscapeFilter(e.DN), ldap.EscapeFilter(name)), []string{"dn"}, nil))
			if err != nil {
				return nil, err // Fehler ist kein Austritt
			}
			drin = len(gr.Entries) == 1
		}
		if !drin {
			return nil, nil
		}
	}
	return e, nil
}

// berechtigt: Steht der Benutzer noch im Verzeichnis (und in der Gruppe)? Gefragt wird
// bei Passkey-Anmeldung, SSH und laufenden Sitzungen – sonst bliebe der Zugang nach
// dem Austritt bestehen. Ergebnis 5 Minuten gemerkt; bei Fehlern gilt: nein.
func (c *ldapKonfig) berechtigt(name string) bool {
	if !repoName.MatchString(name) {
		return false
	}
	c.mu.Lock()
	if m, ok := c.gemerkt[name]; ok && time.Since(m.wann) < 5*time.Minute {
		c.mu.Unlock()
		return m.ok
	}
	c.mu.Unlock()
	c.mu.Lock()
	if time.Since(c.ausfall) < 30*time.Second {
		c.mu.Unlock()
		return false // gerade ausgefallen: nicht jede Anfrage bis zum Timeout warten lassen
	}
	c.mu.Unlock()
	ok, err := c.nachschlagen(name)
	if err != nil {
		// Verzeichnis nicht erreichbar: jetzt nein, aber nicht als Austritt merken –
		// sobald es wieder antwortet, geht es weiter (Sitzungen bleiben bestehen).
		c.mu.Lock()
		c.ausfall = time.Now()
		c.mu.Unlock()
		return false
	}
	c.mu.Lock()
	if c.gemerkt == nil {
		c.gemerkt = map[string]ldapMerker{}
	}
	c.gemerkt[name] = ldapMerker{ok, time.Now()}
	c.mu.Unlock()
	return ok
}

// sicherWeg: Das Verzeichnis hat (innerhalb der letzten 5 Minuten) geantwortet, dass
// es den Benutzer nicht mehr gibt – im Unterschied zu „gerade nicht erreichbar“.
func (c *ldapKonfig) sicherWeg(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	m, ok := c.gemerkt[name]
	return ok && !m.ok && time.Since(m.wann) < 5*time.Minute
}

func (c *ldapKonfig) nachschlagen(name string) (bool, error) {
	conn, err := c.verbinden()
	if err != nil {
		return false, err
	}
	defer conn.Close()
	if c.BindDN != "" {
		if err := conn.Bind(c.BindDN, c.BindPW); err != nil {
			return false, err
		}
	}
	e, err := c.eintrag(conn, name)
	return e != nil, err
}

type ldapMerker struct {
	ok   bool
	wann time.Time
}
