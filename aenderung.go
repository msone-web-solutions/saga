package main

import (
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// rules:changes und rules:exists wie in GitLab.
//
// changes vergleicht die geänderten Dateien des Laufs mit Mustern:
//   - Push auf einen Branch: Unterschied zum Stand vor dem Push
//   - Kandidat im Merge-Train: Unterschied zwischen main und dem Kandidaten
//   - compare_to: Unterschied zwischen dieser Ref und dem Commit des Laufs
//
// Ist der Unterschied unbekannt (neuer Branch, Tag, Zeitplan, Lauf per Hand,
// Lauf auf main nach der Landung), gilt changes als zutreffend – wie in GitLab.
// exists prüft, ob im Commit eine passende Datei liegt.

type aenderungen struct {
	bekannt   bool
	dateien   []string            // geänderte Dateien (bekannt == true)
	vergleich map[string][]string // compare_to-Ref → geänderte Dateien (fehlt: Ref unbekannt)
	baum      []string            // alle Dateien im Commit (für exists)
	// baumUnvollstaendig: zu groß oder nicht lesbar – exists gilt dann als zutreffend
	// (lieber ein Job zu viel als ein still ausgelassener Test).
	baumUnvollstaendig bool
}

// maxBaum: so viele Dateien liest Saga für exists höchstens.
const maxBaum = 200000

// aenderungenFuer liest die Änderungen eines Laufs aus git (ohne s.mu).
// vorher: Vergleichs-Commit (leer oder Nullen: unbekannt).
func (s *Server) aenderungenFuer(repo, sha, vorher string, k *konfig) aenderungen {
	a := aenderungen{vergleich: map[string][]string{}}
	if k == nil {
		return a
	}
	dir := s.repoDir(repo)
	if vorher != "" && strings.Trim(vorher, "0") != "" && shaName.MatchString(vorher) {
		if d, ok := geaenderteDateien(dir, vorher, sha); ok {
			a.bekannt, a.dateien = true, d
		}
	}
	for _, ref := range k.vergleichsRefs() {
		if d, ok := geaenderteDateien(dir, ref, sha); ok {
			a.vergleich[ref] = d
		}
	}
	a.baumDazu(dir, sha, k)
	return a
}

// baumDazu nimmt die Dateien eines Commits in die Liste für exists auf.
func (a *aenderungen) baumDazu(dir, sha string, k *konfig) {
	if k == nil || !k.brauchtBaum() || strings.HasPrefix(sha, "-") {
		return
	}
	out, err := exec.Command("git", "-C", dir, "ls-tree", "-r", "-z", "--name-only", sha).Output()
	if err != nil {
		a.baumUnvollstaendig = true
		return
	}
	for _, f := range strings.Split(string(out), "\x00") {
		if f == "" {
			continue
		}
		if len(a.baum) >= maxBaum {
			a.baumUnvollstaendig = true
			return
		}
		a.baum = append(a.baum, f)
	}
}

// geaenderteDateien: Dateien, die sich zwischen von und bis unterscheiden.
func geaenderteDateien(dir, von, bis string) ([]string, bool) {
	if strings.HasPrefix(von, "-") || strings.HasPrefix(bis, "-") {
		return nil, false
	}
	out, err := exec.Command("git", "-C", dir, "diff", "--name-only", "-z", "--no-renames", von, bis, "--").Output()
	if err != nil {
		return nil, false
	}
	var d []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			d = append(d, f)
		}
	}
	return d, true
}

func (k *konfig) vergleichsRefs() []string {
	var refs []string
	for _, d := range k.Jobs {
		for _, r := range d.Rules {
			if r.CompareTo != "" && !slices.Contains(refs, r.CompareTo) {
				refs = append(refs, r.CompareTo)
			}
		}
	}
	return refs
}

// nutztChanges: Hängt die Auswahl der Jobs von geänderten Dateien ab?
func (k *konfig) nutztChanges() bool {
	for _, d := range k.Jobs {
		for _, r := range d.Rules {
			if len(r.Changes) > 0 {
				return true
			}
		}
	}
	return false
}

func (k *konfig) brauchtBaum() bool {
	for _, d := range k.Jobs {
		for _, r := range d.Rules {
			if len(r.Exists) > 0 {
				return true
			}
		}
	}
	return false
}

// changesPasst: trifft rules:changes für diesen Lauf zu?
func (a aenderungen) changesPasst(r regel) bool {
	dateien, bekannt := a.dateien, a.bekannt
	if r.CompareTo != "" {
		dateien, bekannt = a.vergleich[r.CompareTo]
		if !bekannt {
			return true // Ref gibt es nicht: lieber laufen als still auslassen
		}
	}
	if !bekannt {
		return true
	}
	for _, f := range dateien {
		for _, m := range r.Changes {
			if globPasst(m, f) {
				return true
			}
		}
	}
	return false
}

func (a aenderungen) existsPasst(r regel) bool {
	if a.baumUnvollstaendig {
		return true
	}
	for _, f := range a.baum {
		for _, m := range r.Exists {
			if globPasst(m, f) {
				return true
			}
		}
	}
	return false
}

var globCache sync.Map // Muster → *regexp.Regexp (nil: ungültig)

// globPasst: Dateimuster wie in GitLab (fnmatch mit **, {a,b}, ?, [..]).
// „dir/**/*“ trifft alles unter dir, „*.go“ nur in der obersten Ebene.
func globPasst(muster, pfad string) bool {
	muster = strings.TrimPrefix(muster, "/")
	var re *regexp.Regexp
	if v, ok := globCache.Load(muster); ok {
		re, _ = v.(*regexp.Regexp)
	} else {
		re, _ = regexp.Compile("^" + globRegex(muster) + "$")
		if globZahl.Add(1) < 10000 { // Speicher begrenzen
			globCache.Store(muster, re)
		}
	}
	return re != nil && re.MatchString(pfad)
}

var globZahl atomic.Int64

// globGueltig: Muster beim Einlesen der Pipeline prüfen (statt den Job später still
// auszulassen).
func globGueltig(muster string) error {
	if _, err := regexp.Compile("^" + globRegex(strings.TrimPrefix(muster, "/")) + "$"); err != nil {
		return fmt.Errorf("Muster %q ungültig", muster)
	}
	return nil
}

func globRegex(m string) string {
	var b strings.Builder
	klammer := 0
	for i := 0; i < len(m); i++ {
		c := m[i]
		switch {
		case c == '*' && i+1 < len(m) && m[i+1] == '*':
			i++
			if i+1 < len(m) && m[i+1] == '/' {
				i++
				b.WriteString("(?:.*/)?") // „**/“: beliebig viele Ordner, auch keiner
			} else {
				b.WriteString(".*")
			}
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		case c == '{':
			klammer++
			b.WriteString("(?:")
		case c == '}' && klammer > 0:
			klammer--
			b.WriteString(")")
		case c == ',' && klammer > 0:
			b.WriteString("|")
		case c == '[':
			j := strings.IndexByte(m[i+1:], ']')
			if j < 0 {
				b.WriteString(`\[`)
				continue
			}
			inhalt := m[i+1 : i+1+j]
			if strings.HasPrefix(inhalt, "!") {
				inhalt = "^" + inhalt[1:]
			}
			b.WriteString("[" + strings.ReplaceAll(inhalt, `\`, `\\`) + "]")
			i += j + 1
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	for ; klammer > 0; klammer-- {
		b.WriteString(")")
	}
	return b.String()
}
