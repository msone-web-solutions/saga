package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestGitTiefe(t *testing.T) {
	for v, soll := range map[string]int{"": 20, "  ": 20, "x": 20, "-3": 20, "0": 0, "1": 1, "50": 50, "9999999": 100000} {
		if ist := gitTiefe(v); ist != soll {
			t.Errorf("gitTiefe(%q) = %d, erwartet %d", v, ist, soll)
		}
	}
}

// Mit echtem Docker (SAGA_DOCKER_TEST=1): Der Job bekommt das .git mit der geholten
// Historie, git im Container liest es, und ein Image mit eigenem Startbefehl läuft.
func TestJobBekommtGitHistorie(t *testing.T) {
	if os.Getenv("SAGA_DOCKER_TEST") != "1" {
		t.Skip("nur mit SAGA_DOCKER_TEST=1 (braucht Docker)")
	}
	quelle := t.TempDir()
	git(t, quelle, "init", "-q", "-b", "main")
	for _, n := range []string{"a", "b", "c"} {
		commitFile(t, quelle, n+".txt", n, "Commit "+n)
	}
	sha := strings.TrimSpace(git(t, quelle, "rev-parse", "HEAD"))
	dir := t.TempDir()
	for _, a := range [][]string{{"init", "-q", "-b", "saga"}, {"fetch", "-q", "--depth", "2", "file://" + quelle, sha}, {"checkout", "-q", "FETCH_HEAD"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, a...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	name := "saga-test-gitjob-" + strings.ToLower(t.Name())
	// Wie startSandbox: der Startbefehl des Images (hier gitleaks) wird übergangen.
	if out, err := exec.CommandContext(ctx, "docker", "run", "-d", "--rm", "--name", name, "--entrypoint", "sleep", "zricethezav/gitleaks:v8.30.1", "300").CombinedOutput(); err != nil {
		t.Fatalf("Container: %v %s", err, out)
	}
	defer exec.Command("docker", "rm", "-f", name).Run()
	if err := copySource(ctx, dir, name, io.Discard); err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(ctx, "docker", "exec", "-e", "GIT_CONFIG_COUNT=1", "-e", "GIT_CONFIG_KEY_0=safe.directory", "-e", "GIT_CONFIG_VALUE_0=/work",
		name, "git", "-C", "/work", "log", "--format=%s").CombinedOutput()
	if err != nil {
		t.Fatalf("git im Container: %v %s", err, out)
	}
	if got := strings.Fields(strings.TrimSpace(string(out))); len(got) != 4 || !strings.Contains(string(out), "Commit c") || strings.Contains(string(out), "Commit a") {
		t.Fatalf("erwartet die zwei geholten Commits (b, c), bekommen %q", out)
	}
	if out, err := exec.CommandContext(ctx, "docker", "exec", name, "cat", "/work/c.txt").CombinedOutput(); err != nil || string(out) != "c" {
		t.Fatalf("Dateien fehlen: %v %q", err, out)
	}
}
