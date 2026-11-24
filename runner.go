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
	"syscall"
	"time"
)

type runner struct {
	server  string
	name    string
	work    string
	slots   int
	mu      sync.Mutex
	cancels map[string]context.CancelFunc
}

func runRunner(args []string) {
	host, _ := os.Hostname()
	fs := flag.NewFlagSet("runner", flag.ExitOnError)
	server := fs.String("server", "http://127.0.0.1:7420", "Adresse des Servers")
	name := fs.String("name", strings.Split(host, ".")[0], "Name des Runners")
	slots := fs.Int("slots", max(2, runtime.NumCPU()/2), "parallele Jobs")
	work := fs.String("work", "data/runner", "Arbeitsordner")
	fs.Parse(args)

	abs, _ := filepath.Abs(*work)
	os.RemoveAll(abs)
	os.MkdirAll(abs, 0o755)
	r := &runner{server: *server, name: *name, work: abs, slots: *slots, cancels: map[string]context.CancelFunc{}}
	for {
		err := r.connect()
		log.Printf("Verbindung beendet (%v) – neuer Versuch in 1 s", err)
		r.cancelAll()
		time.Sleep(time.Second)
	}
}

// connect hält die Dauerverbindung: Der Server schiebt Jobs und Abbrüche
// sofort durch, es wird nicht gepollt.
func (r *runner) connect() error {
	u := fmt.Sprintf("%s/runner/connect?name=%s&slots=%d", r.server, url.QueryEscape(r.name), r.slots)
	resp, err := http.Get(u)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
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
		case "job":
			go r.run(m.Job)
		case "cancel":
			r.mu.Lock()
			if c := r.cancels[m.ID]; c != nil {
				c()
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
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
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

func (r *runner) post(path string, body []byte) {
	resp, err := http.Post(r.server+path, "application/octet-stream", bytes.NewReader(body))
	if err == nil {
		resp.Body.Close()
	}
}

func (r *runner) run(j *Job) {
	ctx, cancel := context.WithCancel(context.Background())
	r.mu.Lock()
	r.cancels[j.ID] = cancel
	r.mu.Unlock()
	dir := filepath.Join(r.work, j.ID)
	out := &logBuf{}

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
					r.post("/runner/jobs/"+j.ID+"/log", b)
				}
			case <-stop:
				if b := out.take(); b != nil {
					r.post("/runner/jobs/"+j.ID+"/log", b)
				}
				return
			}
		}
	}()

	exit := r.execute(ctx, j, dir, out)
	if ctx.Err() != nil {
		fmt.Fprintln(out, "■ abgebrochen")
	}
	close(stop)
	<-flushed
	body, _ := json.Marshal(map[string]any{"runner": r.name, "exit": exit})
	r.post("/runner/jobs/"+j.ID+"/done", body)

	r.mu.Lock()
	delete(r.cancels, j.ID)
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
		{"init", "-q", "-b", "munin"},
		{"fetch", "-q", "--depth", "1", repoURL, j.SHA},
		{"-c", "advice.detachedHead=false", "checkout", "-q", "FETCH_HEAD"},
	} {
		c := exec.CommandContext(ctx, "git", a...)
		c.Dir = dir
		c.Stdout, c.Stderr = out, out
		if err := c.Run(); err != nil {
			fmt.Fprintln(out, "Quelle holen fehlgeschlagen:", err)
			return 1
		}
	}
	fmt.Fprintf(out, "▸ %s@%s geholt in %d ms\n", j.Repo, j.SHA[:8], time.Since(t0).Milliseconds())

	script := "set -ex\n" + strings.Join(j.Script, "\n") + "\n"
	env := []string{"CI=1", "MUNIN_REPO=" + j.Repo, "MUNIN_REF=" + j.Ref, "MUNIN_SHA=" + j.SHA, "MUNIN_JOB=" + j.Name}
	var c *exec.Cmd
	if j.Image == "" {
		c = exec.CommandContext(ctx, "sh", "-c", script)
		c.Dir = dir
		c.Env = append(os.Environ(), env...)
		c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	} else {
		cname := "munin-" + j.ID
		a := []string{"run", "--rm", "--name", cname, "-v", dir + ":/work", "-w", "/work",
			"-v", "munin-cache-" + j.Repo + ":/cache"}
		for _, e := range env {
			a = append(a, "-e", e)
		}
		a = append(a, j.Image, "sh", "-c", script)
		c = exec.CommandContext(ctx, "docker", a...)
		c.Cancel = func() error {
			exec.Command("docker", "kill", cname).Run()
			return c.Process.Kill()
		}
	}
	c.Stdout, c.Stderr = out, out
	c.WaitDelay = 2 * time.Second
	if err := c.Start(); err != nil {
		fmt.Fprintln(out, "Start fehlgeschlagen:", err)
		return 1
	}
	r.post("/runner/jobs/"+j.ID+"/started", nil)
	err := c.Wait()
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() > 0 {
		return ee.ExitCode()
	}
	return 1
}
