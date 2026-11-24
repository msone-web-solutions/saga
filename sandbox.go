package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Warme Sandboxes: Der Runner hält je Repo und Image ein paar gestartete
// Container vor. Ein Job übernimmt einen davon, statt einen neuen zu starten.
// Jeder Container wird genau einmal benutzt und danach weggeworfen.

const sandboxSleep = "2147483647"

type pool struct {
	mu       sync.Mutex
	prefix   string // "saga-<runner>-", damit sich mehrere Runner nicht in die Quere kommen
	size     int
	seq      int
	ready    map[string][]string
	starting map[string]int
}

func newPool(prefix string, size int) *pool {
	return &pool{prefix: prefix, size: size, ready: map[string][]string{}, starting: map[string]int{}}
}

// cleanupSandboxes räumt Container aus früheren Läufen dieses Runners weg –
// nur die eigenen, andere Runner auf demselben Rechner bleiben unberührt.
func cleanupSandboxes(prefix string) {
	for _, kind := range []string{"warm-", "job-", "prep-build-"} {
		out, _ := exec.Command("docker", "ps", "-aq", "--filter", "name=^/"+prefix+kind).Output()
		if ids := strings.Fields(string(out)); len(ids) > 0 {
			exec.Command("docker", append([]string{"rm", "-f"}, ids...)...).Run()
		}
	}
}

// jobNetz ist ein internes Docker-Netz: kein Internet, kein Weg zum Rechner
// (host.docker.internal), keine Namensauflösung. Jobs laufen dort, solange sie
// nicht ausdrücklich netz: true verlangen. Das Vorbereiten (setup) hat Netz.
const jobNetz = "saga-jobs"

func ensureJobNetz() error {
	if exec.Command("docker", "network", "inspect", jobNetz).Run() == nil {
		return nil
	}
	out, err := exec.Command("docker", "network", "create", "--internal", jobNetz).CombinedOutput()
	if err != nil && !strings.Contains(string(out), "already exists") {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func startSandbox(ctx context.Context, name, repo, image string, netz bool) error {
	args := []string{"run", "-d", "--rm", "--name", name, "-v", "saga-cache-" + repo + ":/cache"}
	if !netz {
		args = append(args, "--network", jobNetz)
	}
	out, err := exec.CommandContext(ctx, "docker", append(args, image, "sleep", sandboxSleep)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func removeSandbox(name string) {
	exec.Command("docker", "rm", "-f", name).Run()
}

func (p *pool) take(key string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.ready[key]
	if len(l) == 0 {
		return "", false
	}
	p.ready[key] = l[1:]
	return l[0], true
}

// fill startet im Hintergrund so viele Container nach, bis der Vorrat steht.
func (p *pool) fill(key, repo, image string, netz bool) {
	for {
		p.mu.Lock()
		if len(p.ready[key])+p.starting[key] >= p.size {
			p.mu.Unlock()
			return
		}
		p.starting[key]++
		p.seq++
		name := fmt.Sprintf("%swarm-%d-%d", p.prefix, os.Getpid(), p.seq)
		p.mu.Unlock()

		err := startSandbox(context.Background(), name, repo, image, netz)

		p.mu.Lock()
		p.starting[key]--
		if err == nil {
			p.ready[key] = append(p.ready[key], name)
		}
		p.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// copySource legt den Stand des Commits nach /work im Container. Dateien eines
// älteren Stands (aus der vorbereiteten Umgebung) werden vorher entfernt,
// Ergebnisse der Vorbereitung wie vendor/ oder node_modules/ bleiben liegen.
func copySource(ctx context.Context, dir, name string, out io.Writer) error {
	const inner = `mkdir -p /work && cd /work && if [ -f /.saga-files ]; then xargs -0 rm -f < /.saga-files; fi && tar -xf -`
	return pipeInto(ctx, dir, []string{"git", "archive", "--format=tar", "HEAD"}, name, inner, out)
}

func pipeInto(ctx context.Context, dir string, src []string, name, inner string, out io.Writer) error {
	a := exec.CommandContext(ctx, src[0], src[1:]...)
	a.Dir = dir
	a.Stderr = out
	b := exec.CommandContext(ctx, "docker", "exec", "-i", name, "sh", "-c", inner)
	b.Stdout, b.Stderr = out, out
	p, err := a.StdoutPipe()
	if err != nil {
		return err
	}
	b.Stdin = p
	if err := a.Start(); err != nil {
		return err
	}
	errB := b.Run()
	errA := a.Wait()
	if errB != nil {
		return errB
	}
	return errA
}

// prepare führt die setup-Schritte einmal aus und friert das Ergebnis als Image
// ein. Der Schlüssel ist der Hash aus Image, Schritten und den genannten
// Dateien – ändert sich die Lock-Datei nicht, wird nichts neu installiert.
func (r *runner) prepare(ctx context.Context, j *Job, dir string, out io.Writer) (string, error) {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00", j.Image, strings.Join(j.Setup.Run, "\n"))
	for _, f := range j.Setup.Files {
		clean := filepath.Clean(f)
		if filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
			return "", fmt.Errorf("setup.files: ungültiger Pfad %q", f)
		}
		b, err := os.ReadFile(filepath.Join(dir, clean))
		if err != nil {
			return "", fmt.Errorf("setup.files: %s fehlt im Commit", f)
		}
		fmt.Fprintf(h, "%s\x00", clean)
		h.Write(b)
		h.Write([]byte{0})
	}
	key := hex.EncodeToString(h.Sum(nil))[:16]
	tag := "saga-prep:" + key
	// Der Platz fasst alle Stände desselben Jobs: Ändert sich nur die Lock-Datei,
	// ersetzt der neue Stand den alten, statt dass sich Images ansammeln.
	ps := sha256.Sum256([]byte(j.Repo + "\x00" + j.Name + "\x00" + j.Image + "\x00" + strings.Join(j.Setup.Run, "\n")))
	slot := hex.EncodeToString(ps[:])[:16]

	// Gleichzeitige Jobs mit demselben Schlüssel warten, statt doppelt zu bauen.
	r.mu.Lock()
	l := r.prepLocks[key]
	if l == nil {
		l = &sync.Mutex{}
		r.prepLocks[key] = l
	}
	r.mu.Unlock()
	l.Lock()
	defer l.Unlock()

	if exec.CommandContext(ctx, "docker", "image", "inspect", tag).Run() == nil {
		fmt.Fprintf(out, "▸ Abhängigkeiten unverändert – vorbereitete Umgebung %s wiederverwendet\n", key)
		return tag, nil
	}
	t0 := time.Now()
	name := r.pool.prefix + "prep-build-" + key
	removeSandbox(name)
	if err := startSandbox(ctx, name, j.Repo, j.Image, true); err != nil { // setup lädt Abhängigkeiten
		return "", err
	}
	defer removeSandbox(name)
	if err := copySource(ctx, dir, name, out); err != nil {
		return "", fmt.Errorf("Quelle kopieren: %v", err)
	}
	if err := pipeInto(ctx, dir, []string{"git", "ls-tree", "-r", "-z", "--name-only", "HEAD"}, name, "cat > /.saga-files", out); err != nil {
		return "", fmt.Errorf("Dateiliste: %v", err)
	}
	fmt.Fprintln(out, "▸ Abhängigkeiten werden vorbereitet (einmalig für diesen Stand)")
	c := exec.CommandContext(ctx, "docker", "exec", "-w", "/work", name, "sh", "-c", "set -ex\n"+strings.Join(j.Setup.Run, "\n")+"\n")
	c.Stdout, c.Stderr = out, out
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("setup fehlgeschlagen: %v", err)
	}
	if b, err := exec.CommandContext(ctx, "docker", "commit", "--change", "LABEL saga.slot="+slot, name, tag).CombinedOutput(); err != nil {
		return "", fmt.Errorf("Einfrieren fehlgeschlagen: %v %s", err, b)
	}
	fmt.Fprintf(out, "▸ Abhängigkeiten vorbereitet in %d ms → %s\n", time.Since(t0).Milliseconds(), key)
	go prunePrep(slot, tag, keepPrep)
	return tag, nil
}

// runInSandbox führt das Skript in einem Container aus – in einem warmen aus
// dem Vorrat, sonst in einem frisch gestarteten.
func (r *runner) runInSandbox(ctx context.Context, j *Job, dir, script string, env []string, out io.Writer) int {
	image := j.Image
	if j.Setup != nil && len(j.Setup.Run) > 0 {
		tag, err := r.prepare(ctx, j, dir, out)
		if err != nil {
			fmt.Fprintln(out, "Vorbereitung:", err)
			return 1
		}
		image = tag
	}
	if !j.Netz {
		if err := ensureJobNetz(); err != nil { // Docker kann nach dem Runner gestartet sein
			fmt.Fprintln(out, "Abgeschottetes Job-Netz fehlt:", err)
			return exitStoerung
		}
	}
	key := fmt.Sprintf("%s|%s|%t", j.Repo, image, j.Netz)
	kind := "warm"
	name, ok := r.pool.take(key)
	if ok {
		fmt.Fprintln(out, "▸ warme Sandbox übernommen")
	} else {
		kind = "kalt"
		t0 := time.Now()
		name = fmt.Sprintf("%sjob-%s-%d", r.pool.prefix, j.ID, j.Attempt)
		removeSandbox(name)
		if err := startSandbox(ctx, name, j.Repo, image, j.Netz); err != nil {
			fmt.Fprintln(out, "Sandbox starten fehlgeschlagen:", err)
			return exitStoerung
		}
		fmt.Fprintf(out, "▸ Sandbox kalt gestartet in %d ms\n", time.Since(t0).Milliseconds())
	}
	defer func() { go removeSandbox(name) }()
	if r.pool.size > 0 {
		go r.pool.fill(key, j.Repo, image, j.Netz)
	}
	if err := copySource(ctx, dir, name, out); err != nil {
		fmt.Fprintln(out, "Quelle kopieren fehlgeschlagen (Container nicht bereit):", err)
		return exitStoerung
	}
	args := []string{"exec", "-w", "/work"}
	for _, e := range env {
		args = append(args, "-e", e)
	}
	args = append(args, name, "sh", "-c", script)
	c := exec.CommandContext(ctx, "docker", args...)
	c.Cancel = func() error {
		removeSandbox(name)
		return c.Process.Kill()
	}
	c.Stdout, c.Stderr = out, out
	c.WaitDelay = 2 * time.Second
	if err := c.Start(); err != nil {
		fmt.Fprintln(out, "Start fehlgeschlagen:", err)
		return exitStoerung
	}
	r.post("/runner/jobs/"+j.ID+"/started", []byte(fmt.Sprintf(`{"sandbox":%q,"attempt":%d}`, kind, j.Attempt)))
	code := exitCode(c.Wait())
	if code != 0 && ctx.Err() == nil && !laeuft(name) {
		// Der Container ist während des Jobs verschwunden (Docker neu gestartet o. Ä.).
		fmt.Fprintln(out, "■ Container während des Jobs verschwunden – Störung, kein Testergebnis")
		return exitStoerung
	}
	return code
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() > 0 {
		return ee.ExitCode()
	}
	return 1
}

// keepPrep vorbereitete Stände bleiben je Job liegen: der aktuelle und der
// vorige, damit ein Zurückwechseln (Revert, älterer Branch) nicht neu installiert.
const keepPrep = 2

// prunePrep löscht ältere vorbereitete Images desselben Platzes. Images, die
// noch ein Container nutzt (warme Sandbox, laufender Job), lehnt docker ab –
// sie gehen beim nächsten Durchlauf weg.
func prunePrep(slot, current string, keep int) {
	out, err := exec.Command("docker", "images", "--filter", "label=saga.slot="+slot,
		"--format", "{{.Repository}}:{{.Tag}}\t{{.CreatedAt}}").Output()
	if err != nil {
		return
	}
	type img struct{ tag, created string }
	var list []img
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if f := strings.SplitN(line, "\t", 2); len(f) == 2 && f[0] != current {
			list = append(list, img{f[0], f[1]})
		}
	}
	// Neueste zuerst; CreatedAt ist "2026-11-24 20:16:15 +0100 CET" und sortiert als Text richtig.
	sort.Slice(list, func(a, b int) bool { return list[a].created > list[b].created })
	for i, im := range list {
		if i >= keep-1 {
			exec.Command("docker", "rmi", im.tag).Run()
		}
	}
}

// laeuft prüft, ob ein Container noch läuft.
func laeuft(name string) bool {
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	out, err := exec.CommandContext(ctx, "docker", "inspect", "-f", "{{.State.Running}}", name).Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}
