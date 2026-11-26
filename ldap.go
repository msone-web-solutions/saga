package main

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/url"
	"strings"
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
			return false, fmt.Errorf("Dienstkonto: %v", err)
		}
	}
	filter := strings.ReplaceAll(c.Filter, "%s", ldap.EscapeFilter(name))
	res, err := conn.Search(ldap.NewSearchRequest(c.Basis, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 2, 10, false,
		filter, []string{"dn", "memberOf"}, nil))
	if err != nil {
		return false, err
	}
	if len(res.Entries) != 1 {
		return false, nil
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
			drin = err == nil && len(gr.Entries) == 1
		}
		if !drin {
			return false, nil
		}
	}
	if err := conn.Bind(e.DN, passwort); err != nil {
		if ldap.IsErrorWithCode(err, ldap.LDAPResultInvalidCredentials) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
