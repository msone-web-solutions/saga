package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Pipeline-Beschreibung (Saga CI): Saga liest .saga-ci.yml und .gitlab-ci.yml im
// GitLab-CI-Format (Teilmenge plus Saga-Felder) und das ältere Eigenformat .saga.yml. Beide werden in dieselbe innere Form gebracht:
// Stufen, Jobs mit needs, rules, when, Variablen, Artefakten, Tags, Umgebung.
// Was Saga aus GitLab nicht kennt, steht als Hinweis im Lauf – still ignoriert
// wird nichts.

type jobDef struct {
	Name           string
	Image          string
	Setup          *Setup
	Script         []string
	Timeout        int
	Netz           bool
	Stage          string
	Needs          []string
	NeedsGesetzt   bool // needs: [] heißt „sofort starten“, fehlendes needs heißt „nach den früheren Stufen“
	When           string
	AllowFailure   bool
	AFGesetzt      bool
	Rules          []regel
	Only, Except   []string
	Variables      map[string]string
	Artefakte      []string
	ArtefakteWann  string // on_success (Standard), always, on_failure
	ArtefakteFrist int    // Sekunden; 0 = Standard des Servers, -1 = nie verfallen
	Abhaengig      []string
	AbhGesetzt     bool
	Tags           []string
	Umgebung       string
	Isolation      string // "" oder "vm"
	Dienste        []Dienst
}

// Dienst: Begleit-Container eines Jobs (GitLab: services), z. B. mysql:8 oder docker:dind.
type Dienst struct {
	Image      string            `json:"image"`
	Alias      []string          `json:"alias"`
	Command    []string          `json:"command,omitempty"`
	Entrypoint []string          `json:"entrypoint,omitempty"`
	Variablen  map[string]string `json:"variables,omitempty"`
}

// dienstAlias: wie GitLab – Name ohne Tag, „/“ wird zu „__“ und „-“.
func dienstAlias(img string) []string {
	name := strings.SplitN(img, "@", 2)[0]
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name = name[:i]
	}
	a := []string{strings.ReplaceAll(name, "/", "__")}
	if strings.Contains(name, "/") {
		a = append(a, strings.ReplaceAll(name, "/", "-"))
	}
	return a
}

type regel struct {
	If           string
	When         string
	AllowFailure *bool
	Variables    map[string]string
	Changes      []string // rules:changes (Muster); leer: keine Bedingung
	CompareTo    string   // rules:changes:compare_to
	Exists       []string // rules:exists
}

type konfig struct {
	Format     string // saga oder gitlab
	Stages     []string
	Variables  map[string]string
	Jobs       map[string]*jobDef
	Geschuetzt []string
	Hinweise   []string
	Dateien    []string // per include eingebundene Dateien (gehören zur Pipeline wie die Hauptdatei)
}

var standardStufen = []string{".pre", "build", "test", "deploy", ".post"}

// gitlabReserviert: Schlüssel der obersten Ebene, die keine Jobs sind.
var gitlabReserviert = map[string]bool{"stages": true, "variables": true, "default": true, "workflow": true,
	"include": true, "image": true, "services": true, "before_script": true, "after_script": true, "cache": true, "pages": false,
	"protected": true, "geschuetzt": true} // Saga CI: geschützte Pfade (geschuetzt: alter Name)

// leseKonfig wandelt den Inhalt einer .saga-ci.yml, .saga.yml oder .gitlab-ci.yml um.
func leseKonfig(raw []byte, format string) (*konfig, error) { return leseKonfigMit(raw, format, nil) }

// leseKonfigMit liest auch include: local – holen liefert Dateien aus demselben Commit.
func leseKonfigMit(raw []byte, format string, holen func(pfad string) ([]byte, error)) (*konfig, error) {
	var top map[string]any
	if err := yaml.Unmarshal(raw, &top); err != nil {
		return nil, fmt.Errorf("cannot be parsed: %v", err)
	}
	if top == nil {
		top = map[string]any{}
	}
	k := &konfig{Format: format, Jobs: map[string]*jobDef{}, Variables: map[string]string{}}
	if top["include"] != nil {
		zaehler := 0
		gemischt, err := k.einbinden(top, holen, 0, &zaehler)
		if err != nil {
			return nil, err
		}
		top = gemischt
	}
	k.Stages = alsListe(top["stages"])
	k.Variables = alsVariablen(top["variables"])
	// protected (früher geschuetzt): das neue Feld gewinnt, wenn beide stehen.
	if _, job := top["geschuetzt"].(map[string]any); !job {
		k.Geschuetzt = alsListe(top["geschuetzt"])
	}
	if v, ok := top["protected"]; ok {
		if _, job := v.(map[string]any); !job {
			k.Geschuetzt = alsListe(v)
		}
	}

	var roh map[string]map[string]any
	defaults := map[string]any{}
	switch format {
	case "saga":
		roh = map[string]map[string]any{}
		jobs, _ := top["jobs"].(map[string]any)
		for n, v := range jobs {
			if m, ok := v.(map[string]any); ok {
				roh[n] = m
			}
		}
	default:
		if d, ok := top["default"].(map[string]any); ok {
			defaults = d
		}
		for _, schluessel := range []string{"image", "before_script", "after_script"} { // alte Schreibweise auf oberster Ebene
			if v, ok := top[schluessel]; ok {
				if _, schon := defaults[schluessel]; !schon {
					defaults[schluessel] = v
				}
			}
		}
		if v, ok := top["services"]; ok {
			if _, schon := defaults["services"]; !schon {
				defaults["services"] = v
			}
		}
		for _, s := range []string{"cache", "workflow"} {
			if _, ok := top[s]; ok {
				k.Hinweise = append(k.Hinweise, s+" is not supported by Saga and is ignored")
			}
		}
		roh = map[string]map[string]any{}
		vorlagen := map[string]map[string]any{}
		for n, v := range top {
			m, ok := v.(map[string]any)
			// protected/geschuetzt sind Saga-Felder (Liste); ein Job dieses Namens (Map) bleibt ein Job.
			if !ok || (gitlabReserviert[n] && n != "protected" && n != "geschuetzt") {
				continue
			}
			if strings.HasPrefix(n, ".") {
				vorlagen[n] = m
				continue
			}
			roh[n] = m
		}
		for n, m := range roh {
			aufgeloest, err := aufloesen(m, roh, vorlagen, 0)
			if err != nil {
				return nil, fmt.Errorf("job %s: %v", n, err)
			}
			roh[n] = aufgeloest
		}
	}
	if len(k.Stages) == 0 {
		k.Stages = slices.Clone(standardStufen)
	} else {
		k.Stages = append(append([]string{".pre"}, k.Stages...), ".post")
	}
	for n, m := range roh {
		if !jobName.MatchString(n) {
			return nil, fmt.Errorf("invalid job name %q", n)
		}
		d, err := k.jobAus(n, m, defaults)
		if err != nil {
			return nil, fmt.Errorf("job %s: %v", n, err)
		}
		k.Jobs[n] = d
	}
	return k, k.pruefen()
}

// einbinden löst include auf: Eingebundene Dateien kommen zuerst, die einbindende
// Datei gewinnt (Zuordnungen werden tief gemischt, Listen ersetzt) – wie in GitLab.
func (k *konfig) einbinden(top map[string]any, holen func(string) ([]byte, error), tiefe int, zaehler *int) (map[string]any, error) {
	eintraege := alsRoheListe(top["include"])
	rest := maps.Clone(top)
	delete(rest, "include")
	if len(eintraege) == 0 {
		return rest, nil
	}
	if tiefe >= 5 {
		return nil, fmt.Errorf("include nested too deeply (at most 5 levels)")
	}
	basis := map[string]any{}
	for _, e := range eintraege {
		pfad := ""
		switch x := e.(type) {
		case string:
			if strings.HasPrefix(x, "http://") || strings.HasPrefix(x, "https://") {
				k.Hinweise = append(k.Hinweise, "include remote is not supported: "+x)
				continue
			}
			pfad = x
		case map[string]any:
			if l, ok := x["local"].(string); ok {
				pfad = l
				if x["rules"] != nil || x["inputs"] != nil {
					k.Hinweise = append(k.Hinweise, "include:local with rules/inputs: condition is not evaluated ("+l+")")
				}
			} else {
				for _, art := range []string{"remote", "template", "project", "component"} {
					if x[art] != nil {
						k.Hinweise = append(k.Hinweise, fmt.Sprintf("include %s is not supported (%v)", art, x[art]))
					}
				}
				continue
			}
		default:
			continue
		}
		pfad = strings.TrimPrefix(pfad, "/")
		if pfad == "" || strings.Contains(pfad, "..") || strings.ContainsAny(pfad, "*?[") || !artefaktPfad.MatchString(pfad) {
			return nil, fmt.Errorf("include %q is not allowed (only files from the repo, without .. and wildcards)", pfad)
		}
		if holen == nil {
			return nil, fmt.Errorf("include %q: files cannot be read here", pfad)
		}
		*zaehler++
		k.Dateien = append(k.Dateien, pfad)
		if *zaehler > 20 {
			return nil, fmt.Errorf("more than 20 included files")
		}
		roh, err := holen(pfad)
		if err != nil {
			return nil, fmt.Errorf("include %q is missing in the commit", pfad)
		}
		if len(roh) > 64<<10 {
			return nil, fmt.Errorf("include %q is larger than 64 KB", pfad)
		}
		var teil map[string]any
		if err := yaml.Unmarshal(roh, &teil); err != nil {
			return nil, fmt.Errorf("include %q cannot be parsed: %v", pfad, err)
		}
		teil, err = k.einbinden(teil, holen, tiefe+1, zaehler)
		if err != nil {
			return nil, err
		}
		basis = tiefMischen(basis, teil)
	}
	return tiefMischen(basis, rest), nil
}

// aufloesen setzt extends um: Vorlagen werden tief zusammengeführt, Listen ersetzt.
func aufloesen(m map[string]any, jobs, vorlagen map[string]map[string]any, tiefe int) (map[string]any, error) {
	schritte := 0
	return aufloesenMit(m, jobs, vorlagen, tiefe, map[string]map[string]any{}, &schritte)
}

// aufloesenMit merkt sich aufgelöste Vorlagen (memo) und begrenzt die Arbeit –
// sonst wächst sie mit der Breite der extends-Listen exponentiell.
func aufloesenMit(m map[string]any, jobs, vorlagen map[string]map[string]any, tiefe int, memo map[string]map[string]any, schritte *int) (map[string]any, error) {
	if tiefe > 10 {
		return nil, fmt.Errorf("extends nested too deeply (cycle?)")
	}
	if *schritte++; *schritte > 2000 {
		return nil, fmt.Errorf("extends: too many templates")
	}
	basen := alsListe(m["extends"])
	if len(basen) == 0 {
		return m, nil
	}
	erg := map[string]any{}
	for _, b := range basen {
		v, ok := vorlagen[b]
		if !ok {
			v, ok = jobs[b]
		}
		if !ok {
			return nil, fmt.Errorf("extends: %s does not exist", b)
		}
		fertig, bekannt := memo[b]
		if !bekannt {
			var err error
			if fertig, err = aufloesenMit(v, jobs, vorlagen, tiefe+1, memo, schritte); err != nil {
				return nil, err
			}
			memo[b] = fertig
		}
		erg = tiefMischen(erg, fertig)
	}
	ohne := maps.Clone(m)
	delete(ohne, "extends")
	return tiefMischen(erg, ohne), nil
}

func tiefMischen(a, b map[string]any) map[string]any {
	out := maps.Clone(a)
	if out == nil {
		out = map[string]any{}
	}
	for k, v := range b {
		am, aok := out[k].(map[string]any)
		bm, bok := v.(map[string]any)
		if aok && bok {
			out[k] = tiefMischen(am, bm)
		} else {
			out[k] = v
		}
	}
	return out
}

func (k *konfig) jobAus(name string, m, defaults map[string]any) (*jobDef, error) {
	wert := func(s string) (any, bool) {
		if v, ok := m[s]; ok {
			return v, true
		}
		v, ok := defaults[s]
		return v, ok
	}
	d := &jobDef{Name: name, Stage: "test", When: "on_success", ArtefakteWann: "on_success", Variables: map[string]string{}}
	if v, ok := wert("image"); ok {
		switch x := v.(type) {
		case string:
			d.Image = x
		case map[string]any:
			d.Image, _ = x["name"].(string)
		}
	}
	var vorher, haupt, nachher []string
	if v, ok := wert("before_script"); ok {
		vorher = alsListe(v)
	}
	if v, ok := m["script"]; ok {
		haupt = alsListe(v)
	} else if v, ok := m["run"]; ok {
		haupt = alsListe(v)
	}
	if v, ok := wert("after_script"); ok {
		nachher = alsListe(v)
		k.Hinweise = append(k.Hinweise, fmt.Sprintf("%s: after_script only runs if script passed", name))
	}
	if len(haupt) == 0 && !(m["trigger"] != nil) {
		return nil, fmt.Errorf("script is missing")
	}
	if m["trigger"] != nil {
		return nil, fmt.Errorf("Saga does not support trigger (child pipelines)")
	}
	d.Script = append(append(vorher, haupt...), nachher...)
	if v, ok := m["setup"].(map[string]any); ok {
		d.Setup = &Setup{Files: alsListe(v["files"]), Run: alsListe(v["run"])}
	}
	if v, ok := wert("timeout"); ok {
		t, err := alsSekunden(v)
		if err != nil {
			return nil, err
		}
		d.Timeout = t
	}
	// Netz: .saga.yml schottet ab, wenn nichts steht; GitLab-Jobs erwarten Netz (über den Ausgangs-Proxy).
	d.Netz = k.Format == "gitlab"
	// network (früher netz): das neue Feld gewinnt, wenn beide stehen.
	if v, ok := m["netz"].(bool); ok {
		d.Netz = v
	}
	if v, ok := m["network"].(bool); ok {
		d.Netz = v
	}
	if v, ok := m["stage"].(string); ok {
		d.Stage = v
	}
	if v, ok := m["needs"]; ok {
		d.NeedsGesetzt = true
		for _, x := range alsRoheListe(v) {
			switch y := x.(type) {
			case string:
				d.Needs = append(d.Needs, y)
			case map[string]any:
				if j, ok := y["job"].(string); ok {
					d.Needs = append(d.Needs, j)
				}
				if y["pipeline"] != nil || y["project"] != nil {
					return nil, fmt.Errorf("Saga does not support needs from other pipelines or projects")
				}
			}
		}
	}
	if v, ok := m["dependencies"]; ok {
		d.AbhGesetzt = true
		d.Abhaengig = alsListe(v)
	}
	if v, ok := m["when"].(string); ok {
		d.When = v
	}
	if v, ok := m["allow_failure"]; ok {
		d.AFGesetzt = true
		switch x := v.(type) {
		case bool:
			d.AllowFailure = x
		case map[string]any:
			d.AllowFailure = true // exit_codes: vereinfacht als „darf scheitern“
		}
	}
	if v, ok := m["rules"]; ok {
		for _, x := range alsRoheListe(v) {
			rm, ok := x.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("rules: entry is not a mapping")
			}
			r := regel{Variables: alsVariablen(rm["variables"])}
			r.If, _ = rm["if"].(string)
			r.When, _ = rm["when"].(string)
			if af, ok := rm["allow_failure"].(bool); ok {
				r.AllowFailure = &af
			}
			switch c := rm["changes"].(type) {
			case nil:
			case map[string]any:
				r.Changes = alsListe(c["paths"])
				r.CompareTo, _ = c["compare_to"].(string)
				if r.CompareTo != "" && (strings.HasPrefix(r.CompareTo, "-") || strings.Contains(r.CompareTo, "..") || !refName.MatchString(strings.TrimPrefix(r.CompareTo, "refs/heads/"))) {
					return nil, fmt.Errorf("rules:changes:compare_to %q is invalid", r.CompareTo)
				}
				if len(r.Changes) == 0 {
					return nil, fmt.Errorf("rules:changes needs paths")
				}
			default:
				r.Changes = alsListe(c)
				if len(r.Changes) == 0 {
					return nil, fmt.Errorf("rules:changes is empty")
				}
			}
			switch e := rm["exists"].(type) {
			case nil:
			case map[string]any:
				r.Exists = alsListe(e["paths"])
			default:
				r.Exists = alsListe(e)
			}
			if rm["exists"] != nil && len(r.Exists) == 0 {
				return nil, fmt.Errorf("rules:exists is empty")
			}
			for _, m := range append(slices.Clone(r.Changes), r.Exists...) {
				if err := globGueltig(m); err != nil {
					return nil, fmt.Errorf("%s: rules: %v", name, err)
				}
			}
			if len(r.Changes) > 50 || len(r.Exists) > 50 {
				return nil, fmt.Errorf("rules: at most 50 patterns per changes/exists")
			}
			d.Rules = append(d.Rules, r)
		}
	}
	for feld, ziel := range map[string]*[]string{"only": &d.Only, "except": &d.Except} {
		switch x := m[feld].(type) {
		case nil:
		case map[string]any:
			*ziel = alsListe(x["refs"])
			if x["variables"] != nil || x["changes"] != nil {
				k.Hinweise = append(k.Hinweise, fmt.Sprintf("%s: %s:variables/changes is not evaluated", name, feld))
			}
		default:
			*ziel = alsListe(x)
		}
	}
	maps.Copy(d.Variables, alsVariablen(m["variables"]))
	if v, ok := m["artifacts"].(map[string]any); ok {
		d.Artefakte = alsListe(v["paths"])
		if e, ok := v["expire_in"].(string); ok {
			if strings.TrimSpace(e) == "never" {
				d.ArtefakteFrist = -1
			} else if t, err := alsSekunden(e); err == nil {
				d.ArtefakteFrist = t
			} else {
				return nil, fmt.Errorf("artifacts.expire_in %q cannot be parsed", e)
			}
		}
		if w, ok := v["when"].(string); ok {
			d.ArtefakteWann = w
		}
		for _, p := range d.Artefakte {
			if !artefaktPfad.MatchString(p) || strings.Contains(p, "..") || strings.HasPrefix(p, "/") {
				return nil, fmt.Errorf("artifacts.paths: %q is not allowed (only relative paths of letters, digits, . _ - / *)", p)
			}
		}
		if v["reports"] != nil {
			k.Hinweise = append(k.Hinweise, name+": artifacts:reports is not evaluated")
		}
	}
	if v, ok := wert("tags"); ok {
		d.Tags = alsListe(v)
	}
	switch x := m["environment"].(type) {
	case string:
		d.Umgebung = x
	case map[string]any:
		d.Umgebung, _ = x["name"].(string)
	}
	if v, ok := m["isolation"].(string); ok {
		d.Isolation = v
	}
	if v, ok := wert("services"); ok && v != nil {
		for _, x := range alsRoheListe(v) {
			var dn Dienst
			switch y := x.(type) {
			case string:
				dn.Image = y
			case map[string]any:
				dn.Image, _ = y["name"].(string)
				dn.Alias = alsListe(y["alias"])
				if len(dn.Alias) == 1 && strings.Contains(dn.Alias[0], ",") {
					dn.Alias = strings.Split(dn.Alias[0], ",")
				}
				dn.Command = alsListe(y["command"])
				dn.Entrypoint = alsListe(y["entrypoint"])
				dn.Variablen = alsVariablen(y["variables"])
			}
			if dn.Image == "" {
				return nil, fmt.Errorf("services: entry without name")
			}
			dn.Alias = append(dn.Alias, dienstAlias(dn.Image)...)
			for _, a := range dn.Alias {
				if !geheimNameLocker.MatchString(a) {
					return nil, fmt.Errorf("services: alias %q is invalid", a)
				}
			}
			d.Dienste = append(d.Dienste, dn)
		}
		if len(d.Dienste) > 5 {
			return nil, fmt.Errorf("at most 5 services per job")
		}
	}
	if _, ok := m["cache"]; ok {
		k.Hinweise = append(k.Hinweise, name+": cache is ignored (Saga uses setup)")
	}
	return d, nil
}

var geheimNameLocker = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,62}$`)

var jobName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._:/-]{0,79}$`)

var artefaktPfad = regexp.MustCompile(`^[A-Za-z0-9._/*-]{1,200}$`)

func (k *konfig) pruefen() error {
	if len(k.Jobs) == 0 {
		return fmt.Errorf("no jobs")
	}
	if len(k.Jobs) > maxJobs {
		return fmt.Errorf("%d jobs – at most %d", len(k.Jobs), maxJobs)
	}
	for _, d := range k.Jobs {
		if !slices.Contains(k.Stages, d.Stage) {
			return fmt.Errorf("job %s: stage %q is not listed in stages", d.Name, d.Stage)
		}
		for _, n := range append(slices.Clone(d.Needs), d.Abhaengig...) {
			if k.Jobs[n] == nil {
				return fmt.Errorf("job %s: needs %q, which does not exist", d.Name, n)
			}
		}
		switch d.When {
		case "on_success", "on_failure", "always", "manual", "never":
		case "delayed":
			d.When = "on_success"
			k.Hinweise = append(k.Hinweise, d.Name+": when: delayed runs without delay")
		default:
			return fmt.Errorf("job %s: unknown when %q", d.Name, d.When)
		}
		if d.Isolation != "" && d.Isolation != "vm" && d.Isolation != "container" {
			return fmt.Errorf("job %s: unknown isolation %q (container or vm)", d.Name, d.Isolation)
		}
		if d.Setup != nil && len(d.Setup.Files) > maxSetupDateien {
			return fmt.Errorf("setup.files with %d files – at most %d", len(d.Setup.Files), maxSetupDateien)
		}
	}
	// Kreise in needs
	besucht := map[string]int{}
	var tief func(n string) bool
	tief = func(n string) bool {
		switch besucht[n] {
		case 1:
			return true
		case 2:
			return false
		}
		besucht[n] = 1
		for _, x := range k.Jobs[n].Needs {
			if tief(x) {
				return true
			}
		}
		besucht[n] = 2
		return false
	}
	for n := range k.Jobs {
		if tief(n) {
			return fmt.Errorf("needs form a cycle (at %s)", n)
		}
	}
	return nil
}

// ---------- Auswahl der Jobs für einen Lauf ----------

// laufKontext: woraus der Lauf entsteht – daraus folgen die CI_-Variablen.
type laufKontext struct {
	Repo, Ref, SHA, Quelle string // Quelle: push, merge_train, web, schedule
	Author, Message        string
	Aend                   aenderungen // für rules:changes/exists
}

func (c laufKontext) variablen() map[string]string {
	v := map[string]string{
		"CI": "true", "SAGA": "true", "CI_SERVER_NAME": "Saga",
		"CI_PROJECT_NAME": c.Repo, "CI_PROJECT_PATH": c.Repo,
		"CI_COMMIT_SHA": c.SHA, "CI_COMMIT_SHORT_SHA": short8(c.SHA),
		"CI_COMMIT_REF_NAME": c.Ref, "CI_COMMIT_REF_SLUG": refSlug(c.Ref),
		"CI_DEFAULT_BRANCH": landTarget, "CI_PIPELINE_SOURCE": c.Quelle,
		"CI_COMMIT_AUTHOR": c.Author, "CI_COMMIT_TITLE": c.Message,
		"SAGA_REPO": c.Repo, "SAGA_REF": c.Ref, "SAGA_SHA": c.SHA,
	}
	if tag, ok := strings.CutPrefix(c.Ref, "tags/"); ok {
		v["CI_COMMIT_TAG"] = tag
		v["CI_COMMIT_REF_NAME"] = tag
	} else {
		v["CI_COMMIT_BRANCH"] = c.Ref
	}
	if branch, ok := strings.CutPrefix(c.Ref, "land/"); ok {
		v["CI_MERGE_REQUEST_SOURCE_BRANCH_NAME"] = branch
		v["CI_MERGE_REQUEST_TARGET_BRANCH_NAME"] = landTarget
		v["SAGA_LANDING"] = "1"
		v["SAGA_LANDUNG"] = "1" // alter Name, Übergang
	}
	return v
}

func refSlug(s string) string {
	s = strings.ToLower(s)
	s = regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 63 {
		s = s[:63]
	}
	return s
}

// geplanterJob: ein Job, der in diesem Lauf vorkommt, mit Entscheidung aus rules.
type geplanterJob struct {
	*jobDef
	When         string
	AllowFailure bool
	Env          map[string]string
}

// auswahl bestimmt die Jobs dieses Laufs. Fehler in Ausdrücken landen in hinweise.
func (k *konfig) auswahl(c laufKontext, extra map[string]string) (jobs []geplanterJob, hinweise []string) {
	basis := c.variablen()
	maps.Copy(basis, k.Variables)
	namen := slices.Sorted(maps.Keys(k.Jobs))
	for _, n := range namen {
		d := k.Jobs[n]
		vars := maps.Clone(basis)
		maps.Copy(vars, d.Variables)
		for k, v := range extra { // Variablen des Laufs gehen vor (wie in GitLab) – nur nicht vor Vordefiniertem
			if !gesperrteVariable.MatchString(k) {
				vars[k] = v
			}
		}
		g := geplanterJob{jobDef: d, When: d.When, AllowFailure: d.AllowFailure, Env: vars}
		if d.When == "manual" && !d.AFGesetzt {
			g.AllowFailure = true // wie GitLab: manuelle Jobs halten den Lauf nicht auf
		}
		if len(d.Only) > 0 && !refPasst(d.Only, c) || len(d.Except) > 0 && refPasst(d.Except, c) {
			continue
		}
		if len(d.Rules) > 0 {
			treffer := false
			for _, r := range d.Rules {
				ok := true
				if r.If != "" {
					var err error
					ok, err = werteAus(r.If, vars)
					if err != nil {
						hinweise = append(hinweise, fmt.Sprintf("%s: rules:if %q: %v", n, r.If, err))
						ok = false
					}
				}
				if ok && len(r.Changes) > 0 {
					ok = c.Aend.changesPasst(r)
				}
				if ok && len(r.Exists) > 0 {
					ok = c.Aend.existsPasst(r)
				}
				if !ok {
					continue
				}
				treffer = true
				if r.When != "" {
					g.When = r.When
				} else {
					g.When = "on_success"
				}
				g.AllowFailure = d.AllowFailure && d.AFGesetzt
				if r.AllowFailure != nil {
					g.AllowFailure = *r.AllowFailure
				}
				maps.Copy(g.Env, r.Variables)
				break
			}
			if !treffer {
				continue
			}
		}
		if g.When == "never" {
			continue
		}
		jobs = append(jobs, g)
	}
	return jobs, hinweise
}

func refPasst(liste []string, c laufKontext) bool {
	tag := strings.HasPrefix(c.Ref, "tags/")
	name := strings.TrimPrefix(c.Ref, "tags/")
	for _, e := range liste {
		switch e {
		case "branches":
			if !tag {
				return true
			}
		case "tags":
			if tag {
				return true
			}
		case "merge_requests":
			if c.Quelle == "merge_train" {
				return true
			}
		case "pushes", "web", "schedules", "api", "triggers":
			if map[string]string{"pushes": "push", "web": "web", "schedules": "schedule", "api": "api", "triggers": "trigger"}[e] == c.Quelle {
				return true
			}
		default:
			if len(e) > 2 && strings.HasPrefix(e, "/") && strings.HasSuffix(e, "/") {
				if re, err := regexp.Compile(e[1 : len(e)-1]); err == nil && re.MatchString(name) {
					return true
				}
			} else if e == name {
				return true
			}
		}
	}
	return false
}

// defHash: Fingerabdruck der Jobbeschreibung – ein grüner Job darf nur übernommen
// werden, wenn er genauso definiert war.
func (g geplanterJob) defHash() string {
	b, _ := json.Marshal([]any{g.Image, g.Setup, g.Script, g.Netz, g.Stage, g.Needs, g.Artefakte, g.Tags, g.Isolation, g.Dienste})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

// ---------- Ausdrücke in rules:if ----------

// werteAus wertet GitLab-Ausdrücke aus: $VAR, ${VAR}, "Text", 'Text', /Regex/i,
// null, ==, !=, =~, !~, &&, ||, Klammern.
func werteAus(expr string, vars map[string]string) (bool, error) {
	p := &ausdruck{s: expr, vars: vars}
	v, err := p.oder()
	if err != nil {
		return false, err
	}
	p.leer()
	if p.i < len(p.s) {
		return false, fmt.Errorf("unexpected: %q", p.s[p.i:])
	}
	return v, nil
}

type ausdruck struct {
	s    string
	i    int
	vars map[string]string
}

type operand struct {
	text  string
	null  bool
	regex *regexp.Regexp
}

func (p *ausdruck) leer() {
	for p.i < len(p.s) && (p.s[p.i] == ' ' || p.s[p.i] == '\t' || p.s[p.i] == '\n') {
		p.i++
	}
}

func (p *ausdruck) hat(t string) bool {
	p.leer()
	if strings.HasPrefix(p.s[p.i:], t) {
		p.i += len(t)
		return true
	}
	return false
}

func (p *ausdruck) oder() (bool, error) {
	v, err := p.und()
	if err != nil {
		return false, err
	}
	for p.hat("||") {
		w, err := p.und()
		if err != nil {
			return false, err
		}
		v = v || w
	}
	return v, nil
}

func (p *ausdruck) und() (bool, error) {
	v, err := p.einzeln()
	if err != nil {
		return false, err
	}
	for p.hat("&&") {
		w, err := p.einzeln()
		if err != nil {
			return false, err
		}
		v = v && w
	}
	return v, nil
}

func (p *ausdruck) einzeln() (bool, error) {
	if p.hat("(") {
		v, err := p.oder()
		if err != nil {
			return false, err
		}
		if !p.hat(")") {
			return false, fmt.Errorf("missing closing parenthesis")
		}
		return v, nil
	}
	a, err := p.wert()
	if err != nil {
		return false, err
	}
	for _, op := range []string{"==", "!=", "=~", "!~"} {
		if !p.hat(op) {
			continue
		}
		b, err := p.wert()
		if err != nil {
			return false, err
		}
		switch op {
		case "==", "!=":
			gleich := a.null == b.null && (a.null || a.text == b.text)
			if a.regex != nil || b.regex != nil {
				return false, fmt.Errorf("regex only with =~ or !~")
			}
			return gleich == (op == "=="), nil
		default:
			re := b.regex
			if re == nil && !b.null { // GitLab erlaubt auch eine Variable mit Regex-Text
				t := b.text
				if len(t) > 1 && t[0] == '/' {
					if r, err := regexAus(t); err == nil {
						re = r
					}
				}
			}
			if re == nil {
				return false, fmt.Errorf("no /regex/ to the right of %s", op)
			}
			passt := !a.null && re.MatchString(a.text)
			return passt == (op == "=~"), nil
		}
	}
	return !a.null && a.text != "", nil
}

func (p *ausdruck) wert() (operand, error) {
	p.leer()
	if p.i >= len(p.s) {
		return operand{}, fmt.Errorf("expression ends too early")
	}
	switch c := p.s[p.i]; {
	case c == '$':
		p.i++
		klammer := p.i < len(p.s) && p.s[p.i] == '{'
		if klammer {
			p.i++
		}
		start := p.i
		for p.i < len(p.s) && (p.s[p.i] == '_' || p.s[p.i] >= 'A' && p.s[p.i] <= 'Z' || p.s[p.i] >= 'a' && p.s[p.i] <= 'z' || p.s[p.i] >= '0' && p.s[p.i] <= '9') {
			p.i++
		}
		name := p.s[start:p.i]
		if klammer {
			if p.i >= len(p.s) || p.s[p.i] != '}' {
				return operand{}, fmt.Errorf("missing }")
			}
			p.i++
		}
		if name == "" {
			return operand{}, fmt.Errorf("missing variable name")
		}
		v, ok := p.vars[name]
		return operand{text: v, null: !ok}, nil
	case c == '"' || c == '\'':
		end := strings.IndexByte(p.s[p.i+1:], c)
		if end < 0 {
			return operand{}, fmt.Errorf("unclosed quote")
		}
		t := p.s[p.i+1 : p.i+1+end]
		p.i += end + 2
		return operand{text: t}, nil
	case c == '/':
		end := strings.IndexByte(p.s[p.i+1:], '/')
		for end >= 0 && p.s[p.i+end] == '\\' { // \/ im Muster
			n := strings.IndexByte(p.s[p.i+end+2:], '/')
			if n < 0 {
				end = -1
				break
			}
			end += n + 1
		}
		if end < 0 {
			return operand{}, fmt.Errorf("unclosed regex")
		}
		roh := p.s[p.i : p.i+end+2]
		p.i += end + 2
		for p.i < len(p.s) && strings.IndexByte("imsx", p.s[p.i]) >= 0 {
			roh += string(p.s[p.i])
			p.i++
		}
		re, err := regexAus(roh)
		if err != nil {
			return operand{}, err
		}
		return operand{regex: re}, nil
	case strings.HasPrefix(p.s[p.i:], "null"):
		p.i += 4
		return operand{null: true}, nil
	}
	return operand{}, fmt.Errorf("unexpected: %q", p.s[p.i:])
}

func regexAus(roh string) (*regexp.Regexp, error) {
	ende := strings.LastIndexByte(roh, '/')
	if ende <= 0 {
		return nil, fmt.Errorf("invalid regex")
	}
	muster, flags := roh[1:ende], roh[ende+1:]
	muster = strings.ReplaceAll(muster, `\/`, "/")
	if flags != "" {
		muster = "(?" + flags + ")" + muster
	}
	return regexp.Compile(muster)
}

// ---------- Hilfen für rohe YAML-Werte ----------

func alsRoheListe(v any) []any {
	switch x := v.(type) {
	case []any:
		return x
	case nil:
		return nil
	default:
		return []any{x}
	}
}

func alsListe(v any) []string {
	var out []string
	for _, x := range alsRoheListe(v) {
		switch y := x.(type) {
		case string:
			out = append(out, y)
		case []any: // verschachtelte Listen (Anker in script) werden flach
			out = append(out, alsListe(y)...)
		case nil:
		default:
			out = append(out, fmt.Sprint(y))
		}
	}
	return out
}

func alsVariablen(v any) map[string]string {
	out := map[string]string{}
	m, _ := v.(map[string]any)
	for k, x := range m {
		switch y := x.(type) {
		case map[string]any:
			if w, ok := y["value"]; ok {
				out[k] = fmt.Sprint(w)
			}
		case nil:
			out[k] = ""
		default:
			out[k] = fmt.Sprint(y)
		}
	}
	return out
}

var dauerTeil = regexp.MustCompile(`(\d+)\s*(weeks?|wk|days?|d|hours?|hrs?|h|minutes?|mins?|m|seconds?|secs?|s)\b`)

func alsSekunden(v any) (int, error) {
	switch x := v.(type) {
	case int:
		return x, nil
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
			return n, nil
		}
		gesamt := 0
		for _, m := range dauerTeil.FindAllStringSubmatch(x, -1) {
			n, _ := strconv.Atoi(m[1])
			switch {
			case strings.HasPrefix(m[2], "w"):
				gesamt += n * 7 * 86400
			case strings.HasPrefix(m[2], "d"):
				gesamt += n * 86400
			case m[2][0] == 'h':
				gesamt += n * 3600
			case m[2][0] == 'm':
				gesamt += n * 60
			default:
				gesamt += n
			}
		}
		if gesamt == 0 {
			return 0, fmt.Errorf("timeout %q cannot be parsed", x)
		}
		return gesamt, nil
	}
	return 0, fmt.Errorf("timeout cannot be parsed")
}

// stufenIndex: Position der Stufe in stages.
func (k *konfig) stufenIndex(stage string) int {
	return slices.Index(k.Stages, stage)
}

// sortiereNachStufe ordnet geplante Jobs nach Stufe, dann Name.
func (k *konfig) sortiereNachStufe(js []geplanterJob) {
	sort.SliceStable(js, func(a, b int) bool {
		ia, ib := k.stufenIndex(js[a].Stage), k.stufenIndex(js[b].Stage)
		if ia != ib {
			return ia < ib
		}
		return js[a].Name < js[b].Name
	})
}
