package main

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// Die Weboberfläche (React, gebaut mit Vite nach web/dist) steckt im Binary.
// Bauen: cd web && npm ci && npm run build – danach go build.
//
//go:embed all:web/dist
var webDist embed.FS

const webCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; " +
	"font-src 'self'; connect-src 'self'; worker-src 'self' blob:; object-src 'none'; base-uri 'none'; " +
	"form-action 'self'; frame-ancestors 'none'"

// oberflaecheOeffentlich: Seitenhülle und statische Dateien brauchen keine Anmeldung,
// die Daten dahinter schon (die Oberfläche holt sie über /api mit der Sitzung).
func oberflaecheOeffentlich(r *http.Request) bool {
	p := r.URL.Path
	if strings.HasPrefix(p, "/auth/") {
		return true
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	return !strings.HasPrefix(p, "/api/") && !strings.HasPrefix(p, "/git/") && !strings.HasPrefix(p, "/runner/")
}

func oberflaeche() http.Handler {
	dist, _ := fs.Sub(webDist, "web/dist")
	index, err := fs.ReadFile(dist, "index.html")
	if err != nil {
		index = []byte("<!doctype html><meta charset=utf-8><title>Saga</title><p>Die Weboberfläche ist nicht gebaut: " +
			"<code>cd web &amp;&amp; npm ci &amp;&amp; npm run build</code>, danach <code>go build</code>.</p>")
	}
	dateien := http.FileServerFS(dist)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", webCSP)
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), publickey-credentials-get=(self), publickey-credentials-create=(self)")
		p := path.Clean("/" + r.URL.Path)
		if p != "/" && p != "/index.html" {
			if f, err := dist.Open(strings.TrimPrefix(p, "/")); err == nil {
				st, _ := f.Stat()
				f.Close()
				if st != nil && !st.IsDir() {
					if strings.HasPrefix(p, "/assets/") {
						// Dateinamen tragen einen Inhalts-Hash: dürfen lange im Cache bleiben.
						w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					}
					dateien.ServeHTTP(w, r)
					return
				}
			}
			if path.Ext(p) != "" {
				http.NotFound(w, r)
				return
			}
		}
		// Alle Seiten-Adressen bekommen die Hülle; die Oberfläche wählt die Seite selbst.
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(index)
	})
}
