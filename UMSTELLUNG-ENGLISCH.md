# Switch to English – binding naming spec (temporary, delete after merge)

Goal: everything a user, admin or agent sees or types is English: CLI commands, subcommands, flags, env vars,
Saga CI fields, API paths, JSON fields, webhook payloads, event texts, log markers, error messages, docs.
The web UI is English by default with German as a selectable language. Go identifiers (function/type names)
stay as they are (separate, later). Comments may stay German.

## Compatibility (must)
- Old CLI commands, subcommands and flags keep working for now and print one line to stderr:
  `saga: "<old>" is deprecated, use "<new>"`.
- Old Saga CI fields (`netz`, `geschuetzt`) are still read; new ones win if both are set.
- Persisted files in the data dir (state.json, tokens.json, nutzer.json → users.json, sitzungen.json → sessions.json,
  geheimnisse.json → secrets.json, everything else stored as JSON) are read with the OLD keys too: on load, a generic
  key-renaming step maps old JSON keys to new ones (recursively), then the file is written back with new keys on the next save.
  Old file names are read if the new one does not exist (renamed on first save). Role values `lesen`/`schreiben`
  are normalized to `read`/`write` on load.
- Env vars: new names win, old names still read: `SAGA_GEHEIM_SCHLUESSEL` → `SAGA_SECRET_KEY`.
  Default key file `~/.config/saga/geheim.key` → `~/.config/saga/secret.key` (old path used if only it exists).
  `/etc/saga/geheim.key` → `/etc/saga/secret.key` in deploy files (install.sh: keep using an existing old file).
- The pre-receive hook messages become English; behaviour unchanged (`saga.direkt` git config → `saga.direct`, old still honoured).
- Predefined CI variables stay GitLab-compatible (CI_*). `SAGA_LANDUNG` → `SAGA_LANDING` (set both for now).

## CLI
Commands: server, runner, wait, land, token, `nutzer`→`user`, `geheimnis`→`secret`, `zeitplan`→`schedule`,
`lauf`→`run`, mr, import, `sicherung`→`backup`, credential, `last`→`loadtest`.
Subcommands: `neu`→`new`, `liste`→`list`, `loeschen`→`delete`, `entziehen`→`revoke`, `zuordnen`→`assign`, `link` stays,
`setzen`→`set`, `erstellen`→`create`, `pruefen`→`verify`, `zurueckspielen`→`restore`.
Flags (pattern: translate German words, keep kebab-case):
`-rollen`→`-roles` (values `read,write,runner,admin`), `-datei`→`-file`, `-besitzer`→`-owner`, `-maschine`→`-machine`,
`-nur-branches`→`-branches-only`, `-adresse`→`-url`, `-umgebung`→`-environment`, `-ungeschuetzt`→`-unprotected`,
`-ziel`→`-out`, `-token-datei`→`-token-file`, `-benutzer`→`-user`, `-projekt`→`-project`, `-titel`→`-title`,
`-artefakte-tage`→`-artifact-days`, `-repo-anlegen`→`-create-repos` (values `admin`|`all`, old `alle` accepted),
`-ldap-basis`→`-ldap-base`, `-ldap-gruppe`→`-ldap-group`, `-ldap-bind-pw-datei`→`-ldap-bind-pw-file`,
`-smtp-von`→`-smtp-from`, `-smtp-benutzer`→`-smtp-user`, `-smtp-pw-datei`→`-smtp-pw-file`,
`-intern-ziele`→`-internal-targets`, `-ohne-tags`→`-untagged`, `-privilegiert`→`-privileged`,
`-auch-branches`→`-allow-branches`, `-ausgang-sperre`→`-egress-block`, `-nacharbeit`→`-rework`, `-minuten`→`-minutes`,
`-agenten`→`-agents`, `-zeilen`/`-lines` keep `-lines`. Any other German flag: translate the same way and list it in the PR summary.
Exit codes unchanged.

## Saga CI (`.saga-ci.yml`)
`netz`→`network`, `geschuetzt`→`protected`, `setup` stays (`files`, `run` stay), `isolation` stays.

## API (paths and JSON)
Paths: `/laeufe`→`/pipelines` (POST start run), `/baum`→`/tree`, `/datei`→`/file`, `/historie`→`/history`,
`/umgebungen`→`/environments`, `/anbindung/{art}`→`/integrations/{kind}` (kinds `webhooks`, `mirrors`; old `spiegel`→`mirrors`),
`/api/anbindung/{id}`→`/api/integrations/{id}`, `/einstellungen`→`/settings`, `/zeitplaene`→`/schedules`,
`/api/zeitplaene/{id}`→`/api/schedules/{id}`, `/jobs/{id}/starten`→`/start`, `/wiederholen`→`/retry`,
`/pipelines/{id}/abbrechen`→`/cancel`, `/jobs/{id}/artefakt`→`/artifact`, `/runner/lebt`→`/runner/alive`,
`/runner/jobs/{id}/artefakt`→`/artifact`, `/runner/artefakte/{id}`→`/runner/artifacts/{id}`,
`/mrs/{nr}/{aktion}` actions: `kommentare`→`comments`, `freigeben`→`approve`, `zuruecknehmen`→`unapprove`,
`schliessen`→`close`, `landen`→`land`. Auth: `/auth/anmelden`→`/auth/login`, `/auth/abmelden`→`/auth/logout`,
`/auth/einrichten`→`/auth/setup`, `/auth/ich`→`/auth/me`, `/auth/passwort`→`/auth/password`,
`/auth/passkey/neu/*`→`/auth/passkey/register/*`, `/auth/passkey/anmelden/*`→`/auth/passkey/login/*`.
Old API paths: NOT kept (UI and CLI change together; Saga runs only locally so far). Exception: runner paths keep the old
alias for one release so an old runner can still connect.
JSON fields: translate every German json tag to English snake_case (e.g. `quelle`→`source`, `freigaben`→`approvals`,
`nur_mit_mr`→`mr_required`, `vertraut`→`trusted`, `unvertraut`→`untrusted`, `umgebung`→`environment`, `artefakte`→`artifacts`,
`holen`→`fetch`, `dienste`→`services`, `geheim`→`secrets`, `schein`→`ticket`, `besitzer`→`owner`, `maschine`→`machine`,
`nur_branches`→`branches_only`, `erstellt`→`created`, `geaendert`→`updated`, `autor`→`author`, `titel`→`title`,
`kommentare`→`comments`, `zeile`→`line`, `datei`→`file`, `landung_id`→`landing_id`, `naechster`→`next`, `letzter`→`last`,
`aktiv`→`active`, `von`→`by`, `ereignisse`→`events`, `ziel`→`target`, `hinweise`→`notes`, `stufen`→`stages`,
`dauer_ms`→`duration_ms`, `variablen`→`variables`, `zeitplaene`→`schedules`, `spiegel`→`mirrors`, `pusher` stays).
Keep the ones that are already English. Webhook payload and `X-Saga-*` headers: `X-Saga-Signatur`→`X-Saga-Signature`,
`X-Saga-Ereignis`→`X-Saga-Event`, `X-Saga-Zeit`→`X-Saga-Time`; event names `deploy`, `land`, `push` stay, translate German ones.
Status values: keep `success, failed, running, queued, manual, canceled, skipped, created`; landing statuses
`wartet`→`waiting`, `testet`→`testing`, `gelandet`→`landed`, `rot`→`failed`, `abgelehnt`→`rejected`, `konflikt`→`conflict`;
MR statuses `offen`→`open`, `gelandet`→`landed`, `geschlossen`→`closed`; pipeline source `web`,`push`,`schedule`,`merge_train` stay.
Persisted old status values are mapped on load like keys.

## Texts
All CLI output, error messages, events (`/api/events`, events.jsonl), job log markers (`▸ …`, `■ …`), hook messages,
emails (subject/body) → English. Tone: short and plain.
Web UI: English default; German selectable (per browser, stored in localStorage, switch on the account page next to
appearance; respects `navigator.language` on first visit). All UI strings go through a small i18n helper
(`t('key')`, dictionaries `en`/`de` in `web/src/lib/i18n.ts`). Page routes: `/anmelden`→`/login`, `/einrichten`→`/setup`,
`/konto`→`/account` (old routes redirect). Server texts shown in the UI (events, errors) are English.

## Docs
README.md (already English, update names), docs/BETRIEB.md→docs/OPERATIONS.md, docs/NUTZUNG.md→docs/USAGE.md,
docs/ENTWICKLUNG.md→docs/DEVELOPMENT.md, all English. Update deploy/ (systemd units, install.sh, compose, proxy examples),
dienste.sh and bauen.sh (script names may stay German, their output and flags used inside must match).

## Ownership while working in parallel (worktree ~/MsOne/projects/saga-english, branch `english`)
- Agent GO: all `*.go` (incl. tests), deploy/, dienste.sh, bauen.sh, images/.
- Agent WEB: everything under web/.
- Agent DOCS: README.md, docs/, SECURITY.md, THIRD-PARTY-NOTICES.md.
Nobody commits; the main session integrates, runs tests and commits.
