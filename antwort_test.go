package main

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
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

// Die Statuszeile kommt vom Server: Steuerzeichen darin dürfen nicht ins Terminal (QA #882).
func TestStatuszeileOhneSteuerzeichen(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			bufio.NewReader(c).ReadString('\n')
			c.Write([]byte("HTTP/1.1 503 X\x1b]52;c;Ym9tYg==\x07Y\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"))
			c.Close()
		}
	}()
	_, _, err = warteAbruf("test", func(int) string { return "http://" + ln.Addr().String() }, 1)
	if err == nil || strings.ContainsAny(err.Error(), "\x1b\x07") || !strings.Contains(err.Error(), "503") {
		t.Fatalf("Fehler mit Statuszeile: %q", err)
	}
}

// saga wait gibt Namen, Status und IDs aus der Antwort nur bereinigt aus (Review #882).
func TestPrintWaitOhneSteuerzeichen(t *testing.T) {
	boese := "x\x1b]52;c;Ym9tYg==\x07\x1b[2J"
	res := &waitResult{
		Pipeline: &Pipeline{Repo: "app" + boese, Ref: "main" + boese, SHA: "abc" + boese, Status: "failed" + boese},
		Jobs:     []waitJob{{Job: &Job{ID: "j1" + boese, Name: "test" + boese, Status: "failed" + boese}, LogTail: "ende"}},
	}
	r, w, _ := os.Pipe()
	alt := os.Stdout
	os.Stdout = w
	printWait(res, "http://127.0.0.1:7420")
	os.Stdout = alt
	w.Close()
	out, _ := io.ReadAll(r)
	if strings.ContainsAny(string(out), "\x1b\x07") || !strings.Contains(string(out), "test") {
		t.Fatalf("Steuerzeichen in der Ausgabe: %q", out)
	}
}

// saga mr liste: Titel und Branch geben Nutzer ein – nur bereinigt ins Terminal (Review #884).
func TestMRListeOhneSteuerzeichen(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"nr":1,"status":"offen","branch":"agent/x\u001b[2J","titel":"Fix\u001b]52;c;Ym9tYg==\u0007 Titel"}]`))
	}))
	defer ts.Close()
	r, w, _ := os.Pipe()
	alt := os.Stdout
	os.Stdout = w
	runMR([]string{"liste", "-server", ts.URL, "-repo", "app"})
	os.Stdout = alt
	w.Close()
	out, _ := io.ReadAll(r)
	if strings.ContainsAny(string(out), "\x1b\x07") || !strings.Contains(string(out), "Titel") {
		t.Fatalf("Steuerzeichen in saga mr liste: %q", out)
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
