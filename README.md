# Munin

Schlanker, Git-kompatibler Server mit eingebauter CI für Agenten-Last. POC, läuft nur lokal
(127.0.0.1, ohne Anmeldung). Karte #791.

## Starten

    go build -o munin .
    ./munin server                      # http://127.0.0.1:7420
    ./munin runner -name mac -slots 4   # zweites Terminal

## Benutzen

    git remote add munin http://127.0.0.1:7420/git/<repo>.git
    git push munin main                 # Repo entsteht beim ersten Push

`.munin.yml` im Repo:

    jobs:
      test:
        image: alpine:3.20   # optional, ohne image läuft der Job direkt auf dem Runner
        run:
          - sh test.sh

## Was der POC kann

- Push und Pull über HTTP, durchgereicht an `git http-backend`; `core.fsync=all`, Reflog ohne Ablauf
- Push stößt Jobs im selben Prozess an, Runner hängt an einer Dauerverbindung (kein Polling)
- Überholte Läufe auf demselben Branch werden abgebrochen
- Fällt ein Runner aus, gehen seine Jobs zurück in die Warteschlange
- Ereignisstrom (`/api/events`, `data/events.jsonl`), Lese-API (`/api/state`, `/api/jobs/<id>/log`)
- Live-Anzeige ohne Bedienfunktionen unter `/`

## Was fehlt

Anmeldung und Tokens, SSH, Branch-Schutz, Merge-Queue, warme Sandboxes, Cache nach Lockfile-Hash,
Testauswahl, zweiter Knoten mit synchroner Kopie, Auslagerung auf die Storage Box, SQLite statt state.json.
