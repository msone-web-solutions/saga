<p align="center"><img src="logo/saga-icon-180.png" width="96" alt="Saga logo"></p>

# Saga

**A self-hosted Git server with built-in CI and a merge train, in a single Go binary.**
Saga CI speaks the GitLab CI syntax, so your existing pipelines run as they are. Saga keeps `main` green by testing every change against the current
`main` before it lands, and is built for teams where AI coding agents push many changes in parallel.

> **Status: early.** Saga is in daily use at [msone](https://msone.cloud) with AI agents and has been through
> security audits and red-team testing (see [Security](#security)). It runs on a single server today;
> high availability and Firecracker microVM isolation are on the roadmap. Expect rough edges.

## Why

- **GitLab CI without GitLab.** One binary, no database, no Ruby, no Redis. Point it at a data directory and go.
- **`main` stays green.** Changes land through a merge train: each candidate is tested on top of the ones ahead of
  it, up to 8 at a time. Only green candidates move `main` (compare-and-swap). Tests always come from `main`,
  so a branch cannot weaken its own tests to get in.
- **Made for agents.** `git push && saga wait` returns 0 (green) or 1 (red, with the failing lines);
  `saga land <branch>` returns 0 (landed) or 5 (conflict, with the files and what to do).
- **Untrusted code stays contained.** Jobs run only in containers, without network by default, without access to
  the host or each other. Code that has not landed never sees protected secrets or Docker access.

## Features

- **Git** over HTTP and SSH, protected `main`, tags, mirrors, import from GitLab (branches, tags, CI variables)
- **Saga CI** pipelines in `.saga-ci.yml`, written in GitLab CI syntax (`.gitlab-ci.yml` is read too, for migration): `stages`, `needs`, `rules` (`if`, `changes`, `exists`),
  `only`/`except`, `when: manual`, `allow_failure`, `variables`, `default`, `extends`, `include: local`,
  `artifacts`, `services`, `tags`, `environment`, `timeout`. Anything unsupported is shown on the run — nothing is
  silently ignored.
- **Runners** with tags, warm container pools, frozen dependency setup, and dedicated Docker build runners
  (socket or dind) that only accept trusted jobs
- **Merge requests** with diff, discussion, approvals bound to the exact commit, and landing rules
- **Environments** with deploy history and one-click rollback; manual deploy jobs; schedules and manual runs
- **Secrets** encrypted with AES-256-GCM, key kept outside the data directory, masked in logs, scoped per environment
- **Web UI** (React, embedded in the binary) in English and German: repos, code browser with blame, runs, live logs,
  runners, metrics
- **Sign-in** with passwords, passkeys (WebAuthn) or LDAP/Active Directory; scoped tokens for machines
- **Operations**: verified backups with restore, systemd units with hardening, a read-only container image,
  webhooks (HMAC-signed), email notifications, a metrics API, server-sent events

## Quick start

Requirements: Go 1.26+, Node 22+ (for the web UI), Git, Docker (for runners).

```bash
./bauen.sh                                   # builds web/ and the Go binary with the UI embedded
./saga token new -name me -roles write,admin -machine -file ~/.config/saga/token
./saga server -create-repos all             # http://127.0.0.1:7420 (single-user mode)
./saga runner -name local -slots 4           # second terminal
```

```bash
git config --global --add credential.http://127.0.0.1:7420.helper ""
git config --global --add credential.http://127.0.0.1:7420.helper "!$PWD/saga credential"
git remote add saga http://127.0.0.1:7420/git/app.git
git push saga main                            # first push creates the repo
git switch -c feature/x && git push saga feature/x
saga land feature/x                           # test against main, land when green
```

For a real installation (Debian/Ubuntu with systemd, or Docker Compose, behind a TLS proxy and a VPN), see
[docs/OPERATIONS.md](docs/OPERATIONS.md). Day-to-day usage is in [docs/USAGE.md](docs/USAGE.md), developer notes in
[docs/DEVELOPMENT.md](docs/DEVELOPMENT.md). All docs are in English. Upgrading from a release with German command
names? See [Upgrading from earlier (German) names](docs/OPERATIONS.md#upgrading-from-earlier-german-names).

## Example pipeline (`.saga-ci.yml`)

```yaml
stages: [build, test, deploy]
default:
  image: saga-php-node:8.5
test:
  stage: test
  services: [mysql:8.4]
  variables: { DB_HOST: mysql, MYSQL_ROOT_PASSWORD: test }
  script: [composer install, php artisan test]
staging:
  stage: deploy
  tags: [ansible]
  environment: staging
  script: [ansible-playbook deploy.yml -e version=$CI_COMMIT_SHORT_SHA]
  rules: [{ if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH }]
production:
  stage: deploy
  tags: [ansible]
  environment: production
  needs: [staging]
  script: [ansible-playbook deploy.yml -e version=$CI_COMMIT_SHORT_SHA]
  rules: [{ if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH, when: manual }]
```

## Security

Saga treats every branch as untrusted. Protected secrets and Docker access go only to runs on `main` and on tags
whose commit is in `main` — never to branches or merge-train candidates. Runner messages are bound to the job
assignment, approvals only count from people who did not author or push the change, and LDAP users lose access
when they leave the directory.

The code has been audited (static review and active red-team testing against a local instance) and the findings
fixed with regression tests. Known limits for production use are listed in [docs/OPERATIONS.md](docs/OPERATIONS.md).

Found a vulnerability? Please do not open a public issue — see [SECURITY.md](SECURITY.md).

## Roadmap

- Firecracker executor: every job in its own microVM (KVM), selectable per job or as a server-wide minimum
- High availability: active/passive with continuous replication
- Test impact analysis in the merge train (run only the tests a change affects)
- More GitLab CI: `cache`, remote includes, child pipelines

## License

Saga is free software under the [GNU Affero General Public License v3.0](LICENSE).
You can use it freely, including inside your company. If you offer a modified Saga as a service to others,
you must publish your changes under the same license.

Copyright © 2026 msone web solutions

Parts of the web interface are derived from MIT-licensed projects, see [THIRD-PARTY-NOTICES.md](THIRD-PARTY-NOTICES.md).
The Saga name and logo identify this project; please don't use them for forks in a way that suggests they are
the original.
