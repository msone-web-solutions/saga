package main

// QA #885 (tyr): Umstellung auf Englisch – Kompatibilität mit alten Daten, Saga-CI-Feldern und Optionen.

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Secrets aus einer alten geheimnisse.json (alte Schlüssel) sind entschlüsselbar und gehen
// nur an vertraute Läufe: geschützte nur an main/Tags in main, nie an Branches, Kandidaten im
// Merge-Train oder Tags außerhalb von main; umgebungsgebundene nur an Jobs dieser Umgebung.
func TestQaAlteGeheimnisseNurFuerVertraute(t *testing.T) {
	data := t.TempDir()
	t.Setenv("SAGA_SECRET_KEY", filepath.Join(t.TempDir(), "secret.key"))
	g := neuerGeheimStore(t.TempDir())
	k, err := g.schluessel(true)
	if err != nil {
		t.Fatal(err)
	}
	type m = map[string]any
	zeit := time.Now().UTC().Format(time.RFC3339)
	var alt []m
	for _, e := range []struct {
		name, umgebung, wert string
		geschuetzt           bool
	}{
		{"DEPLOY_KEY", "", "wert-geschuetzt", true},
		{"BRANCH_WERT", "", "wert-offen", false},
		{"PROD_PW", "production", "wert-prod", true},
	} {
		ein := geheimEintrag{Repo: "app", Name: e.name, Umgebung: e.umgebung}
		if err := verschluesseln(k, &ein, []byte(e.wert)); err != nil {
			t.Fatal(err)
		}
		eintrag := m{"repo": "app", "name": e.name, "geschuetzt": e.geschuetzt, "wert": ein.Wert, "geaendert": zeit}
		if e.umgebung != "" {
			eintrag["umgebung"] = e.umgebung
		}
		alt = append(alt, eintrag)
	}
	b, _ := json.Marshal(alt)
	if err := os.WriteFile(filepath.Join(data, "geheimnisse.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}

	s := &Server{pipelines: map[string]*Pipeline{
		"main":   {ID: "main", Repo: "app", Ref: "main", Quelle: "push"},
		"branch": {ID: "branch", Repo: "app", Ref: "agent/x", Quelle: "push"},
		"zug":    {ID: "zug", Repo: "app", Ref: "main", Quelle: "merge_train"},
		"tagneu": {ID: "tagneu", Repo: "app", Ref: "tags/v1", Quelle: "push", Unvertraut: true},
		"tag":    {ID: "tag", Repo: "app", Ref: "tags/v2", Quelle: "push"},
	}, geheimnisse: neuerGeheimStore(data)}

	for _, f := range []struct {
		pipeline, ref, umgebung string
		want                    map[string]string
	}{
		{"main", "main", "", map[string]string{"DEPLOY_KEY": "wert-geschuetzt", "BRANCH_WERT": "wert-offen"}},
		{"main", "main", "production", map[string]string{"DEPLOY_KEY": "wert-geschuetzt", "BRANCH_WERT": "wert-offen", "PROD_PW": "wert-prod"}},
		{"tag", "tags/v2", "", map[string]string{"DEPLOY_KEY": "wert-geschuetzt", "BRANCH_WERT": "wert-offen"}},
		{"branch", "agent/x", "production", map[string]string{"BRANCH_WERT": "wert-offen"}},
		{"zug", "main", "production", map[string]string{"BRANCH_WERT": "wert-offen"}},
		{"tagneu", "tags/v1", "", map[string]string{"BRANCH_WERT": "wert-offen"}},
	} {
		got, err := s.geheimnisseFuer(&Job{PipelineID: f.pipeline, Repo: "app", Ref: f.ref, Umgebung: f.umgebung})
		if err != nil {
			t.Fatalf("%s/%s: %v", f.pipeline, f.umgebung, err)
		}
		if len(got) != len(f.want) {
			t.Errorf("%s (env %q): %d Secrets, want %d (%v)", f.pipeline, f.umgebung, len(got), len(f.want), keys(got))
		}
		for n, w := range f.want {
			if got[n] != w {
				t.Errorf("%s (env %q): %s falsch oder fehlt", f.pipeline, f.umgebung, n)
			}
		}
	}
	// Die alte Datei heißt jetzt secrets.json.
	if _, err := os.Stat(filepath.Join(data, "secrets.json")); err != nil {
		t.Errorf("secrets.json fehlt nach dem Laden: %v", err)
	}
}

func keys(mp map[string]string) []string {
	var l []string
	for k := range mp {
		l = append(l, k)
	}
	slices.Sort(l)
	return l
}

// Alle alten Statuswerte (Landungen, MRs) und Personenkennungen in einem realistisch
// verschachtelten Zustand; Freitexte, die mit „nutzer:“ beginnen, bleiben unverändert.
func TestQaAlteStatusUndPersonenVerschachtelt(t *testing.T) {
	type m = map[string]any
	landungen := m{}
	soll := map[string]string{"wartet": "waiting", "testet": "testing", "gelandet": "landed", "rot": "failed", "abgelehnt": "rejected", "konflikt": "conflict"}
	for alt := range soll {
		landungen["l-"+alt] = m{"id": "l-" + alt, "status": alt, "note": "nutzer: Hinweis bleibt"}
	}
	ein := m{
		"landings": landungen,
		"mrs": []m{
			{"nr": 1, "status": "offen", "titel": "nutzer: Profil", "text": "unzugeordnet: bleibt", "autor": "nutzer:anna", "autor_person": "nutzer:anna",
				"kommentare": []m{{"von": "nutzer:bob", "text": "nutzer: bitte prüfen"}},
				"freigaben":  []m{{"von": "nutzer:bob"}}},
			{"nr": 2, "status": "gelandet", "titel": "x", "autor": "agent", "landung_id": "l-gelandet"},
			{"nr": 3, "status": "geschlossen", "titel": "y", "autor": "agent"},
		},
		"pipelines":  m{"p1": m{"message": "nutzer: Login repariert", "author": "Anna", "quelle": "push"}},
		"zeitplaene": []m{{"von": "nutzer:anna", "text": "nutzer: Nachtlauf", "variablen": m{"X": "nutzer:bleibt"}}},
		"webhooks":   []m{{"von": "nutzer:anna", "ereignisse": []string{"zeitplan", "push"}}},
	}
	b, _ := json.Marshal(ein)
	var got m
	if err := json.Unmarshal(altJSON(b), &got); err != nil {
		t.Fatal(err)
	}
	for alt, neu := range soll {
		l := got["landings"].(m)["l-"+alt].(m)
		if l["status"] != neu || l["note"] != "nutzer: Hinweis bleibt" {
			t.Errorf("landing %s: status=%v note=%v", alt, l["status"], l["note"])
		}
	}
	mrs := got["mrs"].([]any)
	m1, m2, m3 := mrs[0].(m), mrs[1].(m), mrs[2].(m)
	if m1["status"] != "open" || m2["status"] != "landed" || m3["status"] != "closed" || m2["landing_id"] != "l-gelandet" {
		t.Errorf("MR-Status: %v %v %v landing_id=%v", m1["status"], m2["status"], m3["status"], m2["landing_id"])
	}
	if m1["title"] != "nutzer: Profil" || m1["text"] != "unzugeordnet: bleibt" {
		t.Errorf("MR-Freitext verändert: title=%q text=%q", m1["title"], m1["text"])
	}
	if m1["author"] != "user:anna" || m1["author_person"] != "user:anna" {
		t.Errorf("MR-Autor: %v / %v", m1["author"], m1["author_person"])
	}
	k := m1["comments"].([]any)[0].(m)
	if k["by"] != "user:bob" || k["text"] != "nutzer: bitte prüfen" {
		t.Errorf("Kommentar: %v", k)
	}
	if f := m1["approvals"].([]any)[0].(m); f["by"] != "user:bob" {
		t.Errorf("Freigabe: %v", f)
	}
	if p := got["pipelines"].(m)["p1"].(m); p["message"] != "nutzer: Login repariert" || p["source"] != "push" {
		t.Errorf("Pipeline: %v", p)
	}
	z := got["schedules"].([]any)[0].(m)
	if z["by"] != "user:anna" || z["text"] != "nutzer: Nachtlauf" || z["variables"].(m)["X"] != "nutzer:bleibt" {
		t.Errorf("Zeitplan: %v", z)
	}
	w := got["webhooks"].([]any)[0].(m)
	if w["by"] != "user:anna" || !slices.Equal(toStrings(w["events"]), []string{"schedule", "push"}) {
		t.Errorf("Webhook: %v", w)
	}
}

func toStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

// Saga CI: alte Felder wirken, neue gewinnen – auch wenn das neue Feld leer ist.
func TestQaSagaCIAltNeuRandfaelle(t *testing.T) {
	k, err := leseKonfig([]byte("geschuetzt: [deploy.sh]\nprotected: []\njobs:\n  a:\n    image: alpine:3.22\n    netz: true\n    run: [x]\n"), "saga")
	if err != nil {
		t.Fatal(err)
	}
	if len(k.Geschuetzt) != 0 || !k.Jobs["a"].Netz {
		t.Errorf("protected: [] muss gewinnen, netz: true weiter wirken: protected=%v network=%v", k.Geschuetzt, k.Jobs["a"].Netz)
	}
	k, err = leseKonfig([]byte("geschuetzt: deploy.sh\njobs:\n  a:\n    image: alpine:3.22\n    network: false\n    netz: true\n    run: [x]\n"), "saga")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(k.Geschuetzt, []string{"deploy.sh"}) || k.Jobs["a"].Netz {
		t.Errorf("geschuetzt als Zeichenkette / network gewinnt: protected=%v network=%v", k.Geschuetzt, k.Jobs["a"].Netz)
	}
	// GitLab: Job namens geschuetzt bleibt Job; network: false schaltet das GitLab-Standardnetz ab.
	k, err = leseKonfig([]byte("geschuetzt:\n  image: alpine:3.22\n  script: [x]\n  network: false\n"), "gitlab")
	if err != nil || k.Jobs["geschuetzt"] == nil || k.Jobs["geschuetzt"].Netz || len(k.Geschuetzt) != 0 {
		t.Fatalf("gitlab job geschuetzt: err=%v jobs=%v", err, k)
	}
}

// Alte Option mit altem Rollenwert: angenommen, Rollen normalisiert, je altem Namen eine Zeile.
func TestQaAlteRollenOptionMitWerten(t *testing.T) {
	buf := hinweiseMitschneiden(t)
	fs := flag.NewFlagSet("token new", flag.ContinueOnError)
	rollen := fs.String("roles", "", "")
	parseFlags(fs, []string{"-rollen", "lesen, schreiben", "x"})
	if *rollen != "read,write" {
		t.Errorf("roles = %q", *rollen)
	}
	zeilen := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(zeilen) != 2 || !strings.Contains(zeilen[0], `"-rollen" is deprecated, use "-roles"`) || !strings.Contains(zeilen[1], "is deprecated") {
		t.Errorf("Hinweise: %q", buf.String())
	}
	// Neue Namen: kein Hinweis.
	buf.Reset()
	fs = flag.NewFlagSet("token new", flag.ContinueOnError)
	rollen = fs.String("roles", "", "")
	parseFlags(fs, []string{"-roles", "read,write"})
	if *rollen != "read,write" || buf.Len() != 0 {
		t.Errorf("neue Namen: roles=%q hinweise=%q", *rollen, buf.String())
	}
}
