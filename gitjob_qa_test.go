package main

// QA #877 (tyr): Jobs bekommen .git mit Historie bis GIT_DEPTH, Job-Container
// übergehen den ENTRYPOINT des Images. Die Docker-Tests laufen den echten Weg
// runner.execute → runInSandbox → copySource gegen einen Test-Server.

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io/fs"
	"math/big"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestQaGitTiefeRandwerte(t *testing.T) {
	for v, soll := range map[string]int{
		"3": 3, " 3 ": 3, "\t7\n": 7, "+4": 4, "0": 0, "00": 0, "20": 20, "100000": 100000, "100001": 100000,
		"abc": 20, "3.5": 20, "3a": 20, "-1": 20, "-0": 0, "1e3": 20, "0x10": 20, "": 20, "99999999999999999999": 20,
	} {
		if ist := gitTiefe(v); ist != soll {
			t.Errorf("gitTiefe(%q) = %d, erwartet %d", v, ist, soll)
		}
	}
}

const qaCommits = 25 // lineare Historie im Test-Repo

type qaUmgebung struct {
	url    string
	sha    string
	secret string
	prefix string
}

func qaZufall(n int) string {
	const z = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, n)
	for i := range b {
		k, _ := rand.Int(rand.Reader, big.NewInt(int64(len(z))))
		b[i] = z[k.Int64()]
	}
	return string(b)
}

// qaRepo: Test-Server mit Repo "qa" aus 25 linearen Commits; in Commit 23 steht ein
// GitHub-Token (zur Laufzeit erzeugt), Commit 24 entfernt es wieder – nur die Historie
// enthält es.
func qaRepo(t *testing.T) *qaUmgebung {
	t.Helper()
	if os.Getenv("SAGA_DOCKER_TEST") != "1" {
		t.Skip("nur mit SAGA_DOCKER_TEST=1 (braucht Docker)")
	}
	s, err := newTestServer(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	u := &qaUmgebung{url: ts.URL, secret: "ghp_" + qaZufall(36), prefix: "saga-qa877-" + strings.ToLower(qaZufall(6)) + "-"}
	for i := 1; i <= qaCommits; i++ {
		switch i {
		case 1:
			u.sha = commitFile(t, work, "composer.json", "{}\n", "c01")
		case 23:
			u.sha = commitFile(t, work, "config.env", "GITHUB_TOKEN="+u.secret+"\n", "c23 secret")
		case 24:
			os.Remove(filepath.Join(work, "config.env"))
			git(t, work, "add", "-A")
			git(t, work, "commit", "-q", "-m", "c24 secret weg")
			u.sha = git(t, work, "rev-parse", "HEAD")
		default:
			u.sha = commitFile(t, work, fmt.Sprintf("f%02d.txt", i), strconv.Itoa(i), fmt.Sprintf("c%02d", i))
		}
	}
	git(t, work, "push", "-q", ts.URL+"/git/qa.git", "HEAD:refs/heads/work")
	t.Cleanup(func() { cleanupSandboxes(u.prefix) })
	return u
}

func (u *qaUmgebung) runner(t *testing.T, warm int) *runner {
	r := &runner{server: u.url, name: "qa877", work: t.TempDir(), slots: 2, token: testToken, cancels: map[string]context.CancelFunc{},
		pool: newPool(u.prefix, warm), images: "images", prepLocks: map[string]*sync.Mutex{}, executor: "container", ohneTags: true}
	t.Cleanup(func() { r.pool.leeren(); cleanupSandboxes(u.prefix) })
	return r
}

var qaJobNr int

// lauf führt einen Job auf dem echten Weg aus und gibt Exit-Code, Log und den
// Arbeitsordner des Runners (mit dem .git, das in den Container ging) zurück.
func (u *qaUmgebung) lauf(t *testing.T, r *runner, j Job) (int, string, string) {
	t.Helper()
	qaJobNr++
	j.ID = fmt.Sprintf("jqa%d", qaJobNr)
	j.Repo, j.Ref, j.SHA = "qa", "work", u.sha
	if j.Name == "" {
		j.Name = "qa"
	}
	dir := filepath.Join(r.work, j.ID)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	out := &logBuf{}
	code := r.execute(ctx, &j, nil, dir, out)
	return code, string(out.nehmen(true)), dir
}

var qaAnzahl = regexp.MustCompile(`ANZAHL=(\d+)`)

func qaZaehle(t *testing.T, log string) int {
	t.Helper()
	m := qaAnzahl.FindStringSubmatch(log)
	if m == nil {
		t.Fatalf("keine ANZAHL im Log:\n%s", log)
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// Skript für Images mit git: zählt Commits, prüft Besitzwarnung und Stand.
var qaGitSkript = []string{
	`git status --porcelain > /tmp/st 2>&1 || { cat /tmp/st; exit 41; }`,
	`git log --oneline > /tmp/log 2>&1 || { cat /tmp/log; exit 42; }`,
	`if grep -qi dubious /tmp/st /tmp/log; then exit 43; fi`,
	`test "$(git rev-parse HEAD)" = "$SAGA_SHA" || exit 44`,
	`echo "ANZAHL=$(wc -l < /tmp/log | tr -d ' ')"`,
}

// Anforderung 1+2: Anzahl Commits je GIT_DEPTH, git ohne „dubious ownership“,
// im Image mit ENTRYPOINT (gitleaks).
func TestQaGitTiefeImJob(t *testing.T) {
	u := qaRepo(t)
	r := u.runner(t, 0)
	for _, f := range []struct {
		wert string
		soll int
	}{{"", 20}, {"3", 3}, {"0", qaCommits}, {"1", 1}, {"abc", 20}, {"-2", 20}, {"30", qaCommits}} {
		t.Run("GIT_DEPTH="+f.wert, func(t *testing.T) {
			env := map[string]string{}
			if f.wert != "" {
				env["GIT_DEPTH"] = f.wert
			}
			code, log, _ := u.lauf(t, r, Job{Image: "zricethezav/gitleaks:v8.30.1", Script: qaGitSkript, Env: env})
			if code != 0 {
				t.Fatalf("Exit %d:\n%s", code, log)
			}
			if n := qaZaehle(t, log); n != f.soll {
				t.Fatalf("GIT_DEPTH=%q: %d Commits, erwartet %d", f.wert, n, f.soll)
			}
		})
	}
}

// Anforderung 2: gitleaks git scannt Commits und findet das Secret aus der Historie.
func TestQaGitleaksFindetSecretInHistorie(t *testing.T) {
	u := qaRepo(t)
	r := u.runner(t, 0)
	code, log, _ := u.lauf(t, r, Job{Image: "zricethezav/gitleaks:v8.30.1", Script: []string{
		`test ! -e config.env`, // nur in der Historie
		`gitleaks git . --no-banner --redact -v > /tmp/gl 2>&1 && echo "GL_EXIT=0" || echo "GL_EXIT=$?"`,
		`cat /tmp/gl`,
	}})
	if code != 0 {
		t.Fatalf("Exit %d:\n%s", code, log)
	}
	if strings.Contains(log, u.secret) {
		t.Fatalf("Secret unredigiert im Log")
	}
	m := regexp.MustCompile(`(\d+) commits scanned`).FindStringSubmatch(log)
	if m == nil || m[1] == "0" {
		t.Fatalf("gitleaks hat keine Commits gescannt:\n%s", log)
	}
	if !regexp.MustCompile(`leaks found: [1-9]`).MatchString(log) || !strings.Contains(log, "GL_EXIT=1") || !strings.Contains(log, "github-pat") {
		t.Fatalf("gitleaks hat das Secret aus Commit c23 nicht gefunden:\n%s", log)
	}
	// c24 entfernt nur Zeilen – gitleaks zählt es nicht; mehr als die 20 geholten darf es nie sein.
	if n, _ := strconv.Atoi(m[1]); n < 19 || n > 20 {
		t.Errorf("erwartet 19–20 gescannte Commits (Standardtiefe 20), bekommen %d", n)
	}
}

// Anforderung 4: keine Zugangsdaten im .git – weder auf dem Runner (das, was in den
// Container geht) noch im Container selbst.
func TestQaGitOhneZugangsdaten(t *testing.T) {
	u := qaRepo(t)
	r := u.runner(t, 0)
	code, log, dir := u.lauf(t, r, Job{Image: "zricethezav/gitleaks:v8.30.1", Env: map[string]string{"QA_T": testToken, "GIT_DEPTH": "0"}, Script: []string{
		`test -d .git`,
		`if grep -rlaF -- "$QA_T" /work/.git; then exit 51; fi`,
		`if grep -rlaiE -- 'bearer|extraheader|authorization' /work/.git; then exit 52; fi`,
		`cat .git/config; ls -la .git`,
	}})
	if code != 0 {
		t.Fatalf("Exit %d (51 = Token, 52 = Auth-Header im .git):\n%s", code, log)
	}
	filepath.WalkDir(filepath.Join(dir, ".git"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(p)
		l := bytes.ToLower(b)
		if bytes.Contains(b, []byte(testToken)) || bytes.Contains(l, []byte("bearer")) || bytes.Contains(l, []byte("extraheader")) {
			t.Errorf("Zugangsdaten in %s", p)
		}
		return nil
	})
}

// Anforderung 3: normale Images wie vorher – alpine (ohne git) und saga-php-node.
func TestQaNormaleImages(t *testing.T) {
	u := qaRepo(t)
	r := u.runner(t, 0)
	code, log, _ := u.lauf(t, r, Job{Image: "alpine:3.22", Script: []string{`test -f f25.txt`, `test -d .git`, `test -f .git/shallow`, `echo ALPINE_OK`}})
	if code != 0 || !strings.Contains(log, "\nALPINE_OK") {
		t.Fatalf("alpine: Exit %d:\n%s", code, log)
	}
	code, log, _ = u.lauf(t, r, Job{Image: "saga-php-node:8.5", Env: map[string]string{"GIT_DEPTH": "3"}, Script: append([]string{`php -r 'echo "PHP_OK\n";'`}, qaGitSkript...)})
	if code != 0 || !strings.Contains(log, "\nPHP_OK") || qaZaehle(t, log) != 3 {
		t.Fatalf("saga-php-node: Exit %d:\n%s", code, log)
	}
	// Fehlschlag bleibt Fehlschlag (Exit-Code des Skripts kommt durch).
	code, _, _ = u.lauf(t, r, Job{Image: "zricethezav/gitleaks:v8.30.1", Script: []string{"exit 7"}})
	if code != 7 {
		t.Fatalf("Exit-Code des Skripts verloren: %d", code)
	}
}

// Anforderung 3: setup (vorbereitete Umgebung) und warmer Vorrat (zweiter Job auf
// demselben Image). Ein .git aus der Vorbereitung wird durch das des Commits ersetzt.
func TestQaSetupUndWarmerVorrat(t *testing.T) {
	u := qaRepo(t)
	r := u.runner(t, 1)
	setup := &Setup{Files: []string{"composer.json"}, Run: []string{
		"touch /work/vorbereitet",
		"mkdir -p /work/.git && echo alt > /work/.git/ALT-" + u.prefix,
	}}
	var tags []string
	t.Cleanup(func() {
		for _, tag := range tags {
			exec.Command("docker", "rmi", "-f", tag).Run()
		}
	})
	skript := append([]string{`test -f vorbereitet`, `test ! -e .git/ALT-*`, `test -f composer.json`}, qaGitSkript...)
	job := func(tiefe string) (int, string) {
		code, log, _ := u.lauf(t, r, Job{Name: "setup", Image: "saga-php-node:8.5", Setup: setup, Env: map[string]string{"GIT_DEPTH": tiefe}, Script: skript})
		if m := regexp.MustCompile(`(saga-prep:)?\b([0-9a-f]{16})\b`).FindStringSubmatch(log); m != nil {
			tags = append(tags, "saga-prep:"+m[2])
		}
		return code, log
	}
	code, log := job("4")
	if code != 0 || qaZaehle(t, log) != 4 {
		t.Fatalf("erster Job mit setup: Exit %d:\n%s", code, log)
	}
	// Warten, bis der Vorrat einen warmen Container hat (Ereignis statt fester Pause).
	key := ""
	deadline := time.Now().Add(90 * time.Second)
	for {
		r.pool.mu.Lock()
		n := 0
		for k, l := range r.pool.ready {
			if len(l) > 0 && strings.Contains(k, "saga-prep:") {
				key, n = k, len(l)
			}
		}
		r.pool.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("kein warmer Container im Vorrat")
		}
		time.Sleep(200 * time.Millisecond)
	}
	code, log = job("2")
	if code != 0 || !strings.Contains(log, "warme Sandbox übernommen") || qaZaehle(t, log) != 2 {
		t.Fatalf("zweiter Job (warm, %s): Exit %d:\n%s", key, code, log)
	}

	// Warmer Vorrat mit einem Image, das einen ENTRYPOINT hat.
	r2 := u.runner(t, 1)
	img := "zricethezav/gitleaks:v8.30.1"
	if code, log, _ := u.lauf(t, r2, Job{Image: img, Script: qaGitSkript}); code != 0 {
		t.Fatalf("gitleaks kalt: Exit %d:\n%s", code, log)
	}
	deadline = time.Now().Add(90 * time.Second)
	for {
		r2.pool.mu.Lock()
		n := len(r2.pool.ready[fmt.Sprintf("qa|%s|false|", img)])
		r2.pool.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("kein warmer gitleaks-Container im Vorrat")
		}
		time.Sleep(200 * time.Millisecond)
	}
	code, log, _ = u.lauf(t, r2, Job{Image: img, Env: map[string]string{"GIT_DEPTH": "5"}, Script: append([]string{`gitleaks version`}, qaGitSkript...)})
	if code != 0 || !strings.Contains(log, "warme Sandbox übernommen") || qaZaehle(t, log) != 5 {
		t.Fatalf("gitleaks warm: Exit %d:\n%s", code, log)
	}
}

// „wie GitLab“: /work ist der saubere Stand des Commits – keine fremden Dateien im
// Arbeitsbaum oder im .git (z. B. AppleDouble-Dateien ._* aus dem tar von macOS),
// keine Warnungen beim Auspacken. Prüfen viele Pipelines mit git status --porcelain.
func TestQaArbeitsbaumSauber(t *testing.T) {
	u := qaRepo(t)
	r := u.runner(t, 0)
	for _, img := range []string{"zricethezav/gitleaks:v8.30.1", "saga-php-node:8.5"} {
		t.Run(img, func(t *testing.T) {
			code, log, _ := u.lauf(t, r, Job{Image: img, Script: []string{
				`git status --porcelain > /tmp/st`,
				`echo "FREMD=$(find /work -name '._*' | wc -l | tr -d ' ')"`,
				`echo "STATUS_ZEILEN=$(wc -l < /tmp/st | tr -d ' ')"`,
				`cat /tmp/st`,
			}})
			if code != 0 {
				t.Fatalf("Exit %d:\n%s", code, log)
			}
			if !strings.Contains(log, "FREMD=0") || !strings.Contains(log, "STATUS_ZEILEN=0") {
				t.Errorf("Arbeitsbaum nicht sauber (fremde ._*-Dateien bzw. git status nicht leer):\n%s", qaKurz(log))
			}
			if n := strings.Count(log, "Ignoring unknown extended header"); n > 0 {
				t.Errorf("%d tar-Warnungen im Job-Log", n)
			}
		})
	}
}

func qaKurz(log string) string {
	var out []string
	for _, l := range strings.Split(log, "\n") {
		if !strings.Contains(l, "Ignoring unknown extended header") && !strings.HasPrefix(l, "+ ") {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// Doku (NUTZUNG.md) und Karte: mit dem .git funktioniert git describe – dafür braucht
// der Job die Tags der geholten Historie (GitLab holt sie mit).
func TestQaGitDescribeMitTag(t *testing.T) {
	u := qaRepo(t)
	work := t.TempDir()
	git(t, work, "clone", "-q", u.url+"/git/qa.git", ".")
	git(t, work, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "tag", "-a", "v1.2.0", "-m", "v1.2.0", u.sha+"~2")
	git(t, work, "push", "-q", "origin", "v1.2.0")
	r := u.runner(t, 0)
	code, log, _ := u.lauf(t, r, Job{Image: "zricethezav/gitleaks:v8.30.1", Script: []string{`echo "DESCRIBE=$(git describe --tags 2>&1)"`}})
	if code != 0 || !strings.Contains(log, "DESCRIBE=v1.2.0-2-g") {
		t.Fatalf("git describe --tags liefert nicht v1.2.0-2-g…:\n%s", qaKurz(log))
	}
}

// Anforderung 2 auf verbreiteten älteren Basen: Ubuntu 22.04 (git 2.34, z. B. Playwright-
// Images) darf auch keine „dubious ownership“ melden.
func TestQaKeinDubiousAufJammy(t *testing.T) {
	u := qaRepo(t)
	r := u.runner(t, 0)
	code, log, _ := u.lauf(t, r, Job{Image: "buildpack-deps:jammy-scm", Script: qaGitSkript})
	if code != 0 || qaZaehle(t, log) != 20 {
		t.Fatalf("Exit %d (41/42 = git meldet Fehler, 43 = dubious):\n%s", code, qaKurz(log))
	}
}

// Review #877: Tags außerhalb der geholten Historie dürfen nicht die ganze Historie
// nachziehen – GIT_DEPTH gilt für alles, was im Job ankommt.
func TestGitTiefeGiltAuchMitTags(t *testing.T) {
	u := qaRepo(t)
	work := t.TempDir()
	git(t, work, "clone", "-q", u.url+"/git/qa.git", ".")
	git(t, work, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "tag", "-a", "alt", "-m", "alt", u.sha+"~10")
	git(t, work, "push", "-q", "origin", "alt")
	r := u.runner(t, 0)
	code, log, _ := u.lauf(t, r, Job{Image: "zricethezav/gitleaks:v8.30.1", Env: map[string]string{"GIT_DEPTH": "3"},
		Script: []string{`echo "ALLE=$(git rev-list --all --count) TAGS=[$(git tag | tr '\n' ' ')]"`}})
	if code != 0 || !strings.Contains(log, "ALLE=3 TAGS=[]") {
		t.Fatalf("erwartet 3 Commits und keinen Tag außerhalb der Tiefe:\n%s", qaKurz(log))
	}
}

// Nach-QA #877 (cc13e8d): .git gehört dem Benutzer im Container (tar -o) – git liest es
// auch ohne safe.directory; core.ignorecase ist im Linux-Container aus.
func TestQaGitBesitzUndIgnorecase(t *testing.T) {
	u := qaRepo(t)
	r := u.runner(t, 0)
	for _, img := range []string{"zricethezav/gitleaks:v8.30.1", "saga-php-node:8.5"} {
		t.Run(img, func(t *testing.T) {
			code, log, _ := u.lauf(t, r, Job{Image: img, Script: []string{
				`test "$(stat -c %u .git/HEAD)" = "$(id -u)" || { stat -c '%u %n' .git/HEAD; exit 61; }`,
				`test -z "$(find /work/.git ! -user "$(id -u)" | head -1)" || exit 62`,
				`GIT_CONFIG_COUNT=0 git status --porcelain > /tmp/st 2>&1 || { cat /tmp/st; exit 63; }`,
				`test "$(git config --get core.ignorecase)" = false || exit 64`,
				`mv f02.txt F02.txt && git status --porcelain | grep -q 'F02.txt' || exit 65`,
			}})
			if code != 0 {
				t.Fatalf("Exit %d (61/62 Besitz, 63 ohne safe.directory, 64/65 ignorecase):\n%s", code, qaKurz(log))
			}
		})
	}
}

// Nach-QA: --tags holt alle Tags; Randfälle: Tag außerhalb der Tiefe, Tag auf einem
// Seitenzweig, Tag auf einen Blob. Der Abruf darf nicht scheitern, git log (HEAD)
// zählt weiter nach GIT_DEPTH, describe findet den nächsten Tag.
func TestQaTagsRandfaelle(t *testing.T) {
	u := qaRepo(t)
	work := t.TempDir()
	git(t, work, "clone", "-q", u.url+"/git/qa.git", ".")
	g := func(a ...string) string {
		return git(t, work, append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid"}, a...)...)
	}
	g("tag", "-a", "v0.1.0", "-m", "alt", u.sha+"~22")
	g("tag", "-a", "v1.2.0", "-m", "neu", u.sha+"~2")
	g("checkout", "-q", "-b", "seite", u.sha+"~5")
	commitFile(t, work, "seite.txt", "s", "seite")
	g("tag", "seite-1")
	blob := strings.TrimSpace(g("hash-object", "-w", "composer.json"))
	g("tag", "blob-tag", blob)
	g("push", "-q", "origin", "--tags")
	r := u.runner(t, 0)
	for _, f := range []struct {
		tiefe, describe string
		anzahl          int
	}{{"", "v1.2.0-2-g", 20}, {"3", "v1.2.0-2-g", 3}, {"0", "v1.2.0-2-g", qaCommits}} {
		t.Run("GIT_DEPTH="+f.tiefe, func(t *testing.T) {
			env := map[string]string{}
			if f.tiefe != "" {
				env["GIT_DEPTH"] = f.tiefe
			}
			code, log, _ := u.lauf(t, r, Job{Image: "zricethezav/gitleaks:v8.30.1", Env: env, Script: append([]string{
				`echo "DESCRIBE=$(git describe --tags)"`, `echo "TAGS=$(git tag | tr '\n' ,)"`,
				`gitleaks git . --no-banner --redact > /tmp/gl 2>&1 || true; grep -o '[0-9]* commits scanned' /tmp/gl`,
			}, qaGitSkript...)})
			if code != 0 {
				t.Fatalf("Exit %d:\n%s", code, qaKurz(log))
			}
			if !strings.Contains(log, "DESCRIBE="+f.describe) || qaZaehle(t, log) != f.anzahl {
				t.Fatalf("describe/Anzahl falsch (erwartet %s…, %d):\n%s", f.describe, f.anzahl, qaKurz(log))
			}
			t.Log(regexp.MustCompile(`TAGS=\S*|\d+ commits scanned`).FindAllString(log, -1))
		})
	}
}
