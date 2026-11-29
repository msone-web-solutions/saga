package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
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
	extra    []string // zusätzliche docker-run-Argumente (Docker-Socket beim Build-Runner)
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
			exec.Command("docker", append([]string{"rm", "-f", "-v"}, ids...)...).Run()
		}
	}
	out, _ := exec.Command("docker", "network", "ls", "-q", "--filter", "label=saga.netz=job", "--filter", "name=^"+prefix).Output()
	for _, id := range strings.Fields(string(out)) {
		exec.Command("docker", "network", "disconnect", "-f", id, ausgang).Run()
		exec.Command("docker", "network", "disconnect", "-f", id, ausgangAlt).Run()
		exec.Command("docker", "network", "rm", id).Run()
	}
}

// Netze für Jobs. Beide sind intern (kein Weg nach draußen, kein Weg zum Rechner):
//
//	saga-jobs  normale Jobs – gar kein Netz
//	<job>-netz je Job mit netz: true und je Vorbereitung (setup) ein eigenes Netz,
//	           darin nur der Job und der Ausgangs-Proxy saga-ausgang: ins Internet
//	           nur über den Proxy, nie zum Rechner, in private Netze oder zu
//	           anderen Jobs (images/ausgang: Namensfilter plus Firewall)
//	saga-netz  bleibt als Stammnetz des Proxys bestehen, Jobs hängen nicht mehr daran
const (
	jobNetz     = "saga-jobs"
	ausgangNetz = "saga-netz"
	ausgang     = "saga-egress"
	ausgangTag  = "saga-egress:4"
	proxyURL    = "http://saga-egress:8888"
	// ausgangAlt: Name des Proxys vor der Umstellung auf Englisch – wird beim Start entfernt.
	ausgangAlt = "saga-ausgang"
)

// proxyEnv geht nur an einzelne Befehle (docker exec -e), nie in die Container-
// Konfiguration – sonst landete es in eingefrorenen Images.
var proxyEnv = []string{
	"HTTP_PROXY=" + proxyURL, "HTTPS_PROXY=" + proxyURL, "http_proxy=" + proxyURL, "https_proxy=" + proxyURL,
	"NO_PROXY=localhost,127.0.0.1", "no_proxy=localhost,127.0.0.1",
	"npm_config_proxy=" + proxyURL, "npm_config_https_proxy=" + proxyURL, "NODE_USE_ENV_PROXY=1",
}

func docker(ctx context.Context, args ...string) ([]byte, error) {
	c, stop := context.WithTimeout(ctx, 2*time.Minute) // docker darf nie unbegrenzt hängen
	defer stop()
	return exec.CommandContext(c, "docker", args...).CombinedOutput()
}

func ensureNetz(name string) error {
	if _, err := docker(context.Background(), "network", "inspect", name); err == nil {
		return nil
	}
	out, err := docker(context.Background(), "network", "create", "--internal", name)
	if err != nil && !strings.Contains(string(out), "already exists") {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ensureJobNetz: Im Job-Netz sehen sich die Container gegenseitig nicht (enable_icc=false) –
// sonst erreicht ein Branch-Job die Dienste im Job eines anderen Repos oder Agenten.
func ensureJobNetz() error {
	const icc = "com.docker.network.bridge.enable_icc"
	out, err := docker(context.Background(), "network", "inspect", "-f", "{{index .Options \""+icc+"\"}}", jobNetz)
	if err == nil && strings.TrimSpace(string(out)) == "false" {
		return nil
	}
	if err == nil { // altes Netz ohne Sperre: ersetzen, sobald niemand mehr daran hängt
		if out, err := docker(context.Background(), "network", "rm", jobNetz); err != nil {
			jobNetzWarnung.Do(func() {
				log.Printf("WARNING: %s does not isolate jobs from each other yet and is in use (%s) – it is replaced once all runners have restarted", jobNetz, strings.TrimSpace(string(out)))
			})
			return nil
		}
	}
	out, err = docker(context.Background(), "network", "create", "--internal", "-o", icc+"=false", jobNetz)
	if err != nil && !strings.Contains(string(out), "already exists") {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

var jobNetzWarnung sync.Once

// ausgangZusatz: weitere Ziele, die Jobs nie erreichen (Runner-Option -ausgang-sperre).
var ausgangZusatz []string

// ausgangSperre: Ziele, die der Proxy zusätzlich zu den privaten Netzen sperrt – die
// eigenen öffentlichen Adressen dieses Rechners (sonst erreichte ein Job über sie
// Dienste des Rechners) und -ausgang-sperre.
func ausgangSperre() string {
	var z []string
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsGlobalUnicast() && adresseErlaubtMit(n.IP, nil) {
				z = append(z, n.IP.String())
			}
		}
	}
	z = append(z, ausgangZusatz...)
	slices.Sort(z)
	return strings.Join(slices.Compact(z), " ")
}

// ensureAusgang stellt Netz und Proxy für Jobs mit Netz bereit.
func ensureAusgang(imagesDir string) error {
	if err := ensureNetz(ausgangNetz); err != nil {
		return err
	}
	ctx := context.Background()
	docker(ctx, "rm", "-f", ausgangAlt) // alter Proxy von vor der Umstellung – auch wenn der neue schon läuft
	// Läuft der richtige Proxy, hängt er an bridge (Internet) und nie am Job-Netz?
	// Dazu kommen die eigenen Netze der Jobs mit netz: true.
	sperre := ausgangSperre()
	kennung := fmt.Sprintf("%x", sha256.Sum256([]byte(sperre)))[:16]
	if out, err := docker(ctx, "inspect", "-f", `{{.State.Running}} {{.Config.Image}} {{range $k, $v := .NetworkSettings.Networks}}{{$k}},{{end}} {{index .Config.Labels "saga.sperre"}}`, ausgang); err == nil {
		f := strings.Fields(string(out))
		if len(f) == 4 && f[0] == "true" && f[1] == ausgangTag && strings.HasPrefix(f[2], "bridge,") && !strings.Contains(","+f[2], ","+jobNetz+",") && f[3] == kennung {
			return nil
		}
	}
	if _, err := docker(ctx, "image", "inspect", ausgangTag); err != nil {
		if out, err := docker(ctx, "build", "-q", "-t", ausgangTag, filepath.Join(imagesDir, "egress")); err != nil {
			return fmt.Errorf("building proxy image: %v %s", err, out)
		}
	}
	docker(ctx, "rm", "-f", ausgangAlt) // alter Proxy von vor der Umstellung
	docker(ctx, "rm", "-f", ausgang)
	if out, err := docker(ctx, "run", "-d", "--name", ausgang, "--restart", "unless-stopped", "--cap-add", "NET_ADMIN", "--network", "bridge",
		"--label", "saga.sperre="+kennung, "-e", "SAGA_SPERRE="+sperre, ausgangTag); err != nil {
		return fmt.Errorf("starting proxy: %v %s", err, out)
	}
	if out, err := docker(ctx, "network", "connect", ausgangNetz, ausgang); err != nil {
		return fmt.Errorf("connecting proxy: %v %s", err, out)
	}
	return nil
}

// Grenzen für jeden Job-Container: Speicher, CPU, Prozesse, keine neuen Rechte.
var grenzen = []string{
	"--memory", "4g", "--memory-swap", "4g", "--cpus", "4", "--pids-limit", "2048",
	"--security-opt", "no-new-privileges",
	"--cap-drop", "NET_RAW", "--cap-drop", "MKNOD", "--cap-drop", "SYS_CHROOT", "--cap-drop", "AUDIT_WRITE", "--cap-drop", "SETFCAP",
}

// cacheVolume: Nur Läufe, die main schreiben dürfen (Landungen, main), teilen sich
// einen Cache je Repo und Runner. Branch-Jobs und die Vorbereitung bekommen einen
// Wegwerf-Cache – sonst könnte ein Branch Werkzeuge oder Composer-/npm-Einstellungen
// für fremde Läufe oder das eingefrorene Vorbereitungs-Image unterschieben.
// Kandidaten im Merge-Train führen Code aus dem Branch aus: Sie bekommen einen
// Wegwerf-Cache wie Branch-Jobs, nie den von main – sonst könnte ein Kandidat Dateien ablegen, die ein
// main-Lauf mit Secrets und Docker-Zugang später benutzt.
func (p *pool) cacheVolume(repo, art string) string {
	switch art {
	case "main":
		return p.prefix + "cache-" + repo
	}
	return "" // Kandidaten und Branches: Wegwerf-Cache je Job
}

func cacheArt(j *Job) string {
	switch {
	case j.Ref == landTarget:
		return "main"
	}
	return ""
}

// startSandbox startet einen Job-Container; cache "" = Wegwerf-Volume.
func startSandbox(ctx context.Context, name, cache, image string, netz bool, extra ...string) error {
	netzName := jobNetz
	if netz {
		// Jeder Job mit Netz bekommt ein eigenes internes Netz, in dem nur er und der
		// Proxy hängen: So sehen sich auch Jobs mit Netz nicht gegenseitig.
		netzName = name + "-netz"
		if err := legeJobNetzAn(ctx, netzName); err != nil {
			return err
		}
		if out, err := docker(ctx, "network", "connect", netzName, ausgang); err != nil && !strings.Contains(string(out), "already exists") {
			docker(ctx, "network", "rm", netzName)
			return fmt.Errorf("proxy into job network: %v: %s", err, strings.TrimSpace(string(out)))
		}
	}
	vol := "/cache" // anonym, verschwindet mit dem Container (--rm)
	if cache != "" {
		vol = cache + ":/cache"
	}
	args := append([]string{"run", "-d", "--rm", "--name", name, "-v", vol, "--network", netzName}, grenzen...)
	args = append(args, extra...)
	// Der Startbefehl des Images wird übergangen (wie in GitLab mit entrypoint: [""]):
	// Images wie gitleaks oder sonar-scanner starten sonst ihr Werkzeug und beenden sich,
	// bevor das Skript des Jobs laufen kann.
	out, err := docker(ctx, append(args, "--entrypoint", "sleep", image, sandboxSleep)...)
	if err != nil {
		if netz {
			entferneJobNetz(name + "-netz")
		}
		if s := string(out); strings.Contains(s, "executable file not found") && (strings.Contains(s, `"sleep"`) || strings.Contains(s, "`sleep`")) {
			// Das Image hat kein sleep (z. B. distroless): Neuversuche helfen nicht. Andere
			// fehlende Programme (Credential-Helper, Runtime) bleiben Störungen.
			return errKonfig{fmt.Errorf("image %s has no sleep – jobs need an image with shell tools (%s)", image, antwortKurz(out))}
		}
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func removeSandbox(name string) {
	// -v: das anonyme /cache-Volume des Containers mit weg (blieb sonst je Job liegen).
	docker(context.Background(), "rm", "-f", "-v", name)
	entferneJobNetz(name + "-netz")
}

// legeJobNetzAn legt das eigene Netz eines Jobs an – als kleines /28 aus
// 10.231.0.0/16, denn Dockers Standard (ein /16 je Netz) reicht nur für gut 20 Netze.
func legeJobNetzAn(ctx context.Context, netz string) error {
	h := fnv.New32a()
	h.Write([]byte(netz))
	start := int(h.Sum32() % 4096)
	var letzte string
	for i := 0; i < 32; i++ {
		n := (start + i*131) % 4096 // gestreut weiterprobieren, falls belegt
		subnetz := fmt.Sprintf("10.231.%d.%d/28", n/16, (n%16)*16)
		out, err := docker(ctx, "network", "create", "--internal", "--label", "saga.netz=job", "--subnet", subnetz, netz)
		if err == nil || strings.Contains(string(out), "already exists") {
			return nil
		}
		letzte = strings.TrimSpace(string(out))
		if !strings.Contains(letzte, "overlap") {
			break
		}
	}
	return fmt.Errorf("job network %s: %s", netz, letzte)
}

// entferneJobNetz löst den Proxy vom eigenen Netz eines Jobs und löscht es (falls es eins gab).
func entferneJobNetz(netz string) {
	ctx := context.Background()
	if _, err := docker(ctx, "network", "inspect", "-f", "{{.Name}}", netz); err != nil {
		return
	}
	docker(ctx, "network", "disconnect", "-f", netz, ausgang)
	docker(ctx, "network", "rm", netz)
}

// leeren vergisst alle warmen Container (nach einem Docker-Ausfall sind sie weg).
func (p *pool) leeren() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, l := range p.ready {
		for _, name := range l {
			go removeSandbox(name)
		}
		delete(p.ready, k)
	}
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
func (p *pool) fill(key, cache, image string, netz bool) {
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

		err := startSandbox(context.Background(), name, cache, image, netz)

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
	if err := pipeInto(ctx, dir, []string{"git", "archive", "--format=tar", "HEAD"}, name, inner, out); err != nil {
		return err
	}
	// Dazu das .git (Historie bis GIT_DEPTH, ohne Zugangsdaten: die kamen nur über die
	// Umgebung des fetch). Ein .git aus einer vorbereiteten Umgebung wird ersetzt.
	// COPYFILE_DISABLE und --no-xattrs: macOS-tar packt sonst ._*-Dateien und Dateiattribute
	// mit (git status zeigt sie, GNU tar warnt je Datei). -o: Besitzer nicht übernehmen,
	// dann gehört .git dem Benutzer im Container (auch git vor 2.38 ohne safe.directory).
	return pipeInto(ctx, dir, []string{"env", "COPYFILE_DISABLE=1", "tar", "--no-xattrs", "-cf", "-", ".git"}, name, `cd /work && rm -rf .git && tar -xof -`, out)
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
	// Die Vorbereitung sieht nur die genannten Dateien (z. B. composer.json und
	// composer.lock), nie den übrigen Code des Commits: So kann ein Branch das
	// eingefrorene Image nicht mit eigenem Code präparieren. Gelesen wird aus git,
	// nicht aus dem Dateisystem – Symlinks und riesige Dateien werden abgelehnt.
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00", j.Repo, j.Image, strings.Join(j.Setup.Run, "\n"))
	type datei struct {
		name string
		mode int64
		data []byte
	}
	var dateien []datei
	var summe int64
	gesehen := map[string]bool{}
	for _, f := range j.Setup.Files {
		clean := filepath.ToSlash(filepath.Clean(f))
		if filepath.IsAbs(clean) || clean == "." || strings.HasPrefix(clean, "..") || strings.HasPrefix(clean, "-") {
			return "", fmt.Errorf("setup.files: invalid path %q", f)
		}
		info, _ := exec.CommandContext(ctx, "git", "-C", dir, "ls-tree", "-l", "HEAD", "--", clean).Output()
		felder := strings.Fields(string(info)) // <mode> blob <oid> <size>\t<pfad>
		if len(felder) < 4 || felder[1] != "blob" || (felder[0] != "100644" && felder[0] != "100755") {
			return "", fmt.Errorf("setup.files: %s is missing in the commit or not a regular file", f)
		}
		n, _ := strconv.ParseInt(felder[3], 10, 64)
		if n > 20<<20 {
			return "", fmt.Errorf("setup.files: %s is larger than 20 MB", f)
		}
		if gesehen[clean] {
			continue
		}
		gesehen[clean] = true
		if summe += n; summe > 50<<20 {
			return "", fmt.Errorf("setup.files: larger than 50 MB in total")
		}
		b, err := exec.CommandContext(ctx, "git", "-C", dir, "cat-file", "blob", felder[2]).Output()
		if err != nil {
			return "", fmt.Errorf("setup.files: %s not readable", f)
		}
		mode := int64(0o644)
		if felder[0] == "100755" {
			mode = 0o755
		}
		dateien = append(dateien, datei{clean, mode, b})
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

	if _, err := docker(ctx, "image", "inspect", tag); err == nil {
		fmt.Fprintf(out, "▸ dependencies unchanged – reusing prepared environment %s\n", key)
		return tag, nil
	}
	if err := ensureAusgang(r.images); err != nil {
		return "", errStoerung{fmt.Errorf("egress proxy: %v", err)}
	}
	t0 := time.Now()
	name := r.pool.prefix + "prep-build-" + key
	removeSandbox(name)
	if err := startSandbox(ctx, name, "", j.Image, true); err != nil {
		if errors.As(err, new(errKonfig)) {
			return "", err // falsch konfiguriert: rot, nicht neu versuchen
		}
		return "", errStoerung{err}
	}
	defer removeSandbox(name)

	// Nur die Abhängigkeitsdateien als tar in den Container.
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	var liste bytes.Buffer
	for _, d := range dateien {
		tw.WriteHeader(&tar.Header{Name: d.name, Mode: d.mode, Size: int64(len(d.data)), Typeflag: tar.TypeReg, ModTime: time.Unix(0, 0)})
		tw.Write(d.data)
		liste.WriteString(d.name)
		liste.WriteByte(0)
	}
	tw.Close()
	auspacken := exec.CommandContext(ctx, "docker", "exec", "-i", name, "sh", "-c", "mkdir -p /work && cd /work && tar -xf -")
	auspacken.Stdin, auspacken.Stdout, auspacken.Stderr = &buf, out, out
	if err := auspacken.Run(); err != nil {
		return "", errStoerung{fmt.Errorf("copying files: %v", err)}
	}
	merken := exec.CommandContext(ctx, "docker", "exec", "-i", name, "sh", "-c", "cat > /.saga-files")
	merken.Stdin = &liste
	if err := merken.Run(); err != nil {
		return "", errStoerung{fmt.Errorf("file list: %v", err)}
	}

	fmt.Fprintf(out, "▸ preparing dependencies (only %s, network only through the proxy)\n", strings.Join(j.Setup.Files, ", "))
	args := []string{"exec", "-w", "/work"}
	for _, e := range proxyEnv {
		args = append(args, "-e", e)
	}
	c := exec.CommandContext(ctx, "docker", append(args, name, "sh", "-c", "set -ex\n"+strings.Join(j.Setup.Run, "\n")+"\n")...)
	c.Stdout, c.Stderr = out, out
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("setup failed: %v", err)
	}
	if b, err := docker(ctx, "commit", "--change", "LABEL saga.slot="+slot, name, tag); err != nil {
		return "", errStoerung{fmt.Errorf("freezing failed: %v %s", err, b)}
	}
	fmt.Fprintf(out, "▸ dependencies prepared in %d ms → %s\n", time.Since(t0).Milliseconds(), key)
	go prunePrep(slot, tag, keepPrep)
	return tag, nil
}

// errStoerung markiert Fehler der Umgebung (Docker), nicht des Codes.
type errStoerung struct{ error }

// errKonfig: die Pipeline verlangt etwas, das dieser Runner nicht darf – rot, kein Neuversuch.
type errKonfig struct{ error }

// runInSandbox führt das Skript in einem Container aus – in einem warmen aus
// dem Vorrat, sonst in einem frisch gestarteten.
func (r *runner) runInSandbox(ctx context.Context, j *Job, dir, script string, env []string, geheim map[string]string, out io.Writer) int {
	image := j.Image
	if j.Setup != nil && len(j.Setup.Run) > 0 {
		tag, err := r.prepare(ctx, j, dir, out)
		if err != nil {
			fmt.Fprintln(out, "setup:", err)
			var st errStoerung
			if errors.As(err, &st) {
				return exitStoerung
			}
			return 1
		}
		image = tag
	}
	if err := ensureJobNetz(); err != nil { // Docker kann nach dem Runner gestartet sein
		fmt.Fprintln(out, "job network missing:", err)
		return exitStoerung
	}
	if j.Netz {
		if err := ensureAusgang(r.images); err != nil {
			fmt.Fprintln(out, "egress proxy missing:", err)
			return exitStoerung
		}
	}
	cache := r.pool.cacheVolume(j.Repo, cacheArt(j))
	key := fmt.Sprintf("%s|%s|%t|%s", j.Repo, image, j.Netz, cache)
	kind := "warm"
	name, ok := r.pool.take(key)
	for ok && !laeuft(name) { // nach einem Docker-Neustart zeigt der Vorrat auf tote Container
		removeSandbox(name)
		name, ok = r.pool.take(key)
	}
	if ok {
		fmt.Fprintln(out, "▸ warm sandbox taken")
	} else {
		kind = "cold"
		t0 := time.Now()
		name = fmt.Sprintf("%sjob-%s-%d", r.pool.prefix, j.ID, j.Attempt)
		removeSandbox(name)
		var extra []string
		if j.Vertraut || r.branches {
			extra = r.pool.extra
		} else if len(r.pool.extra) > 0 {
			fmt.Fprintln(out, "▸ no Docker access: only pipelines on main and tags get it")
		}
		if err := startSandbox(ctx, name, cache, image, j.Netz, extra...); err != nil {
			fmt.Fprintln(out, "starting sandbox failed:", err)
			if errors.As(err, new(errKonfig)) {
				return 1 // falsch konfiguriert: rot, nicht neu versuchen
			}
			return exitStoerung
		}
		fmt.Fprintf(out, "▸ sandbox cold-started in %d ms\n", time.Since(t0).Milliseconds())
	}
	defer func() { go removeSandbox(name) }()
	if r.pool.size > 0 {
		go r.pool.fill(key, cache, image, j.Netz)
	}
	if err := copySource(ctx, dir, name, out); err != nil {
		fmt.Fprintln(out, "copying source failed (container not ready):", err)
		return exitStoerung
	}
	if len(j.Dienste) > 0 {
		aufraeumen, err := r.diensteStarten(ctx, j, name, dir, env, geheim, out)
		defer aufraeumen()
		if err != nil {
			fmt.Fprintln(out, "■ service container:", err)
			var k errKonfig
			if errors.As(err, &k) {
				return 1 // falsch konfiguriert: rot, nicht neu versuchen
			}
			return exitStoerung
		}
	}
	for _, id := range j.Holen {
		if err := r.artefaktAuspacken(ctx, j, id, name); err != nil {
			fmt.Fprintf(out, "fetching artifacts of %s failed: %v\n", id, err)
			return exitStoerung
		}
		fmt.Fprintf(out, "▸ artifacts of %s unpacked\n", id)
	}
	args := []string{"exec", "-w", "/work"}
	if j.Netz {
		env = append(env, mitDiensten(proxyEnv, j.Dienste)...)
	}
	envArgs, cmdEnv, envAufraeumen, err := dockerUmgebung(env, dir, "exec")
	if err != nil {
		fmt.Fprintln(out, "environment:", err)
		return exitStoerung
	}
	defer envAufraeumen()
	args = append(args, envArgs...)
	args = append(args, name, "sh", "-c", script)
	c := exec.CommandContext(ctx, "docker", args...)
	c.Env = cmdEnv
	c.Cancel = func() error {
		removeSandbox(name)
		return c.Process.Kill()
	}
	c.Stdout, c.Stderr = out, out
	c.WaitDelay = 2 * time.Second
	if err := c.Start(); err != nil {
		fmt.Fprintln(out, "start failed:", err)
		return exitStoerung
	}
	r.post(j, "/runner/jobs/"+j.ID+"/started", []byte(fmt.Sprintf(`{"sandbox":%q,"attempt":%d}`, kind, j.Attempt)))
	code := exitCode(c.Wait())
	if code != 0 && ctx.Err() == nil && !laeuft(name) {
		// Der Container ist während des Jobs verschwunden (Docker neu gestartet o. Ä.).
		fmt.Fprintln(out, "■ container vanished during the job – infrastructure error, no test result")
		return exitStoerung
	}
	wann := j.ArtefakteWann
	if len(j.Artefakte) > 0 && ctx.Err() == nil && (wann == "always" || (wann == "on_failure") == (code != 0)) {
		if n, err := r.artefaktHochladen(ctx, j, name); err != nil {
			fmt.Fprintln(out, "■ artifacts not saved:", err)
		} else {
			fmt.Fprintf(out, "▸ artifacts saved (%s, %d KB)\n", strings.Join(j.Artefakte, " "), n>>10)
		}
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

// artefaktAuspacken holt die Artefakte eines früheren Jobs und packt sie in /work aus.
func (r *runner) artefaktAuspacken(ctx context.Context, j *Job, id, container string) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/runner/artifacts/%s?job=%s", r.server, id, j.ID), nil)
	req.Header.Set("Authorization", "Bearer "+r.token)
	req.Header.Set("X-Saga-Job", j.schein)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("server responds HTTP %d", resp.StatusCode)
	}
	c := exec.CommandContext(ctx, "docker", "exec", "-i", "-w", "/work", container, "tar", "xzf", "-")
	c.Stdin = resp.Body
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// artefaktHochladen packt die Pfade aus artifacts.paths im Container und lädt sie hoch.
// Die Pfade sind geprüft (nur Buchstaben, Ziffern, . _ - / *), Platzhalter wertet die Shell aus.
func (r *runner) artefaktHochladen(ctx context.Context, j *Job, container string) (int64, error) {
	cmd := "tar czf - -- " + strings.Join(j.Artefakte, " ")
	c := exec.CommandContext(ctx, "docker", "exec", "-w", "/work", container, "sh", "-c", cmd)
	var fehler bytes.Buffer
	c.Stderr = &fehler
	pr, pw := io.Pipe()
	c.Stdout = pw
	zaehler := &zaehlLeser{r: pr}
	done := make(chan error, 1)
	go func() {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/runner/jobs/%s/artifact?attempt=%d", r.server, j.ID, j.Attempt), zaehler)
		req.Header.Set("Authorization", "Bearer "+r.token)
		req.Header.Set("X-Saga-Job", j.schein)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 204 {
				err = fmt.Errorf("server responds HTTP %d", resp.StatusCode)
			}
		}
		pr.CloseWithError(err)
		done <- err
	}()
	err := c.Run()
	pw.CloseWithError(err)
	if uerr := <-done; uerr != nil && err == nil {
		err = uerr
	}
	if err != nil {
		return 0, fmt.Errorf("%v %s", err, strings.TrimSpace(fehler.String()))
	}
	return zaehler.n, nil
}

type zaehlLeser struct {
	r io.Reader
	n int64
}

func (z *zaehlLeser) Read(p []byte) (int, error) {
	n, err := z.r.Read(p)
	z.n += int64(n)
	return n, err
}

// dienstUmgebung: Variablen des Jobs für Begleit-Container. Secrets gehen nie an
// Dienste – auch nicht, wenn sie CI_… heißen (CI_REGISTRY_PASSWORD) oder so wie eine
// Variable des Jobs.
func dienstUmgebung(env []string, jobEnv, geheim map[string]string) []string {
	var out []string
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		_, ausJob := jobEnv[k]
		if _, istGeheim := geheim[k]; !istGeheim && (ausJob || strings.HasPrefix(k, "CI") || strings.HasPrefix(k, "SAGA")) {
			out = append(out, e)
		}
	}
	return out
}

// diensteStarten startet die Begleit-Container eines Jobs in einem eigenen internen
// Netz und hängt den Job-Container dazu. Erreichbar sind sie unter ihren Aliasen
// (mysql, redis, docker …). Rückgabe: Aufräumen (immer aufrufen).
func (r *runner) diensteStarten(ctx context.Context, j *Job, jobContainer, dir string, env []string, geheim map[string]string, out io.Writer) (func(), error) {
	netz := jobContainer + "-dienste"
	var namen []string
	aufraeumen := func() {
		c := context.Background()
		docker(c, "network", "disconnect", "-f", netz, jobContainer)
		for _, n := range namen {
			docker(c, "rm", "-f", "-v", n)
		}
		docker(c, "network", "rm", netz)
	}
	if err := legeJobNetzAn(ctx, netz); err != nil {
		return aufraeumen, err
	}
	// Variablen des Jobs (ohne Secrets) gehen wie in GitLab auch an die Dienste.
	dienstEnv := dienstUmgebung(env, j.Env, geheim)
	for i, dn := range j.Dienste {
		name := fmt.Sprintf("%s-svc-%d", jobContainer, i)
		namen = append(namen, name)
		args := []string{"run", "-d", "--rm", "--name", name, "--network", netz}
		for _, a := range dn.Alias {
			args = append(args, "--network-alias", a)
		}
		dind := strings.HasPrefix(dn.Image, "docker:") && strings.Contains(dn.Image, "dind")
		if dind {
			if !r.privileg || !(j.Vertraut || r.branches) {
				return aufraeumen, errKonfig{fmt.Errorf("%s needs a runner with -privileged and a pipeline on main or a tag", dn.Image)}
			}
			args = append(args, "--privileged")
		} else {
			args = append(args, grenzen...)
		}
		alle := slices.Clone(dienstEnv)
		for k, v := range dn.Variablen {
			if geheimName.MatchString(k) {
				alle = append(alle, k+"="+v)
			}
		}
		envArgs, cmdEnv, envAufraeumen, err := dockerUmgebung(alle, dir, fmt.Sprintf("service-%d", i))
		if err != nil {
			return aufraeumen, err
		}
		defer envAufraeumen()
		args = append(args, envArgs...)
		if len(dn.Entrypoint) > 0 {
			args = append(args, "--entrypoint", dn.Entrypoint[0])
		}
		args = append(args, dn.Image)
		if len(dn.Entrypoint) > 1 {
			args = append(args, dn.Entrypoint[1:]...)
		}
		args = append(args, dn.Command...)
		c := exec.CommandContext(ctx, "docker", args...)
		c.Env = cmdEnv
		if b, err := c.CombinedOutput(); err != nil {
			return aufraeumen, fmt.Errorf("starting %s: %v %s", dn.Image, err, strings.TrimSpace(string(b)))
		}
		if dind {
			// dind lädt Basis-Images und schiebt Images: es braucht das Internet.
			if b, err := docker(ctx, "network", "connect", "bridge", name); err != nil {
				return aufraeumen, fmt.Errorf("%s to the internet: %v %s", dn.Image, err, strings.TrimSpace(string(b)))
			}
		}
		fmt.Fprintf(out, "▸ service container %s started (reachable as %s)\n", dn.Image, strings.Join(dn.Alias, ", "))
	}
	if b, err := docker(ctx, "network", "connect", netz, jobContainer); err != nil {
		return aufraeumen, fmt.Errorf("job into the services network: %v %s", err, strings.TrimSpace(string(b)))
	}
	// Warten, bis die Dienste laufen (und gesund sind, falls das Image eine Prüfung hat).
	for _, n := range namen {
		bereit := false
		for ende := time.Now().Add(60 * time.Second); time.Now().Before(ende) && ctx.Err() == nil; time.Sleep(500 * time.Millisecond) {
			b, err := docker(ctx, "inspect", "-f", "{{.State.Running}} {{if .State.Health}}{{.State.Health.Status}}{{end}}", n)
			f := strings.Fields(string(b))
			if err == nil && len(f) >= 1 && f[0] == "true" && (len(f) == 1 || f[1] == "healthy") {
				bereit = true
				break
			}
			if err != nil || (len(f) >= 1 && f[0] == "false") {
				logs, _ := docker(ctx, "logs", "--tail", "20", n)
				return aufraeumen, fmt.Errorf("%s is not running: %s", n, strings.TrimSpace(string(logs)))
			}
		}
		if !bereit {
			fmt.Fprintf(out, "▸ %s is not healthy after 60 s – starting the job anyway\n", n)
		}
	}
	return aufraeumen, nil
}

// dockerUmgebung reicht Variablen an einen Container weiter, ohne dass der docker-Aufruf
// des Runners selbst sie liest:
//   - Werte gehen über die Umgebung des Aufrufs (-e NAME), nie über die Befehlszeile –
//     so stehen Secrets nicht in der Prozessliste;
//   - Variablen, die der docker-Client selbst auswertet (DOCKER_HOST, DOCKER_CONFIG …),
//     gehen über eine Env-Datei (0600) – sonst lenkte ein Job den Runner um.
func dockerUmgebung(env []string, dir, name string) (args, cmdEnv []string, aufraeumen func(), err error) {
	aufraeumen = func() {}
	var datei []string
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		if clientVariable(k) {
			if strings.ContainsAny(v, "\n\r") {
				return nil, nil, aufraeumen, fmt.Errorf("%s must not contain a line break", k)
			}
			datei = append(datei, k+"="+v)
			continue
		}
		args = append(args, "-e", k)
		cmdEnv = append(cmdEnv, e)
	}
	cmdEnv = append(clientUmgebung(), cmdEnv...)
	if len(datei) > 0 {
		pfad := filepath.Join(dir, ".saga-env-"+name)
		if err := os.WriteFile(pfad, []byte(strings.Join(datei, "\n")+"\n"), 0o600); err != nil {
			return nil, nil, aufraeumen, err
		}
		aufraeumen = func() { os.Remove(pfad) }
		args = append(args, "--env-file", pfad)
	}
	return args, cmdEnv, aufraeumen, nil
}

// clientUmgebung: die Umgebung des Runners für den docker-Aufruf.
func clientUmgebung() []string { return os.Environ() }

// clientVariable: Variablen, die der docker-Client oder der Prozessstart selbst auswertet.
func clientVariable(k string) bool {
	switch k {
	case "HOME", "PATH", "TMPDIR", "SSL_CERT_FILE", "SSL_CERT_DIR":
		return true
	}
	for _, p := range []string{"DOCKER_", "BUILDKIT_", "COMPOSE_", "LD_", "DYLD_"} {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}

// mitDiensten: Begleit-Container erreicht der Job direkt, nicht über den Ausgangs-Proxy.
func mitDiensten(proxy []string, dienste []Dienst) []string {
	if len(dienste) == 0 {
		return proxy
	}
	var namen []string
	for _, d := range dienste {
		namen = append(namen, d.Alias...)
	}
	out := slices.Clone(proxy)
	for i, e := range out {
		if k, v, _ := strings.Cut(e, "="); k == "NO_PROXY" || k == "no_proxy" {
			out[i] = k + "=" + v + "," + strings.Join(namen, ",")
		}
	}
	return out
}
