# Saga nutzen

## Anmelden

Im Browser `https://saga.firma.de` – mit Firmen-Login (LDAP) oder dem Einrichtungslink vom Admin. Unter
**Konto**: Passkey hinzufügen (Touch ID, Windows Hello, Sicherheitsschlüssel) und SSH-Schlüssel hinterlegen.

## Git

```bash
git clone ssh://git@saga.firma.de:2222/app.git        # mit SSH-Schlüssel
git clone https://saga.firma.de/git/app.git           # mit Token (Agenten, Skripte)
```

`main` ist geschützt: Arbeit kommt auf einen Branch und wird gelandet.

```bash
git switch -c feature/login
git push -u origin feature/login       # startet die Pipeline für den Branch
saga mr neu -repo app                  # Merge-Request (oder im Leitstand)
saga land -repo app feature/login      # oder im Merge-Request „Landen“
```

**Landen** heißt: Saga testet den Branch zusammen mit dem aktuellen `main` (Merge-Train) und schiebt `main`
nur weiter, wenn alles grün ist. Bei einem Konflikt holt `saga land` den neuen `main` herein und nennt die
Dateien. Ist im Repo eine Freigabe vorgeschrieben, braucht der Merge-Request sie von jemand anderem –
für genau den aktuellen Stand (ein neuer Push macht sie ungültig). Freigeben kann nicht, wer den Merge-Request
eröffnet oder auf den Branch gepusht hat; Agenten-Tokens zählen nicht als Freigabe.

## Pipelines

**Saga CI:** Die Pipeline steht in `.saga-ci.yml` im Wurzelordner des Repos. Die Schreibweise ist die von GitLab CI,
dazu kommen Saga-Felder (`setup`, `netz`, `isolation: vm`). Beim Umzug aus GitLab genügt es, `.gitlab-ci.yml` in
`.saga-ci.yml` umzubenennen; solange es keine `.saga-ci.yml` gibt, liest Saga auch `.gitlab-ci.yml`. Die Pipeline auf
`main` ist geschützt: Änderungen daran landet nur ein Admin. Unterstützt:

| GitLab | in Saga |
|---|---|
| `stages`, `needs`, `dependencies`, `when`, `allow_failure` | ja |
| `rules: if/when/variables/changes/exists`, `only`/`except` (refs) | ja – `changes` vergleicht mit dem Stand vor dem Push, im Merge-Train mit dem Stand davor (`main` bzw. dem Vorgänger im Zug), mit `compare_to` mit dieser Ref; unbekannt (neuer Branch, Tag, Zeitplan, per Hand) gilt als zutreffend. `exists` sieht im Merge-Train auch die Dateien aus `main` |
| `image`, `services` (mit `alias`), `script`, `before_script`, `after_script` | ja |
| `variables`, `default`, `extends`, `include: local` | ja |
| `artifacts: paths, when, expire_in` | ja |
| `environment`, `when: manual` | ja, mit Deploy-Historie und Rollback |
| `tags` | wählt den Runner (`docker`, `ansible` …) |
| Zeitpläne, „Run pipeline“ | `saga zeitplan`, `saga lauf`, Knopf im Leitstand |
| `include: remote/project`, `cache`, Kind-Pipelines, `only/except: changes` | nein – Hinweis am Lauf |

Jeder Job bekommt den Code in `/work` samt `.git` mit den letzten 20 Commits (wie GitLab), damit Werkzeuge wie
`gitleaks git` oder `git describe` funktionieren. Mehr Historie: `variables: { GIT_DEPTH: "0" }` (ganz) oder eine
Zahl. Der Startbefehl (ENTRYPOINT) eines Images wird übergangen, wie in GitLab mit `entrypoint: [""]` – fertige
Werkzeug-Images wie `zricethezav/gitleaks` laufen so direkt.

Vordefinierte Variablen wie in GitLab: `CI_COMMIT_SHA`, `CI_COMMIT_SHORT_SHA`, `CI_COMMIT_BRANCH`,
`CI_COMMIT_TAG`, `CI_COMMIT_REF_NAME`, `CI_DEFAULT_BRANCH`, `CI_PIPELINE_SOURCE` (`push`, `merge_train`,
`schedule`, `web`), `CI_PROJECT_NAME`, `CI_JOB_NAME`, `CI_ENVIRONMENT_NAME`.

Typisch:

```yaml
stages: [build, test, deploy]
default:
  image: saga-php-node:8.5
test:
  stage: test
  services: [mysql:8.4]
  variables: { DB_HOST: mysql, MYSQL_ROOT_PASSWORD: test }
  script: [composer install, php artisan test]
image:
  stage: build
  image: docker:27-cli
  tags: [docker]
  script:
    - docker build -t firma/app:$CI_COMMIT_SHORT_SHA .
    - echo "$DOCKERHUB_TOKEN" | docker login -u "$DOCKERHUB_USER" --password-stdin
    - docker push firma/app:$CI_COMMIT_SHORT_SHA
  rules: [{ if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH }]
staging:
  stage: deploy
  tags: [ansible]
  environment: staging
  script: [ansible-playbook deploy.yml -e version=$CI_COMMIT_SHORT_SHA]
  rules: [{ if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH }]
produktion:
  stage: deploy
  tags: [ansible]
  environment: produktion
  needs: [staging]
  script: [ansible-playbook deploy.yml -e version=$CI_COMMIT_SHORT_SHA]
  rules: [{ if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH, when: manual }]
```

Hinweis: Regeln mit `changes`/`exists` steuert der Inhalt des Branches – ein Test, der nur bei bestimmten Dateien
läuft, lässt sich durch Änderungen an diesen Dateien beeinflussen (wie in GitLab). Pflicht-Tests ohne solche Regeln
anlegen.

Deploy-Jobs an `main` binden (wie oben): Kandidaten im Merge-Train und Branches haben weder Secrets
noch Docker-Zugang. Nach dem Landen übernimmt der Lauf auf `main` die grünen Tests aus dem Merge-Train
und führt nur noch die Deploy-Jobs aus.

## Im Leitstand

- **Repo**: Umgebungen mit „zurückrollen“, „Lauf starten“, Zeitpläne, Commits mit Läufen.
- **Code**: Dateien, Historie, Blame.
- **Merge-Requests**: Diff, Commits, Lauf, Diskussion, Freigaben, „Landen“; Regeln für `main`.
- **Mails** (wenn der Admin SMTP eingerichtet hat): an die Empfänger aus den Regeln, wenn `main` rot wird, eine
  Landung abgelehnt wird oder ein Deploy fertig bzw. rot ist.
- **Job**: Log live, „Starten“ (manuelle Jobs), „Wiederholen“, Artefakte herunterladen.
- **Läufe**, **Runner**, **Leitstand** (Kennzahlen, Merge-Queue).

## Für Agenten

```bash
git push saga HEAD:refs/heads/agent/x && saga wait     # 0 grün, 1 rot (mit Fehlerzeilen)
saga land agent/x                                     # 0 gelandet, 5 Konflikt (Dateien und Anleitung)
```
