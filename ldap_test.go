package main

import (
	"net/http/httptest"
	"os"
	"testing"
)

// Läuft nur mit einem Test-LDAP (SAGA_LDAP_TEST=ldap://127.0.0.1:1389), z. B.:
//
//	docker run -d --name saga-ldap-test -p 127.0.0.1:1389:1389 -e LDAP_ADMIN_PASSWORD=adminpw \
//	  -e LDAP_USERS=anna,bert -e LDAP_PASSWORDS=annapw123,bertpw123 -e LDAP_ROOT=dc=firma,dc=test bitnami/openldap:2.6
func TestLDAPAnmeldung(t *testing.T) {
	url := os.Getenv("SAGA_LDAP_TEST")
	if url == "" {
		t.Skip("SAGA_LDAP_TEST nicht gesetzt")
	}
	s, _ := newTestServer(t, t.TempDir())
	s.konten.ldap = &ldapKonfig{URL: url, Basis: "ou=users,dc=firma,dc=test", Filter: "(uid=%s)",
		BindDN: "cn=admin,dc=firma,dc=test", BindPW: "adminpw", Gruppe: "cn=readers,ou=groups,dc=firma,dc=test"}
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	b := neuerBrowser(t, ts.URL)
	for _, fall := range []struct {
		name, pw string
		code     int
	}{{"anna", "falsch-falsch", 401}, {"anna", "", 401}, {"anna*", "annapw123", 401}, {"gibtsnicht", "x", 401}, {"anna", "annapw123", 200}} {
		if code, _, _ := b.tun("POST", "/auth/anmelden", map[string]string{"name": fall.name, "passwort": fall.pw}, nil); code != fall.code {
			t.Errorf("%s/%q: %d, erwartet %d", fall.name, fall.pw, code, fall.code)
		}
	}
	n, ok := s.konten.nutzer.lies("anna")
	if !ok || n.Quelle != "ldap" || n.PwHash != "" {
		t.Fatalf("LDAP-Benutzer nicht übernommen: %+v", n)
	}
	if code, _, _ := b.tun("GET", "/api/repos", nil, nil); code != 200 {
		t.Fatalf("Sitzung nach LDAP-Anmeldung: %d", code)
	}
	if code, _, _ := b.tun("POST", "/auth/passwort", map[string]string{"alt": "annapw123", "neu": "neues-passwort-1"}, nil); code != 409 {
		t.Fatalf("LDAP-Passwort in Saga änderbar: %d", code)
	}
	// Gruppe: wer nicht drin ist, kommt nicht rein.
	s.konten.ldap.Gruppe = "cn=gibtsnicht,ou=users,dc=firma,dc=test"
	if code, _, _ := neuerBrowser(t, ts.URL).tun("POST", "/auth/anmelden", map[string]string{"name": "bert", "passwort": "bertpw123"}, nil); code != 401 {
		t.Fatalf("Anmeldung ohne Gruppe: %d", code)
	}
}
