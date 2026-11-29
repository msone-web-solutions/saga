package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"golang.org/x/crypto/bcrypt"
)

// hinweiseMitschneiden leitet die Hinweise auf alte Namen in einen Puffer um.
func hinweiseMitschneiden(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	alt := hinweisAusgabe
	hinweisAusgabe = &buf
	t.Cleanup(func() { hinweisAusgabe = alt })
	return &buf
}

func TestAlteBefehleUndUnterbefehle(t *testing.T) {
	buf := hinweiseMitschneiden(t)
	for alt, neu := range map[string]string{"nutzer": "user", "geheimnis": "secret", "zeitplan": "schedule", "lauf": "run", "sicherung": "backup", "last": "loadtest"} {
		buf.Reset()
		if got := command(alt); got != neu {
			t.Errorf("command(%q) = %q, want %q", alt, got, neu)
		}
		if want := `saga: "` + alt + `" is deprecated, use "` + neu + `"` + "\n"; buf.String() != want {
			t.Errorf("notice for %q: %q, want %q", alt, buf.String(), want)
		}
	}
	for alt, neu := range map[string]string{"neu": "new", "liste": "list", "loeschen": "delete", "entziehen": "revoke", "zuordnen": "assign",
		"setzen": "set", "erstellen": "create", "pruefen": "verify", "zurueckspielen": "restore"} {
		buf.Reset()
		if got := subcommand(alt); got != neu || !strings.Contains(buf.String(), `"`+alt+`" is deprecated, use "`+neu+`"`) {
			t.Errorf("subcommand(%q) = %q, notice %q", alt, got, buf.String())
		}
	}
	buf.Reset()
	if command("server") != "server" || subcommand("new") != "new" || subcommand("link") != "link" || buf.Len() != 0 {
		t.Errorf("new names must pass without a notice: %q", buf.String())
	}
}

func TestAlteOptionenMitHinweis(t *testing.T) {
	buf := hinweiseMitschneiden(t)
	fs := flag.NewFlagSet("token new", flag.ContinueOnError)
	roles := fs.String("roles", "write", "")
	file := fs.String("file", "", "")
	machine := fs.Bool("machine", false, "")
	repos := fs.String("create-repos", "admin", "")
	title := fs.String("title", "", "")
	parseFlags(fs, []string{"-rollen", "lesen,schreiben", "-maschine", "--datei=x.token", "-repo-anlegen", "alle", "-title", "-datei", "rest", "-besitzer"})
	if *roles != "read,write" || !*machine || *file != "x.token" || *repos != "all" {
		t.Fatalf("roles=%q machine=%v file=%q create-repos=%q", *roles, *machine, *file, *repos)
	}
	if *title != "-datei" {
		t.Errorf("value of -title was rewritten: %q", *title)
	}
	if !slices.Equal(fs.Args(), []string{"rest", "-besitzer"}) {
		t.Errorf("arguments after the flags changed: %q", fs.Args())
	}
	for _, want := range []string{`saga: "-rollen" is deprecated, use "-roles"`, `saga: "-maschine" is deprecated, use "-machine"`,
		`saga: "--datei" is deprecated, use "--file"`, `saga: "-repo-anlegen" is deprecated, use "-create-repos"`,
		`saga: "-create-repos alle" is deprecated, use "-create-repos all"`, `saga: "-roles lesen,schreiben" is deprecated, use "-roles read,write"`} {
		if !strings.Contains(buf.String(), want+"\n") {
			t.Errorf("notice missing: %s\n%s", want, buf.String())
		}
	}
	if strings.Contains(buf.String(), "-title") || strings.Count(buf.String(), "\n") != 6 {
		t.Errorf("unexpected notices:\n%s", buf.String())
	}

	// Neue Namen: keine Hinweise.
	buf.Reset()
	fs = flag.NewFlagSet("x", flag.ContinueOnError)
	roles = fs.String("roles", "write", "")
	parseFlags(fs, []string{"-roles", "runner,admin"})
	if *roles != "runner,admin" || buf.Len() != 0 {
		t.Errorf("roles=%q notices=%q", *roles, buf.String())
	}
}

func TestAlteUmgebungsvariable(t *testing.T) {
	buf := hinweiseMitschneiden(t)
	t.Setenv("SAGA_SECRET_KEY", "")
	t.Setenv("SAGA_GEHEIM_SCHLUESSEL", "/alt/geheim.key")
	if got := envNeu("SAGA_SECRET_KEY", "SAGA_GEHEIM_SCHLUESSEL"); got != "/alt/geheim.key" || !strings.Contains(buf.String(), `"SAGA_GEHEIM_SCHLUESSEL" is deprecated, use "SAGA_SECRET_KEY"`) {
		t.Errorf("old variable: %q, notice %q", got, buf.String())
	}
	t.Setenv("SAGA_SECRET_KEY", "/neu/secret.key")
	if got := envNeu("SAGA_SECRET_KEY", "SAGA_GEHEIM_SCHLUESSEL"); got != "/neu/secret.key" {
		t.Errorf("new variable must win: %q", got)
	}
}

func TestAltJSON(t *testing.T) {
	ein := `{"titel":"alt","title":"neu","status":"offen","rollen":["lesen","runner"],"cred":{"erstellt":1,"status":"offen"},` +
		`"variablen":{"titel":"nutzer:x","datei":"y"},"env":{"status":"offen"},"einstellungen":{"titel":{"freigaben":2}},` +
		`"pusher":{"app/a":["nutzer:anna","unzugeordnet:alt"]},"sandbox":"kalt","ereignisse":["push","zeitplan"]}`
	var got, want any
	json.Unmarshal(altJSON([]byte(ein)), &got)
	json.Unmarshal([]byte(`{"title":"neu","status":"open","roles":["read","runner"],"cred":{"erstellt":1,"status":"offen"},`+
		`"variables":{"titel":"nutzer:x","datei":"y"},"env":{"status":"offen"},"settings":{"titel":{"approvals":2}},`+
		`"pusher":{"app/a":["user:anna","unassigned:alt"]},"sandbox":"cold","events":["push","schedule"]}`), &want)
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if string(g) != string(w) {
		t.Errorf("altJSON:\n got  %s\n want %s", g, w)
	}
	if string(altJSON([]byte("kein json"))) != "kein json" {
		t.Error("non-JSON must stay unchanged")
	}
}

// Review #885: „nutzer:“ wird nur in Personenfeldern umgeschrieben – nie in Commit-Messages,
// Titeln, Kommentaren oder Jobnamen.
func TestAltJSONPersonenNurInPersonenfeldern(t *testing.T) {
	ein := `{"von":"nutzer:anna","autor":"nutzer:bob","autor_person":"nutzer:bob","gestartet_von":"nutzer:cara",` +
		`"titel":"nutzer: Login reparieren","message":"nutzer: fix","text":"nutzer: bitte prüfen","name":"nutzer:import",` +
		`"needs":["nutzer:import"],"pusher":{"app/a":["nutzer:anna"]}}`
	var got map[string]any
	json.Unmarshal(altJSON([]byte(ein)), &got)
	for _, k := range []string{"by", "author", "author_person", "started_by"} {
		if s, _ := got[k].(string); !strings.HasPrefix(s, "user:") {
			t.Errorf("%s: %q nicht umgeschrieben", k, got[k])
		}
	}
	for k, soll := range map[string]string{"title": "nutzer: Login reparieren", "message": "nutzer: fix", "text": "nutzer: bitte prüfen", "name": "nutzer:import"} {
		if got[k] != soll {
			t.Errorf("%s verändert: %q", k, got[k])
		}
	}
	if n, _ := got["needs"].([]any); len(n) != 1 || n[0] != "nutzer:import" {
		t.Errorf("needs verändert: %v", got["needs"])
	}
	if p, _ := got["pusher"].(map[string]any)["app/a"].([]any); len(p) != 1 || p[0] != "user:anna" {
		t.Errorf("pusher nicht umgeschrieben: %v", got["pusher"])
	}
	// Ein zweites Laden ändert nichts mehr.
	zweimal := altJSON(altJSON([]byte(ein)))
	if string(zweimal) != string(altJSON([]byte(ein))) {
		t.Error("altJSON ist nicht stabil")
	}
}

// Review #885: Ein GitLab-Job namens „protected“ bleibt ein Job; die Liste ist das Saga-Feld.
func TestJobNamensProtected(t *testing.T) {
	k, err := leseKonfig([]byte("protected:\n  image: alpine:3.22\n  script: [echo x]\n"), "gitlab")
	if err != nil || k.Jobs["protected"] == nil || len(k.Geschuetzt) != 0 {
		t.Fatalf("Job protected: err=%v jobs=%v geschuetzt=%v", err, k != nil && k.Jobs["protected"] != nil, k.Geschuetzt)
	}
	k, err = leseKonfig([]byte("protected: [tests/]\ntest:\n  image: alpine:3.22\n  script: [echo x]\n"), "gitlab")
	if err != nil || len(k.Geschuetzt) != 1 || k.Jobs["protected"] != nil {
		t.Fatalf("Feld protected: err=%v geschuetzt=%v", err, k.Geschuetzt)
	}
}

// heimdall #885: Logout mit altem und neuem Cookie beendet beide Sitzungen.
func TestLogoutBeendetAltesUndNeuesCookie(t *testing.T) {
	base, data := testOberflaeche(t)
	k := testKonto(t, data, "anna")
	pw := "logout-test-" + zufall(8)
	a := neuerBrowser(t, base)
	a.tun("POST", "/auth/setup", map[string]string{"key": k, "password": pw}, nil)
	b := neuerBrowser(t, base)
	if code, _, _ := b.tun("POST", "/auth/login", map[string]string{"name": "anna", "password": pw}, nil); code != 200 {
		t.Fatalf("second login: %d", code)
	}
	u, _ := url.Parse(base)
	wert := func(br *browser) string {
		for _, c := range br.c.Jar.Cookies(u) {
			if c.Name == sitzungCookie {
				return c.Value
			}
		}
		t.Fatal("no session cookie")
		return ""
	}
	// a meldet sich ab und schickt dabei b's Sitzung unter dem alten Cookie-Namen mit.
	a.c.Jar.SetCookies(u, []*http.Cookie{{Name: altCookie, Value: wert(b), Path: "/"}})
	if code, _, _ := a.tun("POST", "/auth/logout", nil, nil); code != 204 {
		t.Fatalf("logout: %d", code)
	}
	if code, _, _ := b.tun("GET", "/api/repos", nil, nil); code != 401 {
		t.Fatalf("session under the old cookie survives logout: %d", code)
	}
}

// heimdall #885: Ein LDAP-Benutzer ohne LDAP-Konfiguration kommt nicht herein.
func TestLDAPBenutzerOhneLDAPGesperrt(t *testing.T) {
	a := &anmeldeDienst{}
	if a.nochBerechtigt(nutzer{Name: "x", Quelle: "ldap"}) {
		t.Error("LDAP user admitted without LDAP configuration")
	}
	if !a.nochBerechtigt(nutzer{Name: "y"}) {
		t.Error("local user rejected")
	}
}

func TestRollenMitLeerzeichen(t *testing.T) {
	if got := strings.Join(normRollen([]string{"lesen", " schreiben", ""}), ","); got != "read,write" {
		t.Errorf("normRollen: %q", got)
	}
}

// Ein Datenordner von vor der Umstellung (alte Dateinamen, Schlüssel, Status- und
// Rollenwerte): Nach dem Start funktionieren Anmeldung (Passwort, Sitzung, Passkey-Daten),
// Tokens mit ihren Rollen, Secrets, Landungen und Merge-Requests.
func TestAlterDatenordner(t *testing.T) {
	data := t.TempDir()
	t.Setenv("SAGA_SECRET_KEY", filepath.Join(t.TempDir(), "secret.key"))
	jetzt := time.Now().UTC().Truncate(time.Second)
	zeit := jetzt.Format(time.RFC3339)
	schreib := func(name string, v any) {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(data, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	type m = map[string]any

	// nutzer.json mit Passkey (go-webauthn-Credential unverändert eingebettet) und SSH-Schlüssel
	pw := "ein-langes-passwort"
	hash, _ := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
	cred := webauthn.Credential{ID: []byte("credential-id"), PublicKey: []byte{1, 2, 3, 4}, AttestationType: "none",
		Flags: webauthn.CredentialFlags{UserPresent: true, UserVerified: true}, Authenticator: webauthn.Authenticator{AAGUID: make([]byte, 16), SignCount: 7}}
	credJSON, _ := json.Marshal(cred)
	var credRoh any
	json.Unmarshal(credJSON, &credRoh)
	schreib("nutzer.json", []m{{"name": "anna", "admin": true, "erstellt": zeit, "pw_hash": string(hash), "pw_stand": 3, "handle": zufall(32),
		"passkeys":       []m{{"id": "Y3JlZGVudGlhbC1pZA", "name": "Laptop", "erstellt": zeit, "zuletzt": zeit, "cred": credRoh}},
		"ssh_schluessel": []m{{"name": "mac", "schluessel": "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBbAr", "fingerprint": "SHA256:abc", "erstellt": zeit}}}})
	// sitzungen.json: laufende Sitzung von anna (Cookie unter altem Namen)
	sid := zufall(32)
	schreib("sitzungen.json", m{sha(sid): m{"name": "anna", "csrf": "c", "beginn": zeit, "zuletzt": zeit, "pw_stand": 3, "ip": "127.0.0.1"}})
	// tokens.json mit alten Rollen
	agentTok, leserTok := neuesToken(), neuesToken()
	schreib("tokens.json", []m{
		{"name": "anna-agent", "rollen": []string{"schreiben"}, "besitzer": "anna", "hash": tokenHash(agentTok), "erstellt": zeit},
		{"name": "leser", "rollen": []string{"lesen"}, "maschine": true, "nur_branches": true, "hash": tokenHash(leserTok), "erstellt": zeit},
	})
	// geheimnisse.json
	g := neuerGeheimStore(t.TempDir())
	k, err := g.schluessel(true)
	if err != nil {
		t.Fatal(err)
	}
	e := geheimEintrag{Repo: "app", Name: "DB_PASS", Umgebung: "prod"}
	verschluesseln(k, &e, []byte("streng-geheim"))
	schreib("geheimnisse.json", []m{{"repo": "app", "name": "DB_PASS", "umgebung": "prod", "geschuetzt": true, "wert": e.Wert, "geaendert": zeit}})
	// state.json
	schreib("state.json", m{
		"landings": m{
			"l1": m{"id": "l1", "repo": "app", "branch": "agent/a", "sha": strings.Repeat("a", 40), "target": "main", "by": "anna-agent", "status": "gelandet", "attempts": 1, "created": zeit, "finished": zeit, "seit": zeit},
			"l2": m{"id": "l2", "repo": "app", "branch": "agent/b", "sha": strings.Repeat("b", 40), "target": "main", "by": "anna-agent", "status": "konflikt", "attempts": 1, "created": zeit, "finished": zeit, "konflikt_dateien": []string{"a.go"}, "verloren": 2},
			"l3": m{"id": "l3", "repo": "app", "branch": "agent/c", "sha": strings.Repeat("c", 40), "target": "main", "by": "anna-agent", "status": "rot", "attempts": 1, "created": zeit, "finished": zeit},
		},
		"land_order": []string{"l1", "l2", "l3"}, "seq": 5, "next_id": 10, "order": []string{"p1"}, "job_order": []string{"j2"},
		"pipelines": m{"p1": m{"id": "p1", "repo": "app", "ref": "main", "sha": strings.Repeat("a", 40), "message": "x", "author": "anna", "status": "gelandet",
			"created": zeit, "finished": zeit, "job_ids": []string{"j2"}, "quelle": "merge_train", "variablen": m{"datei": "x"}, "hinweise": []string{"Hinweis"}}},
		"jobs": m{"j2": m{"id": "j2", "pipeline_id": "p1", "repo": "app", "ref": "main", "sha": strings.Repeat("a", 40), "name": "test", "script": []string{"true"},
			"status": "success", "queued": zeit, "exit_code": 0, "start_ms": 1, "duration_ms": 2, "attempt": 1, "netz": true, "umgebung": "prod", "sandbox": "kalt",
			"stufen_nr": 1, "artefakte": []string{"dist/"}, "vertraut": true, "env": m{"titel": "bleibt", "X": "nutzer:bleibt"}}},
		"mrs": []m{{"id": "m1", "nr": 1, "repo": "app", "branch": "agent/a", "ziel": "main", "titel": "Fix", "autor": "anna-agent", "autor_person": "nutzer:anna",
			"status": "offen", "erstellt": zeit, "geaendert": zeit, "landung_id": "l1",
			"kommentare": []m{{"id": "k1", "von": "nutzer:bob", "text": "ok", "zeit": zeit, "datei": "a.go", "zeile": 3}},
			"freigaben":  []m{{"von": "nutzer:bob", "sha": strings.Repeat("a", 40), "zeit": zeit}}},
			{"id": "m2", "nr": 2, "repo": "app", "branch": "agent/x", "ziel": "main", "titel": "Alt", "autor": "x", "status": "geschlossen", "erstellt": zeit, "geaendert": zeit, "kommentare": []m{}, "freigaben": []m{}}},
		"einstellungen": m{"titel": m{"freigaben": 1, "nur_mit_mr": true}},
		"pusher":        m{"app/agent/a": []string{"nutzer:anna", "unzugeordnet:alt"}},
		"zeitplaene":    []m{{"id": "z1", "repo": "app", "ref": "main", "cron": "0 3 * * *", "aktiv": true, "von": "nutzer:anna", "variablen": m{"MODUS": "nutzer:x"}}},
		"spiegel":       []m{{"id": "s1", "repo": "app", "url": "https://example.invalid/x.git", "alle_branches": true, "benutzer": "u", "von": "anna"}},
	})

	s, err := newServer(data)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)

	// Landungen, Läufe, Jobs, MRs, Regeln, Pusher, Zeitpläne, Spiegel
	s.mu.Lock()
	if l := s.landings["l1"]; l == nil || l.Status != "landed" || l.Seit.IsZero() {
		t.Errorf("landing l1: %+v", l)
	}
	if l := s.landings["l2"]; l == nil || l.Status != "conflict" || !slices.Equal(l.KonfliktDateien, []string{"a.go"}) || l.Verloren != 2 {
		t.Errorf("landing l2: %+v", l)
	}
	if l := s.landings["l3"]; l == nil || l.Status != "failed" {
		t.Errorf("landing l3: %+v", l)
	}
	if p := s.pipelines["p1"]; p == nil || p.Status != "landed" || p.Quelle != "merge_train" || p.Variablen["datei"] != "x" || !slices.Equal(p.Hinweise, []string{"Hinweis"}) {
		t.Errorf("pipeline p1: %+v", p)
	}
	if j := s.jobs["j2"]; j == nil || !j.Netz || j.Umgebung != "prod" || j.Sandbox != "cold" || j.StufenNr != 1 || !j.Vertraut ||
		!slices.Equal(j.Artefakte, []string{"dist/"}) || j.Env["titel"] != "bleibt" || j.Env["X"] != "nutzer:bleibt" {
		t.Errorf("job j2: %+v", j)
	}
	if len(s.mrs) != 2 {
		t.Fatalf("MRs: %d", len(s.mrs))
	}
	mr := s.mrs[0]
	if mr.Status != "open" || mr.Ziel != "main" || mr.Titel != "Fix" || mr.Autor != "anna-agent" || mr.AutorPerson != "user:anna" || mr.LandungID != "l1" ||
		len(mr.Kommentare) != 1 || mr.Kommentare[0].Von != "user:bob" || mr.Kommentare[0].Datei != "a.go" || mr.Kommentare[0].Zeile != 3 ||
		len(mr.Freigaben) != 1 || mr.Freigaben[0].Von != "user:bob" || mr.Freigaben[0].Zeit.IsZero() {
		t.Errorf("MR 1: %+v", mr)
	}
	if s.mrs[1].Status != "closed" {
		t.Errorf("MR 2: %+v", s.mrs[1])
	}
	if r := s.einstellungen["titel"]; r == nil || r.Freigaben != 1 || !r.NurMitMR {
		t.Errorf("settings (repo name as key must stay): %+v", s.einstellungen)
	}
	if !slices.Equal(s.pusher["app/agent/a"], []string{"user:anna", "unassigned:alt"}) {
		t.Errorf("pusher: %v", s.pusher)
	}
	if len(s.zeitplaene) != 1 || !s.zeitplaene[0].Aktiv || s.zeitplaene[0].Von != "user:anna" || s.zeitplaene[0].Variablen["MODUS"] != "nutzer:x" {
		t.Errorf("schedule: %+v", s.zeitplaene)
	}
	if len(s.spiegel) != 1 || !s.spiegel[0].Alle || s.spiegel[0].Benutzer != "u" {
		t.Errorf("mirror: %+v", s.spiegel)
	}
	s.mu.Unlock()

	// Secrets: unter neuem Namen, Schlüssel und Werte lesbar
	if _, err := os.Stat(filepath.Join(data, "secrets.json")); err != nil {
		t.Errorf("secrets.json missing: %v", err)
	}
	liste := s.geheimnisse.lies()
	if len(liste) != 1 || !liste[0].Geschuetzt || liste[0].Umgebung != "prod" {
		t.Fatalf("secrets: %+v", liste)
	}
	if klar, err := entschluesseln(k, liste[0]); err != nil || klar != "streng-geheim" {
		t.Errorf("secret not decryptable after migration: %v", err)
	}

	// Benutzer: Passkey-Daten von go-webauthn unverändert, SSH-Schlüssel da
	n, ok := s.konten.nutzer.lies("anna")
	if !ok || !n.Admin || n.PwStand != 3 || len(n.Passkeys) != 1 || len(n.SSHSchluessel) != 1 || n.SSHSchluessel[0].Fingerprint != "SHA256:abc" {
		t.Fatalf("user anna: %+v", n)
	}
	// Vergleich mit go-webauthn selbst: dieselben Bytes ohne Umstellung gelesen.
	var ref webauthn.Credential
	json.Unmarshal(credJSON, &ref)
	refJSON, _ := json.Marshal(ref)
	if got, _ := json.Marshal(n.Passkeys[0].Cred); string(got) != string(refJSON) {
		t.Errorf("passkey credential changed:\n got  %s\n want %s", got, refJSON)
	}
	if n.Passkeys[0].Zuletzt == nil || n.Passkeys[0].Erstellt.IsZero() {
		t.Errorf("passkey entry: %+v", n.Passkeys[0])
	}
	if c := (waNutzer{&n}).WebAuthnCredentials(); len(c) != 1 || string(c[0].ID) != "credential-id" || c[0].Authenticator.SignCount != 7 {
		t.Errorf("WebAuthn credentials: %+v", c)
	}
	for _, alt := range []string{"nutzer.json", "sitzungen.json", "geheimnisse.json"} {
		if _, err := os.Stat(filepath.Join(data, alt)); err == nil {
			t.Errorf("%s still there after the switch", alt)
		}
	}

	ts := httptest.NewServer(s.handler())
	defer ts.Close()

	// Sitzung von vorher (alter Cookie-Name) gilt weiter.
	req, _ := http.NewRequest("GET", ts.URL+"/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: "saga_sitzung", Value: sid})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Errorf("old session: %d", resp.StatusCode)
	}
	// Anmelden mit dem Passwort
	b := neuerBrowser(t, ts.URL)
	if code, antw, _ := b.tun("POST", "/auth/login", map[string]string{"name": "anna", "password": pw}, nil); code != 200 {
		t.Errorf("login: %d %v", code, antw)
	}
	if code, antw, _ := b.tun("GET", "/auth/me", nil, nil); code != 200 || fmt.Sprint(antw["user"]) == "" || !strings.Contains(fmt.Sprint(antw["user"]), "name:anna") {
		t.Errorf("/auth/me after login: %d %v", code, antw)
	}

	// Tokens: Rollen auf die neuen Namen abgebildet, Rechte wie vorher
	toks, err := readTokens(filepath.Join(data, "tokens.json"))
	if err != nil || len(toks) != 2 {
		t.Fatalf("tokens: %v %+v", err, toks)
	}
	if !slices.Equal(toks[0].Rollen, []string{"write"}) || toks[0].Besitzer != "anna" || !slices.Equal(toks[1].Rollen, []string{"read"}) || !toks[1].Maschine || !toks[1].NurBranches {
		t.Errorf("tokens: %+v", toks)
	}
	for _, tok := range []string{agentTok, leserTok} {
		if code, body := anfrage(t, "GET", ts.URL+"/api/repos", tok, ""); code != 200 {
			t.Errorf("read with old token: %d %s", code, body)
		}
	}
	if code, _ := anfrage(t, "POST", ts.URL+"/api/repos/app/mrs", leserTok, `{"branch":"agent/z","title":"x"}`); code != 403 {
		t.Errorf("read-only token (old role lesen) may write: %d", code)
	}

	// Gespeichert wird nur noch mit neuen Schlüsseln und Werten.
	s.mu.Lock()
	s.markDirty()
	s.mu.Unlock()
	s.Close()
	raw, _ := os.ReadFile(filepath.Join(data, "state.json"))
	for _, alt := range []string{`"gelandet"`, `"konflikt"`, `"offen"`, `"kommentare"`, `"freigaben"`, `"zeitplaene"`, `"spiegel"`} {
		if bytes.Contains(raw, []byte(alt)) {
			t.Errorf("state.json still contains %s", alt)
		}
	}
	for _, neu := range []string{`"landed"`, `"conflict"`, `"open"`, `"schedules"`, `"mirrors"`, `"user:anna"`} {
		if !bytes.Contains(raw, []byte(neu)) {
			t.Errorf("state.json misses %s", neu)
		}
	}
}
