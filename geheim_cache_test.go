package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// #901: Zwei Schreibvorgänge im selben mtime-Takt (grobe Zeitstempel im Container) dürfen keinen
// Eintrag verlieren. Der Test erzwingt den gleichen Zeitstempel mit os.Chtimes.
func TestGeheimnisseGleicherZeitstempelVerliertNichts(t *testing.T) {
	dir := t.TempDir()
	g := &geheimStore{pfad: filepath.Join(dir, "secrets.json"), schluesselPfad: filepath.Join(dir, "secret.key")}
	k, err := g.schluessel(true)
	if err != nil {
		t.Fatal(err)
	}
	neu := func(name string) geheimEintrag {
		e := geheimEintrag{Repo: "app", Name: name, Geschuetzt: true}
		if err := verschluesseln(k, &e, []byte("wert-"+name)); err != nil {
			t.Fatal(err)
		}
		return e
	}
	fest := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	for _, n := range []string{"A", "B", "C"} {
		if err := g.setzen(neu(n)); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(g.pfad, fest, fest); err != nil {
			t.Fatal(err)
		}
	}
	if l := g.lies(); len(l) != 3 {
		t.Fatalf("nach drei setzen im selben Takt: %d Einträge, erwartet 3: %+v", len(l), l)
	}

	// Löschen im selben Takt: nur das andere Repo bleibt.
	anderes := neu("BLEIBT")
	anderes.Repo = "anderes"
	if err := verschluesseln(k, &anderes, []byte("bleibt")); err != nil {
		t.Fatal(err)
	}
	if err := g.setzen(anderes); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(g.pfad, fest, fest)
	if n, err := g.loescheRepo("app"); err != nil || n != 3 {
		t.Fatalf("loescheRepo: %d %v", n, err)
	}
	os.Chtimes(g.pfad, fest, fest)
	if l := g.lies(); len(l) != 1 || l[0].Repo != "anderes" {
		t.Fatalf("nach dem Löschen: %+v", l)
	}

	// Ein frischer Store (anderer Prozess) liest dasselbe von der Platte.
	g2 := &geheimStore{pfad: g.pfad, schluesselPfad: g.schluesselPfad}
	if l := g2.lies(); len(l) != 1 || l[0].Name != "BLEIBT" {
		t.Fatalf("von der Platte: %+v", l)
	}
}
