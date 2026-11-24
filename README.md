# Saga

Schlanker, Git-kompatibler Server mit eingebauter CI für Agenten-Last. POC, läuft nur lokal
(127.0.0.1, ohne Anmeldung). Karte #791.

## Starten

    go build -o saga .
    ./saga server                      # http://127.0.0.1:7420
    ./saga runner -name mac -slots 4   # zweites Terminal

## Benutzen

    git remote add saga http://127.0.0.1:7420/git/<repo>.git
    git push saga main                 # Repo entsteht beim ersten Push

`.saga.yml` im Repo:

    jobs:
      test:
        image: alpine:3.20   # optional, ohne image läuft der Job direkt auf dem Runner
        setup:               # optional: einmal ausführen und einfrieren,
          files: [composer.lock]   # solange diese Dateien gleich bleiben
          run:
            - composer install
        run:
          - sh test.sh

## Was der POC kann

- Push und Pull über HTTP, durchgereicht an `git http-backend`; `core.fsync=all`, Reflog ohne Ablauf
- Push stößt Jobs im selben Prozess an, Runner hängt an einer Dauerverbindung (kein Polling)
- Überholte Läufe auf demselben Branch werden abgebrochen
- Fällt ein Runner aus, gehen seine Jobs zurück in die Warteschlange
- Ereignisstrom (`/api/events`, `data/events.jsonl`), Lese-API (`/api/state`, `/api/jobs/<id>/log`)
- Live-Anzeige ohne Bedienfunktionen unter `/`: Commits je Repo und Branch mit Lauf-Status, Diff, Läufe, Log, Ereignisse
- Lese-API für Commits: `/api/repos`, `/api/repos/<repo>/commits?ref=`, `/api/repos/<repo>/commits/<sha>`
- Warme Sandboxes: der Runner hält je Repo und Image vorgestartete Container vor (`-warm 2`), jeder wird einmal benutzt
- Vorbereitete Abhängigkeiten: `setup`-Schritte werden als Image eingefroren, Schlüssel ist der Hash aus Image, Schritten und `files`
- Saga prüft sich selbst: `.saga.yml` mit `go vet`, `go test`, `go build`

## Was fehlt

Anmeldung und Tokens, SSH, Branch-Schutz, Merge-Queue, Testauswahl, Aufräumen alter vorbereiteter Umgebungen, zweiter Knoten mit synchroner Kopie, Auslagerung auf die Storage Box, SQLite statt state.json.
