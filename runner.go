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
	"sort"
	"strconv"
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
	tags      []string
	executor  string
	ohneTags  bool
	socket    bool // Jobs bekommen den Docker-Socket des Rechners (docker build/push)
	privileg  bool // Begleit-Container docker:dind dürfen privilegiert laufen
	branches  bool // Docker-Zugang auch für Branch-Läufe (sonst nur main und Tags)
}

func runRunner(args []string) {
	host, _ := os.Hostname()
	fs := flag.NewFlagSet("runner", flag.ExitOnError)
	server := fs.String("server", "http://127.0.0.1:7420", "Adresse des Servers")
	name := fs.String("name", strings.Split(host, ".")[0], "Name des Runners")
	slots := fs.Int("slots", max(2, runtime.NumCPU()/2), "parallele Jobs")
	work := fs.String("work", "data/runner", "Arbeitsordner")
	warm := fs.Int("warm", 4, "vorgehaltene warme Sandboxes je Repo und Image (0 = aus)")
	tokenDatei := fs.String("token-datei", "", "Datei mit dem Runner-Token (Rolle runner); sonst SAGA_TOKEN")
	images := fs.String("images", "images", "Ordner mit den Saga-Images (ausgang)")
	tags := fs.String("tags", "", "Tags dieses Runners, kommagetrennt (z. B. docker,ansible) – Jobs mit tags laufen nur auf passenden Runnern")
	executor := fs.String("executor", "container", "Ausführung: container (Docker, abgeschottet) oder firecracker (microVM je Job)")
	ohneTags := fs.Bool("ohne-tags", true, "auch Jobs ohne tags annehmen (Standard: ja, mit Docker-Zugang: nein)")
	socket := fs.Bool("docker-socket", false, "Jobs bekommen den Docker-Socket des Rechners (docker build/push) – nur auf einem eigenen Build-Rechner")
	sperreArg := fs.String("ausgang-sperre", "", "weitere Ziele (IP oder Netz, kommagetrennt), die Jobs mit Netz nie erreichen – z. B. öffentliche Netze der Firma")
	privileg := fs.Bool("privilegiert", false, "Begleit-Container docker:dind dürfen privilegiert laufen – nur auf einem eigenen Build-Rechner")
	branches := fs.Bool("auch-branches", false, "Docker-Zugang auch für Branch-Läufe (Standard: nur main und Tags)")
	fs.Parse(args)
	ohneGesetzt := false
	fs.Visit(func(f *flag.Flag) { ohneGesetzt = ohneGesetzt || f.Name == "ohne-tags" })
	if (*socket || *privileg) && !ohneGesetzt {
		*ohneTags = false // Docker-Runner nehmen nur Jobs, die ausdrücklich dorthin wollen (tags)
	}
	switch *executor {
	case "container":
	case "firecracker":
		log.Fatal("Executor firecracker: die Weiche steht, die Ausführung in microVMs folgt (braucht Linux mit KVM) – bis dahin -executor container")
	default:
		log.Fatalf("unbekannter Executor %q (container oder firecracker)", *executor)
	}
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
	if netze, err := netzListe(*sperreArg); err != nil {
		log.Fatalf("-ausgang-sperre: %v", err)
	} else {
		for _, n := range netze {
			ausgangZusatz = append(ausgangZusatz, n.String())
		}
	}
	if err := ensureAusgang(*images); err != nil {
		log.Printf("WARNUNG: Ausgangs-Proxy fehlt (%v) – Jobs mit Netz werden neu eingereiht, bis er läuft", err)
	}

	abs, _ := filepath.Abs(*work)
	os.RemoveAll(abs)
	os.MkdirAll(abs, 0o755)
	r := &runner{server: *server, name: *name, work: abs, slots: *slots, token: tok, cancels: map[string]context.CancelFunc{},
		pool: newPool(prefix, *warm), images: *images, prepLocks: map[string]*sync.Mutex{}, executor: *executor, ohneTags: *ohneTags,
		socket: *socket, privileg: *privileg, branches: *branches}
	if *socket {
		r.pool.extra = []string{"-v", "/var/run/docker.sock:/var/run/docker.sock"}
		if *warm > 0 {
			log.Printf("Hinweis: Docker-Runner hält keine warmen Sandboxes vor (der Socket gehört nur in Container vertrauter Jobs)")
			r.pool.size = 0
		}
	}
	for _, t := range strings.Split(*tags, ",") {
		if t = strings.TrimSpace(t); t != "" {
			r.tags = append(r.tags, t)
		}
	}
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
	ohne := "1"
	if !r.ohneTags {
		ohne = "0"
	}
	var dz []string
	if r.socket {
		dz = append(dz, "socket")
	}
	if r.privileg {
		dz = append(dz, "privilegiert")
	}
	br := "0"
	if r.branches {
		br = "1"
	}
	u := fmt.Sprintf("%s/runner/connect?name=%s&slots=%d&lebt=1&executor=%s&tags=%s&ohne_tags=%s&docker=%s&branches=%s", r.server, url.QueryEscape(r.name), r.slots,
		url.QueryEscape(r.executor), url.QueryEscape(strings.Join(r.tags, ",")), ohne, strings.Join(dz, ","), br)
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
		return fmt.Errorf("Server antwortet HTTP %d", resp.StatusCode)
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
			go r.postOK(nil, "/runner/lebt?name="+url.QueryEscape(r.name), nil)
		case "job":
			m.Job.schein = m.Schein
			ctx, cancel := r.anmelden(m.Job) // synchron: ein sofortiges cancel findet den Job
			go r.run(m.Job, m.Geheim, ctx, cancel)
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
	mu     sync.Mutex
	buf    bytes.Buffer
	voll   bool
	masken []string // Secret-Werte, die nie im Log erscheinen
	laenge int      // längste Maske
}

// maskieren merkt sich Secret-Werte; auch jede Zeile eines mehrzeiligen Werts.
func (l *logBuf) maskieren(werte map[string]string) {
	for _, v := range werte {
		for _, t := range append([]string{v}, strings.Split(v, "\n")...) {
			if t = strings.TrimSpace(t); len(t) >= 6 {
				l.masken = append(l.masken, t)
				l.laenge = max(l.laenge, len(t))
			}
		}
	}
	sort.Slice(l.masken, func(a, b int) bool { return len(l.masken[a]) > len(l.masken[b]) })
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

func (l *logBuf) take() []byte { return l.nehmen(false) }

// nehmen gibt den Puffer maskiert heraus. Solange der Job läuft, bleibt ein Rest in
// Länge der längsten Maske zurück – ein Secret, das über zwei Sendungen reicht,
// wird so trotzdem erkannt.
func (l *logBuf) nehmen(ende bool) []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buf.Len() == 0 {
		return nil
	}
	b := append([]byte(nil), l.buf.Bytes()...)
	l.buf.Reset()
	if len(l.masken) == 0 {
		return b
	}
	t := string(b)
	for _, m := range l.masken {
		t = strings.ReplaceAll(t, m, "[maskiert]")
	}
	if !ende && len(t) > 0 {
		rest := min(l.laenge-1, len(t))
		l.buf.WriteString(t[len(t)-rest:])
		t = t[:len(t)-rest]
	}
	if t == "" {
		return nil
	}
	return []byte(t)
}

// postOK schickt eine Meldung und sagt, ob der Server sie angenommen hat
// (404 zählt auch: den Job gibt es nicht mehr, Wiederholen hilft nicht).
func (r *runner) postOK(j *Job, path string, body []byte) bool {
	req, err := http.NewRequest(http.MethodPost, r.server+path, bytes.NewReader(body))
	if err != nil {
		return true
	}
	if j != nil {
		req.Header.Set("X-Saga-Job", j.schein)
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

func (r *runner) post(j *Job, path string, body []byte) {
	req, err := http.NewRequest(http.MethodPost, r.server+path, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("X-Saga-Job", j.schein)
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

func (r *runner) run(j *Job, geheim map[string]string, ctx context.Context, cancel context.CancelFunc) {
	limit := defaultTimeout
	if j.Timeout > 0 {
		limit = time.Duration(j.Timeout) * time.Second
	}
	key := fmt.Sprintf("%s/%d", j.ID, j.Attempt)
	dir := filepath.Join(r.work, fmt.Sprintf("%s-%d", j.ID, j.Attempt))
	out := &logBuf{}
	out.maskieren(geheim)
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
					r.post(j, logPath, b)
				}
			case <-stop:
				if b := out.nehmen(true); b != nil {
					r.post(j, logPath, b)
				}
				return
			}
		}
	}()

	exit := r.execute(ctx, j, geheim, dir, out)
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
		if r.postOK(j, "/runner/jobs/"+j.ID+"/done", body) {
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

// gitTiefe: GIT_DEPTH des Jobs; leer oder ungültig = 20, 0 = ganze Historie.
func gitTiefe(v string) int {
	v = strings.TrimSpace(v)
	if v == "" {
		return 20
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 20
	}
	return min(n, 100000)
}

func (r *runner) execute(ctx context.Context, j *Job, geheim map[string]string, dir string, out *logBuf) int {
	t0 := time.Now()
	os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintln(out, "Arbeitsordner:", err)
		return 1
	}
	// Diesen Commit mit Historie bis GIT_DEPTH holen (wie GitLab: Standard 20, 0 = ganz).
	// Das .git kommt mit in den Job – Werkzeuge wie gitleaks git oder git describe brauchen es.
	repoURL := fmt.Sprintf("%s/git/%s.git", r.server, j.Repo)
	fetch := []string{"fetch", "-q"}
	if tiefe := gitTiefe(j.Env["GIT_DEPTH"]); tiefe > 0 {
		fetch = append(fetch, "--depth", strconv.Itoa(tiefe))
	}
	for _, a := range [][]string{
		{"init", "-q", "-b", "saga"},
		// In eine Ref holen: Dann bringt git die Tags mit, die in der geholten Historie
		// liegen (git describe geht), aber nicht alle Tags samt ihrer Historie.
		append(fetch, repoURL, "+"+j.SHA+":refs/saga/head"),
		{"-c", "advice.detachedHead=false", "checkout", "-q", j.SHA},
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
	env := []string{"CI=1", "SAGA_REPO=" + j.Repo, "SAGA_REF=" + j.Ref, "SAGA_SHA=" + j.SHA, "SAGA_JOB=" + j.Name, "CI_JOB_NAME=" + j.Name,
		"CI_JOB_ID=" + j.ID, "CI_JOB_STAGE=" + j.Stage, "CI_ENVIRONMENT_NAME=" + j.Umgebung,
		// Das .git in /work gehört nicht dem Benutzer im Container: git soll es trotzdem lesen.
		// Der Runner kann auf einem Mac laufen: dessen „Groß/Klein egal“ gilt im Linux-Container nicht.
		"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=safe.directory", "GIT_CONFIG_VALUE_0=/work",
		"GIT_CONFIG_KEY_1=core.ignorecase", "GIT_CONFIG_VALUE_1=false"}
	for _, quelle := range []map[string]string{j.Env, geheim} {
		namen := make([]string, 0, len(quelle))
		for k := range quelle {
			namen = append(namen, k)
		}
		sort.Strings(namen)
		for _, k := range namen {
			if geheimName.MatchString(k) {
				env = append(env, k+"="+quelle[k])
			}
		}
	}
	if j.Image == "" { // der Server lehnt solche Jobs ab; doppelt hält besser
		fmt.Fprintln(out, "Abgelehnt: Jobs laufen nur in Containern (image fehlt)")
		return 126
	}
	return r.runInSandbox(ctx, j, dir, script, env, geheim, out)
}
