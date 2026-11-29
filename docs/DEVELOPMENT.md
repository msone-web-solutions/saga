# Saga – development

Notes for working on the code and on a local single-user setup (macOS). Running on servers: [OPERATIONS.md](OPERATIONS.md),
usage: [USAGE.md](USAGE.md).

## Start

    ./bauen.sh                         # builds web/ (React, Vite) and the Go binary that embeds the UI
    ./saga server                      # http://127.0.0.1:7420
    ./saga runner -name mac -slots 4   # second terminal

As a service (starts at login, restarts after a crash):

    ./dienste.sh install               # then: status | restart (after a new build) | remove
                                       # logs: ~/Library/Logs/saga/

Images for container jobs live under `images/` (e.g. `saga-php-node:8.5` for Laravel with Vite):

    docker build -t saga-php-node:8.5 images/php-node

## Authentication

Tokens with roles `read`, `write`, `runner`, `admin` (delete repos); only the SHA-256 is stored (`data/tokens.json`).

    ./saga token new -name brokkr -roles write -machine   # the token is printed exactly once
    ./saga token new -name x -machine -file ~/.config/saga/token # or written straight to a file (0600)
    ./saga token list
    ./saga token revoke -name brokkr                 # takes effect immediately

Clients use `SAGA_TOKEN` or `~/.config/saga/token`. Git signs in through the credential helper:

    git config --add credential.http://127.0.0.1:7420.helper ""
    git config --add credential.http://127.0.0.1:7420.helper '!/path/to/saga credential'

Unknown host names are rejected (DNS rebinding). Jobs run only in containers: a job without `image` is rejected.

## Web UI

Saga is a single app: the UI (React, sources in `web/`) is embedded in the binary and runs on
the same address as Git and the API, locally https://saga.test (Herd proxy to 127.0.0.1:7420, server with
`-hosts saga.test`). The UI is in English by default; German can be selected on the account page (stored per browser).
People sign in with user name and password or a passkey, machines keep using
tokens. Users are created only on the command line; it prints a one-time link (24 hours) that
the user opens to set their own password:

    ./saga user new -name alice -url https://saga.test    # [-admin] may delete repos
    ./saga user link -name alice -url https://saga.test   # forgot password: new link
    ./saga user list | delete -name alice

Sessions: HttpOnly cookie with SameSite=Strict, 12 hours idle, at most 7 days; a password change
ends all other sessions. Writing requests need the session's CSRF token. After 5 failed attempts
per name or 20 per address, sign-in is locked (1 to 15 min). A browser session may never reach Git or
runner paths. The page sends a strict CSP (own origin only).

Working on the UI: `cd web && npm run dev` (Vite forwards /api and /auth to 127.0.0.1:7420).

## Usage

    git remote add saga http://127.0.0.1:7420/git/<repo>.git
    git push saga main                 # the repo is created on the first push, then main is protected

From then on `main` only gets new states through the merge queue:

    git push saga HEAD:refs/heads/agent/purl && saga land agent/purl
    # 0 landed, 1 red, 5 conflict, 3 timeout, 4/6 rejected

Landings run as a **merge train**: each landing gets a candidate that builds on the one ahead of it
(`main` + A, `main` + A + B, …), up to 8 are tested at the same time. The front one lands via compare-and-swap
as soon as it is green; the ones behind it are already tested by then. If one fails, only it drops out, and the
candidates behind it are rebuilt. Measured: 8 parallel landings with 4 s tests in 8.8 s instead of 31.2 s.

- Tests run with the pipeline from `main` – a branch cannot weaken its tests to land.
  Only someone landing with an admin token can change pipeline files themselves.
- Landing jobs get free runner slots before branch runs.
- Branches under `land/` are reserved; the protection of `main` applies in every spelling.
- Emergency (a pipeline change that `main` itself cannot test): `git -C data/repos/<repo>.git config
  saga.direct true`, push directly, then `--unset` it again immediately.

Wait for the result (for agents: push, wait, fix on red):

    git push saga HEAD && saga wait    # 0 green, 1 red, 2 superseded, 3 timeout, 4 no run
    saga wait -json <sha>              # the same as JSON, options: -repo -timeout -lines

On red, `saga wait` shows the failing lines from the whole log (red tests, diffs,
findings, summary line), the end of the log and the command for the full log.

Old custom format `.saga.yml` (still read; the new format is Saga CI in `.saga-ci.yml`, see below):

    protected: [tests/, deploy.sh]    # optional: can only be landed with an admin token (pipeline files always)
    jobs:
      test:
        image: alpine:3.22   # required: Docker Hub or saga-php/saga-php-node, no custom registries
        setup:               # optional: run once and freeze,
          files: [composer.json, composer.lock]   # the setup step sees only these files
          run:
            - composer install --no-scripts
        run:
          - sh test.sh
        timeout: 600         # optional, seconds; default 30 minutes
        network: true        # optional: the job needs internet (default: isolated)

## Pipelines like GitLab CI

Saga reads the first one that exists of `.saga-ci.yml` (Saga CI), `.saga.yml` (old format) and `.gitlab-ci.yml` (migration).
`.saga-ci.yml` and `.gitlab-ci.yml` use the GitLab CI syntax. Of that, Saga understands:
`stages`, `default`, `extends` (including `.name` templates), `image`, `before_script`/`script`/`after_script`,
`variables`, `needs` (including `needs: []`), `dependencies`, `rules` with `if`/`when`/`allow_failure`/`variables`,
`only`/`except` (refs), `when` (`on_success`, `on_failure`, `always`, `manual`, `never`), `allow_failure`,
`artifacts.paths`/`when`, `tags`, `environment`, `timeout`, `services` (sidecar containers), `include: local`
(nested too). Anything Saga does not know (`include: remote/project/template`, `cache`, `rules:changes`, `trigger` …)
is shown as a note on the run – nothing is silently ignored. Saga's own fields:
`network` (jobs in GitLab syntax have network through the egress proxy, `.saga.yml` jobs do not), `setup`, `isolation: vm`.

Flow: jobs without `needs` wait for all jobs of earlier stages; if one of them is red (without `allow_failure`),
the later ones are skipped. Manual jobs wait with the status "waiting for manual start":

    POST /api/jobs/<id>/start          # manual start (also in the dashboard: open the job → Start)
    POST /api/jobs/<id>/retry          # run a finished job again – this is also how a rollback works

Merge train and main: candidates run with `CI_PIPELINE_SOURCE=merge_train` and `CI_COMMIT_BRANCH=land/<branch>`,
so without deploy jobs that are bound to main via `rules`. After landing, a run on main is created: jobs that were
green in the candidate and are defined the same are taken over (including artifacts); only the jobs for main run.

Environments: every job with `environment` leaves a deploy entry. `GET /api/repos/<repo>/environments`
shows the current state and the latest deploys per environment; in the dashboard this is on the repo page, with
"Roll back" (retries the deploy job of the older state).

Artifacts: `artifacts.paths` are packed in the container after the job (tar.gz, at most 512 MB) and stored;
later jobs get them unpacked before their script (from `needs`, `dependencies` or earlier stages).
Download: `GET /api/jobs/<id>/artifact`.

Secrets (encrypted CI variables) are set only on the command line; the value comes in via stdin:

    ./saga secret set -repo app -name DEPLOY_SSH_KEY -environment production < keyfile
    ./saga secret list -repo app
    ./saga secret delete -repo app -name DEPLOY_SSH_KEY -environment production

AES-256-GCM, key in `~/.config/saga/secret.key` (outside `data/`; `SAGA_SECRET_KEY` sets a
different path). Protected secrets (the default) go only to runs on main and tags – never to branch runs and never
to merge-train candidates, because those run code that has not landed yet. With `-environment` only to jobs with that
`environment`. The runner gets the values for that one attempt only, passes them to the container via the environment
(not the command line) and masks them in the log as `[masked]`.

Sidecar containers (`services`): every job gets its own internal network with its services, reachable under
their alias (`mysql:8.4` → `mysql`, `bitnami/redis` → `bitnami__redis` and `bitnami-redis`, or `alias:`). The
services get the job's variables (without secrets) and no internet. Saga waits until they are running (and "healthy"
if the image has a health check).

Manual runs (GitLab: Run pipeline) and schedules (GitLab: pipeline schedules) start a run for the tip of a
branch, with their own variables; `CI_PIPELINE_SOURCE` is then `web` or `schedule`:

    ./saga run -repo app -ref main -var MODE=full
    ./saga schedule new -repo app -ref main -cron "0 3 * * 1-5" -text "Nightly run" -var MODE=nightly
    ./saga schedule list -repo app
    ./saga schedule delete -id z12

In the dashboard both are on the repo page ("Run pipeline" button, list of schedules).

Building and pushing Docker images – a dedicated build runner with Docker access, like a GitLab Docker runner:

    ./saga runner -name build-1 -tags docker -docker-socket    # jobs get the machine's Docker socket
    ./saga runner -name build-2 -tags docker -privileged       # docker:dind as a privileged sidecar container

Docker access means the job controls the runner machine. That is why such runners only take jobs with matching
`tags` (default `-untagged=false`) and only from runs on main and tags – never branch runs or merge-train
candidates (`-allow-branches` explicitly allows that). Bind such jobs to main via `rules`, otherwise
branch runs wait for a runner that does not exist for them. Example with the socket:

    build-image:
      image: docker:27-cli
      tags: [docker]
      script:
        - docker build -t example/app:$CI_COMMIT_SHORT_SHA .
        - echo "$DOCKERHUB_TOKEN" | docker login -u "$DOCKERHUB_USER" --password-stdin
        - docker push example/app:$CI_COMMIT_SHORT_SHA
      rules: [{ if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH }]

With dind instead of the socket: `services: [docker:27-dind]` and `variables: { DOCKER_HOST: tcp://docker:2375,
DOCKER_TLS_CERTDIR: "" }`. Variables that the docker client reads itself (`DOCKER_*`, `HOME`, `PATH` …) are passed by
the runner only into the container via an env file – they never redirect the runner's own docker call.

Runners with tags and executors:

    ./saga runner -name ansible-1 -tags ansible -untagged=false    # only jobs with tags: [ansible]
    ./saga runner -executor container                               # default; firecracker follows (Linux with KVM)
    ./saga server -isolation vm                                     # all jobs on Firecracker runners only

A job with `tags` runs only on a runner that has all of those tags; `isolation: vm` only on Firecracker runners.

## What Saga does at its core

- Push and pull over HTTP, passed through to `git http-backend`; `core.fsync=all`, reflog without expiry
- A push triggers jobs in the same process; runners hold a persistent connection (no polling)
- Superseded runs on the same branch are canceled
- If a runner fails, its jobs go back into the queue
- Event stream (`/api/events`, `data/events.jsonl`), read API (`/api/state`, `/api/jobs/<id>/log`)
- Live view without controls at `/`: commits per repo and branch with run status, diff, runs, log, events
- Read API for commits: `/api/repos`, `/api/repos/<repo>/commits?ref=`, `/api/repos/<repo>/commits/<sha>`
- Warm sandboxes: the runner keeps pre-started containers per repo and image (`-warm 4`; sleeping containers cost little memory), each used once
- Prepared dependencies: `setup` steps are frozen as an image, keyed by the hash of image, steps and `files`
- Several runners on one machine: container names carry the runner name, each cleans up only its own
- Every job assignment counts as an attempt; reports from an aborted earlier attempt are discarded
- After a crash the server catches up on runs for branch states without a run at startup; an unreadable
  `state.json` is kept instead of overwritten
- Prepared environments clean up after themselves: per job the current and the previous state are kept
- Container jobs run in internal Docker networks with no route to the host and no route to each other:
  `saga-jobs` without any network (containers cannot see each other, `enable_icc=false`); every job with `network: true`
  and every setup step (`setup`) in its own /28 network from 10.231.0.0/16, containing only that job and the
  egress proxy `saga-egress` (images/egress: name filter plus a firewall against private target IPs)
- Cache `/cache`: shared only for landings and main (per repo and runner); branch jobs and setup steps
  get a throwaway cache – a branch cannot slip anything into other runs
- Merge train: conflicts with main are reported right away, even beyond the train depth; a landing without
  a pipeline file or with a deleted one is rejected; the tags `main`, `land/*`, `heads/*` are blocked
- Limits per run: 20 jobs, 20 setup files (50 MB in total), pipeline file 64 KB, push 500 MB
- Outages (Docker gone): requeue after 5/10/20/40 s, at most 5 attempts; a runner without Docker
  disconnects and takes jobs again only once Docker is back; heartbeat: a frozen runner
  is out after 40 s
- `saga land`/`saga wait` keep waiting across a server restart; job output without control characters
- `/api/metrics` shows free disk space; below 2 GB the event stream warns
- The setup step sees only the files from `setup.files` (read from git, no symlinks, at most 20 MB),
  never the rest of the commit's code; the repo is part of the frozen image's key
- Limits per container: 4 GB memory, 4 CPUs, 2,048 processes, no new privileges
- Delete repos with the `admin` role: `curl -X DELETE -H "Authorization: Bearer …" …/api/repos/<repo>` –
  runs, jobs and logs are removed, the repo moves to `data/trash/`
- Time limit per job, so a hanging job does not hold a slot forever
- Load tool: `saga loadtest -server http://127.0.0.1:7421 -minutes 10 -agents 5` against a separate test instance
- The server saves on SIGTERM; the runner retries completion reports; a watchdog marks jobs without a response
  as red after the time limit + 2 min
- Saga tests itself in the `golang:1.27-trixie` container: `go vet`, `go test -race`, `go build`

## What is missing

Firecracker executor, a second node with continuous replication (high availability), test selection in the merge train,
SQLite instead of state.json, `cache` and child pipelines from GitLab.
