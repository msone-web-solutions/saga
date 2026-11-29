package main

import (
	"context"
	"crypto/subtle"
	"crypto/x509"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cgi"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ---------- Datenmodell ----------

type Job struct {
	ID         string     `json:"id"`
	PipelineID string     `json:"pipeline_id"`
	Repo       string     `json:"repo"`
	Ref        string     `json:"ref"`
	SHA        string     `json:"sha"`
	Name       string     `json:"name"`
	Image      string     `json:"image,omitempty"`
	Script     []string   `json:"script"`
	Setup      *Setup     `json:"setup,omitempty"`
	Sandbox    string     `json:"sandbox,omitempty"` // warm, kalt oder leer (ohne Container)
	Status     string     `json:"status"`            // queued, running, success, failed, canceled
	Runner     string     `json:"runner,omitempty"`
	Queued     time.Time  `json:"queued"`
	Started    *time.Time `json:"started,omitempty"`
	Finished   *time.Time `json:"finished,omitempty"`
	ExitCode   int        `json:"exit_code"`
	StartMs    int64      `json:"start_ms"`          // Push fertig → Skript läuft
	DurationMs int64      `json:"duration_ms"`       // Skript-Laufzeit
	Attempt    int        `json:"attempt"`           // zählt jede Vergabe an einen Runner
	Timeout    int        `json:"timeout,omitempty"` // Zeitgrenze in Sekunden (0 = Standard des Runners)
	Netz       bool       `json:"netz,omitempty"`    // Container mit Netz (sonst abgeschottet: kein Internet, kein Zugriff auf den Rechner)

	// Ablauf (Stufen, needs, rules) – siehe pipeline.go und ablauf.go
	Stage          string            `json:"stage,omitempty"`
	StufenNr       int               `json:"stufen_nr"`
	Needs          []string          `json:"needs,omitempty"`
	NeedsGesetzt   bool              `json:"needs_gesetzt,omitempty"`
	When           string            `json:"when,omitempty"`
	AllowFailure   bool              `json:"allow_failure,omitempty"`
	Env            map[string]string `json:"env,omitempty"` // Variablen ohne Geheimnisse
	Tags           []string          `json:"tags,omitempty"`
	Umgebung       string            `json:"umgebung,omitempty"`
	Isolation      string            `json:"isolation,omitempty"`
	Artefakte      []string          `json:"artefakte,omitempty"`
	ArtefakteWann  string            `json:"artefakte_wann,omitempty"`
	Abhaengig      []string          `json:"abhaengig,omitempty"`
	AbhGesetzt     bool              `json:"abh_gesetzt,omitempty"`
	Holen          []string          `json:"holen,omitempty"` // Jobs, deren Artefakte vor dem Skript ausgepackt werden
	ArtefaktBytes  int64             `json:"artefakt_bytes,omitempty"`
	ArtefakteFrist int               `json:"artefakte_frist,omitempty"`
	ArtefakteBis   *time.Time        `json:"artefakte_bis,omitempty"`
	ArtefakteWeg   bool              `json:"artefakte_weg,omitempty"` // abgelaufen und gelöscht
	ArtefaktVon    string            `json:"artefakt_von,omitempty"`  // übernommener Job: Artefakte liegen beim Original
	Uebernommen    string            `json:"uebernommen,omitempty"`   // grün aus dem Kandidatenlauf übernommen
	DefHash        string            `json:"def_hash,omitempty"`
	GestartetVon   string            `json:"gestartet_von,omitempty"`
	Ersetzt        string            `json:"ersetzt,omitempty"`       // dieser Job wiederholt …
	ErsetztDurch   string            `json:"ersetzt_durch,omitempty"` // … und wurde wiederholt von
	Dienste        []Dienst          `json:"dienste,omitempty"`       // Begleit-Container (services)
	Vertraut       bool              `json:"vertraut,omitempty"`      // Lauf auf main/Tag: Docker-Zugang erlaubt

	slot     bool      // belegt gerade einen Platz beim Runner
	nichtVor time.Time // nach einer Störung: frühestens dann wieder vergeben
	schein   string    // Zufallswert je Vergabe: nur der Runner, der den Job bekam, darf dazu melden
	logBytes int64     // bisher geschriebene Log-Bytes des aktuellen Versuchs
}

// Setup beschreibt Schritte, deren Ergebnis eingefroren und wiederverwendet wird,
// solange sich die genannten Dateien (z. B. Lock-Dateien) nicht ändern.
type Setup struct {
	Files []string `json:"files" yaml:"files"`
	Run   []string `json:"run" yaml:"run"`
}

type Pipeline struct {
	ID       string     `json:"id"`
	Repo     string     `json:"repo"`
	Ref      string     `json:"ref"`
	SHA      string     `json:"sha"`
	Message  string     `json:"message"`
	Author   string     `json:"author"`
	Status   string     `json:"status"` // running, success, failed, superseded, skipped
	Note     string     `json:"note,omitempty"`
	Created  time.Time  `json:"created"`
	Finished *time.Time `json:"finished,omitempty"`
	JobIDs   []string   `json:"job_ids"`
	Quelle   string     `json:"quelle,omitempty"` // push, merge_train, web
	// Unvertraut: Tag auf einem Commit, der nicht in main liegt, oder ein Branch mit
	// reserviertem Namen – läuft, bekommt aber weder geschützte Secrets noch Docker.
	Unvertraut bool              `json:"unvertraut,omitempty"`
	Variablen  map[string]string `json:"variablen,omitempty"` // Variablen des Laufs (per Hand, Zeitplan)
	Stages     []string          `json:"stages,omitempty"`
	Hinweise   []string          `json:"hinweise,omitempty"` // was Saga aus der Konfiguration nicht umsetzt
}

type runnerMsg struct {
	Type   string            `json:"type"` // job, cancel, ping
	Job    *Job              `json:"job,omitempty"`
	ID     string            `json:"id,omitempty"`
	Geheim map[string]string `json:"geheim,omitempty"` // Secrets nur für diesen Versuch, nie gespeichert
	Schein string            `json:"schein,omitempty"` // weist den Runner bei Meldungen zu diesem Versuch aus
}

type RunnerInfo struct {
	Name        string    `json:"name"`
	Slots       int       `json:"slots"`
	Busy        int       `json:"busy"`
	Connected   time.Time `json:"connected"`
	LastSeen    time.Time `json:"last_seen"`
	Tags        []string  `json:"tags,omitempty"`
	Executor    string    `json:"executor"`         // container oder firecracker
	OhneTags    bool      `json:"ohne_tags"`        // nimmt auch Jobs ohne tags
	Docker      string    `json:"docker,omitempty"` // Docker-Zugang der Jobs: socket, privilegiert oder beides (Komma)
	Branches    bool      `json:"branches"`         // Docker-Runner nimmt auch Branch-Läufe
	ch          chan runnerMsg
	token       string // Name des Tokens, mit dem sich der Runner verbunden hat
	NurBranches bool   `json:"nur_branches,omitempty"` // Token erlaubt keine vertrauten Jobs
	herzschlag  bool   // der Runner beantwortet Pings – Schweigen heißt: eingefroren
}

// runnerStille: Antwortet ein Runner so lange nicht auf Pings, gilt er als weg
// (eingefroren, Netz hängt) – seine Jobs gehen an andere Runner.
const runnerStille = 40 * time.Second

type Event struct {
	Seq  int       `json:"seq"`
	Time time.Time `json:"time"`
	Type string    `json:"type"`
	Repo string    `json:"repo,omitempty"`
	Text string    `json:"text"`
}

// ---------- Server ----------

type Server struct {
	mu        sync.Mutex
	stille    time.Duration // siehe runnerStille
	halt      chan struct{} // geschlossen, wenn der Server herunterfährt
	haltOnce  sync.Once
	closeOnce sync.Once
	zahlMu    sync.Mutex
	zahlen    map[string]commitZaehler // Commit-Zahl je Repo, gültig solange die Branches stehen
	dataDir   string
	backend   string
	pipelines map[string]*Pipeline
	order     []string // Pipeline-IDs, älteste zuerst
	jobs      map[string]*Job
	jobOrder  []string
	runners   map[string]*RunnerInfo
	nextID    int
	seq       int
	recent    []Event
	evSubs    map[chan Event]struct{}
	evFile    *os.File
	logSubs   map[string]map[chan []byte]struct{}
	repoLocks map[string]*sync.Mutex
	dirty     chan struct{}
	changed   chan struct{} // wird bei jeder Zustandsänderung geschlossen und ersetzt

	tokens        *tokenStore
	konten        *anmeldeDienst // Menschen in der Weboberfläche
	geheimnisse   *geheimStore   // verschlüsselte Secrets je Repo
	deployments   []*Deployment
	zeitplaene    []*Zeitplan
	mrs           []*MergeRequest
	webhooks      []*Webhook
	spiegel       []*Spiegel
	zustellungen  chan zustellung
	mails         chan mailAuftrag // nil: kein SMTP eingerichtet
	spiegelSchub  chan string
	pusher        map[string][]string // "repo/branch" → Personen, die dorthin gepusht haben
	einstellungen map[string]*RepoEinstellung
	mindestIso    string // "vm": jeder Job nur auf Firecracker-Runnern
	// repoAnlegenAlle: Jeder mit Schreibrecht legt per Push ein Repo an (Einzelplatz, Tests).
	// Standard: nur admin – der erste Push setzt main direkt und läuft vertraut.
	repoAnlegenAlle bool
	artefakteTage   int      // Standardfrist für Artefakte ohne expire_in
	hosts           []string // zusätzliche erlaubte Host-Namen (außer 127.0.0.1, localhost, ::1)
	landings        map[string]*Landing
	landOrder       []string
	landWorkers     map[string]bool
	quit            chan struct{}
	saverDone       chan struct{}
}

var repoName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func runServer(args []string) {
	fs := flag.NewFlagSet("server", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:7420", "Adresse (POC: nur lokal)")
	data := fs.String("data", "data", "Datenordner")
	hosts := fs.String("hosts", "", "weitere erlaubte Host-Namen, kommagetrennt (Schutz gegen DNS-Rebinding)")
	repoAnlegen := fs.String("repo-anlegen", "admin", "wer per Push ein neues Repo anlegt: admin oder alle (alle nur am Einzelplatz)")
	iso := fs.String("isolation", "container", "Mindest-Isolation für alle Jobs: container oder vm (nur Firecracker-Runner)")
	artTage := fs.Int("artefakte-tage", 30, "Artefakte ohne expire_in verfallen nach so vielen Tagen")
	sshAddr := fs.String("ssh", "", "Adresse für Git über SSH, z. B. :2222 (leer = aus)")
	proxies := fs.String("proxy", "", "Netze vertrauter Reverse-Proxys (X-Forwarded-*), kommagetrennt, z. B. 172.16.0.0/12; 127.0.0.1 gilt immer")
	var lk ldapKonfig
	fs.StringVar(&lk.URL, "ldap-url", "", "LDAP-Server für die Anmeldung, z. B. ldaps://ldap.firma.de (leer = aus)")
	fs.StringVar(&lk.Basis, "ldap-basis", "", "Suchbasis, z. B. ou=people,dc=firma,dc=de")
	fs.StringVar(&lk.Filter, "ldap-filter", "(uid=%s)", "Suchfilter, %s = Benutzername (z. B. (sAMAccountName=%s) für Active Directory)")
	fs.StringVar(&lk.BindDN, "ldap-bind-dn", "", "Dienstkonto zum Suchen (leer = anonym)")
	ldapPW := fs.String("ldap-bind-pw-datei", "", "Datei mit dem Passwort des Dienstkontos")
	fs.StringVar(&lk.Gruppe, "ldap-gruppe", "", "nur Mitglieder dieser Gruppe (DN) dürfen sich anmelden")
	fs.BoolVar(&lk.StartTLS, "ldap-starttls", false, "ldap:// mit StartTLS")
	ldapCA := fs.String("ldap-ca", "", "PEM-Datei mit der CA des LDAP-Servers (leer = System-CAs)")
	var sk smtpKonfig
	fs.StringVar(&sk.Adresse, "smtp", "", "SMTP-Server für Benachrichtigungen, z. B. mail.firma.de:587 (STARTTLS Pflicht; leer = keine Mails)")
	fs.StringVar(&sk.Von, "smtp-von", "", "Absender der Benachrichtigungen, z. B. saga@firma.de")
	fs.StringVar(&sk.Benutzer, "smtp-benutzer", "", "Benutzer am SMTP-Server (leer = ohne Anmeldung)")
	smtpPW := fs.String("smtp-pw-datei", "", "Datei mit dem SMTP-Passwort")
	intern := fs.String("intern-ziele", "", "interne Netze, die Webhooks, Spiegel und Import ansprechen dürfen, z. B. 10.20.0.0/16 (sonst gesperrt)")
	fs.Parse(args)
	if lk.URL != "" {
		if !strings.HasPrefix(lk.URL, "ldaps://") && !lk.StartTLS {
			log.Fatal("LDAP nur verschlüsselt: ldaps:// oder -ldap-starttls")
		}
		if *ldapPW != "" {
			lk.BindPW = readTokenFile(*ldapPW)
		}
		if *ldapCA != "" {
			pem, err := os.ReadFile(*ldapCA)
			lk.CAs = x509.NewCertPool()
			if err != nil || !lk.CAs.AppendCertsFromPEM(pem) {
				log.Fatal("-ldap-ca nicht lesbar")
			}
		}
	}

	abs, _ := filepath.Abs(*data)
	s, err := newServer(abs)
	if err != nil {
		log.Fatal(err)
	}
	s.artefakteTage = *artTage
	for _, c := range strings.Split(*proxies, ",") {
		if c = strings.TrimSpace(c); c != "" {
			_, n, err := net.ParseCIDR(c)
			if err != nil {
				log.Fatalf("-proxy %q: %v", c, err)
			}
			vertrauteProxies = append(vertrauteProxies, n)
		}
	}
	if lk.URL != "" {
		s.konten.ldap = &lk
		log.Printf("Anmeldung zusätzlich über LDAP: %s", lk.URL)
	}
	if *iso == "vm" {
		s.mindestIso = "vm"
	}
	s.repoAnlegenAlle = *repoAnlegen == "alle"
	if sk.Adresse != "" {
		if !mailAdresse(sk.Von) {
			log.Fatal("-smtp braucht -smtp-von mit einer gültigen Adresse")
		}
		if *smtpPW != "" {
			sk.Passwort = readTokenFile(*smtpPW)
		}
		s.mails = make(chan mailAuftrag, 200)
		go s.mailVersand(sk)
		log.Printf("Benachrichtigungen per Mail über %s", sk.Adresse)
	}
	if n, err := netzListe(*intern); err != nil {
		log.Fatalf("-intern-ziele: %v", err)
	} else {
		interneZiele = n
	}
	for _, h := range strings.Split(*hosts, ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			s.hosts = append(s.hosts, h)
		}
	}
	tokListe, _ := readTokens(s.tokens.path)
	if len(tokListe) == 0 {
		log.Printf("WARNUNG: noch kein Token – niemand kommt rein. Anlegen: saga token neu -data %s -name <name> -rollen schreiben,admin -maschine", abs)
	}
	for _, e := range tokListe {
		if slices.Contains(e.Rollen, "schreiben") && e.Besitzer == "" && !e.Maschine {
			log.Printf("WARNUNG: Token %s (schreiben) ist niemandem zugeordnet – Pushes damit sperren Freigaben. Zuordnen: saga token zuordnen -data %s -name %s -besitzer <benutzer> | -maschine", e.Name, abs, e.Name)
		}
		if e.Besitzer != "" && !nutzerDa(abs, e.Besitzer) {
			log.Printf("WARNUNG: Token %s gehört Benutzer %s, den es nicht gibt – das Token gilt nicht. Entziehen: saga token entziehen -data %s -name %s", e.Name, e.Besitzer, abs, e.Name)
		}
	}
	log.Printf("Saga lauscht auf http://%s  (Daten: %s)", *addr, abs)
	srv := &http.Server{Addr: *addr, Handler: s.handler()}
	// Beim Beenden zuerst die Dauerverbindungen der Runner schließen – sonst wartet
	// Shutdown auf sie bis zur Zeitgrenze, und Fertig-Meldungen gehen in der Zeit verloren.
	srv.RegisterOnShutdown(func() { s.haltOnce.Do(func() { close(s.halt) }) })
	go func() {
		// launchd beendet mit SIGTERM: angenommene Pushes und Landungen noch speichern.
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
		<-sig
		log.Print("Saga wird beendet – speichere den Zustand")
		ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		srv.Shutdown(ctx)
		stop()
		s.Close()
		os.Exit(0)
	}()
	if *sshAddr != "" {
		if err := s.sshStarten(*sshAddr); err != nil {
			log.Fatal("SSH: ", err)
		}
	}
	go s.waechter()
	go s.zeitplanTakt()
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		log.Fatal(err)
	}
	select {} // Shutdown läuft, der Signal-Handler beendet den Prozess
}

func newServer(abs string) (*Server, error) {
	for _, d := range []string{"repos", "logs"} {
		if err := os.MkdirAll(filepath.Join(abs, d), 0o755); err != nil {
			return nil, err
		}
	}
	execPath, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		return nil, fmt.Errorf("git nicht gefunden: %v", err)
	}
	s := &Server{
		stille:    runnerStille,
		dataDir:   abs,
		backend:   filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend"),
		pipelines: map[string]*Pipeline{},
		jobs:      map[string]*Job{},
		runners:   map[string]*RunnerInfo{},
		evSubs:    map[chan Event]struct{}{},
		logSubs:   map[string]map[chan []byte]struct{}{},
		repoLocks: map[string]*sync.Mutex{},
		dirty:     make(chan struct{}, 1),
		changed:   make(chan struct{}),

		tokens:        &tokenStore{path: filepath.Join(abs, "tokens.json")},
		konten:        neuerAnmeldeDienst(abs),
		geheimnisse:   neuerGeheimStore(abs),
		einstellungen: map[string]*RepoEinstellung{},
		zustellungen:  make(chan zustellung, 1000),
		artefakteTage: 30,
		spiegelSchub:  make(chan string, 100),
		landings:      map[string]*Landing{},
		landWorkers:   map[string]bool{},
		quit:          make(chan struct{}),
		halt:          make(chan struct{}),
		saverDone:     make(chan struct{}),
	}
	s.evFile, _ = os.OpenFile(filepath.Join(abs, "events.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if old, _ := filepath.Glob(filepath.Join(abs, "push-*")); len(old) > 0 {
		for _, f := range old { // Reste abgebrochener Uploads
			os.Remove(f)
		}
	}
	s.load()
	// Alle Repos bekommen den aktuellen Schutz-Hook, auch solche von vor dem Schutz.
	if entries, err := os.ReadDir(filepath.Join(abs, "repos")); err == nil {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".git") && e.IsDir() {
				s.installHook(filepath.Join(abs, "repos", e.Name()))
			}
		}
	}
	s.reconcile()
	s.mu.Lock()
	for _, id := range s.landOrder {
		if l := s.landings[id]; l.offen() {
			s.kickLanding(l.Repo)
		}
	}
	s.mu.Unlock()
	go s.saver()
	go s.zusteller()
	go s.spiegler()
	return s, nil
}

func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/repos", s.apiRepos)
	mux.HandleFunc("GET /api/repos/{repo}/commits", s.apiCommits)
	mux.HandleFunc("GET /api/repos/{repo}/commits/{sha}", s.apiCommit)
	mux.HandleFunc("GET /api/repos/{repo}/commits/{sha}/wait", s.apiWait)
	mux.HandleFunc("POST /api/repos/{repo}/land", s.apiLand)
	mux.HandleFunc("DELETE /api/repos/{repo}", s.apiRepoLoeschen)
	mux.HandleFunc("GET /api/landings", s.apiLandings)
	mux.HandleFunc("GET /api/landings/{id}/wait", s.apiLandWait)
	// Dasselbe unter dem Repo: auch für Tokens, die auf Repos beschränkt sind (Agenten).
	mux.HandleFunc("GET /api/repos/{repo}/landings/{id}/wait", s.apiLandWait)
	mux.HandleFunc("/git/", s.gitHandler)
	mux.HandleFunc("GET /runner/connect", s.runnerConnect)
	mux.HandleFunc("POST /runner/jobs/{id}/started", s.runnerStarted)
	mux.HandleFunc("POST /runner/jobs/{id}/log", s.runnerLog)
	mux.HandleFunc("POST /runner/jobs/{id}/done", s.runnerDone)
	mux.HandleFunc("POST /runner/lebt", s.runnerLebt)
	mux.HandleFunc("GET /api/state", s.apiState)
	mux.HandleFunc("GET /api/metrics", s.apiMetrics)
	mux.HandleFunc("GET /api/events", s.apiEvents)
	mux.HandleFunc("GET /api/jobs/{id}/log", s.apiJobLog)
	mux.HandleFunc("GET /api/jobs/{id}", s.apiJob)
	mux.HandleFunc("POST /api/jobs/{id}/starten", s.apiJobStarten)
	mux.HandleFunc("POST /api/pipelines/{id}/abbrechen", s.apiLaufAbbrechen)
	mux.HandleFunc("POST /api/jobs/{id}/wiederholen", s.apiJobWiederholen)
	mux.HandleFunc("GET /api/jobs/{id}/artefakt", s.apiArtefakt)
	mux.HandleFunc("GET /api/repos/{repo}/umgebungen", s.apiUmgebungen)
	mux.HandleFunc("POST /api/repos/{repo}/laeufe", s.apiLaufStarten)
	mux.HandleFunc("GET /api/repos/{repo}/baum", s.apiBaum)
	mux.HandleFunc("GET /api/repos/{repo}/datei", s.apiDatei)
	mux.HandleFunc("GET /api/repos/{repo}/historie", s.apiHistorie)
	mux.HandleFunc("GET /api/repos/{repo}/blame", s.apiBlame)
	mux.HandleFunc("GET /api/repos/{repo}/anbindung/{art}", s.apiAnbindung)
	mux.HandleFunc("POST /api/repos/{repo}/anbindung/{art}", s.apiAnbindung)
	mux.HandleFunc("DELETE /api/anbindung/{id}", s.apiAnbindungLoeschen)
	mux.HandleFunc("POST /api/import", s.apiImport)
	mux.HandleFunc("GET /api/tokens", s.apiTokens)
	mux.HandleFunc("POST /api/tokens", s.apiTokens)
	mux.HandleFunc("DELETE /api/tokens", s.apiTokens)
	mux.HandleFunc("GET /api/repos/{repo}/mrs", s.apiMRs)
	mux.HandleFunc("POST /api/repos/{repo}/mrs", s.apiMRNeu)
	mux.HandleFunc("GET /api/repos/{repo}/mrs/{nr}", s.apiMR)
	mux.HandleFunc("POST /api/repos/{repo}/mrs/{nr}/{aktion}", s.apiMRAktion)
	mux.HandleFunc("GET /api/repos/{repo}/einstellungen", s.apiEinstellungen)
	mux.HandleFunc("PUT /api/repos/{repo}/einstellungen", s.apiEinstellungen)
	mux.HandleFunc("GET /api/repos/{repo}/zeitplaene", s.apiZeitplaene)
	mux.HandleFunc("POST /api/repos/{repo}/zeitplaene", s.apiZeitplanNeu)
	mux.HandleFunc("DELETE /api/zeitplaene/{id}", s.apiZeitplanLoeschen)
	mux.HandleFunc("POST /runner/jobs/{id}/artefakt", s.runnerArtefaktHoch)
	mux.HandleFunc("GET /runner/artefakte/{id}", s.runnerArtefaktHolen)
	s.konten.routen(mux)
	mux.Handle("/", oberflaeche())
	return s.anmeldung(mux)
}

func (s *Server) apiJob(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	j := s.jobs[r.PathValue("id")]
	if j == nil {
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	b, _ := json.Marshal(map[string]any{"job": j, "pipeline": s.pipelines[j.PipelineID]})
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Write(b)
}

// ---------- Git ----------

func (s *Server) repoDir(name string) string {
	return filepath.Join(s.dataDir, "repos", name+".git")
}

func (s *Server) repoLock(name string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.repoLocks[name]
	if l == nil {
		l = &sync.Mutex{}
		s.repoLocks[name] = l
	}
	return l
}

func (s *Server) ensureRepo(name string) error {
	dir := s.repoDir(name)
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	l := s.repoLock(name)
	l.Lock()
	defer l.Unlock()
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	// Erst fertig einrichten, dann umbenennen: Ein zweiter Push, der gleichzeitig
	// ankommt, darf nie ein halb eingerichtetes Repo sehen (sonst lehnt git ihn ab).
	final := dir
	dir = final + ".neu"
	os.RemoveAll(dir)
	if out, err := exec.Command("git", "init", "-q", "--bare", "-b", "main", dir).CombinedOutput(); err != nil {
		return fmt.Errorf("git init: %v %s", err, out)
	}
	for _, kv := range [][2]string{
		{"http.receivepack", "true"},
		{"uploadpack.allowAnySHA1InWant", "true"},
		{"core.fsync", "all"}, // Push erst bestätigen, wenn er auf der Platte liegt
		{"core.logAllRefUpdates", "always"},
		{"gc.reflogExpire", "never"}, // überschriebene Stände bleiben wiederherstellbar
		{"gc.reflogExpireUnreachable", "never"},
	} {
		exec.Command("git", "-C", dir, "config", kv[0], kv[1]).Run()
	}
	if err := s.installHook(dir); err != nil {
		return err
	}
	if err := os.Rename(dir, final); err != nil {
		return err
	}
	s.mu.Lock()
	s.publish("repo", name, "Repo angelegt")
	s.mu.Unlock()
	return nil
}

func refs(dir string) map[string]string {
	m := map[string]string{}
	out, _ := exec.Command("git", "-C", dir, "for-each-ref", "--format=%(refname) %(objectname)").Output()
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			m[f[0]] = f[1]
		}
	}
	return m
}

// gitHandler reicht Push und Pull an das normale git durch. Nach einem Push
// vergleicht es die Refs und stößt die Jobs im selben Prozess an.
func (s *Server) gitHandler(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/git/")
	i := strings.Index(rest, ".git/")
	if i <= 0 || !repoName.MatchString(rest[:i]) {
		http.NotFound(w, r)
		return
	}
	name := rest[:i]
	if sub := "/" + rest[i+len(".git/"):] + "/"; strings.Contains(sub, "/../") || strings.Contains(sub, "/./") {
		http.NotFound(w, r) // kein Weg aus dem Repo heraus, auch nicht bis git-http-backend
		return
	}
	isReceive := strings.HasSuffix(r.URL.Path, "/git-receive-pack") || r.URL.Query().Get("service") == "git-receive-pack"
	if !isReceive {
		// Lesen legt nie ein Repo an (sonst entstünde ein gelöschtes Repo leer neu).
		if _, err := os.Stat(s.repoDir(name)); err != nil {
			http.NotFound(w, r)
			return
		}
	} else if _, err := os.Stat(s.repoDir(name)); err != nil && !s.repoAnlegenAlle && !hatRolle(r, "admin") {
		http.Error(w, "Saga: Repo "+name+" gibt es nicht – neue Repos legt admin an (erster Push mit admin-Token oder saga import)", http.StatusForbidden)
		return
	} else if err := s.ensureRepo(name); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	dir := s.repoDir(name)
	isPush := r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/git-receive-pack")
	if isPush {
		if frei := plattenFrei(s.dataDir); frei > 0 && frei < 512<<20 {
			http.Error(w, "Saga: Platte fast voll – Push abgelehnt, bis wieder Platz ist", http.StatusInsufficientStorage)
			return
		}
	}
	// Große Pushes kommen in Häppchen (chunked) ohne Längenangabe. Das CGI-Paket
	// lehnt das ab, deshalb erst in eine Datei schreiben und dann mit Länge weiterreichen.
	if len(r.TransferEncoding) > 0 {
		tmp, err := os.CreateTemp(s.dataDir, "push-*")
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		n, err := io.Copy(tmp, http.MaxBytesReader(w, r.Body, 600<<20))
		if err != nil {
			http.Error(w, "Upload abgebrochen", 400)
			return
		}
		tmp.Seek(0, io.SeekStart)
		r.Body, r.ContentLength, r.TransferEncoding = tmp, n, nil
	}
	// Die Repo-Sperre erst nach dem Upload: Ein langsamer Push hält weder andere
	// Pushes noch Landungen auf.
	var before map[string]string
	if isPush {
		l := s.repoLock(name)
		l.Lock()
		defer l.Unlock()
		before = refs(dir)
	}
	h := &cgi.Handler{
		Path: s.backend,
		Root: "/git",
		Dir:  filepath.Join(s.dataDir, "repos"),
		Env:  []string{"GIT_PROJECT_ROOT=" + filepath.Join(s.dataDir, "repos"), "GIT_HTTP_EXPORT_ALL=1", "SAGA_ADMIN=" + s.adminFuerHook(hatRolle(r, "admin"))},
	}
	h.ServeHTTP(w, r)
	if !isPush {
		return
	}
	s.nachPush(name, before, refs(dir), person(r))
}

// nachPush startet Läufe für geänderte Branches und neue oder versetzte Tags.
func (s *Server) nachPush(name string, before, after map[string]string, wer string) {
	var changed []string
	for ref, sha := range after {
		if (strings.HasPrefix(ref, "refs/heads/") || strings.HasPrefix(ref, "refs/tags/")) && before[ref] != sha {
			changed = append(changed, ref)
		}
	}
	sort.Strings(changed)
	// Pusher zuerst eintragen (der Aufrufer hält die Repo-Sperre; Freigeben und Landen
	// nehmen sie auch): Sonst könnte man im Fenster bis zum Eintrag eigene Commits freigeben.
	if wer != "" {
		s.mu.Lock()
		if s.pusher == nil {
			s.pusher = map[string][]string{}
		}
		for _, ref := range changed {
			if b, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
				if k := name + "/" + b; !slices.Contains(s.pusher[k], wer) && len(s.pusher[k]) < maxPusher {
					s.pusher[k] = append(s.pusher[k], wer)
				}
			}
		}
		s.markDirty()
		s.mu.Unlock()
	}
	for _, ref := range changed {
		sha := after[ref]
		if strings.HasPrefix(ref, "refs/tags/") {
			// Annotierte Tags zeigen auf ein Tag-Objekt: gelaufen wird auf dem Commit.
			if c := strings.TrimSpace(gitOutIn(s.repoDir(name), "rev-parse", "-q", "--verify", ref+"^{commit}")); c != "" {
				sha = c
			}
		}
		s.onPush(name, ref, before[ref], sha, wer)
	}
	// Gelöschte Branches: ihr Pusher-Verzeichnis verfällt – außer es gibt noch einen
	// offenen Merge-Request (sonst: löschen, neu pushen lassen, selbst freigeben).
	s.mu.Lock()
	for ref := range before {
		if b, ok := strings.CutPrefix(ref, "refs/heads/"); ok && after[ref] == "" {
			offen := slices.ContainsFunc(s.mrs, func(m *MergeRequest) bool { return m.Repo == name && m.Branch == b && m.Status == "offen" })
			if !offen {
				delete(s.pusher, name+"/"+b)
			}
		}
	}
	s.mu.Unlock()
}

func (s *Server) onPush(repo, ref, old, sha, wer string) {
	plan := s.planeLauf(repo, sha, sha) // git-Aufrufe vor der Sperre
	vorher := old
	if strings.HasPrefix(ref, "refs/tags/") {
		vorher = "" // Tags: changes gilt immer (wie GitLab)
	}
	plan.aend = s.aenderungenFuer(repo, sha, vorher, plan.konf)
	branch := strings.TrimPrefix(ref, "refs/heads/")
	if tag, ok := strings.CutPrefix(ref, "refs/tags/"); ok {
		// Tag-Läufe: CI_COMMIT_TAG. Vertraut wie main sind sie nur, wenn der Commit
		// in main liegt – sonst könnte jeder mit einem Tag auf eigenem Code Secrets holen.
		branch = "tags/" + tag
		plan.unvertraut = !s.inMain(repo, sha)
		plan.tag = true
	} else if strings.HasPrefix(branch, "tags/") {
		return // Alt-Branch mit reserviertem Namen (der Hook sperrt neue): kein Lauf
	}
	now := time.Now()
	if old == "" {
		old = "neu"
	} else {
		old = old[:8]
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.publish("push", repo, fmt.Sprintf("%s → %s (%s → %s) %s", plan.author, branch, old, sha[:8], plan.msg))

	// Überholte Läufe auf demselben Branch abbrechen.
	for _, pid := range s.order {
		p := s.pipelines[pid]
		if p.Repo == repo && p.Ref == branch && p.Status == "running" {
			for _, jid := range p.JobIDs {
				s.cancelJob(s.jobs[jid])
			}
			p.Status = "superseded"
			p.Finished = &now
			s.publish("pipeline", repo, fmt.Sprintf("Lauf %s überholt von %s – abgebrochen", p.ID, sha[:8]))
		}
	}
	// Eine offene Landung eines älteren Stands dieses Branches ist überholt.
	for _, id := range s.landOrder {
		if l := s.landings[id]; l.Repo == repo && l.Branch == branch && l.offen() && l.SHA != sha {
			s.abbrechenLauf(s.pipelines[l.PipelineID], "Branch neu gepusht")
			s.finishLanding(l, "abgelehnt", fmt.Sprintf("Branch %s neu gepusht (%s → %s) – neu landen", branch, short8(l.SHA), sha[:8]))
		}
	}
	s.startRun(repo, branch, sha, plan)
}

// laufPlan ist alles, was ein Lauf aus git braucht – gelesen ohne s.mu.
type laufPlan struct {
	author, msg, note string
	datei             string // .saga-ci.yml, .saga.yml oder .gitlab-ci.yml
	konf              *konfig
	quelle            string            // leer: push bzw. merge_train
	unvertraut        bool              // siehe Pipeline.Unvertraut
	tag               bool              // Lauf für einen echten Tag (refs/tags/…)
	aend              aenderungen       // für rules:changes/exists
	extra             map[string]string // Variablen des Laufs (Zeitplan, Start per Hand)
}

// pipelineDateien: gelesen wird die erste, die es gibt. .saga-ci.yml ist Saga CI
// (Syntax wie GitLab CI plus Saga-Felder), .saga.yml das ältere Eigenformat,
// .gitlab-ci.yml wird für den Umzug aus GitLab weiter gelesen.
var pipelineDateien = []struct{ name, format string }{{".saga-ci.yml", "gitlab"}, {".saga.yml", "saga"}, {".gitlab-ci.yml", "gitlab"}}

// pipelineNamen: alle Dateinamen, die eine Pipeline sein können – im Merge-Train
// geschützt und Teil des Vergleichs „gleiche Tests“.
func pipelineNamen() []string {
	out := make([]string, 0, len(pipelineDateien))
	for _, d := range pipelineDateien {
		out = append(out, d.name)
	}
	return out
}

// planeLauf liest Autor und Nachricht von sha und die Pipeline aus cfgVon.
// Für Landungen ist cfgVon main: Ein Branch kann seine eigenen Tests nicht
// entschärfen, um grün zu landen.
func (s *Server) planeLauf(repo, sha, cfgVon string) laufPlan {
	dir := s.repoDir(repo)
	var pl laufPlan
	out, _ := exec.Command("git", "-C", dir, "log", "-1", "--format=%an%x00%s", sha).Output()
	if parts := strings.SplitN(strings.TrimSpace(string(out)), "\x00", 2); len(parts) == 2 {
		pl.author, pl.msg = parts[0], parts[1]
	}
	pl.note = "keine Pipeline im Commit (.saga-ci.yml)"
	for _, d := range pipelineDateien {
		raw, err := gitShow(dir, cfgVon, d.name)
		if err != nil {
			continue
		}
		pl.datei, pl.note = d.name, ""
		if len(raw) > 64<<10 {
			pl.note = d.name + " größer als 64 KB"
			break
		}
		k, err := leseKonfigMit(raw, d.format, func(pfad string) ([]byte, error) { return gitShow(dir, cfgVon, pfad) })
		if err != nil {
			pl.note = d.name + ": " + err.Error()
			break
		}
		pl.konf = k
		break
	}
	if r := []rune(pl.msg); len(r) > 200 {
		pl.msg = string(r[:200]) + "…"
	}
	return pl
}

// Grenzen je Lauf: Jobs und Dateien für die Vorbereitung (die liegen im Speicher des Runners).
const maxJobs, maxSetupDateien = 20, 20

// startRun legt einen Lauf an und reiht seine Jobs ein (unter s.mu).
func (s *Server) startRun(repo, branch, sha string, pl laufPlan) *Pipeline {
	now := time.Now()
	quelle := "push"
	if strings.HasPrefix(branch, "land/") {
		quelle = "merge_train"
	}
	if pl.quelle != "" {
		quelle = pl.quelle
	}
	p := &Pipeline{ID: s.newID("p"), Repo: repo, Ref: branch, SHA: sha, Message: pl.msg, Author: pl.author,
		Status: "running", Note: pl.note, Created: now, JobIDs: []string{}, Quelle: quelle,
		Unvertraut: pl.unvertraut || reservierterBranch(branch, quelle), Variablen: pl.extra}
	s.pipelines[p.ID] = p
	s.order = append(s.order, p.ID)
	if pl.note != "" || pl.konf == nil {
		p.Status = "skipped"
		p.Finished = &now
	} else {
		s.laufAnlegen(p, pl, nil)
	}
	s.dispatch()
	s.markDirty()
	return p
}

// maxPusher: so viele Personen merkt sich Saga je Branch; ist die Liste voll, gilt
// jeder als beteiligt (niemand kann freigeben, bis der Branch neu entsteht).
const maxPusher = 200

// adminFuerHook: Wert von SAGA_ADMIN für den pre-receive-Hook (erster Stand von main).
func (s *Server) adminFuerHook(admin bool) string {
	if admin || s.repoAnlegenAlle {
		return "1"
	}
	return "0"
}

// reservierterBranch: Ein Lauf mit Ref tags/… gilt nur als Tag-Lauf, wenn er aus
// einem Tag-Push stammt (Quelle push, dort geprüft). Alles andere ist nie vertraut.
func reservierterBranch(ref, quelle string) bool {
	return strings.HasPrefix(ref, "tags/") && quelle != "push"
}

// inMain: liegt sha in der Geschichte von main? (git-Aufruf, ohne s.mu)
func (s *Server) inMain(repo, sha string) bool {
	return exec.Command("git", "-C", s.repoDir(repo), "merge-base", "--is-ancestor", sha, "refs/heads/"+landTarget).Run() == nil
}

// exitStoerung meldet der Runner, wenn der Job gar nicht erst lief (Docker,
// Container, Quelle). Der Server wertet das nicht als Rot, sondern reiht neu ein.
const exitStoerung = 125

// maxStoerungen Versuche bekommt ein Job, der wegen einer Störung nicht lief;
// stoerungsPause ist die erste Pause davor (danach je doppelt so lang).
const maxStoerungen = 5

var stoerungsPause = 5 * time.Second

// maxLog begrenzt das Log je Job.
const maxLog = 5 << 20

// maxTimeout begrenzt die Zeitgrenze, die eine .saga.yml setzen darf.
const maxTimeout = 30 * 60

// imageName: nur gewöhnliche Image-Namen – nichts, was docker als Option liest.
var imageName = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:@-]{0,199}$`)

// imageErlaubt: Images von Docker Hub und die lokalen Saga-Basis-Images. Keine
// Registry-Hosts im Namen (sonst fragt der Docker-Daemon beliebige Adressen an –
// auch 127.0.0.1 des Macs) und keine Saga-internen Images (Vorbereitung anderer
// Repos, Proxy).
func imageErlaubt(img string) bool {
	if !imageName.MatchString(img) {
		return false
	}
	name := strings.SplitN(img, "@", 2)[0]
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name = name[:i] // Tag ab
	}
	if erster, _, mehr := strings.Cut(name, "/"); mehr && (strings.ContainsAny(erster, ".:") || erster == "localhost") {
		return false
	}
	if strings.HasPrefix(name, "saga-") {
		return name == "saga-php" || name == "saga-php-node"
	}
	return true
}

// ---------- Planer (alle Aufrufe unter s.mu) ----------

// idSprung: so weit springen Nummern und Ereignisse nach einem Neustart vor.
// Gespeichert wird höchstens wenige Sekunden verzögert; so viele IDs entstehen darin nie.
const idSprung = 1000

func (s *Server) newID(prefix string) string {
	s.nextID++
	return prefix + strconv.Itoa(s.nextID)
}

func (s *Server) cancelJob(j *Job) {
	now := time.Now()
	switch j.Status {
	case "queued", "created", "manual":
		j.Status = "canceled"
		j.Finished = &now
	case "running":
		j.Status = "canceled"
		j.Finished = &now
		if ri := s.runners[j.Runner]; ri != nil {
			select {
			case ri.ch <- runnerMsg{Type: "cancel", ID: j.ID}:
			default:
			}
		}
	}
}

// dispatch vergibt wartende Jobs an freie Runner-Plätze. Lande-Jobs (Ref land/…)
// gehen vor: Sie entscheiden, wann main weiterrückt, und damit über die Zeit
// bis deploy-bereit.
func (s *Server) dispatch() {
	for runde := 0; runde < 2; runde++ {
		if !s.dispatchRunde(runde == 0) {
			return
		}
	}
}

// dispatchRunde vergibt Lande-Jobs (nurLanden) oder alle übrigen; false = kein Platz mehr frei.
func (s *Server) dispatchRunde(nurLanden bool) bool {
	for _, id := range s.jobOrder {
		j := s.jobs[id]
		if j.Status != "queued" || strings.HasPrefix(j.Ref, "land/") != nurLanden || time.Now().Before(j.nichtVor) {
			continue
		}
		var pick *RunnerInfo
		frei := false
		for _, ri := range s.runners {
			if ri.Busy >= ri.Slots {
				continue
			}
			frei = true
			if s.passt(j, ri) && (pick == nil || ri.Slots-ri.Busy > pick.Slots-pick.Busy) {
				pick = ri
			}
		}
		if !frei {
			return false
		}
		if pick == nil {
			continue // kein passender Runner frei (tags, Isolation) – andere Jobs dürfen vor
		}
		cp := *j
		cp.Attempt++
		geheim, gerr := s.geheimnisseFuer(j)
		if gerr != nil {
			now := time.Now()
			j.Status, j.ExitCode, j.Finished = "failed", 1, &now
			s.appendLog(j.ID, []byte("■ Secrets nicht lesbar: "+gerr.Error()+"\n"))
			s.fortschreiten(s.pipelines[j.PipelineID])
			continue
		}
		schein := zufall(24)
		select {
		case pick.ch <- runnerMsg{Type: "job", Job: &cp, Geheim: geheim, Schein: schein}:
			j.schein = schein
			if scheinVergeben != nil {
				scheinVergeben(j.ID, schein)
			}
			pick.Busy++
			j.Status = "running"
			j.Runner = pick.Name
			j.Attempt = cp.Attempt
			j.slot = true
			j.logBytes = 0
			if j.Attempt > 1 {
				s.appendLog(j.ID, []byte(fmt.Sprintf("\n── Versuch %d (Job wurde neu eingereiht) ──\n", j.Attempt)))
			}
		default:
			return false
		}
	}
	return true
}

func (s *Server) updatePipeline(p *Pipeline) {
	if p.Status != "running" && p.Status != "manual" {
		return
	}
	laeuft, wartet, blockiert, failed := false, false, false, false
	for _, j := range s.aktiveJobs(p) {
		switch j.Status {
		case "queued", "running":
			laeuft = true
		case "created":
			wartet = true
		case "manual":
			if !j.AllowFailure {
				blockiert = true
			}
		case "failed":
			if !j.AllowFailure {
				failed = true
			}
		case "canceled":
			failed = true
		}
	}
	if laeuft || (wartet && !blockiert) {
		p.Status = "running"
		return
	}
	if blockiert && !failed {
		if p.Status != "manual" {
			p.Status = "manual"
			s.publish("pipeline", p.Repo, fmt.Sprintf("Lauf %s (%s, %s) wartet auf einen Start per Hand", p.ID, p.Ref, short8(p.SHA)))
		}
		return
	}
	now := time.Now()
	p.Finished = &now
	p.Status = "success"
	if failed {
		p.Status = "failed"
	}
	s.publish("pipeline", p.Repo, fmt.Sprintf("Lauf %s (%s, %s): %s nach %d ms",
		p.ID, p.Ref, short8(p.SHA), p.Status, now.Sub(p.Created).Milliseconds()))
	if failed && p.Ref == landTarget {
		var rot []string
		for _, jid := range p.JobIDs {
			if j := s.jobs[jid]; j != nil && j.Status == "failed" && !j.AllowFailure {
				rot = append(rot, j.Name)
			}
		}
		s.mailen(p.Repo, "main ist rot", fmt.Sprintf("Lauf %s auf main (%s, %s von %s) ist rot.\nRote Jobs: %s\n",
			p.ID, short8(p.SHA), p.Message, p.Author, strings.Join(rot, ", ")))
	}
}

// ---------- Runner-Schnittstelle ----------

func (s *Server) runnerConnect(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	slots, _ := strconv.Atoi(r.URL.Query().Get("slots"))
	fl, ok := w.(http.Flusher)
	if name == "" || slots < 1 || !ok {
		http.Error(w, "name und slots nötig", 400)
		return
	}
	ri := &RunnerInfo{Name: name, Slots: slots, Connected: time.Now(), LastSeen: time.Now(), ch: make(chan runnerMsg, 256),
		herzschlag: r.URL.Query().Get("lebt") == "1", Executor: r.URL.Query().Get("executor"), OhneTags: r.URL.Query().Get("ohne_tags") != "0"}
	if ri.Executor == "" {
		ri.Executor = "container"
	}
	ri.Docker = r.URL.Query().Get("docker")
	ri.Branches = r.URL.Query().Get("branches") == "1"
	for _, t := range strings.Split(r.URL.Query().Get("tags"), ",") {
		if t = strings.TrimSpace(t); t != "" {
			ri.Tags = append(ri.Tags, t)
		}
	}
	ri.token = r.Header.Get("X-Saga-Token")
	ri.NurBranches = r.Header.Get("X-Saga-Nur-Branches") == "1"
	s.mu.Lock()
	if alt := s.runners[name]; alt != nil {
		// Derselbe Runner meldet sich neu, bevor die alte Verbindung als tot erkannt ist.
		// Ein anderes Token darf den Namen nicht übernehmen (sonst ließe sich ein Runner verdrängen).
		if alt.token != ri.token {
			s.mu.Unlock()
			http.Error(w, "Runner-Name "+name+" ist mit einem anderen Token verbunden", http.StatusConflict)
			return
		}
		s.requeueRunner(name)
	}
	s.runners[name] = ri
	dz := ""
	if ri.Docker != "" {
		dz = ", Docker-Zugang " + ri.Docker
	}
	s.publish("runner", "", fmt.Sprintf("Runner %s verbunden (%d Plätze, %s%s%s)", name, slots, ri.Executor, tagText(ri.Tags), dz))
	s.dispatch()
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/x-ndjson")
	enc := json.NewEncoder(w)
	enc.Encode(runnerMsg{Type: "ping"})
	fl.Flush()
	s.mu.Lock()
	stille := s.stille
	s.mu.Unlock()
	tick := time.NewTicker(min(10*time.Second, stille/4))
	defer tick.Stop()
	trennen := func(grund string) {
		s.mu.Lock()
		if s.runners[name] == ri {
			delete(s.runners, name)
			s.requeueRunner(name)
			s.publish("runner", "", fmt.Sprintf("Runner %s %s – seine Jobs zurück in die Warteschlange", name, grund))
			s.dispatch()
			s.markDirty()
		}
		s.mu.Unlock()
	}
	for {
		select {
		case m := <-ri.ch:
			enc.Encode(m)
			fl.Flush()
		case <-tick.C:
			s.mu.Lock()
			still := ri.herzschlag && time.Since(ri.LastSeen) > s.stille
			s.mu.Unlock()
			if still {
				trennen(fmt.Sprintf("antwortet seit %d s nicht", int(stille.Seconds())))
				return
			}
			enc.Encode(runnerMsg{Type: "ping"})
			fl.Flush()
		case <-r.Context().Done():
			trennen("getrennt")
			return
		case <-s.halt:
			trennen("getrennt (Server wird beendet)")
			return
		}
	}
}

// runnerLebt: Antwort des Runners auf einen Ping.
func (s *Server) runnerLebt(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if ri := s.runners[r.URL.Query().Get("name")]; ri != nil && ri.token == r.Header.Get("X-Saga-Token") {
		ri.LastSeen = time.Now()
	}
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// requeueRunner stellt die laufenden Jobs eines weggefallenen Runners zurück
// in die Warteschlange (unter s.mu).
func (s *Server) requeueRunner(name string) {
	for _, j := range s.jobs {
		if j.Runner != name {
			continue
		}
		j.slot = false
		if j.Status == "running" {
			j.Status, j.Runner, j.Started = "queued", "", nil
		}
	}
}

// scheinVergeben: nur für Tests (Test-Runner melden mit dem Schein der Vergabe).
var scheinVergeben func(jobID, schein string)

// vomRunner: Meldungen zu einem Job nimmt der Server nur vom Runner an, der ihn
// bekommen hat (Schein der Vergabe). Ohne Anmelde-Schicht (Tests, die Handler direkt
// ansprechen) gibt es kein Token und damit auch keine Prüfung.
func vomRunner(r *http.Request, j *Job) bool {
	if r.Header.Get("X-Saga-Token") == "" {
		return true
	}
	return j.schein != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Saga-Job")), []byte(j.schein)) == 1
}

func (s *Server) appendLog(id string, chunk []byte) {
	if f, err := os.OpenFile(s.logPath(id), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		f.Write(chunk)
		f.Close()
	}
}

func (s *Server) runnerStarted(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sandbox string `json:"sandbox"`
		Attempt int    `json:"attempt"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[r.PathValue("id")]
	if j == nil || j.Status != "running" || body.Attempt != j.Attempt || !vomRunner(r, j) {
		return
	}
	now := time.Now()
	j.Started = &now
	j.StartMs = now.Sub(j.Queued).Milliseconds()
	j.Sandbox = body.Sandbox
	extra := ""
	if j.Sandbox != "" {
		extra = ", Sandbox " + j.Sandbox
	}
	s.publish("job", j.Repo, fmt.Sprintf("Job %s (%s) läuft auf %s – Start nach %d ms%s", j.Name, j.ID, j.Runner, j.StartMs, extra))
	s.markDirty()
}

func (s *Server) logPath(id string) string {
	return filepath.Join(s.dataDir, "logs", id+".log")
}

func (s *Server) runnerLog(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	chunk, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if len(chunk) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[id]
	if j == nil {
		http.NotFound(w, r)
		return
	}
	if a, _ := strconv.Atoi(r.URL.Query().Get("attempt")); a != j.Attempt || !vomRunner(r, j) {
		return // Nachzügler eines früheren Versuchs oder fremder Runner
	}
	// Höchstens maxLog je Job: Ein Job mit Endlos-Ausgabe darf die Platte nicht füllen.
	if j.logBytes >= maxLog {
		return
	}
	if j.logBytes+int64(len(chunk)) > maxLog {
		chunk = append(chunk[:maxLog-j.logBytes], []byte("\n■ Log bei 5 MB gekürzt – weitere Ausgabe wird verworfen\n")...)
	}
	j.logBytes += int64(len(chunk))
	s.appendLog(id, chunk)
	for ch := range s.logSubs[id] {
		select {
		case ch <- chunk:
		default:
		}
	}
}

func (s *Server) runnerDone(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Runner  string `json:"runner"`
		Exit    int    `json:"exit"`
		Attempt int    `json:"attempt"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[r.PathValue("id")]
	if j == nil {
		http.NotFound(w, r)
		return
	}
	// Nur die Meldung des aktuellen Versuchs zählt – Nachzügler eines
	// abgebrochenen Versuchs dürfen weder das Ergebnis noch die Plätze verfälschen.
	current := body.Attempt == j.Attempt && j.Runner == body.Runner && vomRunner(r, j)
	if current && j.slot {
		j.slot = false
		if ri := s.runners[body.Runner]; ri != nil && ri.Busy > 0 {
			ri.Busy--
		}
	}
	if current && j.Status == "running" && body.Exit == exitStoerung && j.Attempt < maxStoerungen {
		// Docker weg, Container tot, Quelle nicht geholt: das sagt nichts über den Code.
		// Mit wachsender Pause neu einreihen (5, 10, 20, 40 s), damit ein kurzer
		// Docker-Ausfall nicht alle Versuche in einer Sekunde verbraucht.
		pause := stoerungsPause << (j.Attempt - 1)
		j.Status, j.Runner, j.Started, j.nichtVor = "queued", "", nil, time.Now().Add(pause)
		time.AfterFunc(pause+50*time.Millisecond, func() {
			s.mu.Lock()
			s.dispatch()
			s.mu.Unlock()
		})
		s.appendLog(j.ID, []byte(fmt.Sprintf("\n■ Störung beim Runner (kein Testergebnis) – Job wird in %d s neu eingereiht (Versuch %d von %d)\n", int(pause.Seconds()), j.Attempt, maxStoerungen)))
		s.publish("job", j.Repo, fmt.Sprintf("Job %s (%s): Störung beim Runner – neu eingereiht", j.Name, j.ID))
		s.dispatch()
		s.markDirty()
		return
	}
	if current && j.Status == "running" {
		now := time.Now()
		j.Finished = &now
		j.ExitCode = body.Exit
		if j.Started != nil {
			j.DurationMs = now.Sub(*j.Started).Milliseconds()
		}
		j.Status = "success"
		if body.Exit != 0 {
			j.Status = "failed"
		}
		s.publish("job", j.Repo, fmt.Sprintf("Job %s (%s): %s nach %d ms", j.Name, j.ID, j.Status, j.DurationMs))
		s.deploymentFesthalten(j)
		s.fortschreiten(s.pipelines[j.PipelineID])
	}
	if j.Status != "queued" && j.Status != "running" {
		for ch := range s.logSubs[j.ID] {
			close(ch)
		}
		delete(s.logSubs, j.ID)
	}
	s.dispatch()
	s.markDirty()
}

// ---------- Ereignisstrom ----------

func (s *Server) publish(typ, repo, text string) {
	s.seq++
	ev := Event{Seq: s.seq, Time: time.Now(), Type: typ, Repo: repo, Text: text}
	s.recent = append(s.recent, ev)
	if len(s.recent) > 200 {
		s.recent = s.recent[len(s.recent)-200:]
	}
	if s.evFile != nil {
		b, _ := json.Marshal(ev)
		s.evFile.Write(append(b, '\n'))
	}
	for ch := range s.evSubs {
		select {
		case ch <- ev:
		default:
		}
	}
	s.melden(ev)
}

func sseStart(w http.ResponseWriter) (http.Flusher, bool) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "kein Streaming", 500)
		return nil, false
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	return fl, true
}

func sseSend(w io.Writer, event string, v any) {
	b, _ := json.Marshal(v)
	if event != "" {
		fmt.Fprintf(w, "event: %s\n", event)
	}
	fmt.Fprintf(w, "data: %s\n\n", b)
}

func (s *Server) apiEvents(w http.ResponseWriter, r *http.Request) {
	fl, ok := sseStart(w)
	if !ok {
		return
	}
	ch := make(chan Event, 256)
	s.mu.Lock()
	s.evSubs[ch] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.evSubs, ch)
		s.mu.Unlock()
	}()
	fmt.Fprint(w, ": verbunden\n\n")
	fl.Flush()
	for {
		select {
		case ev := <-ch:
			sseSend(w, "", ev)
			fl.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

func (s *Server) apiJobLog(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	j := s.jobs[id]
	if j == nil {
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	if r.URL.Query().Get("follow") == "" {
		s.mu.Unlock() // Datei ohne die globale Sperre lesen
		data, _ := os.ReadFile(s.logPath(id))
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write(data)
		return
	}
	data, _ := os.ReadFile(s.logPath(id)) // mit Sperre, damit kein Häppchen zwischen Lesen und Abo fehlt
	done := j.Status != "queued" && j.Status != "running"
	var ch chan []byte
	if !done {
		ch = make(chan []byte, 1024)
		if s.logSubs[id] == nil {
			s.logSubs[id] = map[chan []byte]struct{}{}
		}
		s.logSubs[id][ch] = struct{}{}
	}
	s.mu.Unlock()

	fl, ok := sseStart(w)
	if !ok {
		return
	}
	sseSend(w, "", string(data))
	if done {
		sseSend(w, "end", "")
		fl.Flush()
		return
	}
	fl.Flush()
	for {
		select {
		case b, open := <-ch:
			if !open {
				sseSend(w, "end", "")
				fl.Flush()
				return
			}
			sseSend(w, "", string(b))
			fl.Flush()
		case <-r.Context().Done():
			s.mu.Lock()
			if subs := s.logSubs[id]; subs != nil {
				delete(subs, ch)
			}
			s.mu.Unlock()
			return
		}
	}
}

// ---------- Lese-API ----------

func (s *Server) apiState(w http.ResponseWriter, r *http.Request) {
	type pipeView struct {
		*Pipeline
		Jobs []*Job `json:"jobs"`
	}
	s.mu.Lock()
	runners := make([]*RunnerInfo, 0, len(s.runners))
	for _, ri := range s.runners {
		runners = append(runners, ri)
	}
	sort.Slice(runners, func(a, b int) bool { return runners[a].Name < runners[b].Name })
	pipes := []pipeView{}
	for i := len(s.order) - 1; i >= 0 && len(pipes) < 60; i-- {
		p := s.pipelines[s.order[i]]
		v := pipeView{Pipeline: p, Jobs: []*Job{}}
		for _, jid := range p.JobIDs {
			v.Jobs = append(v.Jobs, s.jobs[jid])
		}
		pipes = append(pipes, v)
	}
	queued, running := 0, 0
	for _, j := range s.jobs {
		switch j.Status {
		case "queued":
			queued++
		case "running":
			running++
		}
	}
	events := s.recent
	if len(events) > 60 {
		events = events[len(events)-60:]
	}
	out, _ := json.Marshal(map[string]any{
		"runners": runners, "pipelines": pipes, "events": events,
		"queued": queued, "running": running, "total_pipelines": len(s.order), "total_jobs": len(s.jobs),
	})
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Write(out)
}

// ---------- Speichern ----------

type savedState struct {
	Landings  map[string]*Landing         `json:"landings"`
	LandOrder []string                    `json:"land_order"`
	Seq       int                         `json:"seq"`
	NextID    int                         `json:"next_id"`
	Order     []string                    `json:"order"`
	JobOrder  []string                    `json:"job_order"`
	Pipelines map[string]*Pipeline        `json:"pipelines"`
	Jobs      map[string]*Job             `json:"jobs"`
	Deploys   []*Deployment               `json:"deployments,omitempty"`
	Plaene    []*Zeitplan                 `json:"zeitplaene,omitempty"`
	MRs       []*MergeRequest             `json:"mrs,omitempty"`
	Webhooks  []*Webhook                  `json:"webhooks,omitempty"`
	Spiegel   []*Spiegel                  `json:"spiegel,omitempty"`
	Regeln    map[string]*RepoEinstellung `json:"einstellungen,omitempty"`
	Pusher    map[string][]string         `json:"pusher,omitempty"`
}

// markDirty wird immer unter s.mu aufgerufen.
func (s *Server) markDirty() {
	close(s.changed)
	s.changed = make(chan struct{})
	select {
	case s.dirty <- struct{}{}:
	default:
	}
}

// Close speichert den letzten Stand und beendet den Speicherfaden.
func (s *Server) Close() {
	s.closeOnce.Do(func() { close(s.quit) })
	<-s.saverDone
}

func (s *Server) saver() {
	defer close(s.saverDone)
	for {
		select {
		case <-s.dirty:
		case <-s.quit:
			s.save()
			return
		}
		select {
		case <-time.After(300 * time.Millisecond):
		case <-s.quit:
		}
		s.save()
	}
}

func (s *Server) save() {
	s.mu.Lock()
	b, _ := json.Marshal(savedState{s.landings, s.landOrder, s.seq, s.nextID, s.order, s.jobOrder, s.pipelines, s.jobs, s.deployments, s.zeitplaene, s.mrs, s.webhooks, s.spiegel, s.einstellungen, s.pusher})
	s.mu.Unlock()
	tmp := filepath.Join(s.dataDir, "state.json.tmp")
	err := writeSynced(tmp, b)
	if err == nil {
		err = os.Rename(tmp, filepath.Join(s.dataDir, "state.json"))
	}
	if err != nil {
		log.Printf("FEHLER: Zustand nicht gespeichert: %v", err)
	}
}

func writeSynced(path string, b []byte) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	return err
}

func (s *Server) load() {
	path := filepath.Join(s.dataDir, "state.json")
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var st savedState
	if json.Unmarshal(b, &st) != nil || st.Pipelines == nil || st.Jobs == nil {
		// Nicht stillschweigend leer starten: Datei aufheben und laut melden.
		bad := path + ".kaputt-" + time.Now().Format("20060102-150405")
		os.Rename(path, bad)
		log.Printf("WARNUNG: state.json nicht lesbar, aufgehoben als %s – Läufe werden aus den Repos nachgeholt", bad)
		return
	}
	s.seq, s.nextID, s.order, s.jobOrder, s.pipelines, s.jobs = st.Seq, st.NextID, st.Order, st.JobOrder, st.Pipelines, st.Jobs
	// state.json kann nach einem harten Absturz hinterherhängen: Nummern und Ereignisse,
	// die danach noch vergeben wurden, dürfen kein zweites Mal vorkommen. Ein Sprung nach
	// vorn ist harmlos – die Lücke in den Nummern stört niemanden.
	s.nextID += idSprung
	s.seq += idSprung
	if st.Landings != nil {
		s.landings, s.landOrder = st.Landings, st.LandOrder
	}
	s.deployments = st.Deploys
	s.zeitplaene = st.Plaene
	s.mrs = st.MRs
	s.webhooks, s.spiegel = st.Webhooks, st.Spiegel
	if st.Regeln != nil {
		s.einstellungen = st.Regeln
	}
	if st.Pusher != nil {
		s.pusher = st.Pusher
	}
	// Altbestand: Tag-Läufe von vor der Prüfung „liegt in main“ – beim Wiederholen
	// sollen sie nicht mehr als vertraut gelten, wenn ihr Commit nicht in main ist.
	for _, p := range s.pipelines {
		if strings.HasPrefix(p.Ref, "tags/") && !p.Unvertraut && !s.inMain(p.Repo, p.SHA) {
			p.Unvertraut = true
		}
	}
	// Läufe, die beim Beenden liefen, kommen zurück in die Warteschlange.
	for _, j := range s.jobs {
		if j.Status == "running" {
			j.Status, j.Runner, j.Started = "queued", "", nil
		}
	}
}

// reconcile gleicht nach dem Start Repos und Läufe ab: Der Zustand wird mit
// kurzer Verzögerung gespeichert, ein Absturz direkt nach einem Push kann den
// Lauf also verlieren – der Commit liegt aber sicher im Repo. Für jeden
// Branch-Stand ohne Lauf wird der Lauf nachgeholt.
func (s *Server) reconcile() {
	entries, _ := os.ReadDir(filepath.Join(s.dataDir, "repos"))
	for _, e := range entries {
		repo, ok := strings.CutSuffix(e.Name(), ".git")
		if !ok || !e.IsDir() {
			continue
		}
		known := map[string]bool{}
		for _, p := range s.pipelines {
			if p.Repo == repo {
				known[p.Ref+"\x00"+p.SHA] = true
			}
		}
		heads := refs(s.repoDir(repo))
		names := make([]string, 0, len(heads))
		for ref := range heads {
			names = append(names, ref)
		}
		sort.Strings(names)
		for _, ref := range names {
			branch, ok := strings.CutPrefix(ref, "refs/heads/")
			if !ok || known[branch+"\x00"+heads[ref]] {
				continue
			}
			// Die höchste vergebene Nummer kann mit verloren gegangen sein.
			for {
				if _, err := os.Stat(s.logPath("j" + strconv.Itoa(s.nextID+1))); err != nil {
					break
				}
				s.nextID++
			}
			s.mu.Lock()
			s.publish("pipeline", repo, fmt.Sprintf("Lauf für %s@%s fehlte nach Neustart – wird nachgeholt", branch, heads[ref][:8]))
			s.mu.Unlock()
			s.onPush(repo, ref, heads[ref], heads[ref], "")
		}
	}
}

// waechter beendet Jobs, von denen der Runner nichts mehr meldet: Ohne ihn
// bliebe ein Platz belegt und eine Landung hinge, bis der Runner neu verbindet.
func (s *Server) waechter() {
	var gewarnt time.Time
	for {
		time.Sleep(30 * time.Second)
		s.pruefeVerschollene(time.Now())
		s.aufraeumen(behalteLaeufe)
		// Volle Platte: Pushes und Logs scheitern dann still – lieber vorher laut werden.
		if frei := plattenFrei(s.dataDir); frei > 0 && frei < 2<<30 && time.Since(gewarnt) > 10*time.Minute {
			gewarnt = time.Now()
			log.Printf("WARNUNG: nur noch %d MB frei für %s", frei>>20, s.dataDir)
			s.mu.Lock()
			s.publish("warnung", "", fmt.Sprintf("Platte fast voll: nur noch %d MB frei – Pushes und Logs können scheitern", frei>>20))
			s.mu.Unlock()
		}
	}
}

// behalteLaeufe abgeschlossene Läufe je Repo bleiben; ältere werden samt Jobs
// und Logs entfernt. Der letzte Lauf jedes Branches und alles, woran eine offene
// Landung hängt, bleibt immer.
const behalteLaeufe = 300

func (s *Server) aufraeumen(behalte int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := s.artefakteVerfallen(time.Now()); n > 0 {
		s.publish("betrieb", "", fmt.Sprintf("%d abgelaufene Artefakte gelöscht", n))
	}
	geschuetzt := map[string]bool{}
	for _, l := range s.landings {
		if l.offen() {
			geschuetzt[l.PipelineID] = true
		}
	}
	deploys := s.deployJobs()
	letzter := map[string]bool{}
	jeRepo := map[string]int{}
	weg := map[string]bool{}
	for i := len(s.order) - 1; i >= 0; i-- { // neueste zuerst
		p := s.pipelines[s.order[i]]
		branch := p.Repo + "\x00" + p.Ref
		if !letzter[branch] {
			letzter[branch] = true
			continue
		}
		if p.Status == "running" || p.Status == "manual" || geschuetzt[p.ID] || haeltDeploy(p, deploys) {
			continue
		}
		jeRepo[p.Repo]++
		if jeRepo[p.Repo] <= behalte {
			continue
		}
		for _, jid := range p.JobIDs {
			if j := s.jobs[jid]; j != nil && (j.Status == "queued" || j.Status == "running") {
				continue
			}
			delete(s.jobs, jid)
			os.Remove(s.logPath(jid))
			os.Remove(s.artefaktPfad(jid))
		}
		delete(s.pipelines, p.ID)
		weg[p.ID] = true
	}
	// Abgeschlossene Landungen: nur die letzten 500 behalten.
	if n := len(s.landOrder); n > 500 {
		for _, id := range s.landOrder[:n-500] {
			if l := s.landings[id]; l != nil && !l.offen() {
				delete(s.landings, id)
			}
		}
		s.landOrder = slices.DeleteFunc(s.landOrder, func(id string) bool { return s.landings[id] == nil })
	}
	// Der Planer braucht nur Jobs, die noch nicht fertig sind.
	s.jobOrder = slices.DeleteFunc(s.jobOrder, func(id string) bool {
		j := s.jobs[id]
		return j == nil || (j.Status != "queued" && j.Status != "running" && j.Status != "created" && j.Status != "manual")
	})
	if len(weg) == 0 {
		return
	}
	s.order = slices.DeleteFunc(s.order, func(id string) bool { return weg[id] })
	s.publish("betrieb", "", fmt.Sprintf("%d alte Läufe aufgeräumt", len(weg)))
	s.markDirty()
}

// pruefeVerschollene setzt Jobs auf rot, die länger als ihre Zeitgrenze plus
// zwei Minuten laufen (unter s.mu).
func (s *Server) pruefeVerschollene(jetzt time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if j.Status != "running" || j.Started == nil {
			continue
		}
		grenze := time.Duration(j.Timeout) * time.Second
		if grenze <= 0 {
			grenze = 30 * time.Minute
		}
		if jetzt.Sub(*j.Started) < grenze+2*time.Minute {
			continue
		}
		j.Status, j.ExitCode, j.Finished = "failed", 124, &jetzt
		if j.slot {
			j.slot = false
			if ri := s.runners[j.Runner]; ri != nil && ri.Busy > 0 {
				ri.Busy--
			}
		}
		s.appendLog(j.ID, []byte("\n■ Keine Rückmeldung vom Runner über die Zeitgrenze hinaus – als rot gewertet\n"))
		s.publish("job", j.Repo, fmt.Sprintf("Job %s (%s): keine Rückmeldung vom Runner – rot", j.Name, j.ID))
		s.updatePipeline(s.pipelines[j.PipelineID])
	}
	s.dispatch()
	s.markDirty()
}
