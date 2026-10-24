# M0 kickoff: what to build first

M0 from the spec: repo, CI, Dockerfile, compose service, migrations,
`/healthz`, nightly snapshot with a tested restore, an empty page reachable
on the tailnet. Everything below is decided unless marked open.

## Layout

```
go.mod                      module github.com/mechie/butaca, go 1.27
cmd/butaca/main.go          subcommands: serve, migrate, snapshot, sql, healthcheck
internal/db/                open (rw + hardened ro), migrations runner, snapshot
internal/db/migrations/     0001_init.sql … (embedded)
internal/web/               handlers, middleware (identity, CSRF, CSP), templates/, static/
internal/jobs/              jobs table poller (M0: nightly snapshot only)
Dockerfile
compose.example.yml         service block with placeholders
.github/workflows/ci.yml
.github/dependabot.yml
docs/                       decisions, research (this folder)
research/                   exploration client + driver spike (not shipped)
```

## Steps

1. `go mod init github.com/mechie/butaca`; only direct dependency:
   `github.com/ncruces/go-sqlite3` (justify it in README). Import
   `time/tzdata` so `localtime` works in a distroless image.
2. `internal/db`: DSN `file:/data/butaca.db?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_txlock=immediate`.
   Read-only opener for `sql`: `mode=ro&_pragma=query_only(1)`, then
   `Limit(LIMIT_ATTACHED, 0)` and an authorizer (deny ATTACH, PRAGMA writes;
   blank `works.metadata`) in the `driver.Open` init hook. Start from
   `research/spike/spike_test.go`.
3. Migrations: numbered embedded SQL files, `schema_migrations(version,
   applied_at)`, each in a transaction; `serve` runs pending migrations
   after taking a snapshot.
4. `snapshot`: `VACUUM INTO '/backups/butaca-YYYYMMDD-HHMMSS.sqlite3.tmp'`,
   open it read-only, `PRAGMA integrity_check` = `ok`, rename to final name,
   prune to 14 daily + 12 monthly. Copy `covers/` alongside (later).
5. HTTP: `net/http` mux; middleware order: identity (`Tailscale-User-Login`
   required, allow-list `BUTACA_ALLOWED_LOGINS`) → `CrossOriginProtection`
   → CSP `default-src 'self'` → handler. `/healthz` skips identity (it is
   called from inside the container) and checks a DB `SELECT 1`.
6. `healthcheck` subcommand: GET `http://127.0.0.1:8080/healthz`, exit 0/1.
   Distroless has no curl, so compose's healthcheck runs
   `["/butaca", "healthcheck"]`.
7. Logging: `log/slog` JSON to stdout; never log env values or headers
   other than the login.
8. Dockerfile: `golang:1.27` build stage with `CGO_ENABLED=0 -trimpath
   -ldflags='-s -w'`, then `gcr.io/distroless/static-debian12:nonroot`.
   Expect ~15 MB. Pin base images by digest (Dependabot updates them).
9. Compose service (`compose.example.yml`; real values for a given server
   live outside the repo):

   ```yaml
   butaca:
     image: ghcr.io/mechie/butaca:0.0.1
     container_name: butaca
     restart: unless-stopped
     ports:
       - "127.0.0.1:<loopback port>:8080"   # loopback only; Tailscale Serve is the way in
     env_file: ./butaca/.env                # provider keys; never in the repo
     environment:
       - TZ=<your time zone>
       - BUTACA_ALLOWED_LOGINS=<tailnet login>   # copy from the first request's log line
     volumes:
       - butaca-data:/data                  # live DB + covers: named volume
       - <backups dir>:/backups             # snapshots; covered by the host's backup tool
     mem_limit: 128m
     healthcheck:
       test: ["CMD", "/butaca", "healthcheck"]
       interval: 60s
   volumes:
     butaca-data:
   ```

   Then on the host, once:
   `tailscale serve --bg --https=<serve port> http://127.0.0.1:<loopback port>`.
10. CI (`ci.yml`): on push, `go vet`, `staticcheck`, `go test ./...`,
    `govulncheck`; on `v*` tags, build and push to GHCR. Pin every action by
    commit SHA. Dependabot for gomod, github-actions, docker.
11. Restore drill, documented in README and done once: `docker compose stop
    butaca`, copy a snapshot into the volume as `butaca.db` (via a throwaway
    container mounting both), start, open the page.

## Before M0 can be called done

- Docker engine starts on boot, and builds work from the dev shell.
- A phone on the tailnet opens `https://<host>:<serve port>` and sees the
  logged-in name; a request without the identity header gets 403.

## Starting M1+

The schema in the spec plus the amendments in `decisions.md`
(`person_aliases`, `passes.is_repeat`, `source_order`). The year-membership
view in `research/spike/schema.sql` passes its tests and is a starting
point for `v_entry_years`.
