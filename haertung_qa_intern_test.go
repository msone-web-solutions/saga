package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
	"github.com/go-webauthn/webauthn/webauthn"
)

// QA #857 (tyr): Gegenproben zur Härtung, die neue Felder (Unvertraut, Besitzer, LDAP-Merker)
// brauchen – laufen nur auf dem Stand nach der Härtung.

// Ein Tag, der von main auf ungelandeten Code versetzt wird, und ein annotierter Tag auf
// ungelandetem Code laufen unvertraut; ein annotierter Tag auf main vertraut.
func TestQaTagVersetztUndAnnotiert(t *testing.T) {
	s, ts := qaServer(t)
	neuerRegieRunner(t, ts.URL, "r1", "", nil)
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	mainSHA := commitFile(t, work, ".gitlab-ci.yml", "x: { image: alpine:3.22, script: echo x }\n", "Pipeline")
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "main")
	git(t, work, "checkout", "-q", "-b", "boese")
	boese := commitFile(t, work, "boese.txt", "x\n", "nicht gelandet")

	lauf := func(ref, sha string) *Pipeline {
		t.Helper()
		var p *Pipeline
		warteBis(t, "Lauf "+ref, func() bool { p, _ = letzterLauf(s, "app", ref); return p != nil && p.SHA == sha })
		return p
	}
	git(t, work, "push", "-q", ts.URL+"/git/app.git", mainSHA+":refs/tags/v2")
	if p := lauf("tags/v2", mainSHA); p.Unvertraut {
		t.Fatal("Tag auf main gilt als unvertraut")
	}
	git(t, work, "push", "-q", "-f", ts.URL+"/git/app.git", boese+":refs/tags/v2")
	if p := lauf("tags/v2", boese); !p.Unvertraut {
		t.Fatal("versetzter Tag auf ungelandetem Code gilt als vertraut")
	}
	git(t, work, "tag", "-a", "-m", "annotiert", "v3", boese)
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "refs/tags/v3")
	if p := lauf("tags/v3", boese); !p.Unvertraut {
		t.Fatal("annotierter Tag auf ungelandetem Code gilt als vertraut")
	}
	git(t, work, "tag", "-a", "-m", "annotiert", "v4", mainSHA)
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "refs/tags/v4")
	if p := lauf("tags/v4", mainSHA); p.Unvertraut {
		t.Fatal("annotierter Tag auf main gilt als unvertraut")
	}
}

// Freigaben: Wer mit einem persönlichen Token gepusht hat, gibt im Browser nicht frei;
// ein Push mit einem unzugeordneten Alt-Token sperrt Freigaben für alle.
func TestQaFreigabeImBrowserNachPushMitToken(t *testing.T) {
	data := t.TempDir()
	s, err := newTestServer(t, data)
	if err != nil {
		t.Fatal(err)
	}
	anna, alt := neuesToken(), neuesToken()
	l, _ := readTokens(data + "/tokens.json")
	writeTokens(data+"/tokens.json", append(l,
		tokenEintrag{Name: "anna-token", Rollen: []string{"schreiben"}, Hash: tokenHash(anna), Besitzer: "anna"},
		tokenEintrag{Name: "alt", Rollen: []string{"schreiben"}, Hash: tokenHash(alt)}))
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", "x: { image: alpine:3.22, script: echo x }\n")

	browserFuer := func(name string) *browser {
		k := testKonto(t, data, name)
		b := neuerBrowser(t, ts.URL)
		if c, _, _ := b.tun("POST", "/auth/einrichten", map[string]string{"schluessel": k, "passwort": "ein-langes-passwort"}, nil); c != 200 {
			t.Fatalf("einrichten %s: %d", name, c)
		}
		return b
	}
	annaB, marcelB := browserFuer("anna"), browserFuer("marcel")

	work := t.TempDir()
	git(t, work, "clone", "-q", ts.URL+"/git/app.git", ".")
	git(t, work, "checkout", "-q", "-b", "agent/v")
	commitFile(t, work, "v.txt", "v\n", "von anna")
	if out, err := qaPush(t, work, anna, "origin", "agent/v"); err != nil {
		t.Fatalf("Push als anna: %v %s", err, out)
	}
	git(t, work, "checkout", "-q", "-b", "agent/u", "main")
	commitFile(t, work, "u.txt", "u\n", "mit Alt-Token")
	if out, err := qaPush(t, work, alt, "origin", "agent/u"); err != nil {
		t.Fatalf("Push mit Alt-Token: %v %s", err, out)
	}
	for _, br := range []string{"agent/v", "agent/u"} {
		if c, b := anfrage(t, "POST", ts.URL+"/api/repos/app/mrs", testToken, `{"branch":"`+br+`","titel":"`+br+`"}`); c != 200 {
			t.Fatalf("MR %s: %d %s", br, c, b)
		}
	}
	if c, _, _ := annaB.tun("POST", "/api/repos/app/mrs/1/freigeben", map[string]string{}, nil); c != 403 {
		t.Fatalf("anna gibt im Browser eigene Token-Commits frei: %d", c)
	}
	if c, _, _ := marcelB.tun("POST", "/api/repos/app/mrs/2/freigeben", map[string]string{}, nil); c != 403 {
		t.Fatalf("Freigabe trotz Push mit unzugeordnetem Token: %d", c)
	}
	if c, _, _ := marcelB.tun("POST", "/api/repos/app/mrs/1/freigeben", map[string]string{}, nil); c != 200 {
		t.Fatalf("marcel kann annas MR nicht freigeben: %d", c)
	}
}

// qaLDAPSetzen stellt das Verzeichnis für einen Benutzer: drin, weg (Antwort „gibt es
// nicht“) oder ausfall (nicht erreichbar) – ohne echten LDAP-Server.
func qaLDAPSetzen(c *ldapKonfig, name, zustand string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gemerkt == nil {
		c.gemerkt = map[string]ldapMerker{}
	}
	c.ausfall = time.Time{}
	switch zustand {
	case "drin":
		c.gemerkt[name] = ldapMerker{true, time.Now()}
	case "weg":
		c.gemerkt[name] = ldapMerker{false, time.Now()}
	case "ausfall":
		delete(c.gemerkt, name)
		c.ausfall = time.Now()
	}
}

func qaLDAPServer(t *testing.T) (*Server, *httptest.Server, *ldapKonfig, string) {
	t.Helper()
	data := t.TempDir()
	s, err := newTestServer(t, data)
	if err != nil {
		t.Fatal(err)
	}
	c := &ldapKonfig{URL: "ldaps://127.0.0.1:1"} // nie erreichbar: nur die Merker zählen
	s.konten.ldap = c
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	return s, ts, c, data
}

// Laufende Sitzung: Ausfall des Verzeichnisses sperrt nur vorübergehend, ein Austritt meldet ab.
func TestQaLDAPSitzungAusfallUndAustritt(t *testing.T) {
	_, ts, c, data := qaLDAPServer(t)
	k := testKonto(t, data, "lena")
	b := neuerBrowser(t, ts.URL)
	if code, _, _ := b.tun("POST", "/auth/einrichten", map[string]string{"schluessel": k, "passwort": "ein-langes-passwort"}, nil); code != 200 {
		t.Fatalf("einrichten: %d", code)
	}
	l, _ := readNutzer(filepath.Join(data, "nutzer.json"))
	for i := range l {
		if l[i].Name == "lena" {
			l[i].Quelle = "ldap"
		}
	}
	writeNutzer(filepath.Join(data, "nutzer.json"), l)
	for _, schritt := range []struct {
		zustand string
		code    int
	}{{"drin", 200}, {"ausfall", 401}, {"drin", 200}, {"weg", 401}, {"drin", 401}} {
		qaLDAPSetzen(c, "lena", schritt.zustand)
		if code, _, _ := b.tun("GET", "/api/repos", nil, nil); code != schritt.code {
			t.Fatalf("Verzeichnis %s: %d statt %d", schritt.zustand, code, schritt.code)
		}
	}
}

// Passkey-Anmeldung eines LDAP-Benutzers: nur, solange er im Verzeichnis steht.
func TestQaLDAPPasskeyNachAustritt(t *testing.T) {
	_, ts, c, data := qaLDAPServer(t)
	// WebAuthn verlangt einen Domainnamen als RP-ID – localhost statt 127.0.0.1.
	basis := strings.Replace(ts.URL, "127.0.0.1", "localhost", 1)
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	koord := func(b []byte) []byte { return append(make([]byte, 32-len(b)), b...) }
	pk, err := webauthncbor.Marshal(webauthncose.EC2PublicKeyData{
		PublicKeyData: webauthncose.PublicKeyData{KeyType: int64(webauthncose.EllipticKey), Algorithm: int64(webauthncose.AlgES256)},
		Curve:         int64(webauthncose.P256), XCoord: koord(priv.X.Bytes()), YCoord: koord(priv.Y.Bytes())})
	if err != nil {
		t.Fatal(err)
	}
	credID := []byte("qa-passkey-0001")
	b64 := base64.RawURLEncoding.EncodeToString
	handle := zufall(32)
	writeNutzer(filepath.Join(data, "nutzer.json"), []nutzer{{Name: "lena", Quelle: "ldap", Handle: handle, Erstellt: time.Now(),
		Passkeys: []passkeyEintrag{{ID: b64(credID), Name: "qa", Erstellt: time.Now(),
			Cred: webauthn.Credential{ID: credID, PublicKey: pk, AttestationType: "none", Flags: webauthn.CredentialFlags{UserPresent: true, UserVerified: true}}}}}})
	zaehler := uint32(0)
	anmelden := func() int {
		t.Helper()
		b := neuerBrowser(t, basis)
		code, m, _ := b.tun("POST", "/auth/passkey/anmelden/start", nil, nil)
		if code != 200 {
			t.Fatalf("start: %d %v", code, m)
		}
		challenge := m["optionen"].(map[string]any)["publicKey"].(map[string]any)["challenge"].(string)
		cd, _ := json.Marshal(map[string]any{"type": "webauthn.get", "challenge": challenge, "origin": basis, "crossOrigin": false})
		rp := sha256.Sum256([]byte("localhost"))
		zaehler++
		ad := append(append([]byte{}, rp[:]...), 0x05) // UP + UV
		ad = binary.BigEndian.AppendUint32(ad, zaehler)
		h := sha256.Sum256(cd)
		dig := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
		sig, err := ecdsa.SignASN1(rand.Reader, priv, dig[:])
		if err != nil {
			t.Fatal(err)
		}
		roh, _ := base64.RawURLEncoding.DecodeString(handle)
		code, _, _ = b.tun("POST", "/auth/passkey/anmelden/ende", map[string]any{"id": b64(credID), "rawId": b64(credID), "type": "public-key",
			"response": map[string]string{"clientDataJSON": b64(cd), "authenticatorData": b64(ad), "signature": b64(sig), "userHandle": b64(roh)}}, nil)
		return code
	}
	qaLDAPSetzen(c, "lena", "drin")
	if code := anmelden(); code != 200 {
		t.Fatalf("Passkey-Anmeldung im Verzeichnis: %d (Gegenkontrolle des Test-Authenticators)", code)
	}
	qaLDAPSetzen(c, "lena", "weg")
	if code := anmelden(); code != 401 {
		t.Fatalf("Passkey-Anmeldung nach Austritt: %d", code)
	}
}

// Git über SSH: ein LDAP-Benutzer nach dem Austritt kommt nicht mehr an die Repos.
func TestQaLDAPSSHNachAustritt(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("kein ssh")
	}
	s, ts, c, data := qaLDAPServer(t)
	pushKonfig(t, ts.URL, "app", "main", ".gitlab-ci.yml", "x: { image: alpine:3.22, script: echo x }\n")
	privat, oeffentlich := sshSchluesselpaar(t, t.TempDir(), "lena")
	k, err := sshSchluesselLesen(oeffentlich)
	if err != nil {
		t.Fatal(err)
	}
	writeNutzer(filepath.Join(data, "nutzer.json"), []nutzer{{Name: "lena", Quelle: "ldap", Handle: zufall(32), Erstellt: time.Now(), SSHSchluessel: []sshSchluessel{k}}})
	addr, err := s.sshLauschen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(addr)
	klonen := func() (string, error) {
		c := exec.Command("git", "clone", "-q", "ssh://git@127.0.0.1/app.git", filepath.Join(t.TempDir(), "k"))
		c.Env = append(os.Environ(), "GIT_SSH_COMMAND=ssh -i "+privat+" -o IdentitiesOnly=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o BatchMode=yes -p "+port)
		out, err := c.CombinedOutput()
		return string(out), err
	}
	qaLDAPSetzen(c, "lena", "drin")
	if out, err := klonen(); err != nil {
		t.Fatalf("Klonen im Verzeichnis: %v %s", err, out)
	}
	qaLDAPSetzen(c, "lena", "weg")
	if out, err := klonen(); err == nil || !strings.Contains(out, "gibt es nicht mehr") {
		t.Fatalf("Klonen nach Austritt: %v %s", err, out)
	}
}

// Runner-Protokoll: Herzschlag nur mit dem eigenen Token; ein Token -nur-branches kommt
// über die Anmeldung beim Runner an und hält main-Jobs fern.
func TestQaRunnerLebtUndNurBranchesUeberHTTP(t *testing.T) {
	data := t.TempDir()
	s, err := newTestServer(t, data)
	if err != nil {
		t.Fatal(err)
	}
	fremd, nb := neuesToken(), neuesToken()
	l, _ := readTokens(data + "/tokens.json")
	writeTokens(data+"/tokens.json", append(l, tokenEintrag{Name: "runner-fremd", Rollen: []string{"runner"}, Hash: tokenHash(fremd)},
		tokenEintrag{Name: "runner-nb", Rollen: []string{"runner"}, Hash: tokenHash(nb), NurBranches: true}))
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	ctx, abbrechen := context.WithCancel(context.Background())
	t.Cleanup(abbrechen) // läuft vor ts.Close: die Dauerverbindungen der Runner schließen

	verbinden := func(name, tok string) {
		req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/runner/connect?name="+name+"&slots=1", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		go func() {
			if resp, err := http.DefaultClient.Do(req); err == nil {
				buf := make([]byte, 4096)
				for {
					if _, err := resp.Body.Read(buf); err != nil {
						break
					}
				}
				resp.Body.Close()
			}
		}()
		warteBis(t, "Runner "+name+" verbunden", func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.runners[name] != nil })
	}
	verbinden("zug", testToken)
	alt := time.Now().Add(-time.Hour)
	s.mu.Lock()
	s.runners["zug"].LastSeen = alt
	s.mu.Unlock()
	lebt := func(tok string) {
		req, _ := http.NewRequest("POST", ts.URL+"/runner/lebt?name=zug", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}
	lebt(fremd)
	s.mu.Lock()
	if !s.runners["zug"].LastSeen.Equal(alt) {
		s.mu.Unlock()
		t.Fatal("Herzschlag mit fremdem Token angenommen")
	}
	s.mu.Unlock()
	lebt(testToken)
	s.mu.Lock()
	if s.runners["zug"].LastSeen.Equal(alt) {
		s.mu.Unlock()
		t.Fatal("Herzschlag mit eigenem Token nicht angenommen (Gegenkontrolle)")
	}
	s.mu.Unlock()

	verbinden("nb", nb)
	s.mu.Lock()
	ri := s.runners["nb"]
	p := &Pipeline{ID: "pqa", Repo: "app", Ref: "main", Quelle: "push"}
	s.pipelines[p.ID] = p
	ok := !ri.NurBranches || s.passt(&Job{PipelineID: "pqa", Repo: "app", Ref: "main"}, ri)
	delete(s.pipelines, p.ID)
	s.mu.Unlock()
	if ok {
		t.Fatal("Runner mit Token -nur-branches bekäme main-Jobs")
	}
}

// Neue Repos über SSH legt nur ein Admin an – auch mit einem Branch statt main.
func TestQaSSHRepoAnlegenNurAdmin(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("kein ssh")
	}
	data := t.TempDir()
	s, err := newTestServer(t, data)
	if err != nil {
		t.Fatal(err)
	}
	s.repoAnlegenAlle = false // vor dem Start des SSH-Servers: kein Wettlauf
	privat, oeffentlich := sshSchluesselpaar(t, t.TempDir(), "lena")
	k, err := sshSchluesselLesen(oeffentlich)
	if err != nil {
		t.Fatal(err)
	}
	writeNutzer(filepath.Join(data, "nutzer.json"), []nutzer{{Name: "lena", Handle: zufall(32), Erstellt: time.Now(), SSHSchluessel: []sshSchluessel{k}}})
	addr, err := s.sshLauschen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(addr)
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "agent/x")
	commitFile(t, work, "a.txt", "a\n", "a")
	c := exec.Command("git", "push", "-q", "ssh://git@127.0.0.1/neu.git", "agent/x")
	c.Dir = work
	c.Env = append(os.Environ(), "GIT_SSH_COMMAND=ssh -i "+privat+" -o IdentitiesOnly=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o BatchMode=yes -p "+port)
	if out, err := c.CombinedOutput(); err == nil || !strings.Contains(string(out), "legt ein Admin an") {
		t.Fatalf("Repo über SSH ohne admin angelegt: %v %s", err, out)
	}
	if _, err := os.Stat(s.repoDir("neu")); err == nil {
		t.Fatal("Repo-Ordner trotz Ablehnung angelegt")
	}
}
