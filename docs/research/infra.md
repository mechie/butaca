# Infrastructure research

Researched 2026-10-23 and 2026-10-24, for Docker on a Linux host or
Docker Desktop (WSL2) on Windows.

## Deployment shape

```
phone ──tailnet──▶ butaca-ts container (own tailnet node, Serve, ts.net cert)
                    └─ unix:/run/butaca/butaca.sock (shared volume) → butaca container
```

Why a sidecar and a socket rather than Serve on the host or a shared
network namespace: `../decisions.md`.

The sidecars use userspace networking, so they run with no capabilities
and a read-only root. Outside its state volume, Tailscale writes only
sockets, in `/tmp` and `/run/tailscale` (tmpfs). It runs as root, but
without capabilities root obeys file permissions: `group_add: 65532` lets
it open Butaca's 0660 sockets, and `serve.json` and its folder must be
root's or readable by everyone. Checked on a Headscale tailnet (v1.106.6: first join,
identity header, state kept when recreated) and on a real one (v1.106.5,
nodes already joined: HTTPS and Funnel). Issuing or renewing a
certificate wasn't; those files go in the state volume.

## Authentication: Tailscale Serve identity headers

[Tailscale Serve docs](https://tailscale.com/kb/1312/serve): Serve adds
`Tailscale-User-Login`, `Tailscale-User-Name` and (if available)
`Tailscale-User-Profile-Pic` to proxied requests, and **removes any copies
the client sent**. Not set for traffic from tagged devices or Funnel; set
for users a device has been shared with. Non-ASCII values may be RFC 2047
encoded (the app decodes them).

In front of a Unix socket, Serve sends `Host: localhost`; the address the
browser used is in `X-Forwarded-Host` and `X-Forwarded-Proto`, which it
sets itself (`ipn/ipnlocal/serve.go`, v1.106.6).

How the app uses them: [security.md](../security.md).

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
  snapshots go to a **bind-mounted host folder**
  ([self-hosting.md](../self-hosting.md#backups)).
- A named volume lives inside Docker Desktop's VHDX. A host backup tool may
  copy that file, but a live VHDX copy is not a consistent backup. The
  snapshots are the backup.
- `VACUUM INTO` output is in rollback-journal mode (`journal_mode=delete`,
  verified), so stock `sqlite3` on the host opens a snapshot
  with no `-wal`/`-shm` files. Make sure the host's backup tool doesn't
  exclude `.sqlite3`.

## Go and the SQLite driver

- `net/http.CrossOriginProtection` exists since Go 1.25. Verified:
  same-origin POST allowed; cross-site and same-site-other-port POST
  rejected (so another app on the same host's :443 can't post into Butaca);
  GET always allowed; header-less clients (curl, CLI) allowed. Modern
  browsers send `Sec-Fetch-Site`, which decides alone. The fallback for
  those that don't compares `Origin`, when sent, with `Host`; behind
  Serve's socket that's `localhost`, so their posts are refused.
- Both pure-Go drivers (`ncruces/go-sqlite3`, `modernc.org/sqlite`) passed
  a test of everything Butaca needs (WAL, STRICT tables, generated columns,
  JSON, `VACUUM INTO`, read-only connections, concurrent writers with
  `_txlock=immediate` + `busy_timeout`, arm64 cross-compile with
  `CGO_ENABLED=0`). **ncruces was chosen** for a smaller dependency tree
  and a clean per-connection init hook; modernc stays the fallback, with
  identical DSNs.
- **Read-only isn't enough:** `mode=ro` + `query_only=1` still permit
  `ATTACH DATABASE`, which can create files and read other databases, and
  `VACUUM INTO` runs on a read-only connection and writes a new file. So
  `butaca sql` ([assistants.md](../assistants.md)) adds layers: `readOnlyAuthorizer` in
  `internal/db/db.go`, no attached databases, and only statements SQLite
  considers read-only.
- **Query plans need statistics.** Without `sqlite_stat1`, SQLite guesses
  join orders, and some guesses walk every library entry once per
  collection. `serve` runs `PRAGMA
  optimize=0x10002` at startup and daily (`db.Optimize`), as SQLite
  advises for long-lived processes.
- **Filters reach into views, but not through a GROUP BY.** SQLite
  pushes a filter into a view's UNION ALL arms, so `v_entry_years`
  filtered by `user_id` and `year` reads only that user's rows; filter
  it by parameters, since a column of the outer query (`r.user_id`) isn't
  pushed. A filter on a grouped view such as `v_year_score` stops at its
  HAVING, so it's worked out for every user each time; what helps there
  is fewer statements using it per page, and picking rows on cheap
  columns before filling in `v_library`'s costly ones.

## Remote MCP

Opt-in remote MCP adds a second socket and a second Funnel sidecar node:
`mcp.md`.
