package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Sicherung: ein tar.gz mit je Repo einem git-Bundle (konsistenter Stand aller Refs,
// auch während Pushes) und den Dateien des Datenordners. Der Schlüssel der Secrets
// (secret.key) gehört NICHT hinein – er wird getrennt verwahrt, sonst öffnet ein
// gestohlenes Backup alle Secrets.
//
//	saga backup create -data data -out /backup/saga-$(date +%F).tar.gz
//	saga backup verify -file …            # Bundles, Prüfsummen, Zustand
//	saga backup restore -file … -data neu/   # nur in einen leeren Ordner

type sicherungManifest struct {
	Version  int               `json:"version"`
	Erstellt time.Time         `json:"created"`
	Repos    map[string]string `json:"repos"` // Repo → Prüfsumme der Refs
	Dateien  map[string]string `json:"files"` // Pfad im Archiv → sha256
}

// Dateien des Datenordners, die in die Sicherung gehören (Laufzeitdaten wie
// sessions.json, runner/, push-* bleiben draußen). nutzer.json und geheimnisse.json:
// alte Namen in einem noch nicht umgestellten Datenordner (der Server benennt sie beim Start um).
var sicherungDateien = []string{"state.json", "tokens.json", "users.json", "secrets.json", "events.jsonl", "nutzer.json", "geheimnisse.json"}

// Ordner: papierkorb und artefakte sind die alten Namen von trash und artifacts.
var sicherungOrdner = []string{"logs", "artifacts", "artefakte", "trash", "papierkorb"}

func refPruefsumme(dir string) string {
	r := refs(dir)
	namen := make([]string, 0, len(r))
	for n := range r {
		namen = append(namen, n)
	}
	sort.Strings(namen)
	h := sha256.New()
	for _, n := range namen {
		fmt.Fprintf(h, "%s %s\n", n, r[n])
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func sicherungErstellen(data, ziel string, mitArtefakten bool) (*sicherungManifest, error) {
	tmp, err := os.MkdirTemp(filepath.Dir(ziel), ".saga-sicherung-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	m := &sicherungManifest{Version: 1, Erstellt: time.Now().UTC(), Repos: map[string]string{}, Dateien: map[string]string{}}

	f, err := os.OpenFile(ziel+".tmp", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	hinein := func(quelle, name string) error {
		fi, err := os.Stat(quelle)
		if err != nil {
			return err
		}
		src, err := os.Open(quelle)
		if err != nil {
			return err
		}
		defer src.Close()
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: fi.Size(), ModTime: fi.ModTime(), Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		h := sha256.New()
		if _, err := io.Copy(io.MultiWriter(tw, h), src); err != nil {
			return err
		}
		m.Dateien[name] = hex.EncodeToString(h.Sum(nil))
		return nil
	}
	fehler := func(err error) (*sicherungManifest, error) {
		tw.Close()
		gz.Close()
		f.Close()
		os.Remove(ziel + ".tmp")
		return nil, err
	}

	eintraege, _ := os.ReadDir(filepath.Join(data, "repos"))
	for _, e := range eintraege {
		repo, ok := strings.CutSuffix(e.Name(), ".git")
		if !ok || !e.IsDir() || !repoName.MatchString(repo) {
			continue
		}
		dir := filepath.Join(data, "repos", e.Name())
		if len(refs(dir)) == 0 {
			continue // leeres Repo: nichts zu sichern
		}
		bundle := filepath.Join(tmp, repo+".bundle")
		if out, err := exec.Command("git", "-C", dir, "bundle", "create", "--quiet", bundle, "--branches", "--tags").CombinedOutput(); err != nil {
			return fehler(fmt.Errorf("bundle %s: %v %s", repo, err, out))
		}
		m.Repos[repo] = bundleRefSumme(bundle)
		if err := hinein(bundle, "repos/"+repo+".bundle"); err != nil {
			return fehler(err)
		}
	}
	for _, d := range sicherungDateien {
		if _, err := os.Stat(filepath.Join(data, d)); err == nil {
			if err := hinein(filepath.Join(data, d), d); err != nil {
				return fehler(err)
			}
		}
	}
	for _, ordner := range sicherungOrdner {
		if (ordner == "artifacts" || ordner == "artefakte") && !mitArtefakten {
			continue
		}
		filepath.WalkDir(filepath.Join(data, ordner), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.HasSuffix(p, ".tmp") {
				return nil
			}
			rel, _ := filepath.Rel(data, p)
			return hinein(p, filepath.ToSlash(rel))
		})
	}
	mb, _ := json.MarshalIndent(m, "", "  ")
	if err := tw.WriteHeader(&tar.Header{Name: "manifest.json", Mode: 0o600, Size: int64(len(mb)), ModTime: time.Now(), Typeflag: tar.TypeReg}); err != nil {
		return fehler(err)
	}
	tw.Write(mb)
	if err := tw.Close(); err != nil {
		return fehler(err)
	}
	if err := gz.Close(); err != nil {
		return fehler(err)
	}
	if err := f.Sync(); err != nil {
		return fehler(err)
	}
	f.Close()
	return m, os.Rename(ziel+".tmp", ziel)
}

// bundleRefSumme: Prüfsumme der Refs in einem Bundle (gleiche Form wie refPruefsumme).
func bundleRefSumme(bundle string) string {
	c := exec.Command("git", "bundle", "list-heads", bundle)
	c.Dir = os.TempDir() // list-heads braucht kein Repo, aber einen lesbaren Arbeitsordner
	out, _ := c.Output()
	zeilen := strings.Split(strings.TrimSpace(string(out)), "\n")
	sort.Slice(zeilen, func(a, b int) bool {
		fa, fb := strings.Fields(zeilen[a]), strings.Fields(zeilen[b])
		return len(fa) == 2 && len(fb) == 2 && fa[1] < fb[1]
	})
	h := sha256.New()
	for _, z := range zeilen {
		if f := strings.Fields(z); len(f) == 2 {
			fmt.Fprintf(h, "%s %s\n", f[1], f[0])
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// sicherungAuspacken entpackt in ordner und prüft Prüfsummen und Bundles.
func sicherungAuspacken(datei, ordner string) (*sicherungManifest, error) {
	f, err := os.Open(datei)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("not gzip: %v", err)
	}
	tr := tar.NewReader(gz)
	summen := map[string]string{}
	var m *sicherungManifest
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("archive corrupt: %v", err)
		}
		name := filepath.Clean(h.Name)
		if h.Typeflag != tar.TypeReg || strings.HasPrefix(name, "..") || filepath.IsAbs(name) {
			return nil, fmt.Errorf("unexpected entry %q", h.Name)
		}
		if name == "manifest.json" {
			m = &sicherungManifest{}
			roh, err := io.ReadAll(io.LimitReader(tr, 64<<20))
			if err == nil {
				err = json.Unmarshal(altJSON(roh), m) // ältere Sicherungen: "dateien", "erstellt"
			}
			if err != nil {
				return nil, fmt.Errorf("manifest.json: %v", err)
			}
			continue
		}
		ziel := filepath.Join(ordner, name)
		os.MkdirAll(filepath.Dir(ziel), 0o700)
		out, err := os.OpenFile(ziel, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return nil, err
		}
		hs := sha256.New()
		_, err = io.Copy(io.MultiWriter(out, hs), tr)
		out.Close()
		if err != nil {
			return nil, err
		}
		summen[filepath.ToSlash(name)] = hex.EncodeToString(hs.Sum(nil))
	}
	if m == nil {
		return nil, errors.New("manifest.json missing – not a complete backup")
	}
	for name, soll := range m.Dateien {
		if got, da := summen[name]; !da || soll == "" || got != soll {
			return nil, fmt.Errorf("%s: checksum mismatch or file missing", name)
		}
	}
	// git bundle verify braucht ein Repo – unabhängig vom Arbeitsordner (der Dienst läuft in /).
	// Außerhalb des Entpackordners: Das Archiv darf keine Konfiguration (config,
	// objects/info/alternates) in das Prüf-Repo schmuggeln.
	pruefRepo := ""
	if len(m.Repos) > 0 {
		d, err := os.MkdirTemp("", "saga-pruef-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(d)
		pruefRepo = filepath.Join(d, "pruef.git")
		if out, err := exec.Command("git", "init", "-q", "--bare", pruefRepo).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("verify repo: %v %s", err, out)
		}
	}
	for repo, soll := range m.Repos {
		if !repoName.MatchString(repo) {
			return nil, fmt.Errorf("manifest: invalid repo name %q", repo)
		}
		b := filepath.Join(ordner, "repos", repo+".bundle")
		if out, err := exec.Command("git", "-C", pruefRepo, "bundle", "verify", "--quiet", b).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("bundle %s invalid: %s", repo, strings.TrimSpace(string(out)))
		}
		if bundleRefSumme(b) != soll {
			return nil, fmt.Errorf("bundle %s: refs do not match the manifest", repo)
		}
	}
	if _, err := os.Stat(filepath.Join(ordner, "state.json")); err == nil {
		var st savedState
		b, _ := os.ReadFile(filepath.Join(ordner, "state.json"))
		if json.Unmarshal(altJSON(b), &st) != nil || st.Pipelines == nil {
			return nil, errors.New("state.json not readable")
		}
	}
	return m, nil
}

func sicherungZurueckspielen(datei, data string) (*sicherungManifest, error) {
	if eintraege, err := os.ReadDir(data); err == nil && len(eintraege) > 0 {
		return nil, fmt.Errorf("%s is not empty – restore only into an empty directory", data)
	}
	tmp, err := os.MkdirTemp("", "saga-zurueck-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	m, err := sicherungAuspacken(datei, tmp)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(data, "repos"), 0o755); err != nil {
		return nil, err
	}
	for repo := range m.Repos {
		ziel := filepath.Join(data, "repos", repo+".git")
		if out, err := exec.Command("git", "clone", "--quiet", "--mirror", filepath.Join(tmp, "repos", repo+".bundle"), ziel).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("%s: %v %s", repo, err, out)
		}
		exec.Command("git", "-C", ziel, "remote", "remove", "origin").Run()
		for _, kv := range [][2]string{{"http.receivepack", "true"}, {"uploadpack.allowAnySHA1InWant", "true"}, {"core.fsync", "all"},
			{"core.logAllRefUpdates", "always"}, {"gc.reflogExpire", "never"}, {"gc.reflogExpireUnreachable", "never"}} {
			exec.Command("git", "-C", ziel, "config", kv[0], kv[1]).Run()
		}
		if refPruefsumme(ziel) != m.Repos[repo] {
			return nil, fmt.Errorf("%s: refs do not match after restore", repo)
		}
	}
	for name := range m.Dateien {
		if strings.HasPrefix(name, "repos/") {
			continue
		}
		ziel := filepath.Join(data, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(ziel), 0o755)
		if err := os.Rename(filepath.Join(tmp, filepath.FromSlash(name)), ziel); err != nil {
			b, rerr := os.ReadFile(filepath.Join(tmp, filepath.FromSlash(name)))
			if rerr != nil || os.WriteFile(ziel, b, 0o600) != nil {
				return nil, fmt.Errorf("%s: %v", name, err)
			}
		}
	}
	return m, nil
}

func runSicherung(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: saga backup create|verify|restore [-data dir] [-out file] [-file file]")
		os.Exit(2)
	}
	args[0] = subcommand(args[0])
	fs := flag.NewFlagSet("backup "+args[0], flag.ExitOnError)
	data := fs.String("data", "data", "data directory of the server (restore: empty target directory)")
	ziel := fs.String("out", "", "output file, e.g. /backup/saga-2026-11-26.tar.gz")
	datei := fs.String("file", "", "backup file")
	artefakte := fs.Bool("artifacts", true, "include artifacts")
	parseFlags(fs, args[1:])
	var m *sicherungManifest
	var err error
	switch args[0] {
	case "create":
		if *ziel == "" {
			*ziel = fmt.Sprintf("saga-%s.tar.gz", time.Now().Format("2006-01-02-1504"))
		}
		m, err = sicherungErstellen(*data, *ziel, *artefakte)
		if err == nil {
			fmt.Printf("backup %s: %d repos, %d files. The secrets key (%s) is NOT included – keep it separately.\n",
				*ziel, len(m.Repos), len(m.Dateien), standardSchluessel())
		}
	case "verify":
		tmp, _ := os.MkdirTemp("", "saga-pruefen-")
		m, err = sicherungAuspacken(*datei, tmp)
		os.RemoveAll(tmp) // vor einem möglichen os.Exit: defer liefe dann nicht
		if err == nil {
			fmt.Printf("backup from %s is OK: %d repos, %d files\n", m.Erstellt.Local().Format("2006-01-02 15:04"), len(m.Repos), len(m.Dateien))
		}
	case "restore":
		m, err = sicherungZurueckspielen(*datei, *data)
		if err == nil {
			fmt.Printf("restored to %s: %d repos. Then: saga server -data %s (hooks are installed on start)\n", *data, len(m.Repos), *data)
		}
	default:
		err = fmt.Errorf("unknown subcommand: %s", args[0])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
