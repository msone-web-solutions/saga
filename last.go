package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// saga last: Dauerlast gegen einen laufenden Saga-Server. Simulierte Agenten
// committen, pushen, warten auf das Ergebnis und machen weiter. Schreibt jede
// Messung als JSON-Zeile; die Auswertung macht ein eigenes Skript.

const lastYML = `jobs:
  unit:
    image: alpine:3.20
    run:
      - sh job.sh
  sandbox:
    image: alpine:3.20
    run:
      - sh job.sh
`

const lastJob = `i=0; while [ $i -lt 60 ]; do echo "Zeile $i $SAGA_JOB $SAGA_SHA"; i=$((i+1)); done
sleep 1
if [ -f FAIL ]; then echo "FEHLER: absichtlich rot"; exit 1; fi
echo fertig
`

type lastRun struct {
	server string
	work   string
	start  time.Time
	stop   time.Time
	mu     sync.Mutex
	out    *os.File
}

func (l *lastRun) rec(kind string, kv map[string]any) {
	kv["kind"] = kind
	kv["t"] = float64(time.Since(l.start).Milliseconds()) / 1000
	b, _ := json.Marshal(kv)
	l.mu.Lock()
	l.out.Write(append(b, '\n'))
	l.mu.Unlock()
}

func gitIn(dir string, args ...string) (string, error) {
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(append(os.Environ(), gitAuthEnv(clientToken())...), "GIT_AUTHOR_NAME=agent", "GIT_AUTHOR_EMAIL=agent@example.invalid",
		"GIT_COMMITTER_NAME=agent", "GIT_COMMITTER_EMAIL=agent@example.invalid", "GIT_TERMINAL_PROMPT=0")
	out, err := c.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func runLast(args []string) {
	fs := flag.NewFlagSet("last", flag.ExitOnError)
	server := fs.String("server", "http://127.0.0.1:7421", "Adresse des Servers (eigene Testinstanz!)")
	minutes := fs.Float64("minuten", 10, "Dauer")
	agents := fs.Int("agenten", 5, "simulierte Agenten")
	branches := fs.Int("branches", 4, "Branches je Agent")
	work := fs.String("work", "last-work", "Arbeitsordner (wird geleert)")
	outPath := fs.String("out", "messung.jsonl", "Messdatei")
	pids := fs.String("pids", "", "PIDs von Server,Runner für die Speichermessung")
	state := fs.String("state", "", "Pfad zur state.json des Servers (für die Größenmessung)")
	modus := fs.String("modus", "push", "push: Branches pushen und warten · konflikt: alle landen Änderungen an denselben heißen Zeilen")
	heiss := fs.Int("heiss", 1, "konflikt: Anzahl heißer Zeilen in shared.txt")
	nacharbeit := fs.Float64("nacharbeit", 3, "konflikt: Sekunden, die ein Agent zum Auflösen eines Konflikts braucht")
	fs.Parse(args)

	abs, _ := filepath.Abs(*work)
	os.RemoveAll(abs)
	os.MkdirAll(abs, 0o755)
	f, err := os.Create(*outPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	l := &lastRun{server: *server, work: abs, start: time.Now(), out: f}
	l.stop = l.start.Add(time.Duration(*minutes * float64(time.Minute)))

	var wg sync.WaitGroup
	heissRepo := fmt.Sprintf("heiss-%d", l.start.Unix())
	for n := 0; n < *agents; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if *modus == "konflikt" {
				l.konfliktAgent(n, heissRepo, *heiss, time.Duration(*nacharbeit*float64(time.Second)))
				return
			}
			repo := "last-a"
			if n >= (*agents+1)/2 {
				repo = "last-b"
			}
			l.agent(n, repo, *branches)
		}()
	}
	done := make(chan struct{})
	go l.probe(strings.Split(*pids, ","), *state, done)
	wg.Wait()
	time.Sleep(3 * time.Second)
	close(done)
	if st := l.state(); st != nil {
		l.rec("ende", map[string]any{"queued": st["queued"], "running": st["running"],
			"pipelines": st["total_pipelines"], "jobs": st["total_jobs"]})
	}
	f.Close()
	fmt.Println("fertig:", *outPath)
}

func (l *lastRun) agent(n int, repo string, nBranches int) {
	rnd := rand.New(rand.NewSource(int64(n) + 1))
	url := l.server + "/git/" + repo + ".git"
	dir := filepath.Join(l.work, fmt.Sprintf("agent-%d", n))
	os.MkdirAll(dir, 0o755)
	gitIn(dir, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(dir, ".saga.yml"), []byte(lastYML), 0o644)
	os.WriteFile(filepath.Join(dir, "job.sh"), []byte(lastJob), 0o644)
	gitIn(dir, "add", "-A")
	gitIn(dir, "commit", "-q", "-m", "Start")
	var names []string
	for i := 0; i < nBranches; i++ {
		// Laufkennung im Namen: ein neuer Lauf gegen dieselben Repos würde sonst
		// an den Branches des letzten Laufs abprallen (fetch first).
		b := fmt.Sprintf("agent-%d-%d-b%d", n, l.start.Unix(), i)
		gitIn(dir, "branch", b)
		names = append(names, b)
	}
	self, _ := os.Executable()
	seq, fehlerInFolge := 0, 0
	for time.Now().Before(l.stop) {
		if fehlerInFolge >= 20 { // Lauf wäre wertlos – laut abbrechen statt stumm weiterzählen
			l.rec("abbruch", map[string]any{"agent": n, "repo": repo, "grund": "20 Pushes in Folge abgelehnt"})
			fmt.Fprintf(os.Stderr, "agent %d: 20 Pushes in Folge abgelehnt – Abbruch\n", n)
			return
		}
		b := names[rnd.Intn(len(names))]
		gitIn(dir, "checkout", "-q", b)
		rounds := 1
		if rnd.Float64() < 0.15 { // manchmal zwei Pushes direkt hintereinander
			rounds = 2
		}
		sha, fail := "", false
		for k := 0; k < rounds; k++ {
			seq++
			fn := filepath.Join(dir, fmt.Sprintf("datei-%d.txt", rnd.Intn(20)))
			fh, _ := os.OpenFile(fn, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
			fmt.Fprintf(fh, "%d %d %s\n", n, seq, strings.Repeat("x", rnd.Intn(2000)))
			fh.Close()
			fail = rnd.Float64() < 0.1
			if fail {
				os.WriteFile(filepath.Join(dir, "FAIL"), []byte("1"), 0o644)
			} else {
				os.Remove(filepath.Join(dir, "FAIL"))
			}
			gitIn(dir, "add", "-A")
			gitIn(dir, "commit", "-q", "-m", fmt.Sprintf("Agent %d Schritt %d", n, seq))
			sha, _ = gitIn(dir, "rev-parse", "HEAD")
			t0 := time.Now()
			out, err := gitIn(dir, "push", "-q", url, b)
			m := map[string]any{"agent": n, "repo": repo, "ms": time.Since(t0).Milliseconds(), "ok": err == nil}
			if err != nil {
				m["err"] = out[:min(len(out), 300)]
				fehlerInFolge++
			} else {
				fehlerInFolge = 0
			}
			l.rec("push", m)
		}
		t0 := time.Now()
		c := exec.Command(self, "wait", "-server", l.server, "-repo", repo, "-json", "-timeout", "120", sha)
		raw, err := c.Output()
		m := map[string]any{"agent": n, "repo": repo, "ms": time.Since(t0).Milliseconds(), "exit": c.ProcessState.ExitCode(), "expect_fail": fail}
		var res waitResult
		if json.Unmarshal(raw, &res) == nil && res.Pipeline != nil {
			m["status"] = res.Pipeline.Status
			var st, du []int64
			var sb []string
			for _, j := range res.Jobs {
				st, du, sb = append(st, j.StartMs), append(du, j.DurationMs), append(sb, j.Sandbox)
			}
			m["start_ms"], m["dur_ms"], m["sandbox"] = st, du, sb
		} else {
			m["status"] = "?"
			m["err"] = fmt.Sprint(err)
		}
		l.rec("wait", m)
		time.Sleep(time.Duration(300+rnd.Intn(2200)) * time.Millisecond)
	}
}

const heissYML = `jobs:
  test:
    image: alpine:3.20
    run:
      - sleep 2
      - "! grep -q '^<<<<<<<' shared.txt"
`

// konfliktAgent ändert immer wieder eine der heißen Zeilen in shared.txt und
// landet die Änderung über die Merge-Queue. Bei Konflikt löst er ihn wie ein
// echter Agent: main holen, mergen, die eigene Zeile auf den neuen Stand setzen,
// neu pushen und neu landen – so lange, bis die Änderung gelandet ist.
func (l *lastRun) konfliktAgent(n int, repo string, heiss int, nacharbeit time.Duration) {
	rnd := rand.New(rand.NewSource(int64(n) + 1))
	url := l.server + "/git/" + repo + ".git"
	dir := filepath.Join(l.work, fmt.Sprintf("agent-%d", n))
	os.MkdirAll(dir, 0o755)
	gitIn(dir, "init", "-q", "-b", "main")
	gitIn(dir, "remote", "add", "saga", url) // damit saga land main nachziehen kann
	if n == 0 {                              // Agent 0 legt das Repo an, die anderen warten auf main
		var sb strings.Builder
		for i := 1; i <= 200; i++ {
			fmt.Fprintf(&sb, "zeile %d\n", i)
		}
		os.WriteFile(filepath.Join(dir, "shared.txt"), []byte(sb.String()), 0o644)
		os.WriteFile(filepath.Join(dir, ".saga.yml"), []byte(heissYML), 0o644)
		gitIn(dir, "add", "-A")
		gitIn(dir, "commit", "-q", "-m", "Start")
		if out, err := gitIn(dir, "push", "-q", url, "main"); err != nil {
			fmt.Fprintln(os.Stderr, "agent 0: Repo anlegen:", out)
			return
		}
	}
	for i := 0; i < 100; i++ {
		if _, err := gitIn(dir, "fetch", "-q", url, "main"); err == nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	branch := fmt.Sprintf("agent-%d", n)
	self, _ := os.Executable()
	schreibe := func(zeile, seq int) {
		raw, _ := os.ReadFile(filepath.Join(dir, "shared.txt"))
		zeilen := strings.Split(string(raw), "\n")
		zeilen[zeile] = fmt.Sprintf("zeile %d: agent %d änderung %d", zeile+1, n, seq)
		os.WriteFile(filepath.Join(dir, "shared.txt"), []byte(strings.Join(zeilen, "\n")), 0o644)
	}
	seq := 0
	for time.Now().Before(l.stop) {
		seq++
		gitIn(dir, "fetch", "-q", url, "main")
		gitIn(dir, "checkout", "-q", "-B", branch, "FETCH_HEAD")
		zeile := rnd.Intn(heiss) * 5 // heiße Zeilen mit Abstand, damit sie sich nicht gegenseitig stören
		schreibe(zeile, seq)
		gitIn(dir, "commit", "-q", "-am", fmt.Sprintf("Agent %d Änderung %d", n, seq))
		t0, versuche, ergebnis := time.Now(), 0, ""
		for ergebnis == "" {
			versuche++
			if out, err := gitIn(dir, "push", "-q", "-f", url, branch); err != nil {
				ergebnis = "push: " + out[:min(len(out), 200)]
				break
			}
			t1 := time.Now()
			c := exec.Command(self, "land", "-server", l.server, "-repo", repo, "-timeout", "600", branch)
			c.Dir = dir
			c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=agent", "GIT_AUTHOR_EMAIL=agent@example.invalid",
				"GIT_COMMITTER_NAME=agent", "GIT_COMMITTER_EMAIL=agent@example.invalid")
			out, _ := c.CombinedOutput()
			code := c.ProcessState.ExitCode()
			l.rec("landung", map[string]any{"agent": n, "aenderung": seq, "versuch": versuche, "exit": code, "ms": time.Since(t1).Milliseconds()})
			switch {
			case code == 0:
				ergebnis = "gelandet"
			case code == 5 && versuche < 50 && time.Now().Before(l.stop.Add(5*time.Minute)):
				time.Sleep(nacharbeit + time.Duration(rnd.Intn(1000))*time.Millisecond)
				// saga land hat main schon hereingeholt und steht im Konflikt – oder nicht (-nachziehen=false).
				_, imMerge := gitIn(dir, "rev-parse", "-q", "--verify", "MERGE_HEAD")
				var err error
				if imMerge != nil {
					gitIn(dir, "fetch", "-q", url, "main")
					_, err = gitIn(dir, "merge", "-q", "--no-edit", "FETCH_HEAD")
				} else {
					err = fmt.Errorf("Konflikt aus saga land")
				}
				if err != nil {
					// Konflikt lösen: Stand von main nehmen, eigene Änderung neu anwenden.
					gitIn(dir, "checkout", "--theirs", "shared.txt")
					schreibe(zeile, seq)
					gitIn(dir, "add", "shared.txt")
					gitIn(dir, "commit", "-q", "--no-edit")
				}
			default:
				ergebnis = fmt.Sprintf("exit %d: %s", code, strings.TrimSpace(string(out))[:min(len(strings.TrimSpace(string(out))), 200)])
			}
		}
		l.rec("aenderung", map[string]any{"agent": n, "aenderung": seq, "versuche": versuche, "ms": time.Since(t0).Milliseconds(), "ergebnis": ergebnis})
		time.Sleep(time.Duration(500+rnd.Intn(1500)) * time.Millisecond)
	}
}

func (l *lastRun) get(path string) (float64, []byte, error) {
	t0 := time.Now()
	resp, err := authGet(l.server+path, clientToken())
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return float64(time.Since(t0).Microseconds()) / 1000, b, nil
}

func (l *lastRun) state() map[string]any {
	_, b, err := l.get("/api/state")
	if err != nil {
		return nil
	}
	var st map[string]any
	json.Unmarshal(b, &st)
	return st
}

func rssMB(pid string) int {
	out, _ := exec.Command("ps", "-o", "rss=", "-p", strings.TrimSpace(pid)).Output()
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n / 1024
}

func (l *lastRun) probe(pids []string, statePath string, done chan struct{}) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		msState, b, err := l.get("/api/state")
		if err != nil {
			l.rec("probe", map[string]any{"err": err.Error()})
		} else {
			var st map[string]any
			json.Unmarshal(b, &st)
			msRepos, _, _ := l.get("/api/repos")
			m := map[string]any{"api_state_ms": msState, "api_repos_ms": msRepos, "queued": st["queued"], "running": st["running"],
				"pipelines": st["total_pipelines"], "jobs": st["total_jobs"]}
			if len(pids) == 2 {
				m["server_mb"], m["runner_mb"] = rssMB(pids[0]), rssMB(pids[1])
			}
			if fi, err := os.Stat(statePath); err == nil {
				m["state_kb"] = fi.Size() / 1024
			}
			l.rec("probe", m)
		}
		select {
		case <-done:
			return
		case <-t.C:
		}
	}
}
