# Saga

Schlanker, Git-kompatibler Server mit eingebauter CI für Agenten-Last. POC, läuft nur lokal
(127.0.0.1, ohne Anmeldung). Karte #791.

## Starten

    go build -o saga .
    ./saga server                      # http://127.0.0.1:7420
    ./saga runner -name mac -slots 4   # zweites Terminal

Als Dienst (startet mit der Anmeldung, Neustart nach Absturz):

    ./dienste.sh installieren          # danach: status | neustart (nach neuem Build) | entfernen
                                       # Logs: ~/Library/Logs/saga/

Images für Container-Jobs liegen unter `images/` (z. B. `saga-php-node:8.5` für Laravel mit Vite):

    docker build -t saga-php-node:8.5 images/php-node

## Benutzen

    git remote add saga http://127.0.0.1:7420/git/<repo>.git
    git push saga main                 # Repo entsteht beim ersten Push

Auf das Ergebnis warten (für Agenten: pushen, warten, bei Rot nachbessern):

    git push saga HEAD && saga wait    # 0 grün, 1 rot, 2 überholt, 3 Wartezeit um, 4 kein Lauf
    saga wait -json <sha>              # dasselbe als JSON, Optionen: -repo -timeout -lines

Bei Rot zeigt `saga wait` die Fehlerzeilen aus dem ganzen Log (rote Tests, Abweichungen,
Fundstellen, Summenzeile), das Log-Ende und den Aufruf für das volle Log.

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
        timeout: 600         # optional, Sekunden; Standard 30 Minuten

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
- Mehrere Runner auf einem Rechner: Containernamen tragen den Runner-Namen, jeder räumt nur seine eigenen weg
- Jede Vergabe eines Jobs zählt als Versuch; Meldungen eines abgebrochenen früheren Versuchs werden verworfen
- Nach einem Absturz holt der Server beim Start Läufe für Branch-Stände ohne Lauf nach; eine unlesbare
  `state.json` wird aufgehoben statt überschrieben
- Vorbereitete Umgebungen räumen sich selbst auf: je Job bleiben der aktuelle und der vorige Stand
- Zeitgrenze je Job, damit ein hängender Job keinen Platz dauerhaft belegt
- Lastwerkzeug: `saga last -server http://127.0.0.1:7421 -minuten 10 -agenten 5` gegen eine eigene Testinstanz
- Saga prüft sich selbst: `.saga.yml` mit `go vet`, `go test`, `go build`

## Was fehlt

Anmeldung und Tokens, SSH, Branch-Schutz, Merge-Queue, Testauswahl, zweiter Knoten mit synchroner Kopie, Auslagerung auf die Storage Box, SQLite statt state.json.
