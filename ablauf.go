package main

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"time"
)

// Ablauf eines Laufs: Jobs warten („created“), bis ihre Vorgänger fertig sind –
// über needs oder, ohne needs, über die Stufen. Dann laufen sie, werden
// übersprungen oder warten als „manual“ auf einen Klick.

// laufAnlegen legt die Jobs eines Laufs aus der Konfiguration an (unter s.mu).
// uebernehmen: grüner Kandidatenlauf desselben Stands, dessen gleich definierte
// Jobs nicht noch einmal laufen (Lauf auf main nach der Landung).
func (s *Server) laufAnlegen(p *Pipeline, pl laufPlan, uebernehmen *Pipeline) {
	now := time.Now()
	ctx := laufKontext{Repo: p.Repo, Ref: p.Ref, SHA: p.SHA, Quelle: p.Quelle, Author: pl.author, Message: pl.msg, Aend: pl.aend}
	geplant, hinweise := pl.konf.auswahl(ctx, pl.extra)
	p.Hinweise = append(slices.Clone(pl.konf.Hinweise), hinweise...)
	p.Stages = pl.konf.Stages
	pl.konf.sortiereNachStufe(geplant)
	alt := map[string]*Job{}
	if uebernehmen != nil {
		for _, jid := range uebernehmen.JobIDs {
			if j := s.jobs[jid]; j != nil && j.ErsetztDurch == "" {
				alt[j.Name] = j
			}
		}
	}
	for _, g := range geplant {
		j := &Job{ID: s.newID("j"), PipelineID: p.ID, Repo: p.Repo, Ref: p.Ref, SHA: p.SHA, Name: g.Name,
			Image: g.Image, Setup: g.Setup, Script: g.Script, Timeout: g.Timeout, Netz: g.Netz, Status: "created", Queued: now,
			Stage: g.Stage, StufenNr: pl.konf.stufenIndex(g.Stage), Needs: g.Needs, NeedsGesetzt: g.NeedsGesetzt,
			When: g.When, AllowFailure: g.AllowFailure, Env: g.Env, Tags: g.Tags, Umgebung: g.Umgebung,
			Isolation: g.Isolation, Artefakte: g.Artefakte, ArtefakteWann: g.ArtefakteWann,
			Abhaengig: g.Abhaengig, AbhGesetzt: g.AbhGesetzt, DefHash: g.defHash(), Dienste: g.Dienste, ArtefakteFrist: g.ArtefakteFrist}
		if j.Timeout <= 0 || j.Timeout > maxTimeout {
			j.Timeout = maxTimeout
		}
		os.Remove(s.logPath(j.ID))
		s.jobs[j.ID] = j
		s.jobOrder = append(s.jobOrder, j.ID)
		p.JobIDs = append(p.JobIDs, j.ID)
		if a := alt[g.Name]; a != nil && a.Status == "success" && a.DefHash == j.DefHash && j.Umgebung == "" {
			j.Status, j.Uebernommen, j.ExitCode = "success", a.ID, 0
			j.Started, j.Finished, j.DurationMs, j.Runner, j.Sandbox = a.Started, a.Finished, a.DurationMs, a.Runner, a.Sandbox
			j.ArtefaktVon, j.ArtefaktBytes = a.artefaktID(), a.ArtefaktBytes
			s.appendLog(j.ID, []byte(fmt.Sprintf("▸ Übernommen aus Lauf %s (Job %s): derselbe Stand war vor der Landung grün.\n", a.PipelineID, a.ID)))
			continue
		}
		for _, dn := range g.Dienste {
			if !imageErlaubt(dn.Image) {
				j.Status, j.ExitCode, j.Finished = "failed", 126, &now
				s.appendLog(j.ID, []byte("■ Abgelehnt: service "+dn.Image+" ist kein erlaubtes Image (Docker Hub, ohne eigene Registry).\n"))
			}
		}
		if !imageErlaubt(g.Image) {
			j.Status, j.ExitCode, j.Finished = "failed", 126, &now
			s.appendLog(j.ID, []byte("■ Abgelehnt: Jeder Job braucht ein gültiges image von Docker Hub (z. B. alpine:3.22) oder ein Saga-Basis-Image (saga-php, saga-php-node). Eigene Registries, Vorbereitungs-Images und Jobs direkt auf dem Rechner gibt es in Saga nicht.\n"))
		}
	}
	namen := make([]string, 0, len(geplant))
	for _, g := range geplant {
		namen = append(namen, g.Name)
	}
	if len(geplant) == 0 {
		p.Status, p.Finished = "skipped", &now
		p.Note = "keine Jobs für diesen Stand (rules/only)"
		return
	}
	s.publish("pipeline", p.Repo, fmt.Sprintf("Lauf %s gestartet: %s", p.ID, strings.Join(namen, ", ")))
	s.fortschreiten(p)
}

// aktiveJobs: Jobs des Laufs ohne die, die durch „Wiederholen“ ersetzt wurden.
func (s *Server) aktiveJobs(p *Pipeline) []*Job {
	var out []*Job
	for _, jid := range p.JobIDs {
		if j := s.jobs[jid]; j != nil && j.ErsetztDurch == "" {
			out = append(out, j)
		}
	}
	return out
}

// vorgaenger: Jobs, auf die j wartet, und ob das ausdrücklich über needs geschieht.
func vorgaenger(j *Job, alle []*Job) ([]*Job, bool) {
	var out []*Job
	if j.NeedsGesetzt {
		for _, d := range alle {
			if slices.Contains(j.Needs, d.Name) {
				out = append(out, d)
			}
		}
		return out, true
	}
	for _, d := range alle {
		if d.StufenNr < j.StufenNr {
			out = append(out, d)
		}
	}
	return out, false
}

// fortschreiten entscheidet für wartende Jobs, ob sie starten (unter s.mu).
func (s *Server) fortschreiten(p *Pipeline) {
	if p == nil {
		return
	}
	alle := s.aktiveJobs(p)
	for geaendert := true; geaendert; {
		geaendert = false
		for _, j := range alle {
			if j.Status != "created" {
				continue
			}
			deps, ausdruecklich := vorgaenger(j, alle)
			warten, schlecht := false, false
			for _, d := range deps {
				switch d.Status {
				case "created", "queued", "running":
					warten = true
				case "manual":
					if ausdruecklich || !d.AllowFailure {
						warten = true
					}
				case "failed":
					if !d.AllowFailure {
						schlecht = true
					}
				case "canceled":
					schlecht = true
				case "skipped":
					if ausdruecklich {
						schlecht = true
					}
				}
			}
			if warten {
				continue
			}
			now := time.Now()
			ueberspringen := func(grund string) {
				j.Status, j.Finished = "skipped", &now
				s.appendLog(j.ID, []byte("▸ Übersprungen: "+grund+"\n"))
			}
			switch j.When {
			case "always":
				s.einreihen(j, alle)
			case "on_failure":
				if schlecht {
					s.einreihen(j, alle)
				} else {
					ueberspringen("läuft nur, wenn vorher etwas rot war")
				}
			case "manual":
				if schlecht {
					ueberspringen("ein Vorgänger ist rot")
				} else {
					j.Status = "manual"
					s.publish("job", j.Repo, fmt.Sprintf("Job %s (%s) wartet auf Start per Hand", j.Name, j.ID))
				}
			default:
				if schlecht {
					ueberspringen("ein Vorgänger ist rot")
				} else {
					s.einreihen(j, alle)
				}
			}
			geaendert = true
		}
	}
	s.updatePipeline(p)
	s.dispatch()
	s.markDirty()
}

// einreihen macht einen Job startbereit und legt fest, wessen Artefakte er bekommt.
func (s *Server) einreihen(j *Job, alle []*Job) {
	var quellen []*Job
	switch {
	case j.AbhGesetzt:
		for _, d := range alle {
			if slices.Contains(j.Abhaengig, d.Name) {
				quellen = append(quellen, d)
			}
		}
	default:
		quellen, _ = vorgaenger(j, alle)
	}
	j.Holen = nil
	for _, d := range quellen {
		if id := d.artefaktID(); id != "" && d.ArtefaktBytes > 0 {
			j.Holen = append(j.Holen, id)
		}
	}
	j.Status = "queued"
	j.Queued = time.Now()
	j.Vertraut = s.vertraut(j)
	if !slices.Contains(s.jobOrder, j.ID) {
		s.jobOrder = append(s.jobOrder, j.ID)
	}
}

// artefaktID: Job, in dessen Datei die Artefakte liegen (bei übernommenen Jobs der Originaljob).
func (j *Job) artefaktID() string {
	if j.ArtefaktVon != "" {
		return j.ArtefaktVon
	}
	if j.ArtefaktBytes > 0 {
		return j.ID
	}
	return ""
}

// ---------- Start per Hand, Wiederholen, Umgebungen ----------

// apiJobStarten startet einen manuellen Job.
func (s *Server) apiJobStarten(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[r.PathValue("id")]
	if j == nil {
		http.NotFound(w, r)
		return
	}
	if j.Status != "manual" {
		http.Error(w, "Job wartet nicht auf einen Start per Hand (Status "+j.Status+")", http.StatusConflict)
		return
	}
	p := s.pipelines[j.PipelineID]
	j.GestartetVon = wer(r)
	s.appendLog(j.ID, []byte(fmt.Sprintf("▸ Per Hand gestartet von %s\n", j.GestartetVon)))
	s.publish("job", j.Repo, fmt.Sprintf("%s startet %s (%s)", j.GestartetVon, j.Name, j.ID))
	if p.Status != "running" {
		p.Status, p.Finished = "running", nil
	}
	s.einreihen(j, s.aktiveJobs(p))
	s.fortschreiten(p)
	writeJSON(w, j)
}

// apiJobWiederholen legt einen fertigen Job neu an – im selben Lauf, mit demselben
// Stand. So entsteht auch ein Rollback: den Deploy-Job eines älteren Laufs wiederholen.
func (s *Server) apiJobWiederholen(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	alt := s.jobs[r.PathValue("id")]
	if alt == nil {
		http.NotFound(w, r)
		return
	}
	if alt.ErsetztDurch != "" {
		http.Error(w, "Job wurde schon wiederholt: "+alt.ErsetztDurch, http.StatusConflict)
		return
	}
	switch alt.Status {
	case "success", "failed", "canceled", "skipped":
	default:
		http.Error(w, "Nur fertige Jobs lassen sich wiederholen (Status "+alt.Status+")", http.StatusConflict)
		return
	}
	p := s.pipelines[alt.PipelineID]
	if p == nil || p.Status == "superseded" {
		http.Error(w, "Lauf ist überholt – neu pushen", http.StatusConflict)
		return
	}
	neu := *alt
	neu.ID = s.newID("j")
	neu.Status, neu.Runner, neu.Started, neu.Finished = "created", "", nil, nil
	neu.ExitCode, neu.DurationMs, neu.StartMs, neu.Attempt, neu.Sandbox = 0, 0, 0, 0, ""
	neu.Uebernommen, neu.ArtefaktVon, neu.ArtefaktBytes, neu.Holen = "", "", 0, nil
	neu.Ersetzt, neu.ErsetztDurch, neu.GestartetVon = alt.ID, "", wer(r)
	neu.slot, neu.logBytes, neu.nichtVor = false, 0, time.Time{}
	alt.ErsetztDurch = neu.ID
	s.jobs[neu.ID] = &neu
	p.JobIDs = append(p.JobIDs, neu.ID)
	s.appendLog(neu.ID, []byte(fmt.Sprintf("▸ Wiederholung von %s, gestartet von %s\n", alt.ID, neu.GestartetVon)))
	s.publish("job", neu.Repo, fmt.Sprintf("%s wiederholt %s (%s → %s)", neu.GestartetVon, neu.Name, alt.ID, neu.ID))
	if p.Status != "running" {
		p.Status, p.Finished = "running", nil
	}
	// Eine Wiederholung startet sofort, auch ein manueller Job (der Klick ist die Freigabe).
	s.einreihen(&neu, s.aktiveJobs(p))
	s.fortschreiten(p)
	writeJSON(w, &neu)
}

// Deployment: ein grüner Job mit environment.
type Deployment struct {
	ID         string    `json:"id"`
	Repo       string    `json:"repo"`
	Umgebung   string    `json:"umgebung"`
	SHA        string    `json:"sha"`
	Ref        string    `json:"ref"`
	JobID      string    `json:"job_id"`
	PipelineID string    `json:"pipeline_id"`
	Von        string    `json:"von,omitempty"`
	Zeit       time.Time `json:"zeit"`
	Status     string    `json:"status"` // success oder failed
}

// deploymentFesthalten wird gerufen, wenn ein Job mit Umgebung fertig ist (unter s.mu).
func (s *Server) deploymentFesthalten(j *Job) {
	if j.Umgebung == "" || (j.Status != "success" && j.Status != "failed") || j.Uebernommen != "" {
		return
	}
	d := &Deployment{ID: s.newID("d"), Repo: j.Repo, Umgebung: j.Umgebung, SHA: j.SHA, Ref: j.Ref, JobID: j.ID,
		PipelineID: j.PipelineID, Von: j.GestartetVon, Zeit: time.Now(), Status: j.Status}
	s.deployments = append(s.deployments, d)
	if len(s.deployments) > 5000 {
		s.deployments = s.deployments[len(s.deployments)-5000:]
	}
	if j.Status == "success" {
		s.publish("deploy", j.Repo, fmt.Sprintf("%s@%s ist auf %s (Job %s)", j.Repo, short8(j.SHA), j.Umgebung, j.ID))
		s.mailen(j.Repo, fmt.Sprintf("Deploy auf %s fertig", j.Umgebung), fmt.Sprintf("%s@%s ist auf %s (Job %s).\n", j.Repo, short8(j.SHA), j.Umgebung, j.ID))
	} else {
		s.publish("deploy", j.Repo, fmt.Sprintf("Deploy von %s@%s auf %s ist rot (Job %s)", j.Repo, short8(j.SHA), j.Umgebung, j.ID))
		s.mailen(j.Repo, fmt.Sprintf("Deploy auf %s ist rot", j.Umgebung), fmt.Sprintf("Deploy von %s@%s auf %s ist rot (Job %s).\n", j.Repo, short8(j.SHA), j.Umgebung, j.ID))
	}
}

// apiUmgebungen: je Umgebung des Repos der aktuelle Stand und die letzten Deploys.
func (s *Server) apiUmgebungen(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.repoFromPath(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	je := map[string][]*Deployment{}
	for i := len(s.deployments) - 1; i >= 0; i-- {
		d := s.deployments[i]
		if d.Repo == repo && len(je[d.Umgebung]) < 20 {
			je[d.Umgebung] = append(je[d.Umgebung], d)
		}
	}
	s.mu.Unlock()
	type umgebung struct {
		Name     string        `json:"name"`
		Aktuell  *Deployment   `json:"aktuell"`
		Historie []*Deployment `json:"historie"`
	}
	out := []umgebung{}
	for n, l := range je {
		u := umgebung{Name: n, Historie: l}
		for _, d := range l {
			if d.Status == "success" {
				u.Aktuell = d
				break
			}
		}
		out = append(out, u)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	writeJSON(w, out)
}

// geschuetzteJobs: Jobs, die Deploys belegen, bleiben beim Aufräumen (für Rollbacks).
func (s *Server) deployJobs() map[string]bool {
	out := map[string]bool{}
	je := map[string]int{}
	for i := len(s.deployments) - 1; i >= 0; i-- {
		d := s.deployments[i]
		k := d.Repo + "\x00" + d.Umgebung
		if je[k] < 20 {
			je[k]++
			out[d.JobID] = true
		}
	}
	return out
}

// ---------- Lauf auf main nach der Landung ----------

// mainLauf legt nach einer Landung den Lauf auf main an (unter s.mu): Jobs, die im
// Kandidaten grün waren, werden übernommen; Jobs nur für main (Deploy) laufen jetzt.
func (s *Server) mainLauf(repo, sha, autor string, kandidat *Pipeline, note string) *Pipeline {
	pl := s.planeLauf(repo, sha, sha)
	pl.aend = s.aenderungenFuer(repo, sha, "", pl.konf)
	if autor != "" {
		pl.author = autor
	}
	now := time.Now()
	p := &Pipeline{ID: s.newID("p"), Repo: repo, Ref: landTarget, SHA: sha, Message: pl.msg, Author: pl.author,
		Status: "running", Note: note, Created: now, JobIDs: []string{}, Quelle: "push"}
	s.pipelines[p.ID] = p
	s.order = append(s.order, p.ID)
	if pl.konf == nil {
		p.Status, p.Finished = "gelandet", &now
		return p
	}
	s.laufAnlegen(p, pl, kandidat)
	if p.Status == "skipped" || p.Status == "success" {
		// Nichts Neues zu tun: der Stand bleibt als „gelandet“ sichtbar.
		p.Status = "gelandet"
		if p.Finished == nil {
			p.Finished = &now
		}
	}
	return p
}

// gitShow liest eine Datei aus einem Commit (ohne s.mu).
func gitShow(dir, rev, datei string) ([]byte, error) {
	return exec.Command("git", "-C", dir, "show", rev+":"+datei).Output()
}

// apiLaufAbbrechen bricht alle offenen Jobs eines Laufs ab (GitLab: Cancel pipeline).
func (s *Server) apiLaufAbbrechen(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pipelines[r.PathValue("id")]
	if p == nil {
		http.NotFound(w, r)
		return
	}
	if p.Status != "running" && p.Status != "manual" {
		http.Error(w, "Lauf ist schon fertig ("+p.Status+")", http.StatusConflict)
		return
	}
	for _, j := range s.aktiveJobs(p) {
		s.cancelJob(j)
	}
	now := time.Now()
	p.Status, p.Finished = "canceled", &now
	s.publish("pipeline", p.Repo, fmt.Sprintf("%s bricht Lauf %s ab (%s, %s)", wer(r), p.ID, p.Ref, short8(p.SHA)))
	s.dispatch()
	s.markDirty()
	writeJSON(w, p)
}
