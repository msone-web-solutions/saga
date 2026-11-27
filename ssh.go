package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// Git über SSH: git clone ssh://git@saga.firma:2222/app.git. Angemeldet wird mit
// den SSH-Schlüsseln, die jeder Benutzer auf seiner Konto-Seite hinterlegt. Erlaubt
// sind nur git-upload-pack und git-receive-pack – keine Shell, kein Port-Forwarding.

type sshSchluessel struct {
	Name        string    `json:"name"`
	Schluessel  string    `json:"schluessel"` // authorized_keys-Zeile ohne Kommentar
	Fingerprint string    `json:"fingerprint"`
	Erstellt    time.Time `json:"erstellt"`
}

func sshHostSchluessel(data string) (ssh.Signer, error) {
	pfad := filepath.Join(data, "ssh_host_ed25519_key")
	if b, err := os.ReadFile(pfad); err == nil {
		return ssh.ParsePrivateKey(b)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	block, err := ssh.MarshalPrivateKey(priv, "saga")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(pfad, pem.EncodeToMemory(block), 0o600); err != nil {
		return nil, err
	}
	return ssh.NewSignerFromKey(priv)
}

func (s *Server) sshStarten(addr string) error {
	_, err := s.sshLauschen(addr)
	return err
}

// sshLauschen startet den SSH-Dienst und gibt die tatsächliche Adresse zurück.
func (s *Server) sshLauschen(addr string) (string, error) {
	host, err := sshHostSchluessel(s.dataDir)
	if err != nil {
		return "", err
	}
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			fp := ssh.FingerprintSHA256(key)
			for _, n := range s.konten.nutzer.alle() {
				for _, k := range n.SSHSchluessel {
					if k.Fingerprint == fp {
						return &ssh.Permissions{Extensions: map[string]string{"nutzer": n.Name, "admin": fmt.Sprint(n.Admin)}}, nil
					}
				}
			}
			return nil, errors.New("unbekannter Schlüssel")
		},
		ServerVersion: "SSH-2.0-Saga",
		MaxAuthTries:  3,
	}
	cfg.AddHostKey(host)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	log.Printf("Saga-SSH lauscht auf %s (Host-Schlüssel %s)", ln.Addr(), ssh.FingerprintSHA256(host.PublicKey()))
	go func() {
		<-s.quit
		ln.Close()
	}()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.sshVerbindung(c, cfg)
		}
	}()
	return ln.Addr().String(), nil
}

var gitProtokoll = regexp.MustCompile(`^version=[0-9]$`)

var sshBefehl = regexp.MustCompile(`^(git-upload-pack|git-receive-pack) '?/?(?:git/)?([A-Za-z0-9][A-Za-z0-9._-]*?)(?:\.git)?/?'?$`)

func (s *Server) sshVerbindung(nc net.Conn, cfg *ssh.ServerConfig) {
	defer nc.Close()
	nc.SetDeadline(time.Now().Add(30 * time.Second)) // nur für den Handschlag
	conn, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		return
	}
	nc.SetDeadline(time.Time{})
	defer conn.Close()
	go ssh.DiscardRequests(reqs)
	nutzer := conn.Permissions.Extensions["nutzer"]
	for nch := range chans {
		if nch.ChannelType() != "session" {
			nch.Reject(ssh.UnknownChannelType, "nur git")
			continue
		}
		ch, anfragen, err := nch.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer ch.Close()
			var env []string
			for req := range anfragen {
				switch req.Type {
				case "env":
					var kv struct{ Name, Wert string }
					ssh.Unmarshal(req.Payload, &kv)
					if kv.Name == "GIT_PROTOCOL" && gitProtokoll.MatchString(kv.Wert) {
						env = append(env, "GIT_PROTOCOL="+kv.Wert)
					}
					req.Reply(true, nil)
				case "exec":
					var p struct{ Befehl string }
					ssh.Unmarshal(req.Payload, &p)
					req.Reply(true, nil)
					code := s.sshGit(nutzer, p.Befehl, env, ch)
					b := make([]byte, 4)
					binary.BigEndian.PutUint32(b, uint32(code))
					ch.SendRequest("exit-status", false, b)
					return
				default: // shell, pty-req, subsystem …
					req.Reply(false, nil)
					if req.Type == "shell" {
						fmt.Fprintf(ch.Stderr(), "Hallo %s – Saga erlaubt über SSH nur git clone/fetch/push.\n", nutzer)
						ch.SendRequest("exit-status", false, []byte{0, 0, 0, 1})
						return
					}
				}
			}
		}()
	}
}

func (s *Server) sshGit(nutzer, befehl string, env []string, ch ssh.Channel) int {
	m := sshBefehl.FindStringSubmatch(befehl)
	if m == nil || !repoName.MatchString(m[2]) {
		fmt.Fprintf(ch.Stderr(), "Saga: unbekannter Befehl – nur git-upload-pack/git-receive-pack 'repo.git'\n")
		return 1
	}
	dienst, name := m[1], strings.TrimSuffix(m[2], ".git")
	n, ok := s.konten.nutzer.lies(nutzer)
	if !ok || n.Name == "" || !s.konten.nochBerechtigt(n) {
		fmt.Fprintf(ch.Stderr(), "Saga: Benutzer gibt es nicht mehr\n")
		return 1
	}
	dir := s.repoDir(name)
	var before map[string]string
	if dienst == "git-receive-pack" {
		if frei := plattenFrei(s.dataDir); frei > 0 && frei < 512<<20 {
			fmt.Fprintf(ch.Stderr(), "Saga: Platte fast voll – Push abgelehnt\n")
			return 1
		}
		if _, err := os.Stat(dir); err != nil && !s.repoAnlegenAlle && !n.Admin {
			fmt.Fprintf(ch.Stderr(), "Saga: Repo %s gibt es nicht – neue Repos legt ein Admin an\n", name)
			return 1
		}
		if err := s.ensureRepo(name); err != nil {
			fmt.Fprintf(ch.Stderr(), "Saga: %v\n", err)
			return 1
		}
		l := s.repoLock(name)
		l.Lock()
		defer l.Unlock()
		before = refs(dir)
	} else if _, err := os.Stat(dir); err != nil {
		fmt.Fprintf(ch.Stderr(), "Saga: Repo %s gibt es nicht\n", name)
		return 1
	}
	c := exec.Command(dienst, dir)
	c.Env = append(append(os.Environ(), env...), "SAGA_NUTZER="+nutzer, "SAGA_ADMIN="+s.adminFuerHook(n.Admin))
	c.Stdin, c.Stdout, c.Stderr = ch, ch, ch.Stderr()
	err := c.Run()
	if dienst == "git-receive-pack" {
		s.nachPush(name, before, refs(dir), "nutzer:"+nutzer)
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		return 1
	}
	return 0
}

// sshSchluesselLesen prüft eine authorized_keys-Zeile.
func sshSchluesselLesen(zeile string) (sshSchluessel, error) {
	key, kommentar, _, _, err := ssh.ParseAuthorizedKey([]byte(strings.TrimSpace(zeile)))
	if err != nil {
		return sshSchluessel{}, fmt.Errorf("kein gültiger öffentlicher SSH-Schlüssel")
	}
	switch key.Type() {
	case ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoSKED25519, ssh.KeyAlgoSKECDSA256:
	case ssh.KeyAlgoRSA:
		if k, ok := key.(ssh.CryptoPublicKey); ok {
			if rk, ok := k.CryptoPublicKey().(interface{ Size() int }); ok && rk.Size()*8 < 3072 {
				return sshSchluessel{}, fmt.Errorf("RSA-Schlüssel braucht mindestens 3072 Bit – besser ed25519")
			}
		}
	default:
		return sshSchluessel{}, fmt.Errorf("Schlüsseltyp %s wird nicht angenommen", key.Type())
	}
	return sshSchluessel{Name: kommentar, Schluessel: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))), Fingerprint: ssh.FingerprintSHA256(key), Erstellt: time.Now().UTC()}, nil
}
