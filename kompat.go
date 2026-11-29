package main

// Kompatibilität mit den alten (deutschen) Namen: Befehle, Unterbefehle, Optionen,
// Umgebungsvariablen. Alte Namen gelten weiter und melden eine Zeile auf stderr.

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// hinweisAusgabe: dorthin gehen die Hinweise auf alte Namen (Tests ersetzen sie).
var hinweisAusgabe io.Writer = os.Stderr

func veraltet(alt, neu string) {
	fmt.Fprintf(hinweisAusgabe, "saga: %q is deprecated, use %q\n", alt, neu)
}

var alteBefehle = map[string]string{
	"nutzer": "user", "geheimnis": "secret", "zeitplan": "schedule", "lauf": "run",
	"sicherung": "backup", "last": "loadtest",
}

var alteUnterbefehle = map[string]string{
	"neu": "new", "liste": "list", "loeschen": "delete", "entziehen": "revoke", "zuordnen": "assign",
	"setzen": "set", "erstellen": "create", "pruefen": "verify", "zurueckspielen": "restore",
}

// command bildet einen alten Befehlsnamen auf den neuen ab.
func command(name string) string {
	if neu, ok := alteBefehle[name]; ok {
		veraltet(name, neu)
		return neu
	}
	return name
}

// subcommand bildet einen alten Unterbefehl auf den neuen ab.
func subcommand(name string) string {
	if neu, ok := alteUnterbefehle[name]; ok {
		veraltet(name, neu)
		return neu
	}
	return name
}

var alteOptionen = map[string]string{
	"rollen": "roles", "datei": "file", "besitzer": "owner", "maschine": "machine", "nur-branches": "branches-only",
	"adresse": "url", "umgebung": "environment", "ungeschuetzt": "unprotected", "ziel": "out", "token-datei": "token-file",
	"benutzer": "user", "projekt": "project", "titel": "title", "artefakte-tage": "artifact-days", "repo-anlegen": "create-repos",
	"ldap-basis": "ldap-base", "ldap-gruppe": "ldap-group", "ldap-bind-pw-datei": "ldap-bind-pw-file", "smtp-von": "smtp-from",
	"smtp-benutzer": "smtp-user", "smtp-pw-datei": "smtp-pw-file", "intern-ziele": "internal-targets", "ohne-tags": "untagged",
	"privilegiert": "privileged", "auch-branches": "allow-branches", "ausgang-sperre": "egress-block", "nacharbeit": "rework",
	"minuten": "minutes", "agenten": "agents", "zeilen": "lines", "artefakte": "artifacts", "heiss": "hot", "modus": "mode",
	"nicht-warten": "no-wait", "nachziehen": "sync",
}

// alteWerte: alte Werte einzelner Optionen (nach dem Umbenennen der Option).
var alteWerte = map[string]map[string]string{
	"create-repos": {"alle": "all"},
	"mode":         {"konflikt": "conflict"},
}

// alteRollen: Rollenwerte vor der Umstellung.
var alteRollen = map[string]string{"lesen": "read", "schreiben": "write"}

// normRollen bildet alte Rollennamen auf neue ab (Liste bleibt in ihrer Reihenfolge).
func normRollen(rs []string) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		if r = strings.TrimSpace(r); r == "" {
			continue
		}
		if neu, ok := alteRollen[r]; ok {
			r = neu
		}
		out = append(out, r)
	}
	return out
}

// parseFlags ist fs.Parse, nimmt aber auch die alten Optionsnamen und -werte an.
func parseFlags(fs *flag.FlagSet, args []string) {
	args = append([]string(nil), args...)
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" || len(a) < 2 || a[0] != '-' {
			break
		}
		striche := "-"
		name := a[1:]
		if strings.HasPrefix(name, "-") {
			striche, name = "--", name[1:]
		}
		name, wert, mitWert := strings.Cut(name, "=")
		if neu, ok := alteOptionen[name]; ok && fs.Lookup(name) == nil && fs.Lookup(neu) != nil {
			veraltet(striche+name, striche+neu)
			name = neu
			args[i] = striche + neu
			if mitWert {
				args[i] += "=" + wert
			}
		}
		f := fs.Lookup(name)
		if f == nil || mitWert {
			continue
		}
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
			continue
		}
		i++ // Wert der Option überspringen
	}
	fs.Parse(args)
	fs.Visit(func(f *flag.Flag) {
		if m := alteWerte[f.Name]; m != nil {
			if neu, ok := m[f.Value.String()]; ok {
				veraltet("-"+f.Name+" "+f.Value.String(), "-"+f.Name+" "+neu)
				f.Value.Set(neu)
			}
		}
		if f.Name == "roles" {
			alt := strings.Split(f.Value.String(), ",")
			if neu := normRollen(alt); strings.Join(neu, ",") != f.Value.String() {
				veraltet("-roles "+f.Value.String(), "-roles "+strings.Join(neu, ","))
				f.Value.Set(strings.Join(neu, ","))
			}
		}
	})
}

// envNeu liest eine Umgebungsvariable unter neuem Namen, sonst unter dem alten.
func envNeu(neu, alt string) string {
	if v := os.Getenv(neu); v != "" {
		return v
	}
	if v := os.Getenv(alt); v != "" {
		veraltet(alt, neu)
		return v
	}
	return ""
}

// ---------- gespeicherte Daten ----------

// alteSchluessel: JSON-Schlüssel vor der Umstellung → heute. Beim Laden jeder Datei im
// Datenordner werden alte Schlüssel umbenannt; gespeichert wird nur noch mit den neuen.
var alteSchluessel = map[string]string{
	"abh_gesetzt": "dependencies_set", "abhaengig": "dependencies", "aktiv": "active", "aktuell": "current",
	"alle_branches": "all_branches", "antwort": "response", "artefakt_bytes": "artifact_bytes", "artefakt_von": "artifacts_from",
	"artefakte": "artifacts", "artefakte_bis": "artifacts_expire_at", "artefakte_frist": "artifacts_expire_days",
	"artefakte_wann": "artifacts_when", "artefakte_weg": "artifacts_expired", "autor": "author", "autor_person": "author_person",
	"beginn": "started", "benutzer": "user", "besitzer": "owner", "datei": "file", "dateien": "files", "dienste": "services",
	"einricht_bis": "setup_until", "einricht_sha": "setup_sha", "einstellungen": "settings", "eintraege": "entries",
	"ereignisse": "events", "ersetzt": "replaces", "ersetzt_durch": "replaced_by", "erstellt": "created",
	"freigaben": "approvals", "freigaben_gueltig": "approvals_valid", "geaendert": "updated", "geheim": "secrets",
	"geschuetzt": "protected", "gestartet_von": "started_by", "groesse": "size", "hinweise": "notes", "historie": "history",
	"holen": "fetch", "kommentare": "comments", "konflikt_dateien": "conflict_files", "landung_id": "landing_id",
	"letzte": "last", "letzter": "last", "letzter_lauf": "last_pipeline", "maschine": "machine", "naechster": "next",
	"needs_gesetzt": "needs_set", "netz": "network", "nur_branches": "branches_only", "nur_mit_mr": "mr_required",
	"ohne_tags": "untagged", "pfad": "path", "pw_stand": "pw_version", "quelle": "source", "rollen": "roles",
	"schein": "ticket", "schluessel": "key", "schluessel_enc": "key_enc", "seit": "since", "spiegel": "mirrors",
	"ssh_schluessel": "ssh_keys", "stufen_nr": "stage_index", "titel": "title", "typ": "type", "uebernommen": "reused_from",
	"umgebung": "environment", "unvertraut": "untrusted", "variablen": "variables", "verloren": "lost", "vertraut": "trusted",
	"von": "by", "wert": "value", "zeile": "line", "zeit": "time", "zeitplaene": "schedules", "ziel": "target",
	"zuletzt": "last_used", "gitlab_projekt": "gitlab_project",
}

// alteWerteJSON: alte Werte unter einem (neuen) Schlüssel, für Zeichenketten und Listen davon.
var alteWerteJSON = map[string]map[string]string{
	"status": {"wartet": "waiting", "testet": "testing", "gelandet": "landed", "rot": "failed", "abgelehnt": "rejected",
		"konflikt": "conflict", "offen": "open", "geschlossen": "closed"},
	"roles":   alteRollen,
	"sandbox": {"kalt": "cold"},
	"events":  {"zeitplan": "schedule"},
}

// freieSchluessel: darunter sind die Schlüssel Daten (Variablennamen, Repo-Namen, IDs) –
// sie bleiben, ihre Werte werden weiter umgeschrieben.
var freieSchluessel = map[string]bool{"variables": true, "env": true, "pusher": true, "settings": true, "pipelines": true,
	"jobs": true, "landings": true, "secrets": true, "repos": true, "files": true}

// fremdeSchluessel: Inhalt gehört einer Bibliothek (go-webauthn) und bleibt unangetastet.
var fremdeSchluessel = map[string]bool{"cred": true}

// altJSON schreibt alte Schlüssel und Werte in b auf die neuen um. Ist b kein JSON, bleibt es.
func altJSON(b []byte) []byte {
	var v any
	if json.Unmarshal(b, &v) != nil {
		return b
	}
	v, geaendert := altWert(v, "", false)
	if !geaendert {
		return b
	}
	neu, err := json.Marshal(v)
	if err != nil {
		return b
	}
	return neu
}

// altWert schreibt v rekursiv um; schluessel ist der (neue) Schlüssel, unter dem v steht,
// frei heißt: die Schlüssel von v selbst sind Daten.
func altWert(v any, schluessel string, frei bool) (any, bool) {
	geaendert := false
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, w := range x {
			nk := k
			if n, ok := alteSchluessel[k]; ok && !frei {
				nk = n
				geaendert = true
			}
			if fremdeSchluessel[nk] {
				out[nk] = w
				continue
			}
			kind := nk
			if frei && datenWerte[schluessel] {
				kind = datenWert // Wert einer Variable: bleibt, wie er ist
			}
			if frei && schluessel == "pusher" {
				kind = personWert // Liste der Personen, die auf einen Branch gepusht haben
			}
			nw, g := altWert(w, kind, freieSchluessel[nk] && !frei)
			geaendert = geaendert || g
			if _, schon := x[nk]; schon && nk != k {
				continue // neuer Schlüssel steht schon da: er gewinnt
			}
			out[nk] = nw
		}
		return out, geaendert
	case []any:
		out := make([]any, len(x))
		for i, w := range x {
			nw, g := altWert(w, schluessel, false)
			out[i], geaendert = nw, geaendert || g
		}
		return out, geaendert
	case string:
		if schluessel == datenWert {
			break
		}
		if m := alteWerteJSON[schluessel]; m != nil && !frei {
			if n, ok := m[x]; ok {
				return n, true
			}
		}
		// Personenkennungen nur in Personenfeldern umschreiben – nie in Commit-Messages,
		// Titeln, Kommentaren oder Jobnamen, die zufällig mit „nutzer:“ beginnen.
		if personFelder[schluessel] {
			for alt, neu := range altePersonen {
				if rest, ok := strings.CutPrefix(x, alt); ok {
					return neu + rest, true
				}
			}
		}
	}
	return v, geaendert
}

// altePersonen: Präfixe gespeicherter Personenkennungen (Pusher, Freigaben, MR-Autoren).
var altePersonen = map[string]string{"nutzer:": "user:", "unzugeordnet:": "unassigned:"}

// personFelder: (neue) Schlüssel, deren Werte Personenkennungen sind.
var personFelder = map[string]bool{"by": true, "author": true, "author_person": true, "started_by": true, personWert: true}

const personWert = "\x00person"

// datenWerte: Maps, deren Werte Nutzdaten sind (Variablen) – nie umschreiben.
var datenWerte = map[string]bool{"variables": true, "env": true, "secrets": true}

const datenWert = "\x00wert"

// alteDateinamen: Dateien im Datenordner, die früher anders hießen.
var alteDateinamen = map[string]string{"users.json": "nutzer.json", "sessions.json": "sitzungen.json", "secrets.json": "geheimnisse.json"}

// altDatei: Fehlt pfad, gibt es aber die Datei unter ihrem alten Namen, wird sie umbenannt.
// Gibt pfad zurück.
func altDatei(pfad string) string {
	alt, ok := alteDateinamen[filepath.Base(pfad)]
	if !ok {
		return pfad
	}
	altPfad := filepath.Join(filepath.Dir(pfad), alt)
	if _, err := os.Stat(pfad); os.IsNotExist(err) {
		if _, err := os.Stat(altPfad); err == nil {
			os.Rename(altPfad, pfad)
		}
	}
	return pfad
}

// leseDaten liest eine JSON-Datei aus dem Datenordner (auch unter altem Namen) und
// schreibt alte Schlüssel und Werte auf die neuen um.
func leseDaten(pfad string) ([]byte, error) {
	b, err := os.ReadFile(altDatei(pfad))
	if err != nil {
		return b, err
	}
	return altJSON(b), nil
}

// datenOrdner: Unterordner des Datenordners; ein vorhandener Ordner unter altem Namen
// wird weiter benutzt, solange es den neuen nicht gibt.
func datenOrdner(data, neu, alt string) string {
	n, a := filepath.Join(data, neu), filepath.Join(data, alt)
	if _, err := os.Stat(n); os.IsNotExist(err) {
		if fi, err := os.Stat(a); err == nil && fi.IsDir() {
			return a
		}
	}
	return n
}

// ---------- alte Runner ----------

// runnerAltSchluessel: Felder der Runner-Nachrichten (runnerMsg, Job), die ein Runner
// von vor der Umstellung unter ihrem alten Namen erwartet.
var runnerAltSchluessel = map[string]string{
	"network": "netz", "secrets": "geheim", "ticket": "schein", "stage_index": "stufen_nr", "needs_set": "needs_gesetzt",
	"environment": "umgebung", "artifacts": "artefakte", "artifacts_when": "artefakte_wann", "dependencies": "abhaengig",
	"dependencies_set": "abh_gesetzt", "fetch": "holen", "artifact_bytes": "artefakt_bytes", "artifacts_expire_days": "artefakte_frist",
	"artifacts_expire_at": "artefakte_bis", "artifacts_expired": "artefakte_weg", "artifacts_from": "artefakt_von",
	"reused_from": "uebernommen", "started_by": "gestartet_von", "replaces": "ersetzt", "replaced_by": "ersetzt_durch",
	"services": "dienste", "trusted": "vertraut", "variables": "variablen",
}

// runnerAltJSON kodiert eine Nachricht an einen alten Runner mit den alten Feldnamen.
func runnerAltJSON(m any) []byte {
	b, _ := json.Marshal(m)
	var v any
	if json.Unmarshal(b, &v) != nil {
		return b
	}
	out, _ := json.Marshal(runnerAlt(v, false))
	return out
}

func runnerAlt(v any, frei bool) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, w := range x {
			nk := k
			if a, ok := runnerAltSchluessel[k]; ok && !frei {
				nk = a
			}
			out[nk] = runnerAlt(w, !frei && (k == "secrets" || k == "env" || k == "variables"))
		}
		return out
	case []any:
		for i, w := range x {
			x[i] = runnerAlt(w, false)
		}
	}
	return v
}
