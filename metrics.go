package main

import (
	"net/http"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Kennzahlen für den Leitstand: Zeitreihe, Summen, Branch-Stände und die
// letzten Läufe in einem Aufruf. Alles wird aus dem Zustand im Speicher
// gerechnet, nichts davon wird eigens gespeichert.

var serverStart = time.Now()

type metricBucket struct {
	T          time.Time `json:"t"`
	Pushes     int       `json:"pushes"`
	Success    int       `json:"success"`
	Failed     int       `json:"failed"`
	Superseded int       `json:"superseded"`
	Skipped    int       `json:"skipped"`
	Running    int       `json:"running"`
	StartP50   int64     `json:"start_p50"` // Push fertig → Skript läuft, ms
	RunP50     int64     `json:"run_p50"`   // Push → Ergebnis, ms
	RunP95     int64     `json:"run_p95"`

	starts, runs []int64
}

type metricJob struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Sandbox    string `json:"sandbox,omitempty"`
	Runner     string `json:"runner,omitempty"`
	StartMs    int64  `json:"start_ms"`
	DurationMs int64  `json:"duration_ms"`
}

type metricRun struct {
	ID       string      `json:"id"`
	Repo     string      `json:"repo"`
	Ref      string      `json:"ref"`
	SHA      string      `json:"sha"`
	Status   string      `json:"status"`
	Author   string      `json:"author"`
	Message  string      `json:"message"`
	Created  time.Time   `json:"created"`
	Finished *time.Time  `json:"finished,omitempty"`
	Jobs     []metricJob `json:"jobs"`
}

type metricHead struct {
	Repo    string    `json:"repo"`
	Ref     string    `json:"ref"`
	SHA     string    `json:"sha"`
	Status  string    `json:"status"`
	Created time.Time `json:"created"`
}

func pctl(v []int64, p float64) int64 {
	if len(v) == 0 {
		return 0
	}
	sort.Slice(v, func(a, b int) bool { return v[a] < v[b] })
	return v[min(len(v)-1, int(float64(len(v))*p))]
}

func (s *Server) apiMetrics(w http.ResponseWriter, r *http.Request) {
	minutes := 60
	if n, err := strconv.Atoi(r.URL.Query().Get("minutes")); err == nil && n >= 5 && n <= 1440 {
		minutes = n
	}
	const nBuckets = 60
	step := time.Duration(minutes) * time.Minute / nBuckets
	now := time.Now()
	first := now.Truncate(step).Add(step).Add(-nBuckets * step)
	buckets := make([]metricBucket, nBuckets)
	for i := range buckets {
		buckets[i].T = first.Add(time.Duration(i) * step)
	}

	var allStarts, allRuns []int64
	totals := map[string]int{}
	recent := []metricRun{}
	heads := []metricHead{}
	seenHead := map[string]bool{}

	s.mu.Lock()
	for i := len(s.order) - 1; i >= 0; i-- {
		p := s.pipelines[s.order[i]]
		if key := p.Repo + "\x00" + p.Ref; !seenHead[key] && len(heads) < 400 {
			seenHead[key] = true
			heads = append(heads, metricHead{p.Repo, p.Ref, p.SHA, p.Status, p.Created})
		}
		inWindow := !p.Created.Before(first)
		if !inWindow && len(recent) >= 150 && len(heads) >= 400 {
			break
		}
		if len(recent) < 150 {
			run := metricRun{ID: p.ID, Repo: p.Repo, Ref: p.Ref, SHA: p.SHA, Status: p.Status, Author: p.Author,
				Message: p.Message, Created: p.Created, Finished: p.Finished, Jobs: []metricJob{}}
			for _, jid := range p.JobIDs {
				j := s.jobs[jid]
				run.Jobs = append(run.Jobs, metricJob{j.ID, j.Name, j.Status, j.Sandbox, j.Runner, j.StartMs, j.DurationMs})
			}
			recent = append(recent, run)
		}
		// Ein gelandeter Stand von main ist kein eigener Lauf, er wurde schon als Kandidat getestet.
		if !inWindow || p.Status == "gelandet" {
			continue
		}
		b := &buckets[min(nBuckets-1, int(p.Created.Sub(first)/step))]
		b.Pushes++
		totals["pushes"]++
		totals[p.Status]++
		switch p.Status {
		case "success":
			b.Success++
		case "failed":
			b.Failed++
		case "superseded":
			b.Superseded++
		case "skipped":
			b.Skipped++
		case "running":
			b.Running++
		}
		if p.Finished != nil && (p.Status == "success" || p.Status == "failed") {
			ms := p.Finished.Sub(p.Created).Milliseconds()
			b.runs = append(b.runs, ms)
			allRuns = append(allRuns, ms)
		}
		for _, jid := range p.JobIDs {
			j := s.jobs[jid]
			totals["jobs"]++
			if j.Started != nil {
				b.starts = append(b.starts, j.StartMs)
				allStarts = append(allStarts, j.StartMs)
			}
			switch j.Sandbox {
			case "warm":
				totals["warm"]++
			case "kalt":
				totals["kalt"]++
			}
		}
	}
	runners := make([]*RunnerInfo, 0, len(s.runners))
	for _, ri := range s.runners {
		cp := *ri
		runners = append(runners, &cp)
	}
	queued, running := 0, 0
	for _, j := range s.jobs {
		switch j.Status {
		case "queued":
			queued++
		case "running":
			running++
		}
	}
	events := s.recent
	if len(events) > 40 {
		events = events[len(events)-40:]
	}
	events = append([]Event(nil), events...)
	totalP, totalJ := len(s.order), len(s.jobs)
	landings := []Landing{}
	gelandet, offen := 0, 0
	var landDauer []int64
	for i := len(s.landOrder) - 1; i >= 0; i-- {
		l := s.landings[s.landOrder[i]]
		if len(landings) < 12 {
			landings = append(landings, *l)
		}
		if l.offen() {
			offen++
		}
		if l.Status == "gelandet" && l.Finished != nil && !l.Finished.Before(first) {
			gelandet++
			landDauer = append(landDauer, l.Finished.Sub(l.Created).Milliseconds())
		}
	}
	s.mu.Unlock()

	// Nur Branches, die es noch gibt (gelöschte Branches haben noch Läufe im Verlauf).
	vorhanden := map[string]map[string]string{}
	heads = slices.DeleteFunc(heads, func(h metricHead) bool {
		if strings.HasPrefix(h.Ref, "land/") {
			return false
		}
		rs, ok := vorhanden[h.Repo]
		if !ok {
			rs = refs(s.repoDir(h.Repo))
			vorhanden[h.Repo] = rs
		}
		_, gibt := rs["refs/heads/"+h.Ref]
		return !gibt
	})
	sort.Slice(runners, func(a, b int) bool { return runners[a].Name < runners[b].Name })
	for i := range buckets {
		b := &buckets[i]
		b.StartP50, b.RunP50, b.RunP95 = pctl(b.starts, .5), pctl(b.runs, .5), pctl(b.runs, .95)
	}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	writeJSON(w, map[string]any{
		"now": now, "window_min": minutes, "bucket_s": int(step.Seconds()),
		"buckets": buckets, "recent": recent, "landings": landings, "heads": heads, "runners": runners, "events": events,
		"queued": queued, "running": running, "total_pipelines": totalP, "total_jobs": totalJ,
		"totals": map[string]any{
			"pushes": totals["pushes"], "success": totals["success"], "failed": totals["failed"],
			"superseded": totals["superseded"], "skipped": totals["skipped"], "jobs": totals["jobs"],
			"warm": totals["warm"], "kalt": totals["kalt"], "gelandet": gelandet, "land_offen": offen,
			"land_p50": pctl(landDauer, .5), "land_p95": pctl(landDauer, .95),
			"start_p50": pctl(allStarts, .5), "start_p95": pctl(allStarts, .95),
			"run_p50": pctl(allRuns, .5), "run_p95": pctl(allRuns, .95),
		},
		"server": map[string]any{
			"uptime_s": int(time.Since(serverStart).Seconds()), "heap_mb": float64(mem.HeapAlloc>>10) / 1024,
			"platte_frei_gb": float64(plattenFrei(s.dataDir)>>20) / 1024,
			"goroutines":     runtime.NumGoroutine(),
		},
	})
}

// plattenFrei: freie Bytes auf dem Datenträger des Datenordners (0, wenn unbekannt).
func plattenFrei(dir string) uint64 {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil {
		return 0
	}
	return st.Bavail * uint64(st.Bsize)
}
