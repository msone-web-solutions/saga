package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func sshSchluesselpaar(t *testing.T, dir, name string) (string, string) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	block, _ := ssh.MarshalPrivateKey(priv, "")
	pfad := filepath.Join(dir, name)
	os.WriteFile(pfad, pem.EncodeToMemory(block), 0o600)
	sp, _ := ssh.NewPublicKey(pub)
	return pfad, string(ssh.MarshalAuthorizedKey(sp))
}

func TestGitUeberSSH(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("kein ssh")
	}
	data := t.TempDir()
	s, _ := newTestServer(t, data)
	s.repoAnlegenAlle = false // vor dem Start: der Server liest das Feld nebenläufig
	admin := neuesToken()
	l, _ := readTokens(filepath.Join(data, "tokens.json"))
	writeTokens(filepath.Join(data, "tokens.json"), append(l, tokenEintrag{Name: "admin", Rollen: []string{"schreiben", "admin"}, Hash: tokenHash(admin), Maschine: true}))
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	addr, err := s.sshLauschen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(addr)
	schluessel := t.TempDir()
	privat, oeffentlich := sshSchluesselpaar(t, schluessel, "anna")
	fremd, _ := sshSchluesselpaar(t, schluessel, "fremd")
	k, err := sshSchluesselLesen(oeffentlich)
	if err != nil {
		t.Fatal(err)
	}
	writeNutzer(filepath.Join(data, "nutzer.json"), []nutzer{{Name: "anna", Handle: zufall(32), Erstellt: time.Now(), SSHSchluessel: []sshSchluessel{k}}})

	gitSSH := func(dir, key string, args ...string) (string, error) {
		c := exec.Command("git", args...)
		c.Dir = dir
		c.Env = append(os.Environ(), "GIT_SSH_COMMAND=ssh -i "+key+" -o IdentitiesOnly=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o BatchMode=yes -p "+port,
			"GIT_AUTHOR_NAME=anna", "GIT_AUTHOR_EMAIL=a@example.invalid", "GIT_COMMITTER_NAME=anna", "GIT_COMMITTER_EMAIL=a@example.invalid")
		out, err := c.CombinedOutput()
		return string(out), err
	}
	url := "ssh://git@127.0.0.1/app.git"
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, ".gitlab-ci.yml", "a: { image: alpine:3.22, script: x }\n", "erster Stand")
	// Ohne admin legt anna weder das Repo noch den ersten Stand von main an.
	if out, err := gitSSH(work, privat, "push", "-q", url, "main"); err == nil {
		t.Fatalf("erster Push über SSH ohne admin angenommen: %s", out)
	}
	// Repo ohne main (wie nach einem Import): auch dann nicht.
	pa := exec.Command("git", "-C", work, "push", "-q", ts.URL+"/git/app.git", "main:refs/heads/master")
	pa.Env = append(os.Environ(), gitAuthEnv(admin)...)
	if out, err := pa.CombinedOutput(); err != nil {
		t.Fatalf("admin legt Repo an: %v %s", err, out)
	}
	if out, err := gitSSH(work, privat, "push", "-q", url, "main"); err == nil || !strings.Contains(out, "pusht ein Admin") {
		t.Fatalf("erster main-Push über SSH ohne admin: %v %s", err, out)
	}
	writeNutzer(filepath.Join(data, "nutzer.json"), []nutzer{{Name: "anna", Admin: true, Handle: zufall(32), Erstellt: time.Now(), SSHSchluessel: []sshSchluessel{k}}})
	if out, err := gitSSH(work, privat, "push", "-q", url, "main"); err != nil {
		t.Fatalf("erster Push über SSH: %v %s", err, out)
	}
	commitFile(t, work, "x.txt", "x\n", "zweiter")
	if out, err := gitSSH(work, privat, "push", "-q", url, "main"); err == nil || !strings.Contains(out, "main ist geschützt") {
		t.Fatalf("main über SSH nicht geschützt: %s", out)
	}
	if out, err := gitSSH(work, privat, "push", "-q", url, "HEAD:refs/heads/agent/ssh"); err != nil {
		t.Fatalf("Branch über SSH: %v %s", err, out)
	}
	warteBis(t, "Lauf für den SSH-Push", func() bool { p, _ := letzterLauf(s, "app", "agent/ssh"); return p != nil })
	if out, err := gitSSH(t.TempDir(), privat, "clone", "-q", "ssh://git@127.0.0.1/app", "kopie"); err != nil {
		t.Fatalf("Klonen über SSH: %v %s", err, out)
	}
	if out, err := gitSSH(t.TempDir(), fremd, "clone", "-q", url, "kopie"); err == nil {
		t.Fatalf("fremder Schlüssel darf klonen: %s", out)
	}
	c := exec.Command("ssh", "-i", privat, "-o", "IdentitiesOnly=yes", "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "BatchMode=yes", "-p", port, "git@127.0.0.1", "cat /etc/passwd")
	if out, err := c.CombinedOutput(); err == nil || strings.Contains(string(out), "root:") {
		t.Fatalf("beliebiger Befehl über SSH: %s", out)
	}
	if _, err := gitSSH(t.TempDir(), privat, "clone", "-q", "ssh://git@127.0.0.1/../etc.git", "x"); err == nil {
		t.Fatal("Pfad aus dem Repo-Ordner heraus")
	}
}

func TestSSHSchluesselPruefen(t *testing.T) {
	if _, err := sshSchluesselLesen("ssh-rsa AAAA kaputt"); err == nil {
		t.Fatal("kaputter Schlüssel angenommen")
	}
	_, pub := sshSchluesselpaar(t, t.TempDir(), "k")
	k, err := sshSchluesselLesen(pub)
	if err != nil || !strings.HasPrefix(k.Fingerprint, "SHA256:") {
		t.Fatalf("%v %+v", err, k)
	}
}
