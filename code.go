package main

import (
	"bytes"
	"net/http"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Code im Browser: Dateibaum, Datei, Historie und Blame eines Stands.

// codeRef prüft ref (Branch, Tag oder Commit) und pfad aus der Anfrage.
func (s *Server) codeRef(w http.ResponseWriter, r *http.Request) (repo, rev, pfad string, ok bool) {
	repo, ok = s.repoFromPath(w, r)
	if !ok {
		return
	}
	ref := r.URL.Query().Get("ref")
	if ref == "" {
		ref = landTarget
	}
	pfad = strings.Trim(r.URL.Query().Get("pfad"), "/")
	if pfad != "" && (strings.Contains("/"+pfad+"/", "/../") || strings.HasPrefix(pfad, "-") || strings.ContainsAny(pfad, "\x00\n:") || path.Clean(pfad) != pfad) {
		http.Error(w, "ungültiger Pfad", 400)
		return "", "", "", false
	}
	switch {
	case shaName.MatchString(ref):
		rev = ref
	case refName.MatchString(ref) && !strings.Contains(ref, ".."):
		rev = "refs/heads/" + ref
		if refs(s.repoDir(repo))[rev] == "" {
			if t := strings.TrimSpace(gitOutIn(s.repoDir(repo), "rev-parse", "-q", "--verify", "refs/tags/"+ref)); t != "" {
				rev = "refs/tags/" + ref
			} else {
				http.Error(w, "Branch oder Tag "+ref+" gibt es nicht", 404)
				return "", "", "", false
			}
		}
	default:
		http.Error(w, "ungültige ref", 400)
		return "", "", "", false
	}
	return repo, rev, pfad, true
}

type baumEintrag struct {
	Name    string `json:"name"`
	Pfad    string `json:"pfad"`
	Typ     string `json:"typ"` // datei, ordner, modul
	Groesse int64  `json:"groesse"`
}

func (s *Server) apiBaum(w http.ResponseWriter, r *http.Request) {
	repo, rev, pfad, ok := s.codeRef(w, r)
	if !ok {
		return
	}
	ziel := rev
	if pfad != "" {
		ziel = rev + ":" + pfad
	}
	out, err := exec.Command("git", "-C", s.repoDir(repo), "ls-tree", "-l", "-z", ziel).Output()
	if err != nil {
		http.Error(w, "Ordner gibt es in diesem Stand nicht", 404)
		return
	}
	liste := []baumEintrag{}
	for _, z := range strings.Split(strings.TrimRight(string(out), "\x00"), "\x00") {
		meta, name, ok := strings.Cut(z, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) < 4 {
			continue
		}
		e := baumEintrag{Name: name, Pfad: strings.TrimPrefix(pfad+"/"+name, "/")}
		switch f[1] {
		case "tree":
			e.Typ = "ordner"
		case "commit":
			e.Typ = "modul"
		default:
			e.Typ = "datei"
			e.Groesse, _ = strconv.ParseInt(f[3], 10, 64)
		}
		liste = append(liste, e)
	}
	// Ordner zuerst, dann Dateien, jeweils nach Namen (ls-tree sortiert schon nach Namen).
	sortiert := make([]baumEintrag, 0, len(liste))
	for _, typ := range []string{"ordner", "modul", "datei"} {
		for _, e := range liste {
			if e.Typ == typ {
				sortiert = append(sortiert, e)
			}
		}
	}
	commit := strings.TrimSpace(gitOutIn(s.repoDir(repo), "rev-parse", rev))
	writeJSON(w, map[string]any{"eintraege": sortiert, "commit": commit})
}

const maxDateiAnzeige = 1 << 20

func (s *Server) apiDatei(w http.ResponseWriter, r *http.Request) {
	repo, rev, pfad, ok := s.codeRef(w, r)
	if !ok || pfad == "" {
		if ok {
			http.Error(w, "pfad fehlt", 400)
		}
		return
	}
	dir := s.repoDir(repo)
	groesse, err := exec.Command("git", "-C", dir, "cat-file", "-s", rev+":"+pfad).Output()
	if err != nil {
		http.Error(w, "Datei gibt es in diesem Stand nicht", 404)
		return
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(string(groesse)), 10, 64)
	if r.URL.Query().Get("roh") == "1" {
		inhalt, _ := exec.Command("git", "-C", dir, "cat-file", "blob", rev+":"+pfad).Output()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="`+strings.ReplaceAll(path.Base(pfad), `"`, "")+`"`)
		w.Write(inhalt)
		return
	}
	res := map[string]any{"pfad": pfad, "groesse": n}
	if n > maxDateiAnzeige {
		res["zu_gross"] = true
		writeJSON(w, res)
		return
	}
	inhalt, err := exec.Command("git", "-C", dir, "cat-file", "blob", rev+":"+pfad).Output()
	if err != nil {
		http.Error(w, "Datei nicht lesbar", 500)
		return
	}
	if bytes.IndexByte(inhalt, 0) >= 0 || !utf8.Valid(inhalt) {
		res["binaer"] = true
	} else {
		res["inhalt"] = string(inhalt)
	}
	writeJSON(w, res)
}

func (s *Server) apiHistorie(w http.ResponseWriter, r *http.Request) {
	repo, rev, pfad, ok := s.codeRef(w, r)
	if !ok {
		return
	}
	args := []string{"-C", s.repoDir(repo), "log", "--format=%H%x00%an%x00%aI%x00%s", "-n", "100", "--follow", rev, "--"}
	if pfad == "" {
		args = []string{"-C", s.repoDir(repo), "log", "--format=%H%x00%an%x00%aI%x00%s", "-n", "100", rev}
	} else {
		args = append(args, pfad)
	}
	out, _ := exec.Command("git", args...).Output()
	liste := []commitView{}
	for _, z := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if f := strings.SplitN(z, "\x00", 4); len(f) == 4 {
			liste = append(liste, commitView{SHA: f[0], Author: f[1], Time: f[2], Subject: f[3]})
		}
	}
	writeJSON(w, liste)
}

type blameZeile struct {
	SHA   string `json:"sha"`
	Autor string `json:"autor"`
	Zeit  string `json:"zeit"`
	Titel string `json:"titel"`
	Text  string `json:"text"`
}

func (s *Server) apiBlame(w http.ResponseWriter, r *http.Request) {
	repo, rev, pfad, ok := s.codeRef(w, r)
	if !ok || pfad == "" {
		if ok {
			http.Error(w, "pfad fehlt", 400)
		}
		return
	}
	out, err := exec.Command("git", "-C", s.repoDir(repo), "blame", "--porcelain", rev, "--", pfad).Output()
	if err != nil {
		http.Error(w, "Blame nicht möglich (Datei fehlt oder binär)", 404)
		return
	}
	type info struct{ autor, zeit, titel string }
	bekannt := map[string]*info{}
	var zeilen []blameZeile
	var akt string
	for _, z := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(z, "\t"):
			i := bekannt[akt]
			if i == nil {
				i = &info{}
			}
			zeilen = append(zeilen, blameZeile{SHA: akt, Autor: i.autor, Zeit: i.zeit, Titel: i.titel, Text: z[1:]})
		case len(z) >= 40 && shaName.MatchString(strings.Fields(z)[0]) && len(strings.Fields(z)[0]) == 40:
			akt = strings.Fields(z)[0]
			if bekannt[akt] == nil {
				bekannt[akt] = &info{}
			}
		case strings.HasPrefix(z, "author "):
			bekannt[akt].autor = z[7:]
		case strings.HasPrefix(z, "author-time "):
			bekannt[akt].zeit = z[12:]
		case strings.HasPrefix(z, "summary "):
			bekannt[akt].titel = z[8:]
		}
		if len(zeilen) > 20000 {
			break
		}
	}
	writeJSON(w, zeilen)
}
