package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Antworten des Servers landen im Terminal: ohne Escape-Sequenzen, eine Zeile, kurz.
func TestAntwortKurz(t *testing.T) {
	if got := antwortKurz([]byte("Fehler\x1b]52;c;Ym9tYg==\x07 \x1b[31mrot\x1b[0m\nzweite Zeile")); strings.ContainsAny(got, "\x1b\x07\n") || got != "Fehler rot zweite Zeile" {
		t.Fatalf("nicht bereinigt: %q", got)
	}
	if got := antwortKurz([]byte(strings.Repeat("ä", 500))); len([]rune(got)) != 201 || !strings.HasSuffix(got, "…") {
		t.Fatalf("nicht gekürzt: %d Zeichen", len([]rune(got)))
	}
}

// Ein Server, der statt JSON eine HTML-Seite mit 200 liefert (alter Server), soll nicht
// bis zum Timeout abgefragt werden.
func TestWarteAbrufHTMLKommtSofort(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("<!doctype html><title>Saga</title>"))
	}))
	defer ts.Close()
	t0 := time.Now()
	body, status, err := warteAbruf("test", func(int) string { return ts.URL }, 20)
	if err != nil || status != 200 || !strings.HasPrefix(string(body), "<!doctype") || time.Since(t0) > 3*time.Second {
		t.Fatalf("bekommen %q %d %v nach %s", body, status, err, time.Since(t0))
	}
}
