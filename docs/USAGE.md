# Using Saga

## Sign in

Open `https://saga.example.com` in the browser – with your company login (LDAP) or the setup link from your admin.
Under **Account**: add a passkey (Touch ID, Windows Hello, security key) and your SSH keys. The language
(English or German) is also set there, next to the appearance.

## Git

```bash
git clone ssh://git@saga.example.com:2222/app.git        # with an SSH key
git clone https://saga.example.com/git/app.git           # with a token (agents, scripts)
```

`main` is protected: work goes on a branch and is landed.

```bash
git switch -c feature/login
git push -u origin feature/login       # starts the pipeline for the branch
saga mr new -repo app                  # merge request (or in the dashboard)
saga land -repo app feature/login      # or "Land" in the merge request
```

**Landing** means: Saga tests the branch together with the current `main` (merge train) and moves `main`
only if everything is green. On a conflict, `saga land` merges the new `main` in and names the
files. If the repo requires an approval, the merge request needs one from someone else –
for exactly the current state (a new push invalidates it). Whoever opened the merge request or pushed to the
branch cannot approve; agent tokens do not count as approvals.

## Pipelines

**Saga CI:** the pipeline lives in `.saga-ci.yml` in the root of the repo. The syntax is that of GitLab CI,
plus Saga fields (`setup`, `network`, `isolation: vm`). When migrating from GitLab, renaming `.gitlab-ci.yml` to
`.saga-ci.yml` is enough; as long as there is no `.saga-ci.yml`, Saga also reads `.gitlab-ci.yml`. The pipeline on
`main` is protected: only an admin can land changes to it. Supported:

| GitLab | in Saga |
|---|---|
| `stages`, `needs`, `dependencies`, `when`, `allow_failure` | yes |
| `rules: if/when/variables/changes/exists`, `only`/`except` (refs) | yes – `changes` compares with the state before the push; in the merge train with the state before it (`main` or the candidate ahead in the train); with `compare_to`, with that ref; unknown (new branch, tag, schedule, manual) counts as a match. `exists` also sees the files from `main` in the merge train |
| `image`, `services` (with `alias`), `script`, `before_script`, `after_script` | yes |
| `variables`, `default`, `extends`, `include: local` | yes |
| `artifacts: paths, when, expire_in` | yes |
| `environment`, `when: manual` | yes, with deploy history and rollback |
| `tags` | selects the runner (`docker`, `ansible` …) |
| schedules, "Run pipeline" | `saga schedule`, `saga run`, button in the dashboard |
| `include: remote/project`, `cache`, child pipelines, `only/except: changes` | no – note on the run |

Every job gets the code in `/work` including `.git` with the last 20 commits (like GitLab), so tools such as
`gitleaks git` or `git describe` work. More history: `variables: { GIT_DEPTH: "0" }` (full) or a
number. An image's start command (ENTRYPOINT) is skipped, as in GitLab with `entrypoint: [""]` – ready-made
tool images such as `zricethezav/gitleaks` run directly.

Predefined variables as in GitLab: `CI_COMMIT_SHA`, `CI_COMMIT_SHORT_SHA`, `CI_COMMIT_BRANCH`,
`CI_COMMIT_TAG`, `CI_COMMIT_REF_NAME`, `CI_DEFAULT_BRANCH`, `CI_PIPELINE_SOURCE` (`push`, `merge_train`,
`schedule`, `web`), `CI_PROJECT_NAME`, `CI_JOB_NAME`, `CI_ENVIRONMENT_NAME`.

Typical:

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
    - docker build -t example/app:$CI_COMMIT_SHORT_SHA .
    - echo "$DOCKERHUB_TOKEN" | docker login -u "$DOCKERHUB_USER" --password-stdin
    - docker push example/app:$CI_COMMIT_SHORT_SHA
  rules: [{ if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH }]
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

Note: rules with `changes`/`exists` are controlled by the branch's content – a test that runs only for certain files
can be influenced by changing those files (as in GitLab). Define mandatory tests without such rules.

Bind deploy jobs to `main` (as above): merge-train candidates and branches get neither secrets
nor Docker access. After landing, the run on `main` takes over the green tests from the merge train
and only runs the deploy jobs.

## In the dashboard

- **Repo**: environments with "Roll back", "Run pipeline", schedules, commits with their runs.
- **Code**: files, history, blame.
- **Merge requests**: diff, commits, run, discussion, approvals, "Land"; rules for `main`.
- **Email** (if the admin has set up SMTP): to the recipients from the rules when `main` turns red, a
  landing is rejected, or a deploy finishes or fails.
- **Job**: live log, "Start" (manual jobs), "Retry", download artifacts.
- **Pipelines**, **Runners**, **Dashboard** (metrics, merge queue).

## For agents

```bash
git push saga HEAD:refs/heads/agent/x && saga wait     # 0 green, 1 red (with the failing lines)
saga land agent/x                                     # 0 landed, 5 conflict (files and instructions)
```
