# Running Saga

Saga replaces GitLab and GitLab CI for internal teams: Git server (HTTP and SSH), pipelines (Saga CI,
`.saga-ci.yml` in GitLab CI syntax), runners, merge requests, merge train, environments and secrets – in a single program.
This guide is for admins.

## Architecture

```
Browser/git ──TLS──▶ Proxy (Caddy/nginx) ──▶ saga server (127.0.0.1:7420, SSH :2222)
                                                │  Data: /var/lib/saga (repos, state, logs, artifacts)
                                                │  Secrets key: /etc/saga/secret.key (kept separately!)
                                                ▼
                     saga runner (per machine) ── Docker ── job containers (isolated)
```

- **Server**: one process, no database. State lives in `state.json`, repos are bare repos.
- **Runners** connect to the server and run jobs in containers. Normal runners run on their own machines;
  build runners with Docker access run on a separate, isolated machine.
- **Network**: reachable only inside the VPN. Outbound, the server only needs what mirrors, webhooks and import
  talk to; runners need Docker Hub (or your registry mirror).

## Installation (Debian/Ubuntu, systemd)

```bash
tar xzf saga-<version>-linux.tar.gz && cd saga-<version>-linux
sudo ./install.sh                 # server + runner on this machine
sudo ./install.sh --runner-only   # an additional runner (set the server URL and token afterwards)
```

`install.sh` creates the users `saga` and `saga-runner`, the key `/etc/saga/secret.key`
(**back it up separately right away** – without it all secrets are lost), the runner token and the units
`saga.service`, `saga-runner.service` and `saga-backup.timer`.

Then adjust `/etc/systemd/system/saga.service` and run `systemctl daemon-reload && systemctl restart saga`:

| Option | Purpose |
|---|---|
| `-hosts saga.example.com` | host name of the web UI (protects against DNS rebinding) |
| `-ssh :2222` | Git over SSH |
| `-proxy 10.0.0.0/8` | networks of trusted reverse proxies (otherwise only 127.0.0.1) |
| `-ldap-url ldaps://…` | sign-in via the company directory (see below) |
| `-artifact-days 30` | default retention for artifacts without `expire_in` |
| `-isolation vm` | run all jobs on Firecracker runners only (later) |
| `-smtp mail.example.com:587 -smtp-from saga@example.com` | email notifications (STARTTLS required; `-smtp-user`, `-smtp-pw-file`); recipients per repo under "Rules for main" |
| `-internal-targets 10.20.0.0/16` | internal networks that webhooks, mirrors and import may reach (e.g. the internal GitLab); all other internal addresses are blocked |
| `-create-repos admin` | who may create a new repo and the first state of `main` by pushing (default `admin`; `all` only for single-user setups – it turns off both protections) |

Create the first admin – the link is valid for 24 hours, the admin sets their own password:

```bash
sudo -u saga saga user new -data /var/lib/saga -name alice -admin -url https://saga.example.com
```

### As a container

```bash
head -c 32 /dev/urandom | base64 > deploy/secret.key   # back it up separately!
SAGA_SSH_ADDRESS=10.8.0.5 docker compose -f deploy/compose.yml up -d   # VPN address of the machine
```

The container runs read-only without capabilities. Runners do not belong in this container.

### TLS proxy

Examples are in `deploy/proxy/` (Caddy, nginx). Important: allow pushes up to 500 MB, no buffering
(event stream, live logs), long timeouts. Saga trusts `X-Forwarded-Proto/-For` only from 127.0.0.1
or from the networks in `-proxy`.

## Runners

```bash
saga runner -name build-1 -slots 4 -token-file /etc/saga/runner.token   # default: isolated containers
saga runner -name ansible-1 -tags ansible -untagged=false              # only jobs with tags: [ansible]
saga runner -name docker-1 -tags docker -docker-socket                 # image builds via the Docker socket
saga runner -name dind-1 -tags docker -privileged                      # image builds with docker:dind
```

- Jobs run only in containers, with limits (4 GB, 4 CPUs, 2048 processes) and without network – unless
  `network: true` (default in GitLab format), which goes through an egress proxy that blocks internal addresses.
  The proxy also blocks the runner machine's own public addresses and, with
  `saga runner -egress-block 203.0.113.0/24`, further networks (e.g. the company's public addresses).
- **Docker access** (`-docker-socket`, `-privileged`) means the job controls the machine. Such runners
  take only jobs with matching tags, and only from runs on `main` and tags – never branches
  or merge-train candidates (`-allow-branches` lifts this on purpose). Use a dedicated machine with no
  other services on it.
- Create a runner token: `saga token new -name runner-x -roles runner -file /etc/saga/runner.token`.
- **Separate your runners:** runners that test branches and merge-train candidates run code that is not in `main`
  yet. Give them a token with `-branches-only`: the server never hands them jobs from `main` or from tags, so they never
  get protected secrets. Deploy and build runners live on their own machines with their own tokens.
- The server accepts reports for a job (log, result, artifacts) only from the runner it assigned the job to.
  Only the same token can reconnect a runner name.
- Overview in the dashboard under "Runners".

## Users and sign-in

- **Local**: `saga user new|link|list|delete`. Passwords need at least 12 characters; passkeys are added on the
  account page. `delete` also revokes the user's personal tokens.
- **Failed attempts**: lockout per name and address (5), per address (20) and – against distributed guessing – per name
  across all addresses (50, at most 2 minutes). Nobody can lock someone else out for longer this way; passkeys always work.
- **LDAP/Active Directory**:
  ```
  -ldap-url ldaps://ldap.example.com -ldap-base ou=people,dc=example,dc=com -ldap-filter "(uid=%s)"
  -ldap-bind-dn cn=saga,ou=services,dc=example,dc=com -ldap-bind-pw-file /etc/saga/ldap.pw
  -ldap-group cn=developers,ou=groups,dc=example,dc=com [-ldap-ca /etc/saga/company-ca.pem]
  ```
  Active Directory: `-ldap-filter "(sAMAccountName=%s)"`. Encrypted only (ldaps or `-ldap-starttls`).
  On first sign-in the user is created in Saga; the password is always checked by the directory.
  Passkey sign-in, SSH, open sessions and personal tokens (`-owner`) also ask the directory (result cached for
  5 minutes): anyone deleted there or removed from the group can no longer get in – and neither can anyone while
  the directory is unreachable.
  Active Directory: exclude disabled accounts in the filter, e.g.
  `(&(sAMAccountName=%s)(!(userAccountControl:1.2.840.113556.1.4.803:=2)))`.
- **Machines** (agents, scripts): tokens with roles `read`, `write`, `runner`, `admin`,
  optionally limited to repos: `saga token new -name deploybot -roles read -repos app`.
  `-owner` works only for existing users (LDAP users: sign in once); a personal token is valid only as long as
  its user exists.
  Tokens with `write` need either `-owner <user>` (personal: pushes count as the user's) or `-machine`
  (agent, script). Runner tokens for branch tests: `-branches-only`.
  Older write tokens with neither block approvals on every branch they push to; Saga lists them in the log at
  startup. Assign them: `saga token assign -name <token> -owner <user>` or `-machine`.
- **New repos and the first state of `main`** come only from admins (push with an admin token or an admin's SSH key,
  or `saga import`) – otherwise the first state of `main` would bypass the merge train and approvals.
- **SSH**: every user adds their keys on the account page (ed25519 recommended, RSA from 3072 bits).
- All people have the same rights (read, write); `-admin` may additionally create webhooks, mirrors,
  imports and tokens, delete repos, change the rules for `main` (approvals, merge request required) and
  set variables for runs on `main` (manual run, schedule).
- **Approvals** count only from users (in the browser or with a token that has an owner), never from machine tokens,
  and not from anyone who opened the merge request or pushed to its branch.

## Secrets

```bash
saga secret set -repo app -name DEPLOY_SSH_KEY -environment production < id_deploy
saga secret list -repo app
```

AES-256-GCM in `data/secrets.json`, key in `/etc/saga/secret.key`. Protected secrets go only to
runs on `main` and on tags whose commit is in `main`; with `-environment` only to jobs with that `environment`.
They are masked in the log (literally – anyone who can write to `main` can still print a secret in encoded form;
that is why code that has not landed gets none). A tag on a commit outside `main` runs without secrets and without
Docker access.
Variables for manual runs and schedules: names such as `CI_*`, `GIT_*`, `NODE_OPTIONS`, `ANSIBLE_*`, `*_PROXY` are
blocked; on `main` only admins can set variables. Deleting a repo also deletes its secrets, schedules, webhooks,
mirrors and rules.

## Backup and restore

`saga-backup.timer` backs up daily to `/var/backups/saga` and verifies every backup right away.
For an off-site copy use e.g. restic (encrypted, append-only):

```bash
restic -r sftp:backup@storagebox:/saga backup /var/backups/saga
```

Restore (only into an empty directory), then put the key back in its place:

```bash
saga backup verify -file saga-2026-11-26-0230.tar.gz
saga backup restore -file saga-2026-11-26-0230.tar.gz -data /var/lib/saga-new
```

Practise for real once a month: restore on a second machine, start the server, clone, start a run.

## Migrating from GitLab

```bash
saga import -name app -url https://gitlab.example.com/group/app.git -token-file gitlab.token \
            -gitlab https://gitlab.example.com -project group/app
```

This fetches all branches and tags, imports the CI variables as secrets (protected, with environment) and starts
no runs. The `.gitlab-ci.yml` mostly runs unchanged (best rename it to `.saga-ci.yml`); anything Saga does not know
is shown as a note on the first run. During the switch: mirror back to GitLab (dashboard or API, admin only).

### First pipeline after the import

An imported repo usually has no `.saga-ci.yml` on `main` yet. The first pipeline comes in on a branch and
is landed by an admin (`saga land` with an admin token): it is then tested with the branch's own pipeline,
which must be green. From then on it protects `main`: pipeline files (`.saga-ci.yml`, `.saga.yml`, `.gitlab-ci.yml` and
their `include`s) can only be changed by someone landing with an admin token – even without `protected:` in the file.
Further paths (tests, deploy scripts) are protected with `protected: [tests/, deploy.sh]` in the pipeline.

Anyone with an admin token (including an agent) can land code in one step on a repo without a pipeline, tested only
with its own pipeline. So give admin tokens to people only.

If the pipeline on `main` is broken (cannot be read), Saga rejects every landing, even an admin's. Way out: on the
server run `git -C /var/lib/saga/repos/<repo>.git config saga.direct true`, push the fix directly to `main`, and
immediately run `--unset saga.direct` again.

## Webhooks and mirrors (admin only)

```bash
curl -X POST -H "Authorization: Bearer $TOKEN" https://saga.example.com/api/repos/app/integrations/webhooks \
  -d '{"url":"https://chat.example.com/hooks/abc","format":"chat","events":["deploy","land"]}'
curl -X POST -H "Authorization: Bearer $TOKEN" https://saga.example.com/api/repos/app/integrations/mirrors \
  -d '{"url":"https://github.com/example/app.git","token":"…"}'
```

Webhooks are signed with HMAC-SHA256: `X-Saga-Signature` = HMAC over `<X-Saga-Time>.<body>` (the key is shown
once). Receivers reject deliveries whose `X-Saga-Time` is older than 5 minutes. With a token, mirrors and import
allow only `https` and `ssh`.
Mirrors push `main` and tags (or `all_branches`) after every landing.

## Monitoring

- Logs: `journalctl -u saga -u saga-runner`. Sign-ins and failed attempts are logged there with the address.
- Metrics: `GET /api/metrics`, events: `GET /api/events` (server-sent events).
- Disk space: Saga warns below 2 GB free and rejects pushes below 512 MB. Artifacts expire after `expire_in`.

## Security checklist before going live

- [ ] Reachable only inside the VPN, port 7420 only for the proxy, SSH port only inside the VPN
- [ ] TLS with a company CA or a public certificate, HSTS
- [ ] `secret.key` backed up separately (vault), not in the backup
- [ ] Disks encrypted (LUKS)
- [ ] Build runners with Docker access on their own machine, nothing else on it
- [ ] LDAP encrypted only, service account read-only, group set
- [ ] Daily backup, off-site copy, restore practised
- [ ] Automatic OS updates (unattended-upgrades), Saga updates with restart
- [ ] Penetration test before going live

## Updates

When updating to the release with token assignment (end of 11/2026): `journalctl -u saga | grep -i 'not assigned'`
shows write tokens without an assignment – fix each with `saga token assign`. Remove old cache volumes of
merge-train candidates: `docker volume ls -q | grep -- '-cache-kand-' | xargs -r docker volume rm`.

Unpack the new package, `install -m 0755 saga-linux-amd64 /usr/local/bin/saga`, `systemctl restart saga saga-runner`.
Running jobs go back into the queue on restart; the state is saved on shutdown.

### Upgrading from earlier (German) names

Earlier releases used German names for commands, options, files and API paths. The English release keeps most of
them working for now:

- **CLI**: old commands, subcommands and options (e.g. `saga nutzer neu`, `saga geheimnis setzen`,
  `-rollen`, `-maschine`) still work and print one line to stderr:
  `saga: "<old>" is deprecated, use "<new>"`. Update your scripts, units and agent prompts; the old names will go away.
- **Saga CI**: the old fields `netz` and `geschuetzt` are still read. If both old and new are set, `network` and
  `protected` win.
- **Stored data**: on first start Saga renames `nutzer.json`, `sitzungen.json` and `geheimnisse.json` to
  `users.json`, `sessions.json` and `secrets.json`, reads old JSON keys, role values `lesen`/`schreiben` and old
  status values, and writes the new names on the next save. Nothing to do by hand – but **take a backup before the
  update: there is no way back without restoring it.** An old `saga` binary must not run on a migrated data
  directory (it would write tokens without roles); rebuild every binary at once, including those in agent containers.
- **Container**: the image sets `SAGA_SECRET_KEY`; pass the key path with that name (`-e SAGA_GEHEIM_SCHLUESSEL=…`
  is ignored there).
- **Secrets key**: if only the old key file exists (`/etc/saga/geheim.key`, `~/.config/saga/geheim.key`), Saga keeps
  using it; `install.sh` does not replace it. `SAGA_GEHEIM_SCHLUESSEL` is still read; `SAGA_SECRET_KEY` wins if both
  are set. `git config saga.direkt` is still honoured next to `saga.direct`.
- **Egress proxy**: the new runner renames its proxy container from `saga-ausgang` to `saga-egress` and removes the
  old one. Do not keep an old runner on the same machine after updating one there – it would lose its proxy.
- **Order**: update the server first, then runners and other clients. Runners keep the old paths for one release, so
  an old runner can still connect to a new server – not the other way round.
- **API**: the old German API paths (e.g. `/laeufe`, `/anbindung/…`, `/auth/anmelden`) are gone. Update scripts
  and webhook receivers that call the API or check `X-Saga-Signatur`/`X-Saga-Zeit` (now `X-Saga-Signature`,
  `X-Saga-Time`, `X-Saga-Event`). The webhook body now has the fields `event` and `time` (formerly `ereignis`, `zeit`).

## Limits (current state)

- One server, no high availability. Fallback plan: restore the backup on a second machine
  (minutes to a few hours). Active/passive with continuous replication is planned.
- Firecracker (a microVM per job) is prepared (`-executor firecracker`) but not built yet.
- Not supported from GitLab: `include: remote/project/template`, `cache`, child pipelines.
