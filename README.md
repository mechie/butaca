# Butaca

A self-hosted tracker for everything you watch, read, play and listen to.
One Go binary with an embedded SQLite database, server-rendered HTML, meant
to be installed on a phone as a PWA and reached over a tailnet only.

Status: **M0** (skeleton). It serves a page that shows who you are signed
in as, takes nightly snapshots, and has a read-only SQL hook. Nothing to
track yet.

## Commands

```
butaca serve        run the app (applies pending migrations first)
butaca migrate      apply pending migrations
butaca snapshot     write a verified snapshot to the backup folder, prune old ones
butaca sql QUERY    run one read-only query; -json for JSON, -db FILE for a snapshot
butaca restore FILE replace the database with a snapshot (app must be stopped)
butaca healthcheck  exit 0 if the running app reports healthy
butaca version
```

In the container: `docker exec butaca butaca sql "SELECT * FROM schema_migrations"`.

`butaca sql` opens the database with `mode=ro` and `query_only`, sets
`SQLITE_LIMIT_ATTACHED` to 0, installs an authorizer that allows only
reads, functions and read-only pragmas, and refuses any statement SQLite
doesn't consider read-only (such as `VACUUM INTO`, which would write a new
file). It runs one statement per call.

## Configuration

Environment variables; secrets (provider keys, from M2) go in an env file
outside the repo.

| Variable | Default | |
| --- | --- | --- |
| `BUTACA_ALLOWED_LOGINS` | (none) | Comma-separated Tailscale logins allowed in. Empty refuses everyone. |
| `BUTACA_DATA_DIR` | `/data` | Holds `butaca.db`. |
| `BUTACA_BACKUP_DIR` | `/backups` | Snapshots go here. |
| `BUTACA_ADDR` | `:8080` | `host:port`, or `unix:/path` for a Unix socket (the compose setup). |
| `BUTACA_SNAPSHOT_TIME` | `03:30` | Local time of the nightly snapshot. |
| `BUTACA_LOG_LEVEL` | `info` | `debug` also logs successful health checks. |
| `TZ` | UTC | Time zone for snapshot names and the schedule. |

## Security model

- **Identity** comes from the `Tailscale-User-Login` header that Tailscale
  Serve adds (and strips from client requests). Requests without it, or
  with a login not in `BUTACA_ALLOWED_LOGINS`, get 403. This is only safe
  if nothing but Serve can reach the app. So Serve runs in a Tailscale
  sidecar container that is its own tailnet node, and talks to Butaca over
  a Unix socket in a volume only the two containers mount. Butaca listens
  on no TCP port and publishes none: other containers, and processes on the
  host, have nothing to connect to. What remains trusted is the Docker
  engine and whoever can run `docker` on the host.
- Publishing a loopback port instead (`127.0.0.1:<port>:8080` with Serve on
  the host) is weaker on Docker Desktop: every container can reach the
  host's loopback ports through `host.docker.internal` and forge the
  header. That was verified on a test deployment and is why the sidecar
  exists.
- `/healthz` needs no identity (the container's healthcheck calls it) and
  reveals nothing but whether the database answers. It is reachable from
  the tailnet.
- Cross-origin form posts are refused (`net/http.CrossOriginProtection`).
  Every response carries a strict same-origin Content-Security-Policy.
- Logs carry the login, method, path and status; never other headers,
  query strings or environment values.

## Deploying

Build or pull the image (`ghcr.io/mechie/butaca`, published from `v*`
tags), then add both services from
[`compose.example.yml`](compose.example.yml) to your stack with your
values:

1. In the Tailscale admin console, add a tag (e.g. `tag:butaca`) to
   `tagOwners` and create an auth key with it. Tagged nodes don't expire.
   Identity headers still arrive for requests from your own (untagged)
   devices; only requests *from* tagged devices lack them.
2. Put `TS_AUTHKEY=<key>` in `butaca/tailscale.env` next to the compose
   file, and copy [`deploy/tailscale/serve.json`](deploy/tailscale/serve.json)
   into `butaca/serve/`.
3. `docker compose up -d butaca butaca-ts`. The sidecar registers as
   `https://<hostname>.<tailnet>.ts.net` and fetches its certificate. Its
   state is in the `butaca-ts-state` volume, so the key is used once; you
   can then revoke it and blank the env file.

First login: start with `BUTACA_ALLOWED_LOGINS` empty or a guess, open the
URL from a tailnet device, and copy the login from the `refused login not
in BUTACA_ALLOWED_LOGINS` line in `docker logs butaca`.

To build the image locally: `docker build -t ghcr.io/mechie/butaca:0.0.1 --build-arg VERSION=0.0.1 .`

## Backups

The live database lives in a Docker named volume (fast, and SQLite's WAL
locking is reliable there). Snapshots go to a host folder that the host's
backup tool covers:

- Nightly at `BUTACA_SNAPSHOT_TIME`, and at startup if the newest snapshot
  is over a day old. Also before applying any migration.
- `VACUUM INTO` a `.tmp` file, open it read-only, require
  `PRAGMA integrity_check` = `ok` and Butaca's `application_id`, then
  rename to `butaca-YYYYMMDD-HHMMSS.sqlite3`. A file with that name is
  always a complete, verified snapshot, in rollback-journal mode, so a
  stock `sqlite3` opens it with no `-wal`/`-shm` files.
- Kept: the newest snapshot of each of the last 14 days that have one, and
  of each of the last 12 months. Others are deleted. Files not named like
  snapshots are never touched.

### Restoring

1. Stop the app: `docker compose stop butaca`.
2. Restore a snapshot with a one-off container of the same image, which
   mounts the same volumes:

   ```
   docker compose run --rm --no-deps butaca restore butaca-YYYYMMDD-HHMMSS.sqlite3
   ```

   It verifies the snapshot, moves the current `butaca.db` (and any
   `-wal`/`-shm`) into `/data/replaced-<time>/`, and copies the snapshot in.
   It refuses if `-wal`/`-shm` files exist, which means the app is still
   running; after a crash, add `-force`.
3. Start it again: `docker compose start butaca`, check `docker ps` shows it
   healthy, and open the page.

The `replaced-*` folders are never removed automatically; delete them by
hand once you're happy with the restore.

### Restore drill

Done once on a real deployment, as M0 requires.

**2026-10-24**, image 0.0.1, Docker Desktop (WSL2) on Windows, backups on a
bind-mounted host folder:

1. The container's first start applied `0001_init.sql` and wrote the
   catch-up snapshot `butaca-20261024-011516.sqlite3` (8 KB).
2. Checked the snapshot from the host with an unrelated SQLite build
   (Python's `sqlite3`, SQLite 3.45): `integrity_check` = `ok`,
   `journal_mode` = `delete`, `application_id` = Butaca's,
   `schema_migrations` readable.
3. `docker compose stop butaca`: graceful shutdown, and SQLite removed the
   `-wal`/`-shm` files.
4. `docker compose run --rm --no-deps butaca restore butaca-20261024-011516.sqlite3`:
   moved the old database to `/data/replaced-20261024-011811/`, restored
   the snapshot, exit 0.
5. `docker compose start butaca`: healthy within a minute, the page through
   Serve showed the signed-in login, and `docker exec butaca butaca sql
   "SELECT * FROM schema_migrations"` showed the original `applied_at`.
6. The same `restore` with the app running refused with "database looks in
   use", exit 1, and changed nothing.

M0 has no user data, so this exercised the mechanics only. Repeat it once
M1 holds real entries.

## Development

Go 1.27. No CGO, no Node, no frontend build step.

```
go test ./...
go vet ./...
go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...
```

Tests never touch the network. `research/spike/` is a separate module with
the SQLite driver comparison; it isn't part of the build.

Layout: `cmd/butaca` (subcommands), `internal/db` (open, read-only
hardening, migrations, snapshots, restore), `internal/db/migrations`
(numbered SQL files, embedded), `internal/web` (handlers, middleware,
templates, static files), `internal/jobs` (nightly snapshot).

Migrations are `NNNN_name.sql` files numbered from `0001` with no gaps.
Each runs in its own transaction along with its `schema_migrations` row. A
binary refuses to start on a database migrated by a newer version.

## Dependencies

| Module | Why |
| --- | --- |
| `github.com/ncruces/go-sqlite3` | SQLite without CGO (Wasm build of SQLite translated to Go), so the binary is static and the image distroless. Chosen over `modernc.org/sqlite` for its smaller dependency tree and per-connection init hook; see `docs/research/infra.md`. |

Its own dependencies (`ncruces/go-sqlite3-wasm`, `ncruces/julianday`,
`golang.org/x/sys`) come from the same author or the Go project.
