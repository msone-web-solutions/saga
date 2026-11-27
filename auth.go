package main

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Anmeldung: Jeder Zugriff braucht ein Token. Tokens haben Rollen:
//
//	lesen      Lese-API, Ereignisstrom, git clone/fetch
//	schreiben  zusätzlich git push und saga land
//	runner     Jobs annehmen und Ergebnisse melden, Quellstand per git holen
//	admin      Repos löschen (sie wandern in den Papierkorb data/papierkorb)
//
// Optional ist ein Token auf bestimmte Repos beschränkt (Feld repos).
//
// Abgelegt wird nur der SHA-256 des Tokens (data/tokens.json). Das Token selbst
// sieht man genau einmal, beim Anlegen. Git meldet sich per Basic Auth an
// (Benutzername egal, Passwort = Token), alles andere per Bearer-Header.

var rollen = []string{"lesen", "schreiben", "runner", "admin"}

type tokenEintrag struct {
	Name   string   `json:"name"`
	Rollen []string `json:"rollen"`
	Repos  []string `json:"repos,omitempty"` // leer = alle Repos
	// Besitzer: Benutzer, dem das Token gehört. Pushes damit zählen als seine –
	// er kann einen Merge-Request mit seinen Commits nicht selbst freigeben.
	Besitzer string `json:"besitzer,omitempty"`
	// NurBranches (Runner-Tokens): Runner mit diesem Token bekommen nie vertraute Jobs
	// (main, Tags) und damit weder Secrets noch Docker-Zugang.
	NurBranches bool `json:"nur_branches,omitempty"`
	// Maschine: Token eines Agenten oder Skripts – ausdrücklich keiner Person zugeordnet.
	Maschine bool      `json:"maschine,omitempty"`
	Hash     string    `json:"hash"`
	Erstellt time.Time `json:"erstellt"`
}

type tokenStore struct {
	path  string
	mu    sync.Mutex
	mtime time.Time
	size  int64
	byHex map[string]tokenEintrag
}

func tokenHash(tok string) string {
	h := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(h[:])
}

func readTokens(path string) ([]tokenEintrag, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []tokenEintrag
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("%s nicht lesbar: %v", path, err)
	}
	return list, nil
}

// lookup liest die Datei neu, sobald sie sich geändert hat – neue oder
// entzogene Tokens gelten sofort, ohne Neustart.
func (t *tokenStore) lookup(tok string) (tokenEintrag, bool) {
	if !strings.HasPrefix(tok, "saga_") || len(tok) > 200 {
		return tokenEintrag{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if fi, err := os.Stat(t.path); err != nil {
		t.byHex = nil
	} else if !fi.ModTime().Equal(t.mtime) || fi.Size() != t.size || t.byHex == nil {
		list, err := readTokens(t.path)
		if err != nil {
			// Kaputte Datei: niemand kommt rein, statt dass alte Rechte weiter gelten.
			t.byHex = map[string]tokenEintrag{}
		} else {
			t.byHex = map[string]tokenEintrag{}
			for _, e := range list {
				t.byHex[e.Hash] = e
			}
		}
		t.mtime, t.size = fi.ModTime(), fi.Size()
	}
	want := tokenHash(tok)
	for h, e := range t.byHex {
		if subtle.ConstantTimeCompare([]byte(h), []byte(want)) == 1 {
			return e, true
		}
	}
	return tokenEintrag{}, false
}

func (e tokenEintrag) darf(rolle string) bool {
	switch rolle {
	case "git-lesen": // clone/fetch: alle Rollen, auch der Runner, der den Quellstand holt
		return len(e.Rollen) > 0
	case "lesen":
		return slices.Contains(e.Rollen, "lesen") || slices.Contains(e.Rollen, "schreiben")
	}
	return slices.Contains(e.Rollen, rolle)
}

// ---------- Middleware ----------

// erlaubterHost wehrt DNS-Rebinding ab: Eine fremde Webseite, deren Name auf
// 127.0.0.1 zeigt, schickt ihren eigenen Host-Namen mit und wird abgewiesen.
func (s *Server) erlaubterHost(host string) bool {
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	h = strings.ToLower(strings.Trim(h, "[]"))
	if h == "127.0.0.1" || h == "localhost" || h == "::1" {
		return true
	}
	return slices.Contains(s.hosts, h)
}

func tokenAus(r *http.Request) string {
	if a := r.Header.Get("Authorization"); strings.HasPrefix(a, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(a, "Bearer "))
	}
	// Basic nur für git: Ein Browser, der Zugangsdaten für /git/ gespeichert hat, würde
	// sie sonst auch bei fremden Formular-POSTs an /api mitschicken.
	if _, pw, ok := r.BasicAuth(); ok && strings.HasPrefix(r.URL.Path, "/git/") {
		return pw
	}
	return ""
}

// rolleFuer legt fest, welche Rolle eine Anfrage braucht.
func rolleFuer(r *http.Request) string {
	p := r.URL.Path
	switch {
	case strings.HasPrefix(p, "/runner/"):
		return "runner"
	case strings.HasPrefix(p, "/git/"):
		if strings.HasSuffix(p, "/git-receive-pack") || r.URL.Query().Get("service") == "git-receive-pack" {
			return "schreiben"
		}
		return "git-lesen"
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		return "schreiben"
	default:
		return "lesen"
	}
}

type ctxKey struct{}

func (s *Server) anmeldung(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.erlaubterHost(r.Host) {
			http.Error(w, "unbekannter Host", http.StatusMisdirectedRequest)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if oberflaecheOeffentlich(r) {
			next.ServeHTTP(w, r)
			return
		}
		tok := tokenAus(r)
		if tok == "" && s.konten != nil {
			if si, n := s.konten.sitzungVon(r); si != nil {
				s.alsMensch(w, r, si, n, next)
				return
			}
		}
		e, ok := s.tokens.lookup(tok)
		if ok && e.Besitzer != "" && s.konten != nil {
			// Persönliches Token eines Verzeichnis-Benutzers: gilt nur, solange er dort steht.
			// Persönliche Tokens gelten nur, solange es den Benutzer gibt.
			if n, da := s.konten.nutzer.lies(e.Besitzer); !da || !s.konten.nochBerechtigt(n) {
				ok = false
			}
		}
		if !ok {
			if strings.HasPrefix(r.URL.Path, "/git/") {
				// Basic-Aufforderung: git fragt dann nach Zugangsdaten.
				w.Header().Set("WWW-Authenticate", `Basic realm="Saga", charset="UTF-8"`)
			}
			http.Error(w, "Anmeldung nötig: Token als Passwort (git) oder als Bearer-Header, im Browser über /anmelden", http.StatusUnauthorized)
			return
		}
		if len(e.Repos) > 0 {
			repo, ok := repoAusPfad(r.URL.Path)
			if !ok || !slices.Contains(e.Repos, repo) {
				http.Error(w, fmt.Sprintf("Token %q gilt nur für: %s", e.Name, strings.Join(e.Repos, ", ")), http.StatusForbidden)
				return
			}
		}
		if rolle := rolleFuer(r); !e.darf(rolle) {
			if rolle == "git-lesen" {
				rolle = "lesen"
			}
			http.Error(w, fmt.Sprintf("Token %q fehlt die Rolle %q", e.Name, rolle), http.StatusForbidden)
			return
		}
		r.Header.Del("Authorization") // nicht an git-http-backend weiterreichen
		r.Header.Set("X-Saga-Token", e.Name)
		r.Header.Set("X-Saga-Rollen", strings.Join(e.Rollen, ","))
		person, nurBranches := e.Name, ""
		if e.Besitzer != "" {
			person = "nutzer:" + e.Besitzer
		} else if !e.Maschine && slices.Contains(e.Rollen, "schreiben") {
			// Altbestand ohne Zuordnung: Dahinter kann jeder stecken – Pushes damit sperren
			// Freigaben (fail closed), bis das Token zugeordnet ist.
			person = unzugeordnet + e.Name
		}
		if e.NurBranches {
			nurBranches = "1"
		}
		r.Header.Set("X-Saga-Person", person)
		r.Header.Set("X-Saga-Nur-Branches", nurBranches)
		next.ServeHTTP(w, r)
	})
}

// alsMensch lässt eine angemeldete Browser-Sitzung an die API: lesen und schreiben wie
// ein Token mit Rolle schreiben (admin nur für Admins), nie an Runner- oder Git-Pfade.
// Schreibende Aufrufe brauchen das CSRF-Token der Sitzung.
func (s *Server) alsMensch(w http.ResponseWriter, r *http.Request, si *sitzung, n nutzer, next http.Handler) {
	if strings.HasPrefix(r.URL.Path, "/runner/") || strings.HasPrefix(r.URL.Path, "/git/") {
		http.Error(w, "Git und Runner nur mit Token", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Saga-CSRF")), []byte(si.CSRF)) != 1 {
			http.Error(w, "CSRF-Token fehlt oder ist falsch", http.StatusForbidden)
			return
		}
	}
	rs := []string{"lesen", "schreiben"}
	if n.Admin {
		rs = append(rs, "admin")
	}
	if rolle := rolleFuer(r); rolle != "lesen" && rolle != "schreiben" && !slices.Contains(rs, rolle) {
		http.Error(w, fmt.Sprintf("Benutzer %q fehlt die Rolle %q", n.Name, rolle), http.StatusForbidden)
		return
	}
	r.Header.Del("Authorization")
	r.Header.Set("X-Saga-Token", "nutzer:"+n.Name)
	r.Header.Set("X-Saga-Rollen", strings.Join(rs, ","))
	r.Header.Set("X-Saga-Person", "nutzer:"+n.Name)
	r.Header.Del("X-Saga-Nur-Branches")
	next.ServeHTTP(w, r)
}

// repoAusPfad: Repo einer Anfrage, die genau ein Repo betrifft. Alles Übergreifende
// (Zustand, Kennzahlen, Ereignisse) gilt als kein Repo – für beschränkte Tokens gesperrt.
func repoAusPfad(p string) (string, bool) {
	if rest, ok := strings.CutPrefix(p, "/git/"); ok {
		if i := strings.Index(rest, ".git/"); i > 0 && repoName.MatchString(rest[:i]) {
			return rest[:i], true
		}
		return "", false
	}
	if rest, ok := strings.CutPrefix(p, "/api/repos/"); ok {
		name, _, _ := strings.Cut(rest, "/")
		return name, repoName.MatchString(name)
	}
	return "", false
}

// hatRolle prüft die Rollen des angemeldeten Tokens (von anmeldung gesetzt, vom Client nicht fälschbar).
func hatRolle(r *http.Request, rolle string) bool {
	return slices.Contains(strings.Split(r.Header.Get("X-Saga-Rollen"), ","), rolle)
}

// nutzerDa: gibt es den Benutzer im Datenordner?
func nutzerDa(data, name string) bool {
	l, err := readNutzer(filepath.Join(data, "nutzer.json"))
	return err == nil && slices.ContainsFunc(l, func(n nutzer) bool { return n.Name == name })
}

// wer liefert den Namen des angemeldeten Tokens (für Ereignisse und Landungen).
// unzugeordnet: Präfix für Pushes mit Schreib-Tokens ohne Besitzer und ohne -maschine.
const unzugeordnet = "unzugeordnet:"

func wer(r *http.Request) string {
	return r.Header.Get("X-Saga-Token")
}

// person: der Mensch hinter der Anfrage – der Benutzer der Sitzung oder der Besitzer
// des Tokens; bei Tokens ohne Besitzer der Token-Name.
func person(r *http.Request) string {
	if p := r.Header.Get("X-Saga-Person"); p != "" {
		return p
	}
	return wer(r)
}

// ---------- Befehl: saga token ----------

func neuesToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return "saga_" + base64.RawURLEncoding.EncodeToString(b)
}

func writeTokens(path string, list []tokenEintrag) error {
	sort.Slice(list, func(a, b int) bool { return list[a].Name < list[b].Name })
	b, _ := json.MarshalIndent(list, "", "  ")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func runToken(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Aufruf: saga token neu|liste|zuordnen|entziehen [-data ordner] …")
		os.Exit(2)
	}
	fs := flag.NewFlagSet("token "+args[0], flag.ExitOnError)
	data := fs.String("data", "data", "Datenordner des Servers")
	name := fs.String("name", "", "Name des Tokens (z. B. marcel, brokkr, runner-mac)")
	rolleArg := fs.String("rollen", "schreiben", "Rollen, kommagetrennt: lesen, schreiben, runner, admin")
	repoArg := fs.String("repos", "", "nur diese Repos, kommagetrennt (leer = alle)")
	datei := fs.String("datei", "", "Token in diese Datei schreiben (0600) statt auszugeben")
	besitzer := fs.String("besitzer", "", "Benutzer, dem das Token gehört (seine Pushes zählen bei Freigaben als eigene)")
	maschine := fs.Bool("maschine", false, "Token eines Agenten oder Skripts (keiner Person zugeordnet)")
	nurBranches := fs.Bool("nur-branches", false, "Runner-Token: nie vertraute Jobs (main, Tags), also keine Secrets, kein Docker-Zugang")
	fs.Parse(args[1:])
	path := filepath.Join(*data, "tokens.json")
	list, err := readTokens(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	switch args[0] {
	case "zuordnen":
		if *name == "" || (*besitzer == "") == !*maschine || (*besitzer != "" && !repoName.MatchString(*besitzer)) {
			fmt.Fprintln(os.Stderr, "Aufruf: saga token zuordnen -name N (-besitzer <benutzer> | -maschine)")
			os.Exit(2)
		}
		if *besitzer != "" && !nutzerDa(*data, *besitzer) {
			fmt.Fprintf(os.Stderr, "Benutzer %q gibt es nicht – erst anlegen (LDAP: einmal anmelden)\n", *besitzer)
			os.Exit(2)
		}
		gefunden := false
		for i := range list {
			if list[i].Name == *name {
				list[i].Besitzer, list[i].Maschine, gefunden = *besitzer, *maschine, true
			}
		}
		if !gefunden {
			fmt.Fprintf(os.Stderr, "Token %s gibt es nicht\n", *name)
			os.Exit(1)
		}
		if err := writeTokens(path, list); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("Token %s zugeordnet\n", *name)
	case "neu":
		if !repoName.MatchString(*name) {
			fmt.Fprintln(os.Stderr, "-name fehlt oder ist ungültig")
			os.Exit(2)
		}
		var rs []string
		for _, r := range strings.Split(*rolleArg, ",") {
			r = strings.TrimSpace(r)
			if !slices.Contains(rollen, r) {
				fmt.Fprintf(os.Stderr, "unbekannte Rolle %q (erlaubt: %s)\n", r, strings.Join(rollen, ", "))
				os.Exit(2)
			}
			rs = append(rs, r)
		}
		// Gleicher Name: altes Token wird ersetzt (Rotation).
		list = slices.DeleteFunc(list, func(e tokenEintrag) bool { return e.Name == *name })
		tok := neuesToken()
		var repos []string
		for _, r := range strings.Split(*repoArg, ",") {
			if r = strings.TrimSpace(r); r != "" {
				if !repoName.MatchString(r) {
					fmt.Fprintf(os.Stderr, "ungültiger Repo-Name %q\n", r)
					os.Exit(2)
				}
				repos = append(repos, r)
			}
		}
		if *besitzer != "" && !repoName.MatchString(*besitzer) {
			fmt.Fprintln(os.Stderr, "ungültiger Besitzer")
			os.Exit(2)
		}
		// Nur für bestehende Benutzer: Ein Token für einen Namen, den es (noch) nicht gibt,
		// würde später einem anderen gehören, der so heißt.
		if *besitzer != "" && !nutzerDa(*data, *besitzer) {
			fmt.Fprintf(os.Stderr, "Benutzer %q gibt es nicht – erst anlegen (LDAP: einmal anmelden)\n", *besitzer)
			os.Exit(2)
		}
		// Wer schreiben darf, pusht: Saga muss wissen, ob dahinter ein Benutzer steht –
		// sonst könnte er eigene Commits im Browser selbst freigeben.
		if slices.Contains(rs, "schreiben") && (*besitzer == "") == !*maschine {
			fmt.Fprintln(os.Stderr, "Token mit Rolle schreiben: entweder -besitzer <benutzer> (persönliches Token) oder -maschine (Agent, Skript)")
			os.Exit(2)
		}
		list = append(list, tokenEintrag{Name: *name, Rollen: rs, Repos: repos, Hash: tokenHash(tok), Erstellt: time.Now().UTC(),
			Besitzer: *besitzer, NurBranches: *nurBranches, Maschine: *maschine})
		if err := writeTokens(path, list); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if *datei != "" {
			if err := os.MkdirAll(filepath.Dir(*datei), 0o700); err == nil {
				err = os.WriteFile(*datei, []byte(tok+"\n"), 0o600)
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			fmt.Printf("Token %q (%s) angelegt und in %s abgelegt\n", *name, strings.Join(rs, ", "), *datei)
		} else {
			fmt.Println(tok)
			fmt.Fprintf(os.Stderr, "Token %q (%s) angelegt – wird nur jetzt angezeigt\n", *name, strings.Join(rs, ", "))
		}
	case "liste":
		for _, e := range list {
			repos := "alle Repos"
			if len(e.Repos) > 0 {
				repos = strings.Join(e.Repos, ", ")
			}
			fmt.Printf("%-20s %-26s %-24s angelegt %s\n", e.Name, strings.Join(e.Rollen, ", "), repos, e.Erstellt.Local().Format("02.01.2006 15:04"))
		}
	case "entziehen":
		n := len(list)
		list = slices.DeleteFunc(list, func(e tokenEintrag) bool { return e.Name == *name })
		if len(list) == n {
			fmt.Fprintf(os.Stderr, "kein Token %q\n", *name)
			os.Exit(1)
		}
		if err := writeTokens(path, list); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("Token %q entzogen – gilt ab sofort nicht mehr\n", *name)
	default:
		fmt.Fprintln(os.Stderr, "unbekannt:", args[0])
		os.Exit(2)
	}
}

// ---------- Token auf Client-Seite ----------

// clientToken: SAGA_TOKEN, sonst ~/.config/saga/token.
func clientToken() string {
	if t := strings.TrimSpace(os.Getenv("SAGA_TOKEN")); t != "" {
		return t
	}
	home, _ := os.UserHomeDir()
	b, err := os.ReadFile(filepath.Join(home, ".config", "saga", "token"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func readTokenFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// runCredential ist ein git-Credential-Helper:
//
//	git config credential.http://127.0.0.1:7420.helper '!/pfad/saga credential'
//
// Er liefert das Token nur für lokale Saga-Adressen und speichert nichts.
func runCredential(args []string) {
	if len(args) == 0 || args[0] != "get" {
		return // store/erase: nichts zu tun
	}
	host := ""
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "host="); ok {
			host = v
		}
	}
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	if h != "127.0.0.1" && h != "localhost" && h != "[::1]" && h != "::1" {
		return
	}
	if tok := clientToken(); tok != "" {
		fmt.Printf("username=saga\npassword=%s\n", tok)
	}
}

// authGet stellt eine GET-Anfrage mit Token.
func authGet(url, tok string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	return http.DefaultClient.Do(req)
}

// gitAuthEnv gibt git das Token als Header mit, ohne dass es in der
// Befehlszeile (ps) oder einer Konfigurationsdatei steht.
func gitAuthEnv(tok string) []string {
	if tok == "" {
		return nil
	}
	return []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.extraHeader", "GIT_CONFIG_VALUE_0=Authorization: Bearer " + tok}
}
