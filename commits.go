package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Lese-API für die Anzeige: Repos, Historie und Diff. Alles kommt direkt aus git.

var (
	refName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
	shaName = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
)

type branchView struct {
	Name string `json:"name"`
	SHA  string `json:"sha"`
}

type repoView struct {
	Name     string       `json:"name"`
	Branches []branchView `json:"branches"`
	Commits  int          `json:"commits"`
}

type commitView struct {
	SHA      string `json:"sha"`
	Author   string `json:"author"`
	Time     string `json:"time"`
	Subject  string `json:"subject"`
	Pipeline any    `json:"pipeline,omitempty"`
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func (s *Server) apiRepos(w http.ResponseWriter, r *http.Request) {
	entries, _ := os.ReadDir(filepath.Join(s.dataDir, "repos"))
	out := []repoView{}
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".git")
		if !ok || !e.IsDir() {
			continue
		}
		dir := s.repoDir(name)
		v := repoView{Name: name, Branches: []branchView{}}
		for ref, sha := range refs(dir) {
			if b, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
				v.Branches = append(v.Branches, branchView{b, sha})
			}
		}
		// main zuerst, danach nach Name.
		sort.Slice(v.Branches, func(a, b int) bool {
			x, y := v.Branches[a].Name, v.Branches[b].Name
			if (x == "main") != (y == "main") {
				return x == "main"
			}
			return x < y
		})
		v.Commits = s.commitZahl(name, dir, v.Branches)
		out = append(out, v)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	writeJSON(w, out)
}

func (s *Server) repoFromPath(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := r.PathValue("repo")
	if !repoName.MatchString(name) {
		http.NotFound(w, r)
		return "", false
	}
	if _, err := os.Stat(s.repoDir(name)); err != nil {
		http.NotFound(w, r)
		return "", false
	}
	return name, true
}

func (s *Server) apiCommits(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.repoFromPath(w, r)
	if !ok {
		return
	}
	ref := r.URL.Query().Get("ref")
	if ref == "" {
		ref = "main"
	}
	if !refName.MatchString(ref) || strings.Contains(ref, "..") {
		http.Error(w, "ungültiger Branch", 400)
		return
	}
	raw, err := exec.Command("git", "-C", s.repoDir(repo), "log", "-n", "100",
		"--format=%H%x1f%an%x1f%aI%x1f%s%x1e", "refs/heads/"+ref, "--").Output()
	if err != nil {
		writeJSON(w, []commitView{})
		return
	}

	// Je Commit den neuesten Lauf dazulegen.
	type pipeView struct {
		*Pipeline
		Jobs []*Job `json:"jobs"`
	}
	s.mu.Lock()
	latest := map[string]pipeView{}
	for _, pid := range s.order {
		p := s.pipelines[pid]
		if p.Repo != repo {
			continue
		}
		v := pipeView{Pipeline: p, Jobs: []*Job{}}
		for _, jid := range p.JobIDs {
			v.Jobs = append(v.Jobs, s.jobs[jid])
		}
		latest[p.SHA] = v
	}
	out := []commitView{}
	for _, rec := range strings.Split(string(raw), "\x1e") {
		f := strings.Split(strings.TrimSpace(rec), "\x1f")
		if len(f) != 4 {
			continue
		}
		c := commitView{SHA: f[0], Author: f[1], Time: f[2], Subject: f[3]}
		if p, ok := latest[c.SHA]; ok {
			c.Pipeline = p
		}
		out = append(out, c)
	}
	b, _ := json.Marshal(out)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Write(b)
}

func (s *Server) apiCommit(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.repoFromPath(w, r)
	if !ok {
		return
	}
	sha := r.PathValue("sha")
	if !shaName.MatchString(sha) {
		http.Error(w, "ungültiger Commit", 400)
		return
	}
	out, err := exec.Command("git", "-C", s.repoDir(repo), "show", "--stat", "--patch",
		"--format=commit %H%nAutor:  %an%nDatum:  %aI%n%n    %s%n%n%b", sha, "--").Output()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if len(out) > 2<<20 {
		out = append(out[:2<<20], []byte("\n… gekürzt (Diff größer als 2 MB)\n")...)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write(out)
}

// apiRepoLoeschen entfernt ein Repo samt Läufen, Jobs, Logs und Landungen. Das
// Repo selbst wandert in den Papierkorb (data/papierkorb), es ist nicht weg.
func (s *Server) apiRepoLoeschen(w http.ResponseWriter, r *http.Request) {
	if !hatRolle(r, "admin") {
		http.Error(w, "Repos löschen braucht die Rolle admin", http.StatusForbidden)
		return
	}
	repo, ok := s.repoFromPath(w, r)
	if !ok {
		return
	}
	lk := s.repoLock(repo)
	lk.Lock()
	defer lk.Unlock()

	s.mu.Lock()
	weg := map[string]bool{}
	for _, id := range s.landOrder {
		if l := s.landings[id]; l.Repo == repo {
			weg[id] = true
			delete(s.landings, id)
		}
	}
	s.landOrder = slices.DeleteFunc(s.landOrder, func(id string) bool { return weg[id] })
	jobs, laeufe := 0, 0
	for id, p := range s.pipelines {
		if p.Repo != repo {
			continue
		}
		for _, jid := range p.JobIDs {
			j := s.jobs[jid]
			if j == nil {
				continue
			}
			s.cancelJob(j)
			if j.slot { // Platz sofort freigeben – die Rückmeldung des Runners findet den Job nicht mehr
				if ri := s.runners[j.Runner]; ri != nil && ri.Busy > 0 {
					ri.Busy--
				}
			}
			delete(s.jobs, jid)
			os.Remove(s.logPath(jid))
			weg[jid] = true
			jobs++
		}
		delete(s.pipelines, id)
		weg[id] = true
		laeufe++
	}
	s.order = slices.DeleteFunc(s.order, func(id string) bool { return weg[id] })
	s.jobOrder = slices.DeleteFunc(s.jobOrder, func(id string) bool { return weg[id] })
	// Alles, was am Repo hängt, geht mit – sonst erbte ein neu angelegtes Repo gleichen
	// Namens Secrets, Spiegel, Webhooks, Zeitpläne und Regeln.
	s.zeitplaene = slices.DeleteFunc(s.zeitplaene, func(z *Zeitplan) bool { return z.Repo == repo })
	s.webhooks = slices.DeleteFunc(s.webhooks, func(h *Webhook) bool { return h.Repo == repo })
	s.spiegel = slices.DeleteFunc(s.spiegel, func(sp *Spiegel) bool { return sp.Repo == repo })
	s.mrs = slices.DeleteFunc(s.mrs, func(m *MergeRequest) bool { return m.Repo == repo })
	s.deployments = slices.DeleteFunc(s.deployments, func(d *Deployment) bool { return d.Repo == repo })
	delete(s.einstellungen, repo)
	for k := range s.pusher {
		if strings.HasPrefix(k, repo+"/") {
			delete(s.pusher, k)
		}
	}
	for id := range weg {
		os.Remove(s.artefaktPfad(id))
	}
	geheimWeg, gerr := s.geheimnisse.loescheRepo(repo)
	s.publish("repo", repo, fmt.Sprintf("Repo gelöscht von %s (%d Läufe, %d Jobs, %d Secrets, samt Zeitplänen, Webhooks, Spiegeln, Regeln) – liegt im Papierkorb", wer(r), laeufe, jobs, geheimWeg))
	if gerr != nil {
		s.publish("repo", repo, "Secrets des Repos ließen sich nicht löschen: "+gerr.Error())
	}
	s.dispatch()
	s.markDirty()
	s.mu.Unlock()

	korb := filepath.Join(s.dataDir, "papierkorb")
	os.MkdirAll(korb, 0o755)
	ziel := filepath.Join(korb, fmt.Sprintf("%s-%s.git", repo, time.Now().Format("20060102-150405")))
	if err := os.Rename(s.repoDir(repo), ziel); err != nil {
		http.Error(w, "Verschieben in den Papierkorb fehlgeschlagen: "+err.Error(), 500)
		return
	}
	writeJSON(w, map[string]any{"repo": repo, "laeufe": laeufe, "jobs": jobs, "papierkorb": ziel})
}

// commitZahl zählt die Commits eines Repos – aber nur, wenn sich seine Branches
// seit dem letzten Mal bewegt haben. `git rev-list --count --all` wächst mit der
// Historie; in der Dauerlast stieg /api/repos so von 0,5 auf 2,7 s.
func (s *Server) commitZahl(repo, dir string, branches []branchView) int {
	var fp strings.Builder
	for _, b := range branches {
		fp.WriteString(b.Name + "\x00" + b.SHA + "\x00")
	}
	s.zahlMu.Lock()
	e, ok := s.zahlen[repo]
	s.zahlMu.Unlock()
	if ok && e.fp == fp.String() {
		return e.n
	}
	n := 0
	if out, err := exec.Command("git", "-C", dir, "rev-list", "--count", "--all").Output(); err == nil {
		n, _ = strconv.Atoi(strings.TrimSpace(string(out)))
	}
	s.zahlMu.Lock()
	if s.zahlen == nil {
		s.zahlen = map[string]commitZaehler{}
	}
	s.zahlen[repo] = commitZaehler{fp.String(), n}
	s.zahlMu.Unlock()
	return n
}

type commitZaehler struct {
	fp string
	n  int
}
