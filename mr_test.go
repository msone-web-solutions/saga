package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func anfrage(t *testing.T, methode, url, token, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(methode, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestMergeRequestFreigabeUndLanden(t *testing.T) {
	data := t.TempDir()
	s, _ := newTestServer(t, data)
	// zweites Token für eine Kollegin (Freigabe durch andere)
	anna := neuesToken()
	l, _ := readTokens(data + "/tokens.json")
	admin, bot := neuesToken(), neuesToken()
	// Persönliche Tokens gelten nur, solange es den Benutzer gibt.
	writeNutzer(data+"/nutzer.json", []nutzer{{Name: "anna", Handle: zufall(32), Erstellt: time.Now()}})
	writeTokens(data+"/tokens.json", append(l, tokenEintrag{Name: "anna-token", Rollen: []string{"schreiben"}, Hash: tokenHash(anna), Besitzer: "anna"},
		tokenEintrag{Name: "admin", Rollen: []string{"schreiben", "admin"}, Hash: tokenHash(admin), Maschine: true},
		tokenEintrag{Name: "bot", Rollen: []string{"schreiben"}, Hash: tokenHash(bot), Maschine: true}))
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	neuerRegieRunner(t, ts.URL, "r1", "", nil)

	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	commitFile(t, work, ".gitlab-ci.yml", "test: { image: alpine:3.22, script: echo ok }\n", "Pipeline")
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "main")
	git(t, work, "checkout", "-q", "-b", "agent/f")
	head := commitFile(t, work, "neu.txt", "neu\n", "Neue Datei")
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "agent/f")

	if c, b := anfrage(t, "PUT", ts.URL+"/api/repos/app/einstellungen", admin, `{"freigaben":1,"nur_mit_mr":true}`); c != 200 {
		t.Fatalf("Regeln: %d %s", c, b)
	}
	// Wer nur schreiben darf, schaltet die Regeln nicht ab.
	if c, _ := anfrage(t, "PUT", ts.URL+"/api/repos/app/einstellungen", testToken, `{"freigaben":0,"nur_mit_mr":false}`); c != 403 {
		t.Fatalf("Regeln ohne admin geändert: %d", c)
	}
	if c, b := anfrage(t, "POST", ts.URL+"/api/repos/app/land", testToken, `{"branch":"agent/f"}`); c != 403 || !strings.Contains(b, "Merge-Request") {
		t.Fatalf("Landen ohne MR: %d %s", c, b)
	}
	c, b := anfrage(t, "POST", ts.URL+"/api/repos/app/mrs", testToken, `{"branch":"agent/f","titel":"Neue Datei","text":"bitte prüfen"}`)
	if c != 200 {
		t.Fatalf("MR anlegen: %d %s", c, b)
	}
	if c, _ := anfrage(t, "POST", ts.URL+"/api/repos/app/mrs", testToken, `{"branch":"agent/f","titel":"doppelt"}`); c != 409 {
		t.Fatalf("zweiter offener MR für denselben Branch: %d", c)
	}
	if c, b := anfrage(t, "POST", ts.URL+"/api/repos/app/mrs/1/landen", testToken, `{}`); c != 403 || !strings.Contains(b, "Freigabe") {
		t.Fatalf("Landen ohne Freigabe: %d %s", c, b)
	}
	if c, _ := anfrage(t, "POST", ts.URL+"/api/repos/app/mrs/1/freigeben", testToken, `{}`); c != 403 {
		t.Fatalf("eigene Freigabe erlaubt: %d", c)
	}
	// Ein Maschinen-Token ohne Besitzer ist keine zweite Person.
	if c, _ := anfrage(t, "POST", ts.URL+"/api/repos/app/mrs/1/freigeben", bot, `{}`); c != 403 {
		t.Fatalf("Freigabe durch Maschinen-Token erlaubt: %d", c)
	}
	anfrage(t, "POST", ts.URL+"/api/repos/app/mrs/1/kommentare", anna, `{"text":"sieht gut aus","datei":"neu.txt","zeile":1}`)
	if c, _ := anfrage(t, "POST", ts.URL+"/api/repos/app/mrs/1/freigeben", anna, `{}`); c != 200 {
		t.Fatalf("Freigabe von anna: %d", c)
	}
	var ansicht struct {
		MR struct {
			Kommentare []Kommentar `json:"kommentare"`
		} `json:"mr"`
		Head    string `json:"head"`
		Diff    string `json:"diff"`
		Gueltig int    `json:"freigaben_gueltig"`
		Commits []any  `json:"commits"`
	}
	_, b = anfrage(t, "GET", ts.URL+"/api/repos/app/mrs/1", testToken, "")
	json.Unmarshal([]byte(b), &ansicht)
	if ansicht.Head != head || ansicht.Gueltig != 1 || !strings.Contains(ansicht.Diff, "+neu") || len(ansicht.Commits) != 1 || len(ansicht.MR.Kommentare) != 1 {
		t.Fatalf("Ansicht falsch: %+v", ansicht)
	}
	// Neuer Push: Freigabe gilt nicht mehr.
	commitFile(t, work, "noch.txt", "x\n", "Nachtrag")
	git(t, work, "push", "-q", ts.URL+"/git/app.git", "agent/f")
	if c, b := anfrage(t, "POST", ts.URL+"/api/repos/app/mrs/1/landen", testToken, `{}`); c != 403 {
		t.Fatalf("Landen mit veralteter Freigabe: %d %s", c, b)
	}
	anfrage(t, "POST", ts.URL+"/api/repos/app/mrs/1/freigeben", anna, `{}`)
	if c, b := anfrage(t, "POST", ts.URL+"/api/repos/app/mrs/1/landen", testToken, `{}`); c != 200 {
		t.Fatalf("Landen nach Freigabe: %d %s", c, b)
	}
	warteBis(t, "MR gelandet", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.mrFinden("app", "1").Status == "gelandet"
	})

	// Wer selbst auf den Branch gepusht hat, kann den Merge-Request nicht freigeben –
	// auch wenn ihn jemand anderes eröffnet hat.
	git(t, work, "checkout", "-q", "-b", "agent/g")
	commitFile(t, work, "g.txt", "g\n", "von anna")
	c2 := exec.Command("git", "-C", work, "push", "-q", ts.URL+"/git/app.git", "agent/g")
	c2.Env = append(os.Environ(), gitAuthEnv(anna)...)
	if out, err := c2.CombinedOutput(); err != nil {
		t.Fatalf("Push als anna: %v %s", err, out)
	}
	if c, b := anfrage(t, "POST", ts.URL+"/api/repos/app/mrs", testToken, `{"branch":"agent/g","titel":"G"}`); c != 200 {
		t.Fatalf("zweiter MR: %d %s", c, b)
	}
	if c, _ := anfrage(t, "POST", ts.URL+"/api/repos/app/mrs/2/freigeben", anna, `{}`); c != 403 {
		t.Fatalf("anna gibt eigene Commits frei: %d", c)
	}
}

func TestCodeAnsicht(t *testing.T) {
	s, _ := newTestServer(t, t.TempDir())
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	work := t.TempDir()
	git(t, work, "init", "-q", "-b", "main")
	os.MkdirAll(work+"/src", 0o755)
	commitFile(t, work, "src/a.go", "package a\n\nfunc A() {}\n", "Erste Fassung")
	commitFile(t, work, "src/a.go", "package a\n\nfunc A() { println(1) }\n", "Zweite Fassung")
	git(t, work, "push", "-q", ts.URL+"/git/code.git", "main")

	var baum struct {
		Eintraege []baumEintrag `json:"eintraege"`
	}
	getJSON(t, ts.URL+"/api/repos/code/baum?ref=main", &baum)
	if len(baum.Eintraege) != 1 || baum.Eintraege[0].Typ != "ordner" || baum.Eintraege[0].Pfad != "src" {
		t.Fatalf("Baum: %+v", baum)
	}
	var datei map[string]any
	getJSON(t, ts.URL+"/api/repos/code/datei?ref=main&pfad=src/a.go", &datei)
	if !strings.Contains(datei["inhalt"].(string), "println(1)") {
		t.Fatalf("Datei: %v", datei)
	}
	var hist []commitView
	getJSON(t, ts.URL+"/api/repos/code/historie?ref=main&pfad=src/a.go", &hist)
	if len(hist) != 2 || hist[0].Subject != "Zweite Fassung" {
		t.Fatalf("Historie: %+v", hist)
	}
	var blame []blameZeile
	getJSON(t, ts.URL+"/api/repos/code/blame?ref=main&pfad=src/a.go", &blame)
	if len(blame) != 3 || blame[0].Titel != "Erste Fassung" || blame[2].Titel != "Zweite Fassung" {
		t.Fatalf("Blame: %+v", blame)
	}
	for _, p := range []string{"pfad=../etc/passwd", "pfad=src/../../x", "pfad=-n", "ref=--all", "ref=main&pfad=gibtsnicht"} {
		if c, _ := anfrage(t, "GET", ts.URL+"/api/repos/code/datei?"+p, testToken, ""); c == 200 {
			t.Errorf("%s: 200", p)
		}
	}
}
