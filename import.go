package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// Import: ein Repo aus GitLab (oder jedem Git-Server) mit allen Branches und Tags,
// auf Wunsch samt CI-Variablen aus der GitLab-API (als verschlüsselte Secrets).
// Importierte Stände lösen keine Läufe aus – erst der nächste Push.

type importAuftrag struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	Benutzer  string `json:"benutzer"`
	Token     string `json:"token"`
	GitlabAPI string `json:"gitlab_api"`     // z. B. https://gitlab.firma.de
	Projekt   string `json:"gitlab_projekt"` // z. B. gruppe/app
}

func (s *Server) apiImport(w http.ResponseWriter, r *http.Request) {
	if !hatRolle(r, "admin") {
		http.Error(w, "nur mit Rolle admin", http.StatusForbidden)
		return
	}
	var a importAuftrag
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&a); err != nil {
		http.Error(w, "JSON erwartet", 400)
		return
	}
	if !repoName.MatchString(a.Name) || !zielErlaubt(a.URL, true) || klartextMitToken(a.URL, a.Token) || klartextMitToken(a.GitlabAPI, a.Token) {
		http.Error(w, "name oder url ungültig (https/ssh, keine Zugangsdaten in der URL)", 422)
		return
	}
	if _, err := gitZiel(r.Context(), a.URL); err != nil {
		http.Error(w, err.Error(), 422)
		return
	}
	if _, err := os.Stat(s.repoDir(a.Name)); err == nil {
		http.Error(w, "Repo "+a.Name+" gibt es schon", 409)
		return
	}
	bericht, err := s.importieren(a, wer(r))
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	writeJSON(w, bericht)
}

func (s *Server) importieren(a importAuftrag, wer string) (map[string]any, error) {
	if err := s.ensureRepo(a.Name); err != nil {
		return nil, err
	}
	dir := s.repoDir(a.Name)
	konf, err := gitZiel(context.Background(), a.URL)
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	c := exec.Command("git", "-C", dir, "fetch", "--quiet", "--no-tags", a.URL, "+refs/heads/*:refs/heads/*", "+refs/tags/*:refs/tags/*")
	if a.Token != "" {
		benutzer := a.Benutzer
		if benutzer == "" {
			benutzer = "oauth2"
		}
		auth := base64.StdEncoding.EncodeToString([]byte(benutzer + ":" + a.Token))
		konf = append(konf, [2]string{"http.extraHeader", "Authorization: Basic " + auth})
	}
	c.Env = append(append(ohneProxyUmgebung(c.Environ()), "GIT_TERMINAL_PROMPT=0"), gitKonfigEnv(konf)...)
	if out, err := c.CombinedOutput(); err != nil {
		os.RemoveAll(dir)
		t := strings.TrimSpace(string(out))
		if a.Token != "" {
			t = strings.ReplaceAll(t, a.Token, "[maskiert]")
		}
		return nil, fmt.Errorf("Holen fehlgeschlagen: %s", t)
	}
	heads := refs(dir)
	// Jeden Branch-Stand als „importiert“ vermerken – sonst holt der Abgleich nach
	// einem Neustart für jeden Branch einen Lauf nach.
	s.mu.Lock()
	now := time.Now()
	branches := 0
	for ref, sha := range heads {
		b, ok := strings.CutPrefix(ref, "refs/heads/")
		if !ok {
			continue
		}
		branches++
		p := &Pipeline{ID: s.newID("p"), Repo: a.Name, Ref: b, SHA: sha, Status: "skipped", Note: "importiert – Läufe ab dem nächsten Push",
			Created: now, Finished: &now, JobIDs: []string{}, Quelle: "import"}
		s.pipelines[p.ID] = p
		s.order = append(s.order, p.ID)
	}
	s.publish("repo", a.Name, fmt.Sprintf("%s importiert %s aus %s (%d Branches)", wer, a.Name, a.URL, branches))
	s.markDirty()
	s.mu.Unlock()
	bericht := map[string]any{"repo": a.Name, "branches": branches, "refs": len(heads)}
	if a.GitlabAPI != "" && a.Projekt != "" && a.Token != "" {
		n, hinweise, err := s.gitlabVariablen(a)
		bericht["variablen"], bericht["hinweise"] = n, hinweise
		if err != nil {
			bericht["variablen_fehler"] = err.Error()
		}
	}
	return bericht, nil
}

// gitlabVariablen übernimmt die CI-Variablen eines GitLab-Projekts als Secrets.
func (s *Server) gitlabVariablen(a importAuftrag) (int, []string, error) {
	if !zielErlaubt(a.GitlabAPI, false) {
		return 0, nil, fmt.Errorf("gitlab_api nicht erlaubt")
	}
	k, err := s.geheimnisse.schluessel(true)
	if err != nil {
		return 0, nil, err
	}
	var hinweise []string
	n := 0
	for seite := 1; seite <= 20; seite++ {
		u := fmt.Sprintf("%s/api/v4/projects/%s/variables?per_page=100&page=%d", strings.TrimRight(a.GitlabAPI, "/"), url.PathEscape(a.Projekt), seite)
		req, _ := http.NewRequest(http.MethodGet, u, nil)
		req.Header.Set("PRIVATE-TOKEN", a.Token)
		resp, err := webhookClient.Do(req)
		if err != nil {
			return n, hinweise, err
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return n, hinweise, fmt.Errorf("GitLab antwortet HTTP %d", resp.StatusCode)
		}
		var vars []struct {
			Key       string `json:"key"`
			Value     string `json:"value"`
			Protected bool   `json:"protected"`
			Scope     string `json:"environment_scope"`
			Typ       string `json:"variable_type"`
		}
		if err := json.Unmarshal(b, &vars); err != nil {
			return n, hinweise, err
		}
		for _, v := range vars {
			if !geheimName.MatchString(v.Key) {
				hinweise = append(hinweise, v.Key+": Name ungültig, übersprungen")
				continue
			}
			if v.Typ == "file" {
				hinweise = append(hinweise, v.Key+": Typ file – in Saga als normale Variable (Inhalt statt Dateipfad)")
			}
			e := geheimEintrag{Repo: a.Name, Name: v.Key, Geschuetzt: v.Protected, Geaendert: time.Now().UTC()}
			if v.Scope != "" && v.Scope != "*" {
				if strings.ContainsAny(v.Scope, "*?") {
					hinweise = append(hinweise, v.Key+": Umgebung mit Platzhalter "+v.Scope+" – gilt in Saga für alle Umgebungen")
				} else {
					e.Umgebung = v.Scope
				}
			}
			if err := verschluesseln(k, &e, []byte(v.Value)); err != nil {
				return n, hinweise, err
			}
			if err := s.geheimnisse.setzen(e); err != nil {
				return n, hinweise, err
			}
			n++
		}
		if len(vars) < 100 {
			break
		}
	}
	return n, hinweise, nil
}

// setzen legt einen (schon verschlüsselten) Eintrag ab oder ersetzt ihn.
func (g *geheimStore) setzen(e geheimEintrag) error {
	g.schreibMu.Lock()
	defer g.schreibMu.Unlock()
	liste := slices.Clone(g.lies())
	liste = slices.DeleteFunc(liste, func(x geheimEintrag) bool {
		return x.Repo == e.Repo && x.Name == e.Name && x.Umgebung == e.Umgebung
	})
	liste = append(liste, e)
	b, _ := json.MarshalIndent(liste, "", "  ")
	tmp := g.pfad + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, g.pfad)
}

// loescheRepo entfernt alle Secrets eines Repos.
func (g *geheimStore) loescheRepo(repo string) (int, error) {
	g.schreibMu.Lock()
	defer g.schreibMu.Unlock()
	alt := g.lies()
	liste := slices.DeleteFunc(slices.Clone(alt), func(x geheimEintrag) bool { return x.Repo == repo })
	if len(liste) == len(alt) {
		return 0, nil
	}
	b, _ := json.MarshalIndent(liste, "", "  ")
	tmp := g.pfad + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return 0, err
	}
	return len(alt) - len(liste), os.Rename(tmp, g.pfad)
}

// ---------- Befehl: saga import ----------

func runImport(args []string) {
	fs := flag.NewFlagSet("import", flag.ExitOnError)
	server := fs.String("server", envOr("SAGA_SERVER", "http://127.0.0.1:7420"), "Adresse des Servers")
	name := fs.String("name", "", "Name des Repos in Saga")
	quelle := fs.String("url", "", "Clone-URL (https oder ssh), z. B. https://gitlab.firma.de/gruppe/app.git")
	tokenDatei := fs.String("token-datei", "", "Datei mit dem Zugangs-Token der Quelle (GitLab: Personal Access Token mit read_api, read_repository)")
	benutzer := fs.String("benutzer", "oauth2", "Benutzer zum Token")
	api := fs.String("gitlab", "", "GitLab-Adresse für CI-Variablen, z. B. https://gitlab.firma.de")
	projekt := fs.String("projekt", "", "GitLab-Projekt, z. B. gruppe/app")
	fs.Parse(args)
	a := importAuftrag{Name: *name, URL: *quelle, Benutzer: *benutzer, GitlabAPI: *api, Projekt: *projekt}
	if *tokenDatei != "" {
		a.Token = readTokenFile(*tokenDatei)
	}
	b, code, err := apiAufruf(*server, "POST", "/api/import", a)
	if err != nil || code >= 300 {
		fmt.Fprintf(os.Stderr, "Fehler (%d): %v %s\n", code, err, antwortKurz(b))
		os.Exit(1)
	}
	fmt.Println(ohneSteuerzeichen(strings.TrimSpace(string(b))))
}
