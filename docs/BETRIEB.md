# Saga betreiben

Saga ersetzt GitLab samt GitLab CI für interne Teams: Git-Server (HTTP und SSH), Pipelines (Saga CI,
`.saga-ci.yml` in GitLab-CI-Schreibweise), Runner, Merge-Requests, Merge-Train, Umgebungen, Secrets – ein einziges Programm.
Diese Anleitung richtet sich an Admins.

## Aufbau

```
Browser/git ──TLS──▶ Proxy (Caddy/nginx) ──▶ saga server (127.0.0.1:7420, SSH :2222)
                                                │  Daten: /var/lib/saga (Repos, Zustand, Logs, Artefakte)
                                                │  Schlüssel der Secrets: /etc/saga/geheim.key (getrennt!)
                                                ▼
                     saga runner (je Rechner) ── Docker ── Job-Container (abgeschottet)
```

- **Server**: ein Prozess, keine Datenbank. Zustand in `state.json`, Repos als Bare-Repos.
- **Runner**: verbinden sich zum Server, führen Jobs in Containern aus. Normale Runner laufen auf eigenen
  Rechnern; Build-Runner mit Docker-Zugang auf einem eigenen, abgegrenzten Rechner.
- **Netz**: nur im VPN erreichbar. Der Server braucht nach außen nur, was Spiegel, Webhooks und Import
  ansprechen; Runner brauchen Docker Hub (bzw. den Registry-Spiegel).

## Installation (Debian/Ubuntu, systemd)

```bash
tar xzf saga-<version>-linux.tar.gz && cd saga-<version>-linux
sudo ./install.sh                 # Server + Runner auf diesem Rechner
sudo ./install.sh --nur-runner    # weiterer Runner (Server-Adresse und Token danach eintragen)
```

`install.sh` legt die Benutzer `saga` und `saga-runner` an, den Schlüssel `/etc/saga/geheim.key`
(**sofort getrennt sichern** – ohne ihn sind alle Secrets verloren), das Runner-Token und die Units
`saga.service`, `saga-runner.service`, `saga-sicherung.timer`.

Danach in `/etc/systemd/system/saga.service` anpassen und `systemctl daemon-reload && systemctl restart saga`:

| Option | Zweck |
|---|---|
| `-hosts saga.firma.de` | Hostname der Weboberfläche (Schutz gegen DNS-Rebinding) |
| `-ssh :2222` | Git über SSH |
| `-proxy 10.0.0.0/8` | Netze vertrauter Reverse-Proxys (sonst nur 127.0.0.1) |
| `-ldap-url ldaps://…` | Anmeldung über das Firmenverzeichnis (siehe unten) |
| `-artefakte-tage 30` | Standardfrist für Artefakte ohne `expire_in` |
| `-isolation vm` | alle Jobs nur auf Firecracker-Runnern (später) |
| `-smtp mail.firma.de:587 -smtp-von saga@firma.de` | Mail-Benachrichtigungen (STARTTLS Pflicht; `-smtp-benutzer`, `-smtp-pw-datei`); Empfänger je Repo unter „Regeln für main“ |
| `-intern-ziele 10.20.0.0/16` | interne Netze, die Webhooks, Spiegel und Import ansprechen dürfen (z. B. das interne GitLab); alle anderen internen Adressen sind gesperrt |
| `-repo-anlegen admin` | wer per Push ein neues Repo und den ersten Stand von `main` anlegt (Standard admin; `alle` nur am Einzelplatz – schaltet beide Sperren ab) |

Ersten Admin anlegen – der Link gilt 24 Stunden, das Passwort setzt der Admin selbst:

```bash
sudo -u saga saga nutzer neu -data /var/lib/saga -name marcel -admin -adresse https://saga.firma.de
```

### Als Container

```bash
head -c 32 /dev/urandom | base64 > deploy/geheim.key   # getrennt sichern!
SAGA_SSH_ADRESSE=10.8.0.5 docker compose -f deploy/compose.yml up -d   # VPN-Adresse des Rechners
```

Der Container läuft schreibgeschützt ohne Capabilities. Runner gehören nicht in diesen Container.

### TLS-Proxy

Beispiele in `deploy/proxy/` (Caddy, nginx). Wichtig: Pushes bis 500 MB, kein Puffern
(Ereignisstrom, Live-Logs), lange Timeouts. Saga glaubt `X-Forwarded-Proto/-For` nur von 127.0.0.1
oder aus den Netzen in `-proxy`.

## Runner

```bash
saga runner -name bau-1 -slots 4 -token-datei /etc/saga/runner.token   # Standard: abgeschottete Container
saga runner -name ansible-1 -tags ansible -ohne-tags=false             # nur Jobs mit tags: [ansible]
saga runner -name docker-1 -tags docker -docker-socket                 # Image-Bau über den Docker-Socket
saga runner -name dind-1 -tags docker -privilegiert                    # Image-Bau mit docker:dind
```

- Jobs laufen nur in Containern, mit Grenzen (4 GB, 4 CPUs, 2048 Prozesse), ohne Netz – außer
  `netz: true` (GitLab-Format: Standard) über einen Ausgangs-Proxy, der interne Adressen sperrt.
  Der Proxy sperrt außerdem die eigenen öffentlichen Adressen des Runner-Rechners und, mit
  `saga runner -ausgang-sperre 203.0.113.0/24`, weitere Netze (z. B. öffentliche Adressen der Firma).
- **Docker-Zugang** (`-docker-socket`, `-privilegiert`) heißt: der Job beherrscht den Rechner. Solche
  Runner nehmen nur Jobs mit passenden Tags und nur aus Läufen auf `main` und Tags – nie Branches
  oder Kandidaten im Merge-Train (`-auch-branches` hebt das bewusst auf). Eigener Rechner, keine
  anderen Dienste darauf.
- Runner-Token anlegen: `saga token neu -name runner-x -rollen runner -datei /etc/saga/runner.token`.
- **Runner trennen:** Runner, die Branches und Merge-Train-Kandidaten testen, führen Code aus, der noch nicht in `main`
  ist. Sie bekommen ein Token mit `-nur-branches`: Der Server gibt ihnen nie Jobs aus `main` oder von Tags, also keine
  geschützten Secrets. Deploy- und Build-Runner stehen auf eigenen Rechnern mit eigenem Token.
- Meldungen zu einem Job (Log, Ergebnis, Artefakte) nimmt der Server nur von dem Runner an, der ihn bekommen hat. Einen
  Runner-Namen kann nur dasselbe Token wieder verbinden.
- Übersicht im Leitstand unter „Runner“.

## Benutzer und Anmeldung

- **Lokal**: `saga nutzer neu|link|liste|loeschen`. Passwörter ab 12 Zeichen, Passkeys auf der Konto-Seite.
  `loeschen` entzieht auch die persönlichen Tokens des Benutzers.
- **Fehlversuche**: Sperre je Name und Adresse (5), je Adresse (20) und – gegen verteiltes Raten – je Name über
  alle Adressen (50, höchstens 2 Minuten). Niemand kann so ein fremdes Konto länger aussperren; Passkeys gehen immer.
- **LDAP/Active Directory**:
  ```
  -ldap-url ldaps://ldap.firma.de -ldap-basis ou=people,dc=firma,dc=de -ldap-filter "(uid=%s)"
  -ldap-bind-dn cn=saga,ou=dienste,dc=firma,dc=de -ldap-bind-pw-datei /etc/saga/ldap.pw
  -ldap-gruppe cn=entwickler,ou=gruppen,dc=firma,dc=de [-ldap-ca /etc/saga/firma-ca.pem]
  ```
  Active Directory: `-ldap-filter "(sAMAccountName=%s)"`. Nur verschlüsselt (ldaps oder `-ldap-starttls`).
  Beim ersten Anmelden entsteht der Benutzer in Saga; das Passwort prüft immer das Verzeichnis.
  Auch Passkey-Anmeldung, SSH, laufende Sitzungen und persönliche Tokens (`-besitzer`) fragen das Verzeichnis (Ergebnis 5 Minuten gemerkt): Wer dort
  gelöscht oder aus der Gruppe genommen ist, kommt nicht mehr hinein; ist das Verzeichnis nicht erreichbar, auch nicht.
  Active Directory: gesperrte Konten über den Filter ausschließen, z. B.
  `(&(sAMAccountName=%s)(!(userAccountControl:1.2.840.113556.1.4.803:=2)))`.
- **Maschinen** (Agenten, Skripte): Tokens mit Rollen `lesen`, `schreiben`, `runner`, `admin`,
  optional auf Repos beschränkt: `saga token neu -name deploybot -rollen lesen -repos app`.
  `-besitzer` geht nur für bestehende Benutzer (LDAP-Benutzer: einmal anmelden); ein persönliches Token gilt nur,
  solange es seinen Benutzer gibt.
  Tokens mit `schreiben` brauchen entweder `-besitzer <benutzer>` (persönlich: Pushes zählen als die des
  Benutzers) oder `-maschine` (Agent, Skript). Runner-Tokens für Branch-Tests: `-nur-branches`.
  Ältere Schreib-Tokens ohne beides sperren Freigaben auf jedem Branch, auf den sie pushen; beim Start nennt
  Saga sie im Log. Zuordnen: `saga token zuordnen -name <token> -besitzer <benutzer>` bzw. `-maschine`.
- **Neue Repos und der erste Stand von `main`** kommen nur von admin (Push mit admin-Token bzw. SSH-Schlüssel
  eines Admins, oder `saga import`) – der erste Stand von `main` umgeht sonst Merge-Train und Freigaben.
- **SSH**: jeder Benutzer hinterlegt seine Schlüssel auf der Konto-Seite (ed25519 empfohlen, RSA ab 3072 Bit).
- Alle Menschen haben dieselben Rechte (lesen, schreiben); `-admin` darf zusätzlich Webhooks, Spiegel,
  Import und Tokens anlegen, Repos löschen, die Regeln für `main` ändern (Freigaben, nur mit Merge-Request) und
  Variablen für Läufe auf `main` setzen (Lauf per Hand, Zeitplan).
- **Freigaben** zählen nur von Benutzern (im Browser oder mit einem Token mit Besitzer), nie von Maschinen-Tokens,
  und nicht von jemandem, der den Merge-Request eröffnet oder auf seinen Branch gepusht hat.

## Secrets

```bash
saga geheimnis setzen -repo app -name DEPLOY_SSH_KEY -umgebung produktion < id_deploy
saga geheimnis liste -repo app
```

AES-256-GCM in `data/geheimnisse.json`, Schlüssel in `/etc/saga/geheim.key`. Geschützte Secrets bekommen
nur Läufe auf `main` und auf Tags, deren Commit in `main` liegt; mit `-umgebung` nur Jobs dieser `environment`.
Im Log maskiert (wörtlich – wer in `main` schreiben darf, kann ein Secret trotzdem kodiert ausgeben; darum bekommt
ungelandeter Code keine). Ein Tag auf einem Commit außerhalb von `main` läuft ohne Secrets und ohne Docker-Zugang.
Variablen für Läufe per Hand und Zeitpläne: Namen wie `CI_*`, `GIT_*`, `NODE_OPTIONS`, `ANSIBLE_*`, `*_PROXY` sind
gesperrt, auf `main` setzt sie nur admin. Beim Löschen eines Repos gehen seine Secrets, Zeitpläne, Webhooks,
Spiegel und Regeln mit.

## Sicherung und Wiederherstellung

`saga-sicherung.timer` sichert täglich nach `/var/backups/saga` und prüft jede Sicherung sofort.
Für die Kopie außer Haus z. B. restic (verschlüsselt, append-only):

```bash
restic -r sftp:backup@storagebox:/saga backup /var/backups/saga
```

Wiederherstellen (nur in einen leeren Ordner), dann Schlüssel zurück an seinen Platz:

```bash
saga sicherung pruefen -datei saga-2026-11-26-0230.tar.gz
saga sicherung zurueckspielen -datei saga-2026-11-26-0230.tar.gz -data /var/lib/saga-neu
```

Einmal im Monat echt üben: auf einem zweiten Rechner zurückspielen, Server starten, klonen, einen Lauf starten.

## Umzug aus GitLab

```bash
saga import -name app -url https://gitlab.firma.de/gruppe/app.git -token-datei gitlab.token \
            -gitlab https://gitlab.firma.de -projekt gruppe/app
```

Holt alle Branches und Tags, übernimmt die CI-Variablen als Secrets (geschützt, Umgebung), startet
keine Läufe. Die `.gitlab-ci.yml` läuft weitgehend unverändert (am besten in `.saga-ci.yml` umbenennen); was Saga nicht kennt, steht als Hinweis am
ersten Lauf. Während der Umstellung: Spiegel zurück nach GitLab (Leitstand oder API, nur admin).

### Erste Pipeline nach dem Import

Ein importiertes Repo hat meist noch keine `.saga-ci.yml` auf `main`. Die erste Pipeline kommt über einen Branch und
wird von einem Admin gelandet (`saga land` mit admin-Token): Getestet wird dann mit der Pipeline des Branches selbst,
sie muss grün sein. Danach schützt sie `main`: Pipeline-Dateien (`.saga-ci.yml`, `.saga.yml`, `.gitlab-ci.yml` und
ihre `include`s) ändert nur, wer mit admin-Token landet – auch ohne `geschuetzt:` in der Datei. Weitere Pfade (Tests,
Deploy-Skripte) schützt `geschuetzt: [tests/, deploy.sh]` in der Pipeline.

Wer ein admin-Token hat (auch ein Agent), kann bei einem Repo ohne Pipeline Code in einem Schritt landen, getestet nur
mit der eigenen Pipeline. Admin-Tokens deshalb nur an Menschen geben.

Ist die Pipeline auf `main` kaputt (nicht lesbar), lehnt Saga jede Landung ab, auch die eines Admins. Ausweg: auf dem
Server `git -C /var/lib/saga/repos/<repo>.git config saga.direkt true`, Reparatur direkt auf `main` pushen, sofort
wieder `--unset saga.direkt`.

## Webhooks und Spiegel (nur admin)

```bash
curl -X POST -H "Authorization: Bearer $TOKEN" https://saga.firma.de/api/repos/app/anbindung/webhooks \
  -d '{"url":"https://chat.firma.de/hooks/abc","format":"chat","ereignisse":["deploy","land"]}'
curl -X POST -H "Authorization: Bearer $TOKEN" https://saga.firma.de/api/repos/app/anbindung/spiegel \
  -d '{"url":"https://github.com/firma/app.git","token":"…"}'
```

Webhooks sind mit HMAC-SHA256 signiert: `X-Saga-Signatur` = HMAC über `<X-Saga-Zeit>.<Inhalt>` (Schlüssel wird
einmal angezeigt). Empfänger lehnen Zustellungen ab, deren `X-Saga-Zeit` älter als 5 Minuten ist. Mit Token sind
für Spiegel und Import nur `https` und `ssh` erlaubt.
Spiegel schieben `main` und Tags (oder `alle_branches`) nach jeder Landung.

## Überwachung

- Logs: `journalctl -u saga -u saga-runner`. Anmeldungen und Fehlversuche stehen dort mit Adresse.
- Kennzahlen: `GET /api/metrics`, Ereignisse `GET /api/events` (Server-Sent Events).
- Platz: Saga warnt unter 2 GB frei und lehnt Pushes unter 512 MB ab. Artefakte verfallen nach `expire_in`.

## Sicherheit – Prüfliste vor dem Einsatz

- [ ] Nur im VPN erreichbar, Port 7420 nur für den Proxy, SSH-Port nur im VPN
- [ ] TLS mit Firmen-CA oder öffentlichem Zertifikat, HSTS
- [ ] `geheim.key` getrennt gesichert (Tresor), nicht im Backup
- [ ] Festplatten verschlüsselt (LUKS)
- [ ] Build-Runner mit Docker-Zugang auf eigenem Rechner, sonst nichts darauf
- [ ] LDAP nur verschlüsselt, Dienstkonto nur mit Leserechten, Gruppe gesetzt
- [ ] Sicherung täglich, Kopie außer Haus, Wiederherstellung geübt
- [ ] Betriebssystem-Updates automatisch (unattended-upgrades), Saga-Updates mit Neustart
- [ ] Pentest vor dem Livegang

## Updates

Beim Update auf den Stand mit Token-Zuordnung (Ende 11/2026): `journalctl -u saga | grep zugeordnet` zeigt
Schreib-Tokens ohne Zuordnung – jedes mit `saga token zuordnen` nachziehen. Alte Cache-Volumes der
Merge-Train-Kandidaten entfernen: `docker volume ls -q | grep -- '-cache-kand-' | xargs -r docker volume rm`.


Neues Paket entpacken, `install -m 0755 saga-linux-amd64 /usr/local/bin/saga`, `systemctl restart saga saga-runner`.
Laufende Jobs gehen beim Neustart zurück in die Warteschlange; der Zustand wird beim Beenden gespeichert.

## Grenzen (Stand jetzt)

- Ein Server, keine Hochverfügbarkeit. Ausfallplan: Sicherung auf zweitem Rechner zurückspielen
  (Minuten bis wenige Stunden). Aktiv/passiv mit laufender Replikation ist geplant.
- Firecracker (microVM je Job) ist vorbereitet (`-executor firecracker`), aber noch nicht gebaut.
- Aus GitLab nicht unterstützt: `include: remote/project/template`, `cache`, Kind-Pipelines.
