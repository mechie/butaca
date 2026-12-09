# Butaca

![Butaca](docs/banner.png)

A self-hosted tracker for everything you watch, read, play and listen to.
One Go binary with an embedded SQLite database, server-rendered HTML, meant
to be installed on a phone as a PWA and reached over a tailnet only.

What it does:

- **Tracking**: works entered by hand or found on a provider; passes with
  fuzzy dates, scores, companions and recommenders; a ranked backlog
  (drag to reorder); library filters and saved views; a year in review; notes
  in a little Markdown (emphasis, lists, quotes, spoilers, links); people
  and aliases, with photos framed in the browser; collections; undo from
  an item's history, or from the toast after marking something done,
  moving it in the backlog, logging a play or splitting a whole-show pass
  into seasons; a Trash.
- **Metadata and covers**: TMDB (movies and shows, with seasons),
  Hardcover and Open Library (books), IGDB (games), AniList (manga, and
  anime shows built from their sequel chains), ComicVine (Western comics),
  Podcast Index, BoardGameGeek (board games). A slow background sweep
  keeps anime and TV shows' seasons, and book and film series, up to
  date. Wikidata links anime to TMDB, so a TMDB link or search hit for an
  anime finds the AniList show, and an anime added or matched from TMDB
  is moved to AniList (or reviewed when its seasons don't line up). A wrong match is fixed
  from the item's menu, by search or a pasted link; the same menu
  refreshes a title from its source, keeping what the source no longer
  sends. Titles added by hand take an uploaded cover.
- **Other types**: board game plays with win rates; live events with
  venue, city and performers.
- **Imports**: podcast history from AntennaPod, matched to providers
  afterwards through a review queue, then quick-rating mode to backfill scores one card at a time
  (with games' completion and books' format); a Steam sync, with an
  inbox for picking which owned games to track and hours that follow
  Steam.
- **Inbox**: new seasons of shows you'd finished, new entries in series
  you follow, and Steam games you played but don't track yet, to start,
  log, put on the backlog or skip.
- **Extras**: year rankings ("my #1 book of 2024"), stats (each year in
  review, and all time), an Android share target (share a link into the backlog, with a
  "Recommended by" prompt), a full export as JSON or CSV.
- **AI assistants**: `butaca mcp`, a read-only MCP server for agents on the
  server, and an opt-in remote MCP endpoint for assistants on the phone.
- **Languages**: English and Catalan (Settings → Language, or the
  browser's). In Catalan, movies and shows go by TMDB's Catalan titles.
- **Looks**: light and dark themes (Settings → Appearance, or the
  device's), with each title's cover tinting its page.

Not yet: Catalan descriptions, a CSV import of the export, logging while
offline, purging the Trash, runtimes, page counts and genres in stats.

## Commands

```
butaca serve        run the app (applies pending migrations first)
butaca sql QUERY    run one read-only query and print the rows
butaca mcp          serve the library read-only to an MCP client (over stdio)
butaca snapshot     write a verified snapshot to the backup folder, prune old ones
butaca restore FILE replace the database with a snapshot (app must be stopped)
butaca export -login L [-format json|csv]  L's data as JSON, or a zip of CSVs
butaca import antennapod -login L BACKUP   import L's podcast history (-plan previews)
butaca version      print the version
```

`butaca help` lists every command, flag and environment variable;
`butaca <command> -h` explains one command.

In the container: `docker exec butaca butaca sql "SELECT * FROM v_library"`.
[`docs/schema.md`](docs/schema.md) describes the tables and views, with
example queries, and the export format.

`butaca sql` opens the database with `mode=ro` and `query_only`, sets
`SQLITE_LIMIT_ATTACHED` to 0, installs an authorizer that allows only
reads, functions and read-only pragmas, and refuses any statement SQLite
doesn't consider read-only (such as `VACUUM INTO`, which would write a new
file). It runs one statement per call.

### Asking an assistant: `butaca mcp`

`butaca mcp` is a read-only [Model Context Protocol](https://modelcontextprotocol.io)
server on stdin/stdout, for an MCP client on the server itself (a CLI agent
such as Claude Code or Codex). It opens the database exactly as `butaca sql`
does, so it cannot write, attach other files or change settings, and it
opens no port. Register it with your client, e.g. Claude Code:

```
claude mcp add butaca -- docker exec -i butaca butaca mcp
```

or in a project's `.mcp.json`:

```json
{
  "mcpServers": {
    "butaca": {"command": "docker", "args": ["exec", "-i", "butaca", "butaca", "mcp"]}
  }
}
```

With several users, add `-login <login>`; against a snapshot, run
`butaca mcp -db <snapshot>` instead. Its tools:

| Tool | Answers |
| --- | --- |
| `search_library` | entries by title, type, status, year consumed, score, tag, backlog |
| `entry` | one entry in full: passes, companions, notes, recommenders, collections |
| `year_summary` | a year by type: counts, average scores, the year's ranking |
| `person` | what someone recommended (with the average score) and what was shared with them |
| `backlog` | the backlog in priority order |
| `schema` | `docs/schema.md`, for writing SQL |
| `query` | one read-only SQL statement (100 rows by default, at most 1000; 10 s) |

Titles are in the user's language setting (Settings → Language) where
TMDB has one, and a title in any language finds an entry. The task tools
only return the `-login` user's rows; `query` reads the
whole file, as `butaca sql` does (anyone who can run it can run that).
Output is tab-separated text, sorted deterministically. Logs go to stderr.

### Assistants on the phone: remote MCP

Off unless `BUTACA_MCP_ADDR` is set (setup: "Remote MCP" under
Deploying). Design, threat model, token lifetimes and rate limits:
[`docs/research/mcp.md`](docs/research/mcp.md).

- **Connecting**: add the URL shown in Butaca's Settings,
  `https://<mcp node>.<tailnet>.ts.net/mcp`, to the assistant as a remote
  MCP server (often a "custom connector"). It opens Butaca's consent page,
  on the tailnet: the device must be on it. Allow, and the connection
  appears in Settings → Assistant connections, where it can be revoked.
- **Which assistants**: any MCP client that signs in with OAuth and
  Dynamic Client Registration, once its callback is allowed. CLI agents
  (Codex CLI, Kimi CLI, …) use loopback callbacks, always allowed. Hosted
  assistants call from their vendor's cloud and need their callback in
  `BUTACA_MCP_REDIRECT_URIS`; each one added lets anyone with an account
  there try to get a user to approve their connection, so allow only the
  ones your users use:

  | Assistant | Callback |
  | --- | --- |
  | Claude (add it on the web; then every Claude app has it) | `https://claude.ai/api/mcp/auth_callback` (the default) |
  | ChatGPT (developer mode, on the web) | `https://chatgpt.com/connector_platform_oauth_redirect` |
  | Antigravity | `https://antigravity.google/oauth-callback` |
  | Others (Grok, Le Chat, …) | unpublished: a refused registration logs the callback it asked for |

  The Gemini app can't connect: it needs wildcard callbacks.
- **Tokens**: for clients that take a pasted bearer token rather than
  signing in (the OpenAI, xAI and Gemini APIs, scripts), Settings →
  Assistant connections → New token makes one, shown once. It reads what
  a connection reads; send it as `Authorization: Bearer <token>` to the
  same URL.
- **Who**: logins in `BUTACA_MCP_LOGINS` that are also in
  `BUTACA_ALLOWED_LOGINS`. Each connection reads only its own user's
  library. Taking a login off either list ends its connections at their
  next use.
- **Tools**: the task tools above; no `query` or `schema`, which read
  every user's rows.
- **Expiry**: each connection or token lasts as long as its user picks
  when making it (30 days, 90 days, a year, or until revoked; the last
  choice is offered next). Being unused doesn't end one; Settings shows
  when each was last seen.
- **Operator**: `butaca mcp grants` lists every user's connections and
  tokens, `butaca mcp revoke ID` ends one.

## Configuration

Environment variables; secrets (provider keys) go in an env file outside
the repo. Covers are downloaded (or uploaded) into `covers/` inside
`BUTACA_DATA_DIR`, shrunk to a JPEG 400 px wide (at most 800 tall) and a 160×240 thumbnail;
people's photos go there too, as 320 px squares.

| Variable | Default | |
| --- | --- | --- |
| `BUTACA_ALLOWED_LOGINS` | (none) | Comma-separated Tailscale logins allowed in. Empty refuses everyone. |
| `BUTACA_DATA_DIR` | `/data` | Holds `butaca.db`. |
| `BUTACA_BACKUP_DIR` | `/backups` | Snapshots go here. |
| `BUTACA_ADDR` | `127.0.0.1:8080`; in the image, `unix:/run/butaca/butaca.sock` | `unix:/path` for a Unix socket (the compose setup), or `host:port`. Anything that can connect can claim any login, so a TCP port beyond loopback is refused. |
| `BUTACA_SNAPSHOT_TIME` | `03:30` | Local time of the nightly snapshot. |
| `TZ` | UTC | Time zone for snapshot names, the schedule, and the dates the AntennaPod import reads. |
| `BUTACA_CONTACT` | (none) | An email put in provider User-Agents; raises Open Library's rate limit. |
| `TMDB_READ_ACCESS_TOKEN` | (none) | TMDB v4 read token; enables movie and show search. |
| `BUTACA_TMDB_MAX_AGE_DAYS` | `180` | How long TMDB data may be kept. Works are re-fetched 30 days before; data that couldn't be refreshed in time is dropped (the snapshot and cover, never your entries). **TMDB's terms allow at most 6 months: anything above ~180, or `0` (no limit), breaks them.** |
| `HARDCOVER_API_KEY` | (none) | Hardcover token; enables book search there. Open Library (books) and AniList (manga, anime) need no key and are always on. |
| `IGDB_CLIENT_ID`, `IGDB_CLIENT_SECRET` | (none) | Twitch app credentials; enable game search on IGDB. |
| `COMICVINE_API_KEY` | (none) | Enables Western comics search on ComicVine. |
| `PODCASTINDEX_API_KEY`, `PODCASTINDEX_API_SECRET` | (none) | Enable podcast search on Podcast Index. |
| `BGG_TOKEN` | (none) | BoardGameGeek application token (boardgamegeek.com/applications); enables board game search. |
| `STEAM_API_KEY` | (none) | Steam Web API key; enables the Steam sync. Each user then sets their own SteamID64 in Settings (their profile's game details must be public). With IGDB configured, owned games are matched to IGDB by app ID. |
| `BUTACA_MCP_ADDR` | (off) | `unix:/path` of remote MCP's public socket; turns remote MCP on. A socket only, never a port. |
| `BUTACA_MCP_URL` | (none) | Remote MCP's public origin, `https://<mcp node>.<tailnet>.ts.net` (the Funnel sidecar's name). Required with `BUTACA_MCP_ADDR`. |
| `BUTACA_APP_URL` | (none) | The app's tailnet origin, `https://<app node>.<tailnet>.ts.net`, where users consent. Required with `BUTACA_MCP_ADDR`; must differ from `BUTACA_MCP_URL`. |
| `BUTACA_MCP_LOGINS` | (none) | Comma-separated logins that may connect remotely; each must also be in `BUTACA_ALLOWED_LOGINS`. Empty: nobody. |
| `BUTACA_MCP_REDIRECT_URIS` | `https://claude.ai/api/mcp/auth_callback` | Comma-separated OAuth callbacks hosted assistants may register (see "Assistants on the phone"). Loopback ones (`http://127.0.0.1:<any port>/…`) are always allowed. |

A type without a configured provider is added by hand. `butaca help`
lists the rest: `BUTACA_LOG_LEVEL`, `BUTACA_INSECURE_TCP`, and the
provider addresses only tests change.

## Security model

- **Identity** comes from the `Tailscale-User-Login` header that Tailscale
  Serve adds (and strips from client requests). Requests without it, or
  with a login not in `BUTACA_ALLOWED_LOGINS`, get 403. This is only safe
  if nothing but Serve can reach the app. So Serve runs in a Tailscale
  sidecar container that is its own tailnet node, and talks to Butaca over
  a Unix socket in a volume only the two containers mount. Butaca listens
  on no TCP port and publishes none: other containers, and processes on the
  host, have nothing to connect to. What remains trusted is the Docker
  engine and whoever can run `docker` on the host. Don't swap this for a
  published loopback port with Serve on the host: on Docker Desktop every
  container can reach those (see `docs/decisions.md`).
- `/healthz` needs no identity (the container's healthcheck calls it) and
  reveals nothing but whether the database answers. It is reachable from
  the tailnet.
- The container runs as a non-root user with a read-only root
  filesystem, no capabilities, and a network of its own: the sidecars
  share only their socket's volume with it (`compose.example.yml`).
  Logs are rotated (Docker keeps them forever by default, and anyone can
  make the public MCP endpoint log).
- Cross-origin form posts are refused (`net/http.CrossOriginProtection`).
  Every response carries a strict same-origin Content-Security-Policy, and
  `Cross-Origin-Resource-Policy: same-origin`, so other sites can't load
  even an image from it.
- **Notes** are shown through Butaca's own Markdown renderer
  (`internal/markdown`): the note's text is always escaped, raw HTML shows
  as typed, the only tags are the renderer's own, and links go only to
  http(s) URLs with a host and no credentials. A fuzz test checks the
  output against that list.
- **Between users**, every query is scoped to the login, and what hangs
  off the shared catalog is too: a work's history shows only your own
  edits and provider changes since you added it, and covers and shared
  collections only reach users who have the work. IDs in URLs, forms and
  remote MCP are opaque (`internal/pid`), so they don't count what others
  add. Two things are left, by design: provider responses are cached for
  everyone (searches for 7 days), so a search that answers instantly was
  made recently by someone; and deleting an entry removes it from your
  library, not from the catalog (nothing is hard-deleted), though no one
  without that work can see it. `butaca sql` and local `butaca mcp` read
  the whole file: they are for whoever runs the server.
- Logs carry the login, method, path and status; never other headers,
  query strings or environment values.
- **Remote MCP** (when on) is the only public surface: a second socket,
  published by a second sidecar node that alone has Funnel. It answers
  `/mcp` and the OAuth routes and 404s everything else; only a bearer
  token counts there, and consent happens on the tailnet
  ([`docs/research/mcp.md`](docs/research/mcp.md)).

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

To build the image locally: `docker build -t ghcr.io/mechie/butaca:<version> --build-arg VERSION=<version> .`

### Letting other people in

Share the app's node with them instead of inviting them into the
tailnet: admin console → Machines → `butaca` → Share, with a single-use
invite. Whoever accepts reaches that machine and nothing else of yours,
and it can't connect to their devices. Serve sends their login like
anyone's, so add it to `BUTACA_ALLOWED_LOGINS` from the refused-login log
line, as on first login (it is the account they accepted with, which may
not be the address you invited).

A tailnet *member*, by contrast, reaches whatever the policy lets `*`
reach: with the default allow-all rule, every machine on the tailnet,
the host's other services included. If you keep that rule, narrow it to
your own devices (`"src": ["autogroup:member"]`, since `*` includes shared
users too) and allow shared users only the app's port:

```json
"grants": [
  {"src": ["autogroup:member"], "dst": ["*"], "ip": ["*"]},
  {"src": ["autogroup:shared"], "dst": ["*"], "ip": ["443"]}
]
```

### Remote MCP (optional)

1. Tailnet policy: add `tag:butaca-mcp` to `tagOwners`, and give that tag
   alone the `funnel` node attribute; grant it no access to anything (it
   only receives Funnel traffic):

   ```json
   "tagOwners": {"tag:butaca-mcp": ["autogroup:admin"]},
   "nodeAttrs": [{"target": ["tag:butaca-mcp"], "attr": ["funnel"]}]
   ```

   If the policy still has the default allow-all rule (`src: ["*"]`),
   the tag can reach every node: narrow that rule so `tag:butaca-mcp`
   is in no rule's `src`.
2. Create an auth key with `tag:butaca-mcp` and put `TS_AUTHKEY=<key>` in
   `butaca/tailscale-mcp.env`; copy
   [`deploy/tailscale/serve-mcp.json`](deploy/tailscale/serve-mcp.json)
   into `butaca/serve-mcp/serve.json`.
3. Add [`compose.mcp.example.yml`](compose.mcp.example.yml) on top of
   your stack (`docker compose -f ... -f ...`, or copy its settings,
   mount and `butaca-mcp-ts` service in). Use 0.1.0 or later: it
   creates `/run/butaca-mcp` owned by Butaca's user, which the new volume
   inherits.
4. `docker compose up -d butaca butaca-mcp-ts`. Check from outside the
   tailnet: `curl https://<mcp node>.<tailnet>.ts.net/.well-known/oauth-protected-resource`
   answers JSON and `curl https://<mcp node>.<tailnet>.ts.net/` 404s. Then
   revoke the key and blank the env file, as for the first sidecar.
5. Connect from an assistant (see "Assistants on the phone").

## Backups

The live database lives in a Docker named volume (fast, and SQLite's WAL
locking is reliable there). Snapshots go to a host folder that the host's
backup tool covers:

- Nightly at `BUTACA_SNAPSHOT_TIME`, and at startup if the newest snapshot
  is over a day old. Also before applying any migration.
- `VACUUM INTO` a `.tmp` file, open it read-only, require
  `PRAGMA integrity_check` = `ok` and Butaca's `application_id`, then
  rename to `butaca-YYYYMMDD-HHMMSS.sqlite3` (the next free second if
  another snapshot took that one). A file with that name is
  always a complete, verified snapshot, in rollback-journal mode, so a
  stock `sqlite3` opens it with no `-wal`/`-shm` files.
- Snapshots can be read only by their owner, the image's user (uid
  65532): on a Linux host, give it the folder
  (`chown 65532:65532 <backups dir>`) and run the backup tool as root.
- Covers are mirrored into `covers/` in the backup folder after each
  snapshot (a cover deleted from the app is deleted there too).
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
   `-wal`/`-shm`) into `/data/replaced-<time>/`, copies the snapshot in,
   and copies back any backed-up covers that are missing.
   It refuses if `-wal`/`-shm` files exist, which means the app is still
   running; after a crash, add `-force`.
3. Start it again: `docker compose start butaca`, check `docker ps` shows it
   healthy, and open the page.

The `replaced-*` folders are never removed automatically; delete them by
hand once you're happy with the restore.

### Restore drill

Repeat it after changes to the deployment or to snapshots: stop the app,
`docker compose run --rm --no-deps butaca snapshot` (with the app
stopped, nothing written afterwards is lost), `restore` that file, start,
and check every table's row count and the export (bar `exported_at`)
match the database it replaced. `TestRestoreDrill` (`cmd/butaca`) runs
these steps on the demo library in every test run and checks the export,
rows, covers and old URLs come back exactly; the deployment (volumes,
owners, the image) is what only this drill covers.

## Development

Go 1.27 and `make`: [`docs/development.md`](docs/development.md) has the
checks, tests, demo library, migrations and packages.

## Dependencies

| Module | Why |
| --- | --- |
| `github.com/ncruces/go-sqlite3` | SQLite without CGO (Wasm build of SQLite translated to Go), so the binary is static and the image distroless. Chosen over `modernc.org/sqlite` for its smaller dependency tree and per-connection init hook; see `docs/research/infra.md`. |
| `golang.org/x/image` | Shrinking covers (`internal/covers`): WebP decoding and Catmull-Rom scaling, which the standard library lacks. Pure Go, so decoding a provider's image can't corrupt memory the way a C image library can. |
| `golang.org/x/sync` | The byte budget cover downloads share (`semaphore.Weighted`), which waits by context and in order. |

The UI's typeface, Figtree (SIL Open Font License, `internal/web/static/fonts/OFL.txt`),
is served from `static/fonts/` as two variable woff2 subsets (Latin and
Latin Extended, ~30 KB together): the CSP allows no other origin.

`internal/covers/jpeg16` is a copy of the standard library's JPEG decoder
(BSD-style licence, in its `LICENSE`), changed to keep progressive files'
coefficients in half the memory, so large book covers fit the decoding
budget (`docs/decisions.md`, "Covers").

Its own dependencies (`ncruces/go-sqlite3-wasm`, `ncruces/julianday`,
`golang.org/x/sys`) come from the same author or the Go project.

The MCP server (`internal/mcp`) and remote MCP's OAuth server
(`internal/oauth`) use the standard library only: the official Go SDK
would bring ten more modules and still leave the authorization server to
write (`docs/decisions.md`, "MCP").

Checks only, in the `tools/` module (never in the binary): staticcheck,
gosec and govulncheck, which `make` runs with `go tool`. gosec brings a
large tree (AI SDKs for its autofix, gRPC, cloud clients); its own module
keeps that out of the app's `go.mod`.

Test only, in the `e2e/` module (never in the binary):
`github.com/chromedp/chromedp` drives Chrome over the DevTools protocol
from Go, so browser tests need no Node. It brings `chromedp/cdproto` and
`go-json-experiment/json`.
