package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Secrets (CI-Variablen mit geheimem Wert): verschlüsselt mit AES-256-GCM in
// data/geheimnisse.json. Der Schlüssel liegt außerhalb des Datenordners
// (Standard ~/.config/saga/geheim.key) – eine Kopie der Daten allein verrät nichts.
//
// Wer bekommt ein Secret?
//   - geschützt (Standard): nur Läufe auf main und auf Tags. Branch-Läufe und
//     Kandidaten im Merge-Train enthalten Code, der noch nicht gelandet ist, und
//     bekommen sie nie.
//   - mit Umgebung: nur Jobs mit genau dieser environment.
// Der Runner bekommt die Werte nur für den einen Versuch und maskiert sie im Log.

type geheimEintrag struct {
	Repo       string    `json:"repo"`
	Name       string    `json:"name"`
	Umgebung   string    `json:"environment,omitempty"`
	Geschuetzt bool      `json:"protected"`
	Wert       string    `json:"value"` // base64(nonce || chiffre)
	Geaendert  time.Time `json:"updated"`
}

type geheimStore struct {
	pfad, schluesselPfad string
	mu                   sync.Mutex
	schreibMu            sync.Mutex // ein Schreiber zur Zeit (lesen, ändern, ersetzen)
	mtime                time.Time
	groesse              int64
	liste                []geheimEintrag
}

var geheimName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,99}$`)

func standardSchluessel() string {
	if p := envNeu("SAGA_SECRET_KEY", "SAGA_GEHEIM_SCHLUESSEL"); p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	return schluesselDatei(filepath.Join(home, ".config", "saga"))
}

// schluesselDatei: secret.key im Ordner; die alte geheim.key gilt, solange nur sie existiert.
func schluesselDatei(ordner string) string {
	neu, alt := filepath.Join(ordner, "secret.key"), filepath.Join(ordner, "geheim.key")
	if _, err := os.Stat(neu); os.IsNotExist(err) {
		if _, err := os.Stat(alt); err == nil {
			return alt
		}
	}
	return neu
}

func neuerGeheimStore(data string) *geheimStore {
	return &geheimStore{pfad: altDatei(filepath.Join(data, "secrets.json")), schluesselPfad: standardSchluessel()}
}

func (g *geheimStore) schluessel(anlegen bool) ([]byte, error) {
	b, err := os.ReadFile(g.schluesselPfad)
	if err == nil {
		k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
		if err != nil || len(k) != 32 {
			return nil, fmt.Errorf("key %s is invalid", g.schluesselPfad)
		}
		return k, nil
	}
	if !anlegen || !os.IsNotExist(err) {
		return nil, fmt.Errorf("key %s is missing", g.schluesselPfad)
	}
	k := make([]byte, 32)
	rand.Read(k)
	os.MkdirAll(filepath.Dir(g.schluesselPfad), 0o700)
	if err := os.WriteFile(g.schluesselPfad, []byte(base64.StdEncoding.EncodeToString(k)+"\n"), 0o600); err != nil {
		return nil, err
	}
	return k, nil
}

func (g *geheimStore) lies() []geheimEintrag {
	g.mu.Lock()
	defer g.mu.Unlock()
	fi, err := os.Stat(g.pfad)
	if err != nil {
		return nil
	}
	if !fi.ModTime().Equal(g.mtime) || fi.Size() != g.groesse || g.liste == nil {
		b, _ := os.ReadFile(g.pfad)
		var l []geheimEintrag
		json.Unmarshal(altJSON(b), &l)
		g.liste, g.mtime, g.groesse = l, fi.ModTime(), fi.Size()
	}
	return g.liste
}

// ablegen schreibt die Liste atomar und übernimmt sie sofort in den Zwischenspeicher.
// Ohne das sah ein zweiter Schreiber im selben Zeitstempel-Takt (grobe mtime, z. B. in
// Containern) noch die alte Liste und überschrieb den ersten Eintrag (#901).
func (g *geheimStore) ablegen(liste []geheimEintrag) error {
	b, _ := json.MarshalIndent(liste, "", "  ")
	tmp := g.pfad + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, g.pfad); err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.liste = slices.Clone(liste)
	if g.liste == nil {
		g.liste = []geheimEintrag{}
	}
	if fi, err := os.Stat(g.pfad); err == nil {
		g.mtime, g.groesse = fi.ModTime(), fi.Size()
	}
	return nil
}

func zusatz(e geheimEintrag) []byte { return []byte(e.Repo + "\x00" + e.Name + "\x00" + e.Umgebung) }

func verschluesseln(k []byte, e *geheimEintrag, klar []byte) error {
	b, err := aes.NewCipher(k)
	if err != nil {
		return err
	}
	gcm, _ := cipher.NewGCM(b)
	nonce := make([]byte, gcm.NonceSize())
	rand.Read(nonce)
	e.Wert = base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, klar, zusatz(*e)))
	return nil
}

func entschluesseln(k []byte, e geheimEintrag) (string, error) {
	roh, err := base64.StdEncoding.DecodeString(e.Wert)
	if err != nil {
		return "", err
	}
	b, err := aes.NewCipher(k)
	if err != nil {
		return "", err
	}
	gcm, _ := cipher.NewGCM(b)
	if len(roh) < gcm.NonceSize() {
		return "", errors.New("entry is corrupt")
	}
	klar, err := gcm.Open(nil, roh[:gcm.NonceSize()], roh[gcm.NonceSize():], zusatz(e))
	if err != nil {
		return "", fmt.Errorf("%s cannot be decrypted (wrong key?)", e.Name)
	}
	return string(klar), nil
}

// geheimnisseFuer: Secrets, die dieser Job bekommen darf (unter s.mu).
func (s *Server) geheimnisseFuer(j *Job) (map[string]string, error) {
	if s.geheimnisse == nil {
		return nil, nil
	}
	vertraut := s.vertraut(j)
	var passend []geheimEintrag
	for _, e := range s.geheimnisse.lies() {
		if e.Repo != j.Repo || (e.Umgebung != "" && e.Umgebung != j.Umgebung) || (e.Geschuetzt && !vertraut) {
			continue
		}
		passend = append(passend, e)
	}
	if len(passend) == 0 {
		return nil, nil
	}
	k, err := s.geheimnisse.schluessel(false)
	if err != nil {
		return nil, err
	}
	// Umgebungsgebundene Werte gehen vor allgemeinen gleichen Namens.
	sort.SliceStable(passend, func(a, b int) bool { return passend[a].Umgebung == "" && passend[b].Umgebung != "" })
	out := map[string]string{}
	for _, e := range passend {
		v, err := entschluesseln(k, e)
		if err != nil {
			return nil, err
		}
		out[e.Name] = v
	}
	return out, nil
}

// vertraut: Läufe auf main und auf Tags, deren Commit in main liegt (nicht im
// Merge-Train) – nur sie bekommen geschützte Secrets und Docker-Zugang (unter s.mu).
func (s *Server) vertraut(j *Job) bool {
	p := s.pipelines[j.PipelineID]
	return p != nil && !p.Unvertraut && p.Quelle != "merge_train" && (j.Ref == landTarget || strings.HasPrefix(j.Ref, "tags/"))
}

// ---------- Befehl: saga geheimnis ----------

func runGeheimnis(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: saga secret set|list|delete -repo r [-name N] [-environment e] [-unprotected]  (value via stdin)")
		os.Exit(2)
	}
	args[0] = subcommand(args[0])
	fs := flag.NewFlagSet("secret "+args[0], flag.ExitOnError)
	data := fs.String("data", "data", "data directory of the server")
	repo := fs.String("repo", "", "repo")
	name := fs.String("name", "", "variable name, e.g. DEPLOY_SSH_KEY")
	umgebung := fs.String("environment", "", "only for jobs with this environment (e.g. production)")
	ungeschuetzt := fs.Bool("unprotected", false, "also for branch pipelines (careful: they run code that has not landed yet)")
	parseFlags(fs, args[1:])
	g := neuerGeheimStore(*data)
	liste := slices.Clone(g.lies())
	passt := func(e geheimEintrag) bool { return e.Repo == *repo && e.Name == *name && e.Umgebung == *umgebung }
	schreiben := func() {
		b, _ := json.MarshalIndent(liste, "", "  ")
		tmp := g.pfad + ".tmp"
		if err := os.WriteFile(tmp, b, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Rename(tmp, g.pfad)
	}
	switch args[0] {
	case "set":
		if !repoName.MatchString(*repo) || !geheimName.MatchString(*name) {
			fmt.Fprintln(os.Stderr, "-repo and -name required (name: letters, digits, _)")
			os.Exit(2)
		}
		wert, err := io.ReadAll(io.LimitReader(os.Stdin, 64<<10))
		if err != nil || len(wert) == 0 {
			fmt.Fprintln(os.Stderr, "pass the value via stdin, e.g.: saga secret set … < file")
			os.Exit(2)
		}
		wert = []byte(strings.TrimSuffix(string(wert), "\n"))
		k, err := g.schluessel(true)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		e := geheimEintrag{Repo: *repo, Name: *name, Umgebung: *umgebung, Geschuetzt: !*ungeschuetzt, Geaendert: time.Now().UTC()}
		if err := verschluesseln(k, &e, wert); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		liste = slices.DeleteFunc(liste, passt)
		liste = append(liste, e)
		schreiben()
		fmt.Printf("secret %s for %s saved (%s%s)\n", *name, *repo, map[bool]string{true: "main and tags only", false: "all branches"}[e.Geschuetzt],
			map[bool]string{true: ", environment " + *umgebung, false: ""}[*umgebung != ""])
	case "list":
		for _, e := range liste {
			if *repo != "" && e.Repo != *repo {
				continue
			}
			fmt.Printf("%-20s %-28s %-12s %-18s updated %s\n", e.Repo, e.Name, e.Umgebung,
				map[bool]string{true: "protected", false: "all branches"}[e.Geschuetzt], e.Geaendert.Local().Format("2006-01-02 15:04"))
		}
	case "delete":
		n := len(liste)
		liste = slices.DeleteFunc(liste, passt)
		if len(liste) == n {
			fmt.Fprintln(os.Stderr, "no such secret")
			os.Exit(1)
		}
		schreiben()
		fmt.Printf("secret %s for %s deleted\n", *name, *repo)
	default:
		fmt.Fprintln(os.Stderr, "unknown subcommand:", args[0])
		os.Exit(2)
	}
}
