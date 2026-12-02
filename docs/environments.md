# Environments: matrix and runbook

Ticket BCW-238 (REQ-45, REQ-3, REQ-31; research task T-environments-16, milestone M7 Launch).

This document was checked against the repo on 2026-12-02: `compose.yaml`, `infra/docker-compose.yml`, `deploy/*`, `fleet.conf`, `bin/*`, `.env.example`, `apps/api/internal/config/config.go`, `apps/api/cmd/api/main.go`, `apps/web` and `.github/workflows/*`. Variable names only; no values appear here.

## 1. Repo stack and research assumptions that do not apply

The stack is **Next.js (`apps/web`) + Go API (`apps/api`: chi, pgx/sqlc, goose) + PostgreSQL only. There is no Redis** (see `AGENTS.md`).

| Research assumption | Reality in this repo |
|---|---|
| Node/Payload CMS | Does not exist. Content is Postgres tables behind Go handlers; admin screens are the Next.js `/admin` shell. |
| BullMQ queue on Redis | Does not exist. Jobs are Postgres-backed (`apps/api/internal/contentjobs`), run in-process by `api serve`. |
| Separate worker, runner, scheduler processes | The Go binary has only four subcommands: `serve`, `migrate`, `qa-mint`, `qa-seed` (`apps/api/cmd/api/main.go`). The worker, scheduler, content-publish runner and watchdog are goroutines started inside `serve` when `DATABASE_URL` is set. |
| Novu notifications | No Go or web code reads `NOTIFY_PROVIDER`, `NOVU_API_URL`, `NOVU_API_KEY` or `NOVU_WORKFLOW_ID`. They appear only in `deploy/.env.example`, `deploy/processes.yml` and `deploy/check-env.sh`. Treat Novu as not wired. |

Discrepancy to fix in `deploy/processes.yml`: it starts the `runner`, `worker` and `scheduler` services with `api jobs run ...`, `api worker` and `api scheduler`. Those subcommands do not exist, so the binary exits with `unknown command`. Do not layer that file over the production stack until the commands exist or the services are removed.

Other repo facts the ticket text assumes differently:

- The ticket says `infra/env`. There is no such file. The env var names live in `.env.example` (local), `deploy/.env.example` (production server) and `compose.yaml` (fleet run/QA stack). `infra/` holds only `docker-compose.yml` (local Postgres).
- The repo defines no `staging` environment. The reusable `.github/workflows/deploy.yml` builds for `beta` and `production`, which belong to the fleet's CI, not to a long-running server defined here. See the staging row below.

## 2. Environment matrix

| | Local | Staging | Production |
|---|---|---|---|
| Where | Developer machine | Not defined in the repo. The fleet run/QA stack (`compose.yaml`, `bin/run`) is the closest equivalent and is the one QA uses. | Home server, `/opt/bokashi`, `deploy/compose.yml`, project `bokashi` |
| Services | Postgres 16 (`infra/docker-compose.yml`), Go API with `air` on :8080, Next.js dev on :3000 | `migrate` (one-shot), `api` (:8080), `web` (`$PORT`). No `db` service: the database is the workspace's own. | `db` (postgres:16-alpine), `api` (:8080), `web` (published on `127.0.0.1:3100`) |
| Images | None (source run) | Built from `apps/api/Dockerfile` and `apps/web/Dockerfile` | `ghcr.io/ltln/bokashi-api` and `ghcr.io/ltln/bokashi-web`, tags `latest` and `sha-<short>`, pushed by `release.yml` on merge to `main` |
| Public entry | `http://localhost:3000` | The workspace ingress on `$PORT` | Cloudflare Tunnel (`cloudflared` on the host) to `127.0.0.1:3100` |
| Database | `DATABASE_URL` pointing at the compose Postgres | `DATABASE_URL` and `PG*` from the workspace | Container `db`, volume `bokashi_pgdata`, `pg_dump` backups in `/opt/bokashi/backups`, taken by `deploy.sh` before each migration (newest 14 kept) |
| Cache or queue | None. No Redis | None | None |

### Environment variables

Names are those read by `apps/api/internal/config/config.go`, `apps/web` (`API_INTERNAL_URL`), the compose files and `deploy/`. Defaults are noted by "default" only where the code has one. "Secret" means the value is set in the secret store or `.env`, never committed.

| Name | Read by | Local | Staging | Production | Secret |
|---|---|---|---|---|---|
| `DATABASE_URL` | api | `.env` | workspace injection | built by `deploy/compose.yml` from `POSTGRES_*` | yes |
| `PGHOST`, `PGPORT`, `PGUSER`, `PGPASSWORD`, `PGDATABASE` | passed through by `compose.yaml`; not read in Go | unset | workspace injection | not used | `PGPASSWORD` |
| `POSTGRES_USER`, `POSTGRES_PASSWORD`, `POSTGRES_DB` | `db` container and `deploy/compose.yml` | not used | not used | `/opt/bokashi/.env` | `POSTGRES_PASSWORD` |
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | api | `.env` | workspace secrets | `/opt/bokashi/.env` | secret is |
| `OAUTH_REDIRECT_URL` | api | `.env` | workspace env | `/opt/bokashi/.env` | no |
| `APP_ORIGIN` | api (redirects, Origin check), default `http://localhost:3000` | `.env` | workspace env | `/opt/bokashi/.env` | no |
| `SESSION_SECRET`, `USER_HASH_SECRET` | api | `.env` | workspace secrets | `/opt/bokashi/.env` | yes |
| `INTERNAL_SERVICE_TOKEN` | api (`/internal` routes; empty answers 401) | `.env` | workspace secrets, optional | `/opt/bokashi/.env`, optional | yes |
| `CONSENT_POLICY_VERSION` | api, default `v1` | optional | optional | optional | no |
| `CONTENT_FOUR_EYES` | api, `yes` blocks self-approval | `yes` | `no` (set in `compose.yaml` so a single QA user can publish) | not set in `deploy/.env.example`, so the code default applies | no |
| `SCHEDULER_TZ` | api, default `UTC` | optional | optional | optional | no |
| `PARTITION_JOB_INTERVAL`, `EVENT_STORE_PARTITION_AHEAD_MONTHS`, `EVENT_RETENTION_MONTHS` | api | optional | optional | optional | no |
| `FUNNEL_ROLLUP_HOUR_UTC`, `FUNNEL_ROLLUP_MINUTE_UTC`, `FUNNEL_ROLLUP_WINDOW_DAYS`, `SEGMENT_DAILY_AT` | api | optional | optional | optional | no |
| `ROLLUP_HEALTH_CHECK_INTERVAL`, `ROLLUP_HEALTH_EXPECTED_INTERVAL`, `ROLLUP_HEALTH_GRACE`, `ROLLUP_HEALTH_RUNNING_TIMEOUT` | api | optional | optional | optional | no |
| `BUNDLE_POLL_FLOOR` | api, default `1h` | optional | optional | optional | no |
| `LOG_LEVEL` | api, default `info` | optional | optional | optional | no |
| `PORT` | api (default 8080); web listen port in the root image and fleet run | 8080 for the API | web listen port from the workspace | api fixed at 8080 in compose; web fixed at 3000 in-container | no |
| `API_INTERNAL_URL` | web proxy to the API | `http://localhost:8080` | `http://api:8080` | `http://api:8080` | no |
| `HOSTNAME` | web (Next.js bind address) | not set | `0.0.0.0` | set in the web image | no |
| `API_TAG`, `WEB_TAG` | `deploy/compose.yml` image tags; set by `deploy.sh` on rollback | not used | not used | leave unset | no |
| `QA_RUN_ID`, `QA_LOGIN_EMAIL` | `bin/qa-seed` (injected by the QA runner) | not used | injected by QA | not used | no |
| `NOTIFY_PROVIDER`, `NOVU_API_URL`, `NOVU_API_KEY`, `NOVU_WORKFLOW_ID` | **nothing in the code**; only `deploy/` files | not used | not used | listed in `deploy/.env.example`, no effect today | `NOVU_API_KEY` |

Not every name above is in `.env.example`: `HOSTNAME`, `API_TAG`, `WEB_TAG`, `POSTGRES_*` and the QA names belong to the compose, image and deploy layers.

## 3. Accounts

The ticket asks for provisioner, owner and lead time. The repo records none of these, and nothing in this session could establish them, so each is marked rather than guessed.

| Account | Needed by | Provisioner | Owner | Lead time |
|---|---|---|---|---|
| Google Cloud project with an OAuth client (consent screen, redirect URI per environment) | all environments with sign-in | the person who runs Google Cloud for the project, following `docs/setup/google-oauth.md` | not recorded in the repo | unknown |
| GitHub repository `ltln/bokashi` and GHCR packages | image publishing, production pulls | repository admin | not recorded | unknown |
| GHCR read token (`read:packages` only) on the server | production | repository admin creates it, stored in `~/.docker/config.json` of user `lt` | not recorded | unknown |
| Home server (Ubuntu 22.04, Docker Compose v2, user `lt`, arm64) | production | server owner | not recorded | unknown |
| Cloudflare Zero Trust tunnel and DNS hostname | production public URL | domain owner (tunnel already runs on the host) | not recorded | unknown |
| Novu account | none today (not wired in code) | n/a | n/a | not applicable until a provider is implemented |

## 4. Runbook

### Local

1. `cp .env.example .env`, fill `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, `SESSION_SECRET`, `USER_HASH_SECRET` (generate each with `openssl rand -base64 32`).
2. `make dev` starts Postgres, the Go API on :8080 and Next on :3000. `make migrate` applies goose migrations.
3. Check: `curl -s localhost:8080/healthz` returns `{"status":"ok"}`, and `http://localhost:3000/login` loads.
4. Tests and codegen: `make test`, `make gen`. Promote an admin with `make admin EMAIL=<address>`.

### Staging (fleet run and QA stack)

1. The fleet injects `PORT`, `DATABASE_URL` and the `PG*` variables and runs `bin/run` (install, build, start), driven by `fleet.conf` (`START_CMD`, `HEALTH_PATH='/'`, `QA_SESSION_CHECK='/api/me'`). `bin/start` restarts without rebuilding, `bin/stop` stops, `bin/restart` and `bin/reload` rebuild or reload.
2. `compose.yaml` builds both Dockerfiles. `migrate` runs once and `api` waits for it to complete; `web` waits for `api`.
3. Check: `GET /` on `$PORT` answers, and `GET /api/me` answers (401 when signed out is a live API).
4. QA users come from `bin/qa-login` (`QA_LOGIN_CMD`) and `bin/qa-seed` (`QA_SEED_CMD`, which runs `api qa-seed` inside the api container).

### Production (home server)

Setup is in `deploy/README.md` section 1; short form:

1. Copy `deploy/compose.yml`, `deploy/deploy.sh` and `deploy/.env.example` to `/opt/bokashi`, create `.env` from the example, replace every `CHANGE_ME`, `chmod 600`.
2. Log in to GHCR with a read-only token, enable linger for `lt`, install the user units from `deploy/systemd/`.
3. A merge to `main` runs `release.yml`, which pushes the images. The timer runs `deploy.sh` every 2 minutes: pull, compare image IDs, back up with `pg_dump`, `migrate up`, `docker compose up -d`, health check, rollback of the images on failure (never the database).
4. Day-to-day commands (logs, pause the timer, `FORCE=1` retry, restore a backup) are in `deploy/README.md` section 3.

### Verifying a deploy

A deploy is good when all of these hold:

1. `deploy.sh` exits 0 and its log (`journalctl --user -u bokashi-deploy`) ends with a passing health check. The script checks `http://127.0.0.1:3100/login` through `web` and `/healthz` on the API from inside the `web` container.
2. `cd /opt/bokashi && docker compose ps` shows `db`, `api` and `web` running, and `db` healthy.
3. `curl -I http://127.0.0.1:3100/login` returns 200 on the server, and the public hostname returns the same through the tunnel.
4. Admin check: `GET /api/health/rollups` (admin session) reports no stale `funnel-rollup` or `segment-daily` job.
5. The API log lines (JSON on stdout, one per request with `status` and `durationMs`) show no error burst after the restart.

## 5. Probe results

The only probe in the repo is `docs/probes/p1-payload-restore-draft/`. It is **written but not run**, and it targets Payload, which this repo does not use, so it is not applicable to the real stack. The research root (`/state/attachments/.../research-feature-improvements-dynamic-content-man.zip.d/`) and its evidence files (`knowledge/readiness/...`) were not present in this session, so no probe result from the research could be confirmed.

### Open probes

| Probe | State | Why it is open |
|---|---|---|
| P1 restore and draft write (Payload 3.94.2) | Not run; not applicable | Payload is not in the stack. Replace with an equivalent check against the Go content-versioning handlers if the question still matters. |
| Research evidence in `knowledge/readiness/` (`deliverable/README.md`, `connecting-novu.md`, `techstack/mvp-stack.md`) | Not read | Files absent from this session. Novu notes cannot apply until a notification provider exists in the Go code. |
| Account owners and lead times (section 3) | Unknown | Not recorded anywhere in the repo. |
| `deploy/processes.yml` commands (`jobs run`, `worker`, `scheduler`) | Fails by inspection | Subcommands missing from `apps/api/cmd/api/main.go`. Not executed here because docker is disabled in this session. |

Nothing in this document was settled by running a stack; every check above was made by reading the files.
