# Infrastructure research

Researched 2026-10-23, deployment revised 2026-10-24. Target: Docker
Desktop (WSL2) on Windows today, a Linux host later.

## Deployment shape

```
phone ──tailnet──▶ butaca-ts container (own tailnet node, Serve, ts.net cert)
                    └─ unix:/run/butaca/butaca.sock (shared volume) → butaca container
```

Why a sidecar and a socket rather than Serve on the host or a shared
network namespace: `../decisions.md`.

## Authentication: Tailscale Serve identity headers

[Tailscale Serve docs](https://tailscale.com/kb/1312/serve): Serve adds
`Tailscale-User-Login`, `Tailscale-User-Name` and (if available)
`Tailscale-User-Profile-Pic` to proxied requests, and **removes any copies
the client sent**. Not set for traffic from tagged devices or Funnel; set
for users a device has been shared with. Non-ASCII values may be RFC 2047
encoded (the app decodes them).

How the app uses them: the README's "Security model".

## Docker Desktop and SQLite

- Docker's guidance: named volumes live inside the VM's filesystem and are
  "as fast as on a Linux machine"; Windows bind mounts cross a file-sharing
  layer that is slow for heavy I/O
  ([Docker blog](https://www.docker.com/blog/docker-hearts-wsl-2/),
  [VS Code guidance](https://code.visualstudio.com/remote/advancedcontainers/improve-performance)).
  Nothing official covers SQLite WAL specifically; SQLite's own advice is to
  avoid shared/network filesystems for WAL because it relies on shared-memory
  locking.
- So the live database and covers are in a **named volume**, and
  snapshots go to a **bind-mounted host folder** (README, "Backups").
- A named volume lives inside Docker Desktop's VHDX. A host backup tool may
  copy that file, but a live VHDX copy is not a consistent backup. The
  snapshots are the backup.
- `VACUUM INTO` output is in rollback-journal mode (`journal_mode=delete`,
  verified in the spike), so stock `sqlite3` on the host opens a snapshot
  with no `-wal`/`-shm` files. Make sure the host's backup tool doesn't
  exclude `.sqlite3`.

## Go and the SQLite driver

- `net/http.CrossOriginProtection` exists since Go 1.25. Verified in the
  spike: same-origin POST allowed; cross-site and same-site-other-port POST
  rejected (so another app on the same host's :443 can't post into Butaca);
  GET always allowed; header-less clients (curl, CLI) allowed. Behind Serve
  the `Host` stays the ts.net name and modern browsers send
  `Sec-Fetch-Site`, so the Origin/Host fallback rarely matters.
- Both pure-Go drivers (`ncruces/go-sqlite3`, `modernc.org/sqlite`) passed
  the whole driver spike (a throwaway module, retired; git history has
  it: WAL, STRICT tables, generated columns,
  JSON, `VACUUM INTO`, read-only connections, concurrent writers with
  `_txlock=immediate` + `busy_timeout`, arm64 cross-compile with
  `CGO_ENABLED=0`). **ncruces was chosen** for a smaller dependency tree
  and a clean per-connection init hook; modernc stays the fallback, with
  identical DSNs.
- **Found in the spike:** `mode=ro` + `query_only=1` still permit
  `ATTACH DATABASE`, which can create files and read other databases, and
  `VACUUM INTO` runs on a read-only connection and writes a new file. So
  `butaca sql` adds layers (README, "Commands"): `readOnlyAuthorizer` in
  `internal/db/db.go`, no attached databases, and only statements SQLite
  considers read-only.
- **Query plans need statistics.** Without `sqlite_stat1`, SQLite guessed
  join orders and counted a collection's finished works by walking every
  library entry, for each collection. `serve` runs `PRAGMA
  optimize=0x10002` at startup and daily (`db.Optimize`), as SQLite
  advises for long-lived processes.
- **The year views are worked out whole.** A filter on `year` or an
  entry doesn't reach inside `v_entry_years` (recursive) or
  `v_year_score` (grouped), so each statement using them pays for every
  pass. Rewrites that let a filter in (a join on a table of years, an
  unmaterialized `v_year_score`) were no faster; what helps is fewer
  statements using them per page, and picking rows on cheap columns
  before filling in `v_library`'s costly ones.

## Remote MCP

Opt-in remote MCP adds a second socket and a second Funnel sidecar node:
`mcp.md`.
