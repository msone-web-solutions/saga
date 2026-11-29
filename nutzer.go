package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"golang.org/x/crypto/bcrypt"
)

// Anmeldung für Menschen in der Weboberfläche. Maschinen (git, Runner, Agenten,
// CLI) melden sich weiter mit Tokens an. Menschen haben Benutzername, Passwort
// und Passkeys; die Sitzung lebt in einem HttpOnly-Cookie mit SameSite=Strict,
// schreibende Aufrufe brauchen zusätzlich das CSRF-Token der Sitzung im Header.
//
// Angelegt wird ein Benutzer nur über die Befehlszeile (saga nutzer neu). Sie gibt
// einen Einmal-Link aus, mit dem der Benutzer selbst sein Passwort setzt – kein
// Passwort läuft je über die Befehlszeile oder ein Log.

const (
	sitzungCookie   = "saga_session"
	altCookie       = "saga_sitzung" // Name vor der Umstellung: laufende Sitzungen gelten weiter
	zeremonieCookie = "saga_passkey"
	sitzungLeerlauf = 12 * time.Hour
	sitzungHoechst  = 7 * 24 * time.Hour
	einrichtFrist   = 24 * time.Hour
	pwMin, pwMax    = 12, 72 // bcrypt liest höchstens 72 Byte
	bcryptKosten    = 12
)

type passkeyEintrag struct {
	ID       string              `json:"id"` // base64url der Credential-ID
	Name     string              `json:"name"`
	Erstellt time.Time           `json:"created"`
	Zuletzt  *time.Time          `json:"last_used,omitempty"`
	Cred     webauthn.Credential `json:"cred"`
}

type nutzer struct {
	Name          string           `json:"name"`
	Admin         bool             `json:"admin,omitempty"`
	Erstellt      time.Time        `json:"created"`
	PwHash        string           `json:"pw_hash,omitempty"`
	PwStand       int              `json:"pw_version"` // steigt bei jedem Passwortwechsel: alte Sitzungen enden
	Handle        string           `json:"handle"`     // WebAuthn-User-Handle (zufällig, base64url)
	Passkeys      []passkeyEintrag `json:"passkeys,omitempty"`
	SSHSchluessel []sshSchluessel  `json:"ssh_keys,omitempty"`
	Quelle        string           `json:"source,omitempty"` // leer: lokal; ldap: Passwort prüft das Verzeichnis
	EinrichtSHA   string           `json:"setup_sha,omitempty"`
	EinrichtBis   time.Time        `json:"setup_until,omitzero"`
}

// waNutzer erfüllt webauthn.User.
type waNutzer struct{ n *nutzer }

func (w waNutzer) WebAuthnID() []byte {
	b, _ := base64.RawURLEncoding.DecodeString(w.n.Handle)
	return b
}
func (w waNutzer) WebAuthnName() string        { return w.n.Name }
func (w waNutzer) WebAuthnDisplayName() string { return w.n.Name }
func (w waNutzer) WebAuthnCredentials() []webauthn.Credential {
	out := make([]webauthn.Credential, len(w.n.Passkeys))
	for i, p := range w.n.Passkeys {
		out[i] = p.Cred
	}
	return out
}

// ---------- Ablage data/nutzer.json ----------

type nutzerStore struct {
	path  string
	mu    sync.Mutex
	mtime time.Time
	size  int64
	liste []nutzer
}

func readNutzer(path string) ([]nutzer, error) {
	b, err := leseDaten(path) // auch nutzer.json mit alten Schlüsseln; go-webauthn-Daten (cred) bleiben unberührt
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var l []nutzer
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("%s: cannot read: %v", path, err)
	}
	return l, nil
}

func writeNutzer(path string, l []nutzer) error {
	sort.Slice(l, func(a, b int) bool { return l[a].Name < l[b].Name })
	b, _ := json.MarshalIndent(l, "", "  ")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// frisch liest die Datei neu, wenn sie sich geändert hat (die Befehlszeile schreibt
// auch, während der Server läuft). Aufruf unter t.mu.
func (t *nutzerStore) frisch() {
	fi, err := os.Stat(t.path)
	if err != nil {
		t.liste = nil
		return
	}
	if fi.ModTime().Equal(t.mtime) && fi.Size() == t.size && t.liste != nil {
		return
	}
	l, err := readNutzer(t.path)
	if err != nil {
		log.Printf("users: %v – nobody can log in", err)
		l = []nutzer{}
	}
	t.liste, t.mtime, t.size = l, fi.ModTime(), fi.Size()
}

// lies gibt eine Kopie des Benutzers zurück.
func (t *nutzerStore) lies(name string) (nutzer, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.frisch()
	for _, n := range t.liste {
		if n.Name == name {
			return n, true
		}
	}
	return nutzer{}, false
}

func (t *nutzerStore) alle() []nutzer {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.frisch()
	return slices.Clone(t.liste)
}

// anlegen fügt einen Benutzer hinzu, falls es ihn noch nicht gibt.
func (t *nutzerStore) anlegen(n nutzer) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.frisch()
	if slices.ContainsFunc(t.liste, func(x nutzer) bool { return x.Name == n.Name }) {
		return nil
	}
	l := append(slices.Clone(t.liste), n)
	if err := writeNutzer(t.path, l); err != nil {
		return err
	}
	t.liste = l
	if fi, err := os.Stat(t.path); err == nil {
		t.mtime, t.size = fi.ModTime(), fi.Size()
	}
	return nil
}

// aendern ändert genau einen Benutzer und schreibt die Datei.
func (t *nutzerStore) aendern(name string, f func(n *nutzer) error) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.frisch()
	i := slices.IndexFunc(t.liste, func(n nutzer) bool { return n.Name == name })
	if i < 0 {
		return errors.New("unknown user")
	}
	l := slices.Clone(t.liste)
	if err := f(&l[i]); err != nil {
		return err
	}
	if err := writeNutzer(t.path, l); err != nil {
		return err
	}
	t.liste = l
	if fi, err := os.Stat(t.path); err == nil {
		t.mtime, t.size = fi.ModTime(), fi.Size()
	}
	return nil
}

func sha(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func zufall(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// ---------- Sitzungen ----------

type sitzung struct {
	Name    string    `json:"name"`
	CSRF    string    `json:"csrf"`
	Beginn  time.Time `json:"started"`
	Zuletzt time.Time `json:"last_used"`
	PwStand int       `json:"pw_version"`
	IP      string    `json:"ip"`
}

type zeremonie struct {
	daten webauthn.SessionData
	name  string // bei der Registrierung: wessen Passkey
	bis   time.Time
}

type fehlversuch struct {
	n   int
	bis time.Time
}

type anmeldeDienst struct {
	nutzer *nutzerStore
	pfad   string      // data/sitzungen.json
	ldap   *ldapKonfig // nil: nur lokale Benutzer

	mu         sync.Mutex
	sitzungen  map[string]*sitzung // Schlüssel: SHA-256 der Sitzungs-ID
	zeremonien map[string]zeremonie
	fehler     map[string]*fehlversuch
	wa         map[string]*webauthn.WebAuthn // je Ursprung
}

func neuerAnmeldeDienst(data string) *anmeldeDienst {
	a := &anmeldeDienst{
		nutzer:     &nutzerStore{path: altDatei(filepath.Join(data, "users.json"))},
		pfad:       altDatei(filepath.Join(data, "sessions.json")),
		sitzungen:  map[string]*sitzung{},
		zeremonien: map[string]zeremonie{},
		fehler:     map[string]*fehlversuch{},
		wa:         map[string]*webauthn.WebAuthn{},
	}
	if b, err := leseDaten(a.pfad); err == nil {
		json.Unmarshal(b, &a.sitzungen)
	}
	return a
}

// speichern unter a.mu: Sitzungen überleben einen Neustart des Servers.
func (a *anmeldeDienst) speichern() {
	b, _ := json.Marshal(a.sitzungen)
	tmp := a.pfad + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, a.pfad)
	}
}

// vertrauteProxies: Netze, aus denen ein Reverse-Proxy X-Forwarded-Proto/-For setzen
// darf (saga server -proxy 10.0.0.0/8). Der eigene Rechner ist immer vertraut.
var vertrauteProxies []*net.IPNet

func vomProxy(r *http.Request) bool {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	for _, n := range vertrauteProxies {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func istHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	// Nur ein vertrauter Proxy (Herd, nginx, Caddy) darf TLS melden, sonst niemand.
	return vomProxy(r) && r.Header.Get("X-Forwarded-Proto") == "https"
}

// clientIP: Adresse des Browsers. Hinter einem vertrauten Proxy gilt der letzte Eintrag
// in X-Forwarded-For – den hat der Proxy selbst angehängt; alles davor kann der Client
// frei erfinden (sonst ließe sich die Sperre nach Fehlversuchen umgehen).
func clientIP(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if vomProxy(r) {
		teile := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
		if f := strings.TrimSpace(teile[len(teile)-1]); f != "" && net.ParseIP(f) != nil {
			return f
		}
	}
	return host
}

func ursprung(r *http.Request) string {
	if istHTTPS(r) {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}

// aktuelle Sitzung der Anfrage oder nil. Prüft Ablauf, Benutzer und Passwortstand.
// nochBerechtigt: Benutzer aus dem Verzeichnis müssen dort noch stehen (und in der
// Gruppe sein) – auch für Passkey, SSH und laufende Sitzungen.
func (a *anmeldeDienst) nochBerechtigt(n nutzer) bool {
	// Ein Benutzer aus dem Verzeichnis ohne LDAP-Konfiguration (etwa nach einer überschriebenen
	// Unit) kommt nicht herein: lieber gesperrt als ein ausgeschiedener Mitarbeiter mit Zugang.
	return n.Quelle != "ldap" || (a.ldap != nil && a.ldap.berechtigt(n.Name))
}

// sitzungsCookie: Cookie der Sitzung, auch unter dem alten Namen.
func sitzungsCookie(r *http.Request) (*http.Cookie, error) {
	c, err := r.Cookie(sitzungCookie)
	if err != nil {
		c, err = r.Cookie(altCookie)
	}
	return c, err
}

func (a *anmeldeDienst) sitzungVon(r *http.Request) (*sitzung, nutzer) {
	c, err := sitzungsCookie(r)
	if err != nil || len(c.Value) < 20 || len(c.Value) > 100 {
		return nil, nutzer{}
	}
	key := sha(c.Value)
	a.mu.Lock()
	s := a.sitzungen[key]
	jetzt := time.Now()
	if s != nil && (jetzt.Sub(s.Zuletzt) > sitzungLeerlauf || jetzt.Sub(s.Beginn) > sitzungHoechst) {
		delete(a.sitzungen, key)
		a.speichern()
		s = nil
	}
	if s != nil {
		s.Zuletzt = jetzt
	}
	var kopie *sitzung
	if s != nil {
		k := *s
		kopie = &k
	}
	a.mu.Unlock()
	if kopie == nil {
		return nil, nutzer{}
	}
	n, ok := a.nutzer.lies(kopie.Name)
	if !ok || n.PwStand != kopie.PwStand {
		a.abmelden(c.Value)
		return nil, nutzer{}
	}
	if !a.nochBerechtigt(n) {
		// Abgemeldet wird nur, wenn das Verzeichnis den Benutzer nicht mehr kennt –
		// nicht, wenn es gerade nicht erreichbar ist (dann nur: jetzt kein Zugang).
		if a.ldap != nil && a.ldap.sicherWeg(n.Name) {
			a.abmelden(c.Value)
		}
		return nil, nutzer{}
	}
	return kopie, n
}

func (a *anmeldeDienst) anmelden(w http.ResponseWriter, r *http.Request, n nutzer) {
	id := zufall(32)
	s := &sitzung{Name: n.Name, CSRF: zufall(24), Beginn: time.Now(), Zuletzt: time.Now(), PwStand: n.PwStand, IP: clientIP(r)}
	a.mu.Lock()
	a.sitzungen[sha(id)] = s
	a.speichern()
	a.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: sitzungCookie, Value: id, Path: "/", HttpOnly: true, Secure: istHTTPS(r),
		SameSite: http.SameSiteStrictMode, MaxAge: int(sitzungHoechst.Seconds())})
	log.Printf("login: %s logged in from %s", n.Name, s.IP)
	writeJSON(w, ichAntwort(n, s))
}

func (a *anmeldeDienst) abmelden(id string) {
	a.mu.Lock()
	delete(a.sitzungen, sha(id))
	a.speichern()
	a.mu.Unlock()
}

// alleAbmelden beendet alle Sitzungen eines Benutzers außer der genannten.
func (a *anmeldeDienst) alleAbmelden(name, ausser string) {
	a.mu.Lock()
	for k, s := range a.sitzungen {
		if s.Name == name && k != ausser {
			delete(a.sitzungen, k)
		}
	}
	a.speichern()
	a.mu.Unlock()
}

func ichAntwort(n nutzer, s *sitzung) map[string]any {
	return map[string]any{
		"user": map[string]any{"id": n.Name, "name": n.Name, "email": "", "admin": n.Admin},
		"csrf": s.CSRF,
	}
}

// ---------- Schutz gegen Raten ----------

func (a *anmeldeDienst) gesperrt(keys ...string) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	var rest time.Duration
	for _, k := range keys {
		if f := a.fehler[k]; f != nil {
			rest = max(rest, time.Until(f.bis))
		}
	}
	return rest
}

func (a *anmeldeDienst) fehlschlag(keys ...string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, k := range keys {
		f := a.fehler[k]
		if f == nil {
			f = &fehlversuch{}
			a.fehler[k] = f
		}
		f.n++
		schwelle, hoechstens := 5, 15*time.Minute // je Benutzername und Adresse
		switch {
		case strings.HasPrefix(k, "ip:"):
			schwelle = 20 // je Adresse, über alle Namen (gegen Durchprobieren vieler Namen)
		case strings.HasPrefix(k, "name:"):
			// je Name über alle Adressen: hohe Schwelle, kurze Sperre – bremst verteiltes
			// Raten, ohne dass einer allein ein Konto lange aussperren kann (Passkeys gehen immer).
			schwelle, hoechstens = 50, 2*time.Minute
		}
		if f.n >= schwelle { // ab der Schwelle: 1 min, dann verdoppelt bis zur Höchstdauer
			d := time.Minute << min(f.n-schwelle, 4)
			f.bis = time.Now().Add(min(d, hoechstens))
		}
	}
	if len(a.fehler) > 10000 { // Speicher begrenzen
		for k, f := range a.fehler {
			if time.Now().After(f.bis) {
				delete(a.fehler, k)
			}
		}
	}
}

func (a *anmeldeDienst) erfolg(keys ...string) {
	a.mu.Lock()
	for _, k := range keys {
		delete(a.fehler, k)
	}
	a.mu.Unlock()
}

// ---------- WebAuthn ----------

func (a *anmeldeDienst) webauthnFuer(r *http.Request) (*webauthn.WebAuthn, error) {
	o := ursprung(r)
	a.mu.Lock()
	defer a.mu.Unlock()
	if w := a.wa[o]; w != nil {
		return w, nil
	}
	u, _ := url.Parse(o)
	w, err := webauthn.New(&webauthn.Config{RPID: u.Hostname(), RPDisplayName: "Saga", RPOrigins: []string{o}})
	if err != nil {
		return nil, err
	}
	a.wa[o] = w
	return w, nil
}

func (a *anmeldeDienst) zeremonieMerken(w http.ResponseWriter, r *http.Request, d *webauthn.SessionData, name string) {
	id := zufall(24)
	a.mu.Lock()
	for k, z := range a.zeremonien {
		if time.Now().After(z.bis) {
			delete(a.zeremonien, k)
		}
	}
	a.zeremonien[sha(id)] = zeremonie{daten: *d, name: name, bis: time.Now().Add(5 * time.Minute)}
	a.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: zeremonieCookie, Value: id, Path: "/auth/", HttpOnly: true, Secure: istHTTPS(r),
		SameSite: http.SameSiteStrictMode, MaxAge: 300})
}

// zeremonieHolen gibt die Zeremonie genau einmal heraus.
func (a *anmeldeDienst) zeremonieHolen(w http.ResponseWriter, r *http.Request) (zeremonie, bool) {
	c, err := r.Cookie(zeremonieCookie)
	if err != nil {
		return zeremonie{}, false
	}
	http.SetCookie(w, &http.Cookie{Name: zeremonieCookie, Value: "", Path: "/auth/", MaxAge: -1, HttpOnly: true, Secure: istHTTPS(r), SameSite: http.SameSiteStrictMode})
	a.mu.Lock()
	defer a.mu.Unlock()
	z, ok := a.zeremonien[sha(c.Value)]
	delete(a.zeremonien, sha(c.Value))
	if !ok || time.Now().After(z.bis) {
		return zeremonie{}, false
	}
	return z, true
}

// ---------- HTTP ----------

func fehlerJSON(w http.ResponseWriter, code int, text string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": text})
}

// eingang prüft schreibende Aufrufe an /auth: JSON, gleicher Ursprung, begrenzte Größe.
func eingang(w http.ResponseWriter, r *http.Request, ziel any) bool {
	if o := r.Header.Get("Origin"); o != "" && o != ursprung(r) {
		fehlerJSON(w, http.StatusForbidden, "foreign origin")
		return false
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		fehlerJSON(w, http.StatusForbidden, "foreign origin")
		return false
	}
	if ziel == nil {
		return true
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		fehlerJSON(w, http.StatusUnsupportedMediaType, "JSON expected")
		return false
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(ziel); err != nil {
		fehlerJSON(w, http.StatusBadRequest, "request not readable")
		return false
	}
	return true
}

// angemeldet liefert Sitzung und Benutzer; schreibende Aufrufe brauchen das CSRF-Token.
func (a *anmeldeDienst) angemeldet(w http.ResponseWriter, r *http.Request) (*sitzung, nutzer, bool) {
	s, n := a.sitzungVon(r)
	if s == nil {
		fehlerJSON(w, http.StatusUnauthorized, "not logged in")
		return nil, nutzer{}, false
	}
	if r.Method != http.MethodGet && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Saga-CSRF")), []byte(s.CSRF)) != 1 {
		fehlerJSON(w, http.StatusForbidden, "CSRF token missing or wrong")
		return nil, nutzer{}, false
	}
	return s, n, true
}

func pwPruefen(pw string) string {
	switch {
	case len(pw) < pwMin:
		return fmt.Sprintf("The password needs at least %d characters.", pwMin)
	case len(pw) > pwMax:
		return fmt.Sprintf("The password may be at most %d bytes long.", pwMax)
	}
	return ""
}

// Vergleichswert, damit unbekannte Namen genauso lange brauchen wie falsche Passwörter.
var blindHash, _ = bcrypt.GenerateFromPassword([]byte("saga-blind-vergleich"), bcryptKosten)

func (a *anmeldeDienst) routen(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/me", func(w http.ResponseWriter, r *http.Request) {
		s, n := a.sitzungVon(r)
		if s == nil {
			fehlerJSON(w, http.StatusUnauthorized, "not logged in")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, ichAntwort(n, s))
	})

	mux.HandleFunc("POST /auth/login", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name     string `json:"name"`
			Passwort string `json:"password"`
		}
		if !eingang(w, r, &in) {
			return
		}
		ip := clientIP(r)
		// Sperre je Name nur zusammen mit der Adresse: Sonst könnte jeder ein fremdes Konto
		// aussperren. Gegen verteiltes Raten zählt der Name allein mit hoher Schwelle.
		name := strings.ToLower(in.Name)
		keys := []string{"ip:" + ip, "nameip:" + name + "|" + ip, "name:" + name}
		if rest := a.gesperrt(keys...); rest > 0 {
			fehlerJSON(w, http.StatusTooManyRequests, fmt.Sprintf("Too many failed attempts. Please try again in %d s.", int(rest.Seconds())+1))
			return
		}
		n, ok := a.nutzer.lies(in.Name)
		if a.ldap != nil && (!ok || n.Quelle == "ldap") {
			// Benutzer aus dem Verzeichnis: das Passwort prüft LDAP, nie Saga.
			gut, err := a.ldap.pruefen(in.Name, in.Passwort)
			if err != nil {
				log.Printf("login: LDAP error for %q: %v", in.Name, err)
				fehlerJSON(w, http.StatusBadGateway, "The directory (LDAP) does not answer. Please try again later.")
				return
			}
			if !gut {
				a.fehlschlag(keys...)
				log.Printf("login: failed LDAP attempt for %q from %s", in.Name, ip)
				fehlerJSON(w, http.StatusUnauthorized, "Wrong username or password.")
				return
			}
			if !ok {
				a.nutzer.anlegen(nutzer{Name: in.Name, Quelle: "ldap", Erstellt: time.Now().UTC(), Handle: zufall(32)})
				n, _ = a.nutzer.lies(in.Name)
				log.Printf("login: %s taken over from LDAP", in.Name)
			}
			a.erfolg(keys...)
			a.anmelden(w, r, n)
			return
		}
		hash := blindHash
		if ok && n.PwHash != "" {
			hash = []byte(n.PwHash)
		}
		if bcrypt.CompareHashAndPassword(hash, []byte(in.Passwort)) != nil || !ok || n.PwHash == "" {
			a.fehlschlag(keys...)
			log.Printf("login: failed attempt for %q from %s", in.Name, ip)
			fehlerJSON(w, http.StatusUnauthorized, "Wrong username or password.")
			return
		}
		a.erfolg(keys...)
		a.anmelden(w, r, n)
	})

	mux.HandleFunc("POST /auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if _, _, ok := a.angemeldet(w, r); !ok {
			return
		}
		// Beide Cookies beenden: Wer nach dem Umstieg noch das alte und schon ein neues hat,
		// soll nicht mit dem anderen angemeldet bleiben.
		for _, name := range []string{sitzungCookie, altCookie} {
			if c, err := r.Cookie(name); err == nil {
				a.abmelden(c.Value)
			}
		}
		for _, name := range []string{sitzungCookie, altCookie} {
			http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: istHTTPS(r), SameSite: http.SameSiteStrictMode})
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /auth/setup", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Schluessel string `json:"key"`
			Passwort   string `json:"password"`
		}
		if !eingang(w, r, &in) {
			return
		}
		ip := "ip:" + clientIP(r)
		if rest := a.gesperrt(ip); rest > 0 {
			fehlerJSON(w, http.StatusTooManyRequests, fmt.Sprintf("Too many failed attempts. Please try again in %d s.", int(rest.Seconds())+1))
			return
		}
		if m := pwPruefen(in.Passwort); m != "" {
			fehlerJSON(w, http.StatusUnprocessableEntity, m)
			return
		}
		want := sha(in.Schluessel)
		var name string
		for _, n := range a.nutzer.alle() {
			if n.EinrichtSHA != "" && subtle.ConstantTimeCompare([]byte(n.EinrichtSHA), []byte(want)) == 1 && time.Now().Before(n.EinrichtBis) {
				name = n.Name
			}
		}
		if name == "" || in.Schluessel == "" {
			a.fehlschlag(ip)
			fehlerJSON(w, http.StatusUnauthorized, "The link is invalid or expired. Please request a new one (saga user link).")
			return
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(in.Passwort), bcryptKosten)
		if err != nil {
			fehlerJSON(w, http.StatusInternalServerError, "Could not save the password.")
			return
		}
		err = a.nutzer.aendern(name, func(n *nutzer) error {
			n.PwHash, n.EinrichtSHA, n.EinrichtBis = string(hash), "", time.Time{}
			n.PwStand++
			return nil
		})
		if err != nil {
			fehlerJSON(w, http.StatusInternalServerError, err.Error())
			return
		}
		a.alleAbmelden(name, "")
		n, _ := a.nutzer.lies(name)
		a.anmelden(w, r, n)
	})

	mux.HandleFunc("POST /auth/password", func(w http.ResponseWriter, r *http.Request) {
		_, n, ok := a.angemeldet(w, r)
		if !ok {
			return
		}
		var in struct {
			Alt string `json:"old"`
			Neu string `json:"new"`
		}
		if !eingang(w, r, &in) {
			return
		}
		if rest := a.gesperrt("pw:" + n.Name); rest > 0 {
			fehlerJSON(w, http.StatusTooManyRequests, "Too many failed attempts. Please try again later.")
			return
		}
		if n.Quelle == "ldap" {
			fehlerJSON(w, http.StatusConflict, "The password comes from the directory (LDAP) – change it there.")
			return
		}
		if n.PwHash == "" || bcrypt.CompareHashAndPassword([]byte(n.PwHash), []byte(in.Alt)) != nil {
			a.fehlschlag("pw:" + n.Name)
			fehlerJSON(w, http.StatusUnauthorized, "The current password is wrong.")
			return
		}
		if m := pwPruefen(in.Neu); m != "" {
			fehlerJSON(w, http.StatusUnprocessableEntity, m)
			return
		}
		hash, _ := bcrypt.GenerateFromPassword([]byte(in.Neu), bcryptKosten)
		a.nutzer.aendern(n.Name, func(x *nutzer) error {
			x.PwHash = string(hash)
			x.PwStand++
			return nil
		})
		// Diese Sitzung bleibt (mit neuem Stand), alle anderen enden.
		c, _ := sitzungsCookie(r)
		a.alleAbmelden(n.Name, sha(c.Value))
		a.mu.Lock()
		if s := a.sitzungen[sha(c.Value)]; s != nil {
			s.PwStand++
			a.speichern()
		}
		a.mu.Unlock()
		log.Printf("login: %s changed the password", n.Name)
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /auth/ssh", func(w http.ResponseWriter, r *http.Request) {
		_, n, ok := a.angemeldet(w, r)
		if !ok {
			return
		}
		out := []sshSchluessel{}
		out = append(out, n.SSHSchluessel...)
		writeJSON(w, out)
	})

	mux.HandleFunc("POST /auth/ssh", func(w http.ResponseWriter, r *http.Request) {
		_, n, ok := a.angemeldet(w, r)
		if !ok {
			return
		}
		var in struct {
			Name       string `json:"name"`
			Schluessel string `json:"key"`
		}
		if !eingang(w, r, &in) {
			return
		}
		k, err := sshSchluesselLesen(in.Schluessel)
		if err != nil {
			fehlerJSON(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		if t := strings.TrimSpace(in.Name); t != "" && len(t) <= 60 {
			k.Name = t
		}
		for _, x := range a.nutzer.alle() {
			for _, y := range x.SSHSchluessel {
				if y.Fingerprint == k.Fingerprint {
					fehlerJSON(w, http.StatusConflict, "This key is already stored.")
					return
				}
			}
		}
		a.nutzer.aendern(n.Name, func(x *nutzer) error {
			x.SSHSchluessel = append(x.SSHSchluessel, k)
			return nil
		})
		log.Printf("login: %s added an SSH key (%s)", n.Name, k.Fingerprint)
		writeJSON(w, k)
	})

	mux.HandleFunc("DELETE /auth/ssh", func(w http.ResponseWriter, r *http.Request) {
		_, n, ok := a.angemeldet(w, r)
		if !ok || !eingang(w, r, nil) {
			return
		}
		fp := r.URL.Query().Get("fp")
		err := a.nutzer.aendern(n.Name, func(x *nutzer) error {
			i := slices.IndexFunc(x.SSHSchluessel, func(k sshSchluessel) bool { return k.Fingerprint == fp })
			if i < 0 {
				return errors.New("no such key")
			}
			x.SSHSchluessel = slices.Delete(x.SSHSchluessel, i, i+1)
			return nil
		})
		if err != nil {
			fehlerJSON(w, http.StatusNotFound, err.Error())
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /auth/passkeys", func(w http.ResponseWriter, r *http.Request) {
		_, n, ok := a.angemeldet(w, r)
		if !ok {
			return
		}
		out := []map[string]any{}
		for _, p := range n.Passkeys {
			out = append(out, map[string]any{"id": p.ID, "name": p.Name, "created": p.Erstellt, "last_used": p.Zuletzt})
		}
		writeJSON(w, out)
	})

	mux.HandleFunc("DELETE /auth/passkeys/{id}", func(w http.ResponseWriter, r *http.Request) {
		_, n, ok := a.angemeldet(w, r)
		if !ok || !eingang(w, r, nil) {
			return
		}
		id := r.PathValue("id")
		err := a.nutzer.aendern(n.Name, func(x *nutzer) error {
			i := slices.IndexFunc(x.Passkeys, func(p passkeyEintrag) bool { return p.ID == id })
			if i < 0 {
				return errors.New("no such passkey")
			}
			x.Passkeys = slices.Delete(x.Passkeys, i, i+1)
			return nil
		})
		if err != nil {
			fehlerJSON(w, http.StatusNotFound, err.Error())
			return
		}
		log.Printf("login: %s removed a passkey", n.Name)
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /auth/passkey/register/start", func(w http.ResponseWriter, r *http.Request) {
		_, n, ok := a.angemeldet(w, r)
		if !ok || !eingang(w, r, nil) {
			return
		}
		wa, err := a.webauthnFuer(r)
		if err != nil {
			fehlerJSON(w, http.StatusInternalServerError, err.Error())
			return
		}
		var aus []protocol.CredentialDescriptor
		for _, c := range (waNutzer{&n}).WebAuthnCredentials() {
			aus = append(aus, c.Descriptor())
		}
		opt, d, err := wa.BeginRegistration(waNutzer{&n},
			webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
			webauthn.WithExclusions(aus))
		if err != nil {
			fehlerJSON(w, http.StatusInternalServerError, err.Error())
			return
		}
		a.zeremonieMerken(w, r, d, n.Name)
		writeJSON(w, map[string]any{"options": opt})
	})

	mux.HandleFunc("POST /auth/passkey/register/finish", func(w http.ResponseWriter, r *http.Request) {
		_, n, ok := a.angemeldet(w, r)
		if !ok {
			return
		}
		var in struct {
			Name    string          `json:"name"`
			Antwort json.RawMessage `json:"response"`
		}
		if !eingang(w, r, &in) {
			return
		}
		z, ok := a.zeremonieHolen(w, r)
		if !ok || z.name != n.Name {
			fehlerJSON(w, http.StatusBadRequest, "The request expired. Please try again.")
			return
		}
		wa, err := a.webauthnFuer(r)
		if err != nil {
			fehlerJSON(w, http.StatusInternalServerError, err.Error())
			return
		}
		parsed, err := protocol.ParseCredentialCreationResponseBytes(in.Antwort)
		if err != nil {
			fehlerJSON(w, http.StatusBadRequest, "Passkey response not readable.")
			return
		}
		cred, err := wa.CreateCredential(waNutzer{&n}, z.daten, parsed)
		if err != nil {
			fehlerJSON(w, http.StatusBadRequest, "Passkey was not verified.")
			return
		}
		name := strings.TrimSpace(in.Name)
		if name == "" || len(name) > 60 {
			name = "Passkey"
		}
		err = a.nutzer.aendern(n.Name, func(x *nutzer) error {
			x.Passkeys = append(x.Passkeys, passkeyEintrag{ID: base64.RawURLEncoding.EncodeToString(cred.ID), Name: name, Erstellt: time.Now().UTC(), Cred: *cred})
			return nil
		})
		if err != nil {
			fehlerJSON(w, http.StatusInternalServerError, err.Error())
			return
		}
		log.Printf("login: %s added a passkey (%s)", n.Name, name)
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /auth/passkey/login/start", func(w http.ResponseWriter, r *http.Request) {
		if !eingang(w, r, nil) {
			return
		}
		wa, err := a.webauthnFuer(r)
		if err != nil {
			fehlerJSON(w, http.StatusInternalServerError, err.Error())
			return
		}
		opt, d, err := wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
		if err != nil {
			fehlerJSON(w, http.StatusInternalServerError, err.Error())
			return
		}
		a.zeremonieMerken(w, r, d, "")
		writeJSON(w, map[string]any{"options": opt})
	})

	mux.HandleFunc("POST /auth/passkey/login/finish", func(w http.ResponseWriter, r *http.Request) {
		if !eingang(w, r, nil) {
			return
		}
		ip := "ip:" + clientIP(r)
		if rest := a.gesperrt(ip); rest > 0 {
			fehlerJSON(w, http.StatusTooManyRequests, "Too many failed attempts. Please try again later.")
			return
		}
		z, ok := a.zeremonieHolen(w, r)
		if !ok {
			fehlerJSON(w, http.StatusBadRequest, "The request expired. Please try again.")
			return
		}
		wa, err := a.webauthnFuer(r)
		if err != nil {
			fehlerJSON(w, http.StatusInternalServerError, err.Error())
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil {
			fehlerJSON(w, http.StatusBadRequest, "request not readable")
			return
		}
		parsed, err := protocol.ParseCredentialRequestResponseBytes(body)
		if err != nil {
			a.fehlschlag(ip)
			fehlerJSON(w, http.StatusBadRequest, "Passkey response not readable.")
			return
		}
		var wer nutzer
		cred, err := wa.ValidateDiscoverableLogin(func(rawID, handle []byte) (webauthn.User, error) {
			h := base64.RawURLEncoding.EncodeToString(handle)
			for _, n := range a.nutzer.alle() {
				if n.Handle == h {
					wer = n
					return waNutzer{&wer}, nil
				}
			}
			return nil, errors.New("unknown passkey")
		}, z.daten, parsed)
		if err == nil && !a.nochBerechtigt(wer) {
			err = errors.New("no longer in the directory")
		}
		if err != nil || wer.Name == "" {
			a.fehlschlag(ip)
			log.Printf("login: passkey rejected from %s", clientIP(r))
			fehlerJSON(w, http.StatusUnauthorized, "This passkey is not known here.")
			return
		}
		a.erfolg(ip)
		id := base64.RawURLEncoding.EncodeToString(cred.ID)
		a.nutzer.aendern(wer.Name, func(x *nutzer) error {
			for i := range x.Passkeys {
				if x.Passkeys[i].ID == id {
					t := time.Now().UTC()
					x.Passkeys[i].Zuletzt = &t
					x.Passkeys[i].Cred.Authenticator.SignCount = cred.Authenticator.SignCount
				}
			}
			return nil
		})
		n, _ := a.nutzer.lies(wer.Name)
		a.anmelden(w, r, n)
	})
}

// ---------- Befehl: saga nutzer ----------

func runNutzer(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: saga user new|link|list|delete [-data dir] [-name name] [-url https://saga.test]")
		os.Exit(2)
	}
	args[0] = subcommand(args[0])
	fs := flag.NewFlagSet("user "+args[0], flag.ExitOnError)
	data := fs.String("data", "data", "data directory of the server")
	name := fs.String("name", "", "user name")
	admin := fs.Bool("admin", false, "user may delete repos")
	adresse := fs.String("url", "http://localhost:7420", "URL of the web UI for the setup link")
	parseFlags(fs, args[1:])
	pfad := filepath.Join(*data, "users.json")
	liste, err := readNutzer(pfad)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	link := func(n *nutzer) string {
		k := zufall(32)
		n.EinrichtSHA, n.EinrichtBis = sha(k), time.Now().Add(einrichtFrist).UTC()
		return strings.TrimRight(*adresse, "/") + "/setup#" + k
	}
	i := slices.IndexFunc(liste, func(n nutzer) bool { return n.Name == *name })
	switch args[0] {
	case "new":
		if !repoName.MatchString(*name) {
			fmt.Fprintln(os.Stderr, "-name missing or invalid (letters, digits, . _ -)")
			os.Exit(2)
		}
		if i >= 0 {
			fmt.Fprintf(os.Stderr, "user %q already exists – new link: saga user link -name %s\n", *name, *name)
			os.Exit(1)
		}
		n := nutzer{Name: *name, Admin: *admin, Erstellt: time.Now().UTC(), Handle: zufall(32)}
		l := link(&n)
		liste = append(liste, n)
		if err := writeNutzer(pfad, liste); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(l)
		fmt.Fprintf(os.Stderr, "user %q created. The link is valid for 24 hours and only once.\n", *name)
	case "link":
		if i < 0 {
			fmt.Fprintf(os.Stderr, "no user %q\n", *name)
			os.Exit(1)
		}
		l := link(&liste[i])
		if err := writeNutzer(pfad, liste); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(l)
		fmt.Fprintln(os.Stderr, "New setup link (24 hours, once). Using it resets the password and ends all sessions.")
	case "list":
		for _, n := range liste {
			stand := "password set"
			if n.PwHash == "" {
				stand = "waiting for setup"
			}
			fmt.Printf("%-20s %-24s %d passkey(s)%s  created %s\n", n.Name, stand, len(n.Passkeys),
				map[bool]string{true: "  admin", false: ""}[n.Admin], n.Erstellt.Local().Format("2006-01-02"))
		}
	case "delete":
		if i < 0 {
			fmt.Fprintf(os.Stderr, "no user %q\n", *name)
			os.Exit(1)
		}
		liste = slices.Delete(liste, i, i+1)
		if err := writeNutzer(pfad, liste); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		// Persönliche Tokens des Benutzers gehen mit.
		tokPfad := filepath.Join(*data, "tokens.json")
		if toks, err := readTokens(tokPfad); err == nil {
			rest := slices.DeleteFunc(slices.Clone(toks), func(e tokenEintrag) bool { return e.Besitzer == *name })
			if len(rest) != len(toks) {
				if err := writeTokens(tokPfad, rest); err != nil {
					fmt.Fprintln(os.Stderr, "Tokens:", err)
					os.Exit(1)
				}
				fmt.Printf("%d personal token(s) revoked\n", len(toks)-len(rest))
			}
		}
		fmt.Printf("user %q deleted – their sessions end now\n", *name)
	default:
		fmt.Fprintln(os.Stderr, "unknown subcommand:", args[0])
		os.Exit(2)
	}
}
