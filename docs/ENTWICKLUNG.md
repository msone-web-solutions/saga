# Saga – Entwicklung

Notizen für die Arbeit am Code und am lokalen Einzelplatz (macOS). Betrieb auf Servern: [BETRIEB.md](BETRIEB.md),
Benutzung: [NUTZUNG.md](NUTZUNG.md).

## Starten

    ./bauen.sh                         # baut web/ (React, Vite) und das Go-Binary, das die Oberfläche einbettet
    ./saga server                      # http://127.0.0.1:7420
    ./saga runner -name mac -slots 4   # zweites Terminal

Als Dienst (startet mit der Anmeldung, Neustart nach Absturz):

    ./dienste.sh installieren          # danach: status | neustart (nach neuem Build) | entfernen
                                       # Logs: ~/Library/Logs/saga/

Images für Container-Jobs liegen unter `images/` (z. B. `saga-php-node:8.5` für Laravel mit Vite):

    docker build -t saga-php-node:8.5 images/php-node

## Anmeldung

Tokens mit Rollen `lesen`, `schreiben`, `runner`, `admin` (Repos löschen); abgelegt wird nur der SHA-256 (`data/tokens.json`).

    ./saga token neu -name brokkr -rollen schreiben -maschine   # Token wird genau einmal ausgegeben
    ./saga token neu -name x -maschine -datei ~/.config/saga/token # oder direkt in eine Datei (0600)
    ./saga token liste
    ./saga token entziehen -name brokkr                 # gilt sofort

Clients nehmen `SAGA_TOKEN` oder `~/.config/saga/token`. Git meldet sich über den Credential-Helper an:

    git config --add credential.http://127.0.0.1:7420.helper ""
    git config --add credential.http://127.0.0.1:7420.helper '!/pfad/zu/saga credential'

Fremde Host-Namen werden abgewiesen (DNS-Rebinding). Jobs laufen nur in Containern: ein Job ohne `image` wird abgelehnt.

## Weboberfläche

Saga ist eine einzige App: Die Oberfläche (React, Quellen in `web/`) steckt im Binary und läuft unter
derselben Adresse wie Git und API, lokal https://saga.test (Herd-Proxy auf 127.0.0.1:7420, Server mit
`-hosts saga.test`). Menschen melden sich mit Benutzername und Passwort oder Passkey an, Maschinen weiter
mit Tokens. Benutzer legt nur die Befehlszeile an; sie gibt einen Einmal-Link aus (24 Stunden), mit dem
der Benutzer selbst sein Passwort setzt:

    ./saga nutzer neu -name marcel -adresse https://saga.test   # [-admin] darf Repos löschen
    ./saga nutzer link -name marcel -adresse https://saga.test  # Passwort vergessen: neuer Link
    ./saga nutzer liste | loeschen -name marcel

Sitzungen: HttpOnly-Cookie mit SameSite=Strict, 12 Stunden Leerlauf, höchstens 7 Tage, Passwortwechsel
beendet alle anderen Sitzungen. Schreibende Aufrufe brauchen das CSRF-Token der Sitzung. Ab 5 Fehlversuchen
je Name bzw. 20 je Adresse sperrt die Anmeldung (1 bis 15 min). Eine Browser-Sitzung darf nie an Git- oder
Runner-Pfade. Die Seite schickt eine strenge CSP (nur eigener Ursprung).

Entwickeln an der Oberfläche: `cd web && npm run dev` (Vite leitet /api und /auth an 127.0.0.1:7420 weiter).

## Benutzen

    git remote add saga http://127.0.0.1:7420/git/<repo>.git
    git push saga main                 # Repo entsteht beim ersten Push, danach ist main geschützt

`main` bekommt nur noch Stände über die Merge-Queue:

    git push saga HEAD:refs/heads/agent/purl && saga land agent/purl
    # 0 gelandet, 1 rot, 5 Konflikt, 3 Wartezeit um, 4/6 abgelehnt

Landungen fahren als **Merge-Train**: Jede Landung bekommt einen Kandidaten, der auf dem davor aufbaut
(`main` + A, `main` + A + B, …), bis zu 8 testen gleichzeitig. Der vorderste landet per Compare-and-swap,
sobald er grün ist; die dahinter sind dann schon getestet. Fällt einer durch, fliegt nur er raus, und die
Kandidaten dahinter werden neu gebaut. Gemessen: 8 gleichzeitige Landungen mit 4-s-Tests in 8,8 s statt 31,2 s.

- Getestet wird mit der Pipeline aus `main` – ein Branch kann seine Tests nicht entschärfen, um zu landen.
  Pipeline-Dateien selbst ändert nur, wer mit admin-Token landet.
- Lande-Jobs gehen vor Branch-Läufen an freie Runner-Plätze.
- Branches unter `land/` sind reserviert, der Schutz von `main` gilt in jeder Schreibweise.
- Notfall (eine Pipeline-Änderung, die `main` selbst nicht testen kann): `git -C data/repos/<repo>.git config
  saga.direkt true`, direkt pushen, sofort wieder `--unset`.

Auf das Ergebnis warten (für Agenten: pushen, warten, bei Rot nachbessern):

    git push saga HEAD && saga wait    # 0 grün, 1 rot, 2 überholt, 3 Wartezeit um, 4 kein Lauf
    saga wait -json <sha>              # dasselbe als JSON, Optionen: -repo -timeout -lines

Bei Rot zeigt `saga wait` die Fehlerzeilen aus dem ganzen Log (rote Tests, Abweichungen,
Fundstellen, Summenzeile), das Log-Ende und den Aufruf für das volle Log.

Altes Eigenformat `.saga.yml` (wird weiter gelesen; neu ist Saga CI in `.saga-ci.yml`, siehe unten):

    geschuetzt: [tests/, deploy.sh]   # optional: nur mit admin-Token landbar (Pipeline-Dateien immer)
    jobs:
      test:
        image: alpine:3.22   # Pflicht: Docker Hub oder saga-php/saga-php-node, keine eigenen Registries
        setup:               # optional: einmal ausführen und einfrieren,
          files: [composer.json, composer.lock]   # nur diese Dateien sieht die Vorbereitung
          run:
            - composer install --no-scripts
        run:
          - sh test.sh
        timeout: 600         # optional, Sekunden; Standard 30 Minuten
        netz: true           # optional: Job braucht Internet (Standard: abgeschottet)

## Pipelines wie GitLab CI

Saga liest die erste vorhandene von `.saga-ci.yml` (Saga CI), `.saga.yml` (Altformat) und `.gitlab-ci.yml` (Umzug).
`.saga-ci.yml` und `.gitlab-ci.yml` haben die Schreibweise von GitLab CI. Davon versteht Saga:
`stages`, `default`, `extends` (auch Vorlagen `.name`), `image`, `before_script`/`script`/`after_script`,
`variables`, `needs` (auch `needs: []`), `dependencies`, `rules` mit `if`/`when`/`allow_failure`/`variables`,
`only`/`except` (refs), `when` (`on_success`, `on_failure`, `always`, `manual`, `never`), `allow_failure`,
`artifacts.paths`/`when`, `tags`, `environment`, `timeout`, `services` (Begleit-Container), `include: local`
(auch verschachtelt). Was Saga nicht kennt (`include: remote/project/template`, `cache`, `rules:changes`, `trigger` …),
steht als Hinweis am Lauf – nichts wird still ignoriert. Saga-eigene Felder:
`netz` (Jobs in GitLab-Schreibweise haben Netz über den Ausgangs-Proxy, `.saga.yml`-Jobs nicht), `setup`, `isolation: vm`.

Ablauf: Jobs ohne `needs` warten auf alle Jobs früherer Stufen; ist dort einer rot (ohne `allow_failure`),
werden die späteren übersprungen. Manuelle Jobs warten mit Status „wartet auf Start“:

    POST /api/jobs/<id>/starten        # Start per Hand (auch im Leitstand: Job öffnen → Starten)
    POST /api/jobs/<id>/wiederholen    # fertigen Job neu laufen lassen – so geht auch ein Rollback

Merge-Train und main: Kandidaten laufen mit `CI_PIPELINE_SOURCE=merge_train` und `CI_COMMIT_BRANCH=land/<branch>`,
also ohne Deploy-Jobs, die per `rules` an main hängen. Nach der Landung entsteht ein Lauf auf main: Jobs, die im
Kandidaten grün waren und gleich definiert sind, werden übernommen (samt Artefakten), nur die Jobs für main laufen.

Umgebungen: Jeder Job mit `environment` hinterlässt einen Deploy-Eintrag. `GET /api/repos/<repo>/umgebungen`
zeigt je Umgebung den aktuellen Stand und die letzten Deploys; im Leitstand steht das auf der Repo-Seite, mit
„zurückrollen“ (wiederholt den Deploy-Job des älteren Stands).

Artefakte: `artifacts.paths` werden nach dem Job im Container gepackt (tar.gz, höchstens 512 MB) und gespeichert;
spätere Jobs bekommen sie vor dem Skript ausgepackt (aus `needs`, `dependencies` oder früheren Stufen).
Download: `GET /api/jobs/<id>/artefakt`.

Secrets (verschlüsselte CI-Variablen) setzt nur die Befehlszeile, der Wert kommt über stdin:

    ./saga geheimnis setzen -repo app -name DEPLOY_SSH_KEY -umgebung produktion < schluessel
    ./saga geheimnis liste -repo app
    ./saga geheimnis loeschen -repo app -name DEPLOY_SSH_KEY -umgebung produktion

AES-256-GCM, Schlüssel in `~/.config/saga/geheim.key` (außerhalb von `data/`, `SAGA_GEHEIM_SCHLUESSEL` setzt einen
anderen Pfad). Geschützte Secrets (Standard) bekommen nur Läufe auf main und Tags – nie Branch-Läufe und nie
Kandidaten im Merge-Train, denn dort läuft noch nicht gelandeter Code. Mit `-umgebung` nur Jobs dieser
`environment`. Der Runner bekommt die Werte nur für den einen Versuch, gibt sie über die Umgebung (nicht die
Befehlszeile) an den Container und maskiert sie im Log als `[maskiert]`.

Begleit-Container (`services`): Jeder Job bekommt ein eigenes internes Netz mit seinen Diensten, erreichbar unter
ihrem Alias (`mysql:8.4` → `mysql`, `bitnami/redis` → `bitnami__redis` und `bitnami-redis`, oder `alias:`). Die
Dienste bekommen die Variablen des Jobs (ohne Secrets) und kein Internet. Saga wartet, bis sie laufen (und „healthy“
sind, wenn das Image eine Prüfung hat).

Lauf per Hand (GitLab: Run pipeline) und Zeitpläne (GitLab: Pipeline schedules) starten einen Lauf für die Spitze eines
Branches, mit eigenen Variablen; `CI_PIPELINE_SOURCE` ist dann `web` bzw. `schedule`:

    ./saga lauf -repo app -ref main -var MODUS=voll
    ./saga zeitplan neu -repo app -ref main -cron "0 3 * * 1-5" -text Nachtlauf -var MODUS=nacht
    ./saga zeitplan liste -repo app
    ./saga zeitplan loeschen -id z12

Im Leitstand steht beides auf der Repo-Seite (Knopf „Lauf starten“, Liste der Zeitpläne).

Docker-Images bauen und pushen – ein eigener Build-Runner mit Docker-Zugang, wie ein GitLab-Docker-Runner:

    ./saga runner -name bau-1 -tags docker -docker-socket      # Jobs bekommen den Docker-Socket des Rechners
    ./saga runner -name bau-2 -tags docker -privilegiert       # docker:dind als privilegierter Begleit-Container

Docker-Zugang heißt: der Job beherrscht den Runner-Rechner. Deshalb nehmen solche Runner nur Jobs mit passenden
`tags` (Standard `-ohne-tags=false`) und nur aus Läufen auf main und Tags – nie Branch-Läufe oder Kandidaten im
Merge-Train (`-auch-branches` erlaubt das ausdrücklich). Jobs dafür per `rules` an main binden, sonst warten
Branch-Läufe auf einen Runner, den es für sie nicht gibt. Beispiel mit Socket:

    image-bauen:
      image: docker:27-cli
      tags: [docker]
      script:
        - docker build -t firma/app:$CI_COMMIT_SHORT_SHA .
        - echo "$DOCKERHUB_TOKEN" | docker login -u "$DOCKERHUB_USER" --password-stdin
        - docker push firma/app:$CI_COMMIT_SHORT_SHA
      rules: [{ if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH }]

Mit dind statt Socket: `services: [docker:27-dind]` und `variables: { DOCKER_HOST: tcp://docker:2375,
DOCKER_TLS_CERTDIR: "" }`. Variablen, die der docker-Client selbst liest (`DOCKER_*`, `HOME`, `PATH` …), gibt der
Runner per Env-Datei nur in den Container – sie lenken nie den docker-Aufruf des Runners um.

Runner mit Tags und Ausführung:

    ./saga runner -name ansible-1 -tags ansible -ohne-tags=false   # nur Jobs mit tags: [ansible]
    ./saga runner -executor container                               # Standard; firecracker folgt (Linux mit KVM)
    ./saga server -isolation vm                                     # alle Jobs nur auf Firecracker-Runnern

Ein Job mit `tags` läuft nur auf einem Runner, der alle diese Tags hat; `isolation: vm` nur auf Firecracker-Runnern.

## Was Saga im Kern kann

- Push und Pull über HTTP, durchgereicht an `git http-backend`; `core.fsync=all`, Reflog ohne Ablauf
- Push stößt Jobs im selben Prozess an, Runner hängt an einer Dauerverbindung (kein Polling)
- Überholte Läufe auf demselben Branch werden abgebrochen
- Fällt ein Runner aus, gehen seine Jobs zurück in die Warteschlange
- Ereignisstrom (`/api/events`, `data/events.jsonl`), Lese-API (`/api/state`, `/api/jobs/<id>/log`)
- Live-Anzeige ohne Bedienfunktionen unter `/`: Commits je Repo und Branch mit Lauf-Status, Diff, Läufe, Log, Ereignisse
- Lese-API für Commits: `/api/repos`, `/api/repos/<repo>/commits?ref=`, `/api/repos/<repo>/commits/<sha>`
- Warme Sandboxes: der Runner hält je Repo und Image vorgestartete Container vor (`-warm 4`, schlafende Container kosten kaum Speicher), jeder wird einmal benutzt
- Vorbereitete Abhängigkeiten: `setup`-Schritte werden als Image eingefroren, Schlüssel ist der Hash aus Image, Schritten und `files`
- Mehrere Runner auf einem Rechner: Containernamen tragen den Runner-Namen, jeder räumt nur seine eigenen weg
- Jede Vergabe eines Jobs zählt als Versuch; Meldungen eines abgebrochenen früheren Versuchs werden verworfen
- Nach einem Absturz holt der Server beim Start Läufe für Branch-Stände ohne Lauf nach; eine unlesbare
  `state.json` wird aufgehoben statt überschrieben
- Vorbereitete Umgebungen räumen sich selbst auf: je Job bleiben der aktuelle und der vorige Stand
- Container-Jobs laufen in internen Docker-Netzen ohne Weg zum Rechner und ohne Weg zueinander:
  `saga-jobs` ganz ohne Netz (Container sehen sich nicht, `enable_icc=false`); jeder Job mit `netz: true`
  und jedes Vorbereiten (`setup`) in einem eigenen /28-Netz aus 10.231.0.0/16, darin nur er und der
  Ausgangs-Proxy `saga-ausgang` (images/ausgang: Namensfilter plus Firewall gegen private Ziel-IPs)
- Cache `/cache`: geteilt nur für Landungen und main (je Repo und Runner), Branch-Jobs und Vorbereitung
  bekommen einen Wegwerf-Cache – ein Branch kann fremden Läufen nichts unterschieben
- Merge-Train: Konflikte mit main werden sofort gemeldet, auch hinter der Zugtiefe; eine Landung ohne
  oder mit gelöschter Pipeline-Datei wird abgelehnt; Tags `main`, `land/*`, `heads/*` sind gesperrt
- Grenzen je Lauf: 20 Jobs, 20 Setup-Dateien (zusammen 50 MB), Pipeline-Datei 64 KB, Push 500 MB
- Störung (Docker weg): Neueinreihen nach 5/10/20/40 s, höchstens 5 Versuche; ein Runner ohne Docker
  trennt sich und nimmt erst nach Docker-Rückkehr wieder Jobs an; Herzschlag: ein eingefrorener Runner
  ist nach 40 s raus
- `saga land`/`saga wait` warten nach einem Server-Neustart weiter; Job-Ausgaben ohne Steuerzeichen
- `/api/metrics` zeigt freien Plattenplatz, unter 2 GB warnt der Ereignisstrom
- Das Vorbereiten sieht nur die Dateien aus `setup.files` (aus git gelesen, keine Symlinks, höchstens 20 MB),
  nie den übrigen Code des Commits; das Repo gehört zum Schlüssel des eingefrorenen Images
- Grenzen je Container: 4 GB Speicher, 4 CPUs, 2.048 Prozesse, keine neuen Rechte
- Repos löschen mit Rolle `admin`: `curl -X DELETE -H "Authorization: Bearer …" …/api/repos/<repo>` –
  Läufe, Jobs und Logs werden entfernt, das Repo wandert nach `data/papierkorb/`
- Zeitgrenze je Job, damit ein hängender Job keinen Platz dauerhaft belegt
- Lastwerkzeug: `saga last -server http://127.0.0.1:7421 -minuten 10 -agenten 5` gegen eine eigene Testinstanz
- Server speichert bei SIGTERM; Runner wiederholt Fertig-Meldungen; ein Wächter wertet Jobs ohne Rückmeldung
  nach Zeitgrenze + 2 min als rot
- Saga prüft sich selbst im Container `golang:1.27-trixie`: `go vet`, `go test -race`, `go build`

## Was fehlt

Firecracker-Executor, zweiter Knoten mit laufender Replikation (Hochverfügbarkeit), Testauswahl im Merge-Train,
SQLite statt state.json, `cache` und Kind-Pipelines aus GitLab.
