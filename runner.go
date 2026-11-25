package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

type runner struct {
	server    string
	name      string
	work      string
	slots     int
	token     string
	mu        sync.Mutex
	cancels   map[string]context.CancelFunc
	pool      *pool
	images    string
	prepLocks map[string]*sync.Mutex
}

func runRunner(args []string) {
	host, _ := os.Hostname()
	fs := flag.NewFlagSet("runner", flag.ExitOnError)
	server := fs.String("server", "http://127.0.0.1:7420", "Adresse des Servers")
	name := fs.String("name", strings.Split(host, ".")[0], "Name des Runners")
	slots := fs.Int("slots", max(2, runtime.NumCPU()/2), "parallele Jobs")
	work := fs.String("work", "data/runner", "Arbeitsordner")
	warm := fs.Int("warm", 2, "vorgehaltene warme Sandboxes je Repo und Image (0 = aus)")
	tokenDatei := fs.String("token-datei", "", "Datei mit dem Runner-Token (Rolle runner); sonst SAGA_TOKEN")
	images := fs.String("images", "images", "Ordner mit den Saga-Images (ausgang)")
	fs.Parse(args)
	tok := strings.TrimSpace(os.Getenv("SAGA_TOKEN"))
	if *tokenDatei != "" {
		tok = readTokenFile(*tokenDatei)
	}
	// Jobs ohne Container erben die Umgebung des Runners – das Token gehört nicht hinein.
	os.Unsetenv("SAGA_TOKEN")
	if tok == "" {
		log.Fatal("Runner braucht ein Token mit Rolle runner: -token-datei oder SAGA_TOKEN")
	}
	prefix := "saga-" + strings.Map(func(c rune) rune {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			return c
		}
		return '_'
	}, *name) + "-"
	cleanupSandboxes(prefix)
	if err := ensureJobNetz(); err != nil {
		log.Printf("WARNUNG: Job-Netz %s fehlt (%v) – Container-Jobs werden neu eingereiht, bis Docker läuft", jobNetz, err)
	}
	if err := ensureAusgang(*images); err != nil {
		log.Printf("WARNUNG: Ausgangs-Proxy fehlt (%v) – Jobs mit Netz werden neu eingereiht, bis er läuft", err)
	}

	abs, _ := filepath.Abs(*work)
	os.RemoveAll(abs)
	os.MkdirAll(abs, 0o755)
	r := &runner{server: *server, name: *name, work: abs, slots: *slots, token: tok, cancels: map[string]context.CancelFunc{},
		pool: newPool(prefix, *warm), images: *images, prepLocks: map[string]*sync.Mutex{}}
	for {
		// Ohne Docker kann kein Job laufen: dann gar nicht erst Jobs annehmen, statt
		// sie alle als Störung zurückzugeben – sie warten beim Server auf andere Runner.
		if !dockerBereit() {
			log.Printf("Docker antwortet nicht – Runner nimmt keine Jobs an, bis Docker wieder läuft")
			for !dockerBereit() {
				time.Sleep(3 * time.Second)
			}
			log.Printf("Docker ist zurück")
			r.pool.leeren() // warme Container von vor dem Ausfall gibt es nicht mehr
			ensureJobNetz()
		}
		err := r.connect()
		log.Printf("Verbindung beendet (%v) – neuer Versuch in 1 s", err)
		r.cancelAll()
		time.Sleep(time.Second)
	}
}

// dockerBereit prüft, ob der Docker-Daemon antwortet.
func dockerBereit() bool {
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	return exec.CommandContext(ctx, "docker", "info", "--format", "{{.ServerVersion}}").Run() == nil
}

// connect hält die Dauerverbindung: Der Server schiebt Jobs und Abbrüche
// sofort durch, es wird nicht gepollt.
func (r *runner) connect() error {
	u := fmt.Sprintf("%s/runner/connect?name=%s&slots=%d&lebt=1", r.server, url.QueryEscape(r.name), r.slots)
	ctx, trennen := context.WithCancel(context.Background())
	defer trennen()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// Fällt Docker weg, trennt sich der Runner: Der Server gibt seine Jobs dann
	// anderen Runnern oder hält sie, bis dieser Runner nach Docker-Rückkehr wiederkommt.
	go func() {
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if !dockerBereit() {
					log.Printf("Docker antwortet nicht – trenne vom Server")
					trennen()
					return
				}
			}
		}
	}()
	if resp.StatusCode != 200 {
		return fmt.Errorf("Server antwortet %s", resp.Status)
	}
	log.Printf("Runner %s verbunden mit %s (%d Plätze)", r.name, r.server, r.slots)
	dec := json.NewDecoder(resp.Body)
	for {
		var m runnerMsg
		if err := dec.Decode(&m); err != nil {
			return err
		}
		switch m.Type {
		case "ping": // Herzschlag: der Server erkennt daran einen eingefrorenen Runner
			go r.postOK("/runner/lebt?name="+url.QueryEscape(r.name), nil)
		case "job":
			ctx, cancel := r.anmelden(m.Job) // synchron: ein sofortiges cancel findet den Job
			go r.run(m.Job, ctx, cancel)
		case "cancel":
			r.mu.Lock()
			for key, c := range r.cancels {
				if strings.HasPrefix(key, m.ID+"/") {
					c()
				}
			}
			r.mu.Unlock()
		}
	}
}

func (r *runner) cancelAll() {
	r.mu.Lock()
	for _, c := range r.cancels {
		c()
	}
	r.mu.Unlock()
}

type logBuf struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	voll bool
}

// Der Puffer zwischen zwei Sendungen wächst höchstens auf maxPuffer – der Server
// nimmt ohnehin nur maxLog je Job an; mehr würde nur den Speicher des Runners füllen.
const maxPuffer = 8 << 20

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buf.Len()+len(p) > maxPuffer {
		if !l.voll {
			l.voll = true
			l.buf.WriteString("\n■ Log-Puffer voll – Ausgabe gekürzt\n")
		}
		return len(p), nil
	}
	l.voll = false
	return l.buf.Write(p)
}

func (l *logBuf) take() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buf.Len() == 0 {
		return nil
	}
	b := append([]byte(nil), l.buf.Bytes()...)
	l.buf.Reset()
	return b
}

// postOK schickt eine Meldung und sagt, ob der Server sie angenommen hat
// (404 zählt auch: den Job gibt es nicht mehr, Wiederholen hilft nicht).
func (r *runner) postOK(path string, body []byte) bool {
	req, err := http.NewRequest(http.MethodPost, r.server+path, bytes.NewReader(body))
	if err != nil {
		return true
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode < 500
}

func (r *runner) post(path string, body []byte) {
	req, err := http.NewRequest(http.MethodPost, r.server+path, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Authorization", "Bearer "+r.token)
	resp, err := http.DefaultClient.Do(req)
	if err == nil {
		resp.Body.Close()
	}
}

// defaultTimeout gilt, wenn der Job keine eigene Zeitgrenze nennt – ein
// hängender Job darf keinen Platz für immer belegen.
const defaultTimeout = 30 * time.Minute

// anmelden legt Zeitgrenze und Abbruch eines Jobs an, bevor er startet.
func (r *runner) anmelden(j *Job) (context.Context, context.CancelFunc) {
	limit := defaultTimeout
	if j.Timeout > 0 {
		limit = time.Duration(j.Timeout) * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	r.mu.Lock()
	r.cancels[fmt.Sprintf("%s/%d", j.ID, j.Attempt)] = cancel
	r.mu.Unlock()
	return ctx, cancel
}

func (r *runner) run(j *Job, ctx context.Context, cancel context.CancelFunc) {
	limit := defaultTimeout
	if j.Timeout > 0 {
		limit = time.Duration(j.Timeout) * time.Second
	}
	key := fmt.Sprintf("%s/%d", j.ID, j.Attempt)
	dir := filepath.Join(r.work, fmt.Sprintf("%s-%d", j.ID, j.Attempt))
	out := &logBuf{}
	logPath := fmt.Sprintf("/runner/jobs/%s/log?attempt=%d", j.ID, j.Attempt)

	// Log in kleinen Häppchen laufend an den Server schicken.
	stop := make(chan struct{})
	flushed := make(chan struct{})
	go func() {
		defer close(flushed)
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				if b := out.take(); b != nil {
					r.post(logPath, b)
				}
			case <-stop:
				if b := out.take(); b != nil {
					r.post(logPath, b)
				}
				return
			}
		}
	}()

	exit := r.execute(ctx, j, dir, out)
	if ctx.Err() == context.DeadlineExceeded {
		fmt.Fprintf(out, "■ Zeitgrenze von %d s überschritten – abgebrochen\n", int(limit.Seconds()))
		exit = 124
	} else if ctx.Err() != nil {
		fmt.Fprintln(out, "■ abgebrochen")
	}
	close(stop)
	<-flushed
	body, _ := json.Marshal(map[string]any{"runner": r.name, "exit": exit, "attempt": j.Attempt})
	// Die Fertig-Meldung wird wiederholt, bis der Server sie bestätigt: Geht sie
	// verloren, bliebe der Platz belegt und eine Landung hinge.
	for versuch, pause := 0, 250*time.Millisecond; versuch < 8; versuch, pause = versuch+1, pause*2 {
		if r.postOK("/runner/jobs/"+j.ID+"/done", body) {
			break
		}
		time.Sleep(pause)
	}

	r.mu.Lock()
	delete(r.cancels, key)
	r.mu.Unlock()
	cancel()
	os.RemoveAll(dir)
}

func (r *runner) execute(ctx context.Context, j *Job, dir string, out *logBuf) int {
	t0 := time.Now()
	os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintln(out, "Arbeitsordner:", err)
		return 1
	}
	// Nur genau diesen Commit holen, ohne Historie.
	repoURL := fmt.Sprintf("%s/git/%s.git", r.server, j.Repo)
	for _, a := range [][]string{
		{"init", "-q", "-b", "saga"},
		{"fetch", "-q", "--depth", "1", repoURL, j.SHA},
		{"-c", "advice.detachedHead=false", "checkout", "-q", "FETCH_HEAD"},
	} {
		c := exec.CommandContext(ctx, "git", a...)
		c.Dir = dir
		c.Env = append(os.Environ(), gitAuthEnv(r.token)...)
		c.Stdout, c.Stderr = out, out
		if err := c.Run(); err != nil {
			fmt.Fprintln(out, "Quelle holen fehlgeschlagen:", err)
			return exitStoerung
		}
	}
	// export-ignore/export-subst aus dem Commit gelten im Test nicht: Sonst könnte ein
	// Branch Dateien aus dem Test nehmen, die trotzdem auf main landen.
	os.WriteFile(filepath.Join(dir, ".git", "info", "attributes"), []byte("* -export-ignore -export-subst\n"), 0o644)
	fmt.Fprintf(out, "▸ %s@%s geholt in %d ms\n", j.Repo, j.SHA[:8], time.Since(t0).Milliseconds())

	script := "set -ex\n" + strings.Join(j.Script, "\n") + "\n"
	env := []string{"CI=1", "SAGA_REPO=" + j.Repo, "SAGA_REF=" + j.Ref, "SAGA_SHA=" + j.SHA, "SAGA_JOB=" + j.Name}
	if j.Image == "" { // der Server lehnt solche Jobs ab; doppelt hält besser
		fmt.Fprintln(out, "Abgelehnt: Jobs laufen nur in Containern (image fehlt)")
		return 126
	}
	return r.runInSandbox(ctx, j, dir, script, env, out)
}
