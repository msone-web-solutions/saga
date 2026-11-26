package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Artefakte: Nach einem Job packt der Runner die genannten Pfade als tar.gz und
// lädt sie hoch; spätere Jobs bekommen sie vor dem Skript ausgepackt.

const maxArtefakt = 512 << 20

var jobID = regexp.MustCompile(`^j[0-9]+$`)

func (s *Server) artefaktPfad(id string) string {
	return filepath.Join(s.dataDir, "artefakte", id+".tar.gz")
}

func (s *Server) runnerArtefaktHoch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	attempt, _ := strconv.Atoi(r.URL.Query().Get("attempt"))
	s.mu.Lock()
	j := s.jobs[id]
	ok := j != nil && j.Status == "running" && j.Attempt == attempt && len(j.Artefakte) > 0
	s.mu.Unlock()
	if !ok {
		http.Error(w, "kein laufender Job mit Artefakten", http.StatusConflict)
		return
	}
	os.MkdirAll(filepath.Join(s.dataDir, "artefakte"), 0o755)
	tmp := s.artefaktPfad(id) + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	n, err := io.Copy(f, http.MaxBytesReader(w, r.Body, maxArtefakt))
	f.Close()
	if err != nil {
		os.Remove(tmp)
		http.Error(w, fmt.Sprintf("Artefakt zu groß oder abgebrochen (höchstens %d MB)", maxArtefakt>>20), http.StatusRequestEntityTooLarge)
		return
	}
	os.Rename(tmp, s.artefaktPfad(id))
	s.mu.Lock()
	if j := s.jobs[id]; j != nil {
		j.ArtefaktBytes = n
		s.markDirty()
	}
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// runnerArtefaktHolen liefert Artefakte nur an einen Runner, der gerade einen Job
// hat, der sie holen soll.
func (s *Server) runnerArtefaktHolen(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	fuer := r.URL.Query().Get("job")
	s.mu.Lock()
	j := s.jobs[fuer]
	ok := jobID.MatchString(id) && j != nil && j.Status == "running" && slices.Contains(j.Holen, id)
	s.mu.Unlock()
	if !ok {
		http.Error(w, "Artefakt gehört zu keinem laufenden Job", http.StatusForbidden)
		return
	}
	http.ServeFile(w, r, s.artefaktPfad(id))
}

func (s *Server) apiArtefakt(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	j := s.jobs[r.PathValue("id")]
	var id, name string
	if j != nil {
		id = j.artefaktID()
		name = fmt.Sprintf("%s-%s-%s.tar.gz", j.Repo, strings.ReplaceAll(j.Name, "/", "-"), short8(j.SHA))
	}
	s.mu.Unlock()
	if id == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	w.Header().Set("Content-Type", "application/gzip")
	http.ServeFile(w, r, s.artefaktPfad(id))
}

// passt: darf Runner ri den Job j nehmen? (tags, Isolation)
func (s *Server) passt(j *Job, ri *RunnerInfo) bool {
	if len(j.Tags) == 0 && !ri.OhneTags {
		return false
	}
	for _, t := range j.Tags {
		if !slices.Contains(ri.Tags, t) {
			return false
		}
	}
	if (j.Isolation == "vm" || s.mindestIso == "vm") && ri.Executor != "firecracker" {
		return false
	}
	// Docker-Zugang (Socket des Rechners, privilegierte Begleit-Container) heißt: der Job
	// beherrscht den Runner. Solche Runner bekommen nur Läufe auf main und Tags.
	if ri.Docker != "" && !ri.Branches && !s.vertraut(j) {
		return false
	}
	return true
}

func tagText(t []string) string {
	if len(t) == 0 {
		return ""
	}
	return ", tags " + strings.Join(t, ",")
}

func haeltDeploy(p *Pipeline, deploys map[string]bool) bool {
	for _, jid := range p.JobIDs {
		if deploys[jid] {
			return true
		}
	}
	return false
}
