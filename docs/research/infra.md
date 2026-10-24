# Infrastructure research

Researched 2026-10-23. Target deployment: Docker Desktop (WSL2) on Windows
today, a Linux host later, with Tailscale Serve terminating TLS on the host.

## Deployment shape

Superseded on 2026-10-24 by a Tailscale sidecar; see `../decisions.md`.

```
phone ──tailnet──▶ butaca-ts container (own tailnet node, Serve, ts.net cert)
                    └─ https://<hostname>.<tailnet>.ts.net → unix:/run/butaca/butaca.sock → butaca container
```

- Butaca is its own tailnet node and therefore its own origin: separate
  cookies, CSP, service-worker scope and PWA install from anything else the
  host serves. No base-path support needed.
- Nothing is published to the host; the socket volume is the only way in.

Originally (M0 test deployment): Serve on the host's own tailscaled, on a
dedicated HTTPS port, proxying to a port published on `127.0.0.1`. On
Docker Desktop every container can reach that port via
`host.docker.internal`, so that shape was dropped.

## Authentication: Tailscale Serve identity headers

[Tailscale Serve docs](https://tailscale.com/kb/1312/serve): Serve adds
`Tailscale-User-Login`, `Tailscale-User-Name` and (if available)
`Tailscale-User-Profile-Pic` to proxied requests, and **removes any copies
the client sent**. Not set for traffic from tagged devices or Funnel; set
for users a device has been shared with.

- The app requires `Tailscale-User-Login` and maps it to
  `users.auth_subject`; logins not in `BUTACA_ALLOWED_LOGINS` get 403.
- The header is trustworthy only because the port is loopback-only:
  anything running on the host can forge it, so the host is the trust
  boundary.
- `docker exec … butaca sql …` bypasses HTTP by design.
- Verify on first deploy: the header arrives through Serve from a phone,
  and a request without it is refused.

## Docker Desktop and SQLite

- Docker's guidance: named volumes live inside the VM's filesystem and are
  "as fast as on a Linux machine"; Windows bind mounts cross a file-sharing
  layer that is slow for heavy I/O
  ([Docker blog](https://www.docker.com/blog/docker-hearts-wsl-2/),
  [VS Code guidance](https://code.visualstudio.com/remote/advancedcontainers/improve-performance)).
  Nothing official covers SQLite WAL specifically; SQLite's own advice is to
  avoid shared/network filesystems for WAL because it relies on shared-memory
  locking.
- So: live DB + covers in a **named volume**; snapshots written to a
  **bind-mounted host folder** that the host's backup tool covers.
- A named volume lives inside Docker Desktop's VHDX. A host backup tool may
  copy that file, but a live VHDX copy is not a consistent backup. The
  snapshots are the backup.
- `VACUUM INTO` output is in rollback-journal mode (`journal_mode=delete`,
  verified in the spike), so stock `sqlite3` on the host opens a snapshot
  with no `-wal`/`-shm` files. Name snapshots
  `butaca-YYYYMMDD-HHMMSS.sqlite3` and check the backup tool doesn't
  exclude that extension.

## Go and the SQLite driver

- Current stable Go: **1.27.3**. Use `go 1.27` in `go.mod`.
- `net/http.CrossOriginProtection` exists since Go 1.25. Verified in the
  spike: same-origin POST allowed; cross-site and same-site-other-port POST
  rejected (so another app on the same host's :443 can't post into Butaca);
  GET always allowed; header-less clients (curl, CLI) allowed. Behind Serve
  the `Host` stays the ts.net name and modern browsers send
  `Sec-Fetch-Site`, so the Origin/Host fallback rarely matters.
- Both pure-Go drivers pass the whole spike (`research/spike/`):

| | `github.com/ncruces/go-sqlite3` v0.35.6 | `modernc.org/sqlite` v1.61.0 |
| --- | --- | --- |
| How | SQLite → Wasm → Go (wasm2go); no runtime | SQLite C transpiled to Go |
| SQLite version | 3.53.4 | 3.54.1 |
| Non-stdlib modules linked | 3 (same author) + `x/sys` | 7 from 5 authors |
| Static binary (`-s -w`, minimal server) | 12 MB | 9.9 MB |
| RSS after 50 requests | 10.6 MB | 10.4 MB |
| Build from clean cache | 15 s | 26 s |
| Locking / WAL on Linux | OFD locks, mmap shared memory | SQLite's own unix VFS |
| Per-connection hook | `driver.Open(dsn, initFn)` | global `RegisterConnectionHook` |
| Limits / authorizer | `Conn.Limit`, `Conn.SetAuthorizer` | `sqlite.Limit(*sql.Conn, …)`, `RegisterAuthorizer` |
| Maturity | v0.x, active since 2023 | v1.x, since 2017, widely used |

  Both: WAL, STRICT tables, CHECK constraints with `GLOB` and `date()`,
  generated columns, JSON/JSONB, recursive CTEs in views, `VACUUM INTO`,
  `PRAGMA integrity_check`, `mode=ro` + `query_only`, 8 concurrent writers
  with `_txlock=immediate` + `busy_timeout` and no `SQLITE_BUSY`, arm64
  cross-compile with `CGO_ENABLED=0`. DSN parameters are identical, so
  switching is a two-line change.

  **Pick: ncruces/go-sqlite3** (smaller dependency tree, clean
  per-connection init hook). Fallback: modernc.

- **Found in the spike:** `mode=ro` + `query_only=1` still permits
  `ATTACH DATABASE`, which can create files and read other databases. The
  `sql` subcommand also sets `SQLITE_LIMIT_ATTACHED` to 0 and installs an
  authorizer denying ATTACH and PRAGMA writes.

## PWA share target (M6)

Web Share Target works only for an *installed* PWA; Chrome on Android
supports it ([MDN](https://developer.mozilla.org/en-US/docs/Web/Progressive_web_apps/Manifest/Reference/share_target)).
Use `method: GET` to a page with a pre-filled "add to backlog" form, so the
share has no side effect and needs no CSRF exemption.

## AntennaPod (stretch)

From `PodDBAdapter.java` on AntennaPod's `develop` branch: the exported
database has `Feeds` (title, `download_url` = feed URL), `FeedItems`
(`read` flag, `feed`), `FeedMedia` (`playback_completion_date`,
`last_played_time`, `played_duration`). It keeps only the *last* play time
per episode, not a history, so "which shows in which year" is reliable only
going forward from regular exports. Feed URL → Podcast Index
`/podcasts/byfeedurl`.
