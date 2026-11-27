package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Tokens über die API (nur admin): Runner registrieren und Maschinen-Zugänge anlegen,
// ohne auf dem Server-Rechner die Befehlszeile zu brauchen. Das Token sieht man nur
// in der Antwort auf das Anlegen.

func (s *Server) apiTokens(w http.ResponseWriter, r *http.Request) {
	if !hatRolle(r, "admin") {
		http.Error(w, "nur mit Rolle admin", http.StatusForbidden)
		return
	}
	s.tokens.mu.Lock()
	defer s.tokens.mu.Unlock()
	list, err := readTokens(s.tokens.path)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	switch r.Method {
	case http.MethodGet:
		type sicht struct {
			Name        string    `json:"name"`
			Rollen      []string  `json:"rollen"`
			Repos       []string  `json:"repos,omitempty"`
			Erstellt    time.Time `json:"erstellt"`
			Besitzer    string    `json:"besitzer,omitempty"`
			NurBranches bool      `json:"nur_branches,omitempty"`
			Maschine    bool      `json:"maschine,omitempty"`
		}
		out := []sicht{}
		for _, e := range list {
			out = append(out, sicht{e.Name, e.Rollen, e.Repos, e.Erstellt, e.Besitzer, e.NurBranches, e.Maschine})
		}
		writeJSON(w, out)
	case http.MethodPost:
		var in struct {
			Name        string   `json:"name"`
			Rollen      []string `json:"rollen"`
			Repos       []string `json:"repos"`
			Besitzer    string   `json:"besitzer"`
			NurBranches bool     `json:"nur_branches"`
			Maschine    bool     `json:"maschine"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil || !repoName.MatchString(in.Name) || len(in.Rollen) == 0 || (in.Besitzer != "" && !repoName.MatchString(in.Besitzer)) {
			http.Error(w, "name und rollen nötig", 422)
			return
		}
		if in.Besitzer != "" && (s.konten == nil || !func() bool { _, da := s.konten.nutzer.lies(in.Besitzer); return da }()) {
			http.Error(w, "Benutzer "+in.Besitzer+" gibt es nicht", 422)
			return
		}
		if slices.Contains(in.Rollen, "schreiben") && (in.Besitzer == "") == !in.Maschine {
			http.Error(w, "Token mit Rolle schreiben: entweder besitzer (persönliches Token) oder maschine: true", 422)
			return
		}
		for _, ro := range in.Rollen {
			if !slices.Contains(rollen, ro) {
				http.Error(w, "unbekannte Rolle "+ro, 422)
				return
			}
		}
		for _, rp := range in.Repos {
			if !repoName.MatchString(rp) {
				http.Error(w, "ungültiges Repo "+rp, 422)
				return
			}
		}
		if slices.ContainsFunc(list, func(e tokenEintrag) bool { return e.Name == in.Name }) {
			http.Error(w, "Token "+in.Name+" gibt es schon – erst entziehen", 409)
			return
		}
		tok := neuesToken()
		list = append(list, tokenEintrag{Name: in.Name, Rollen: in.Rollen, Repos: in.Repos, Hash: tokenHash(tok), Erstellt: time.Now().UTC(),
			Besitzer: in.Besitzer, NurBranches: in.NurBranches, Maschine: in.Maschine})
		if err := writeTokens(s.tokens.path, list); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		s.mu.Lock()
		s.publish("betrieb", "", fmt.Sprintf("%s legt Token %s an (%s)", wer(r), in.Name, strings.Join(in.Rollen, ", ")))
		s.mu.Unlock()
		writeJSON(w, map[string]string{"name": in.Name, "token": tok})
	case http.MethodDelete:
		name := r.URL.Query().Get("name")
		n := len(list)
		list = slices.DeleteFunc(list, func(e tokenEintrag) bool { return e.Name == name })
		if len(list) == n {
			http.NotFound(w, r)
			return
		}
		if err := writeTokens(s.tokens.path, list); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		s.mu.Lock()
		s.publish("betrieb", "", fmt.Sprintf("%s entzieht Token %s", wer(r), name))
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}
}
