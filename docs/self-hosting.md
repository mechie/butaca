# Self-hosting

How to run, configure, update and back up Butaca. For a first install,
the [quickstart](quickstart.md) is shorter; this is the reference.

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

`butaca help` lists every command, flag and environment variable, and
`butaca <command> -h` explains one command. In the container, run them
with `docker exec butaca butaca ...`. `sql` and `mcp` are described in
[assistants.md](assistants.md).

## Configuration

Butaca reads environment variables. Keep secrets (provider keys) in an
env file outside any repository. Covers, downloaded or uploaded, go in
`covers/` inside `BUTACA_DATA_DIR`, shrunk to a 400 px wide JPEG (at
most 800 px tall) and a 160×240 thumbnail; people's photos go there too,
as 320 px squares.

| Variable | Default | |
| --- | --- | --- |
| `BUTACA_ALLOWED_LOGINS` | (none) | Comma-separated Tailscale logins allowed in. Empty refuses everyone. |
| `BUTACA_DATA_DIR` | `/data` | Holds `butaca.db`. |
| `BUTACA_BACKUP_DIR` | `/backups` | Where snapshots go. |
| `BUTACA_ADDR` | `127.0.0.1:8080`; in the image, `unix:/run/butaca/butaca.sock` | `unix:/path` for a Unix socket (as in the Compose setup), or `host:port`. Anything that can connect can claim to be any login, so Butaca refuses a TCP address other than loopback. |
| `BUTACA_SNAPSHOT_TIME` | `03:30` | Local time of the nightly snapshot. |
| `TZ` | UTC | Time zone for snapshot names, the snapshot schedule, and the dates the AntennaPod import reads. |
| `BUTACA_CONTACT` | (none) | An email address to put in the User-Agent sent to providers; Open Library allows more requests with one. |
| `TMDB_READ_ACCESS_TOKEN` | (none) | TMDB v4 read access token; turns on movie and show search. |
| `BUTACA_TMDB_MAX_AGE_DAYS` | `180` | How long TMDB data may be kept. Works are re-fetched 30 days before; data that couldn't be refreshed in time is dropped (the provider data and cover, never your entries). **TMDB's terms allow at most 6 months, so a value above about 180, or `0` (no limit), breaks them.** |
| `HARDCOVER_API_KEY` | (none) | Hardcover token; turns on book search there. Open Library (books) and AniList (manga, anime) need no key and are always on. |
| `IGDB_CLIENT_ID`, `IGDB_CLIENT_SECRET` | (none) | Twitch application credentials; turn on game search on IGDB. |
| `COMICVINE_API_KEY` | (none) | Turns on comics search on ComicVine. |
| `PODCASTINDEX_API_KEY`, `PODCASTINDEX_API_SECRET` | (none) | Turn on podcast search on Podcast Index. |
| `BGG_TOKEN` | (none) | BoardGameGeek application token (boardgamegeek.com/applications); turns on board game search. |
| `STEAM_API_KEY` | (none) | Steam Web API key; turns on the Steam sync. Each user then sets their SteamID64 in Settings, and their profile's game details must be public. With IGDB configured, owned games are matched to IGDB by Steam app ID. |
| `BUTACA_MCP_ADDR` | (off) | `unix:/path` of remote MCP's public socket; turns remote MCP on. A socket only, never a port. |
| `BUTACA_MCP_URL` | (none) | Remote MCP's public origin, `https://<mcp node>.<tailnet>.ts.net` (the Funnel sidecar's name). Required with `BUTACA_MCP_ADDR`. |
| `BUTACA_APP_URL` | (none) | The app's tailnet origin, `https://<app node>.<tailnet>.ts.net`, where users give consent. Required with `BUTACA_MCP_ADDR`; must differ from `BUTACA_MCP_URL`. |
| `BUTACA_MCP_LOGINS` | (none) | Comma-separated logins that may connect remotely; each must also be in `BUTACA_ALLOWED_LOGINS`. Empty: nobody. |
| `BUTACA_MCP_REDIRECT_URIS` | `https://claude.ai/api/mcp/auth_callback` | Comma-separated OAuth callbacks that hosted assistants may register ([assistants.md](assistants.md#assistants-on-the-phone-remote-mcp) lists them). Loopback ones (`http://127.0.0.1:<any port>/…`) are always allowed. |

A type with no provider configured is still tracked; you add its titles
by hand. `butaca help` lists the rest: `BUTACA_LOG_LEVEL`,
`BUTACA_INSECURE_TCP`, and the provider addresses that only tests change.

## Deploying

Butaca trusts Tailscale to say who each request is from, so it must be
reachable only through Tailscale Serve. The Compose setup does that with
a Tailscale sidecar container, a node of its own on your tailnet, which
proxies to Butaca over a Unix socket; [security.md](security.md) explains
why.

Pull the image (`ghcr.io/mechie/butaca`, published from `v*` tags) or
build it (`docker build -t butaca:<version> --build-arg
VERSION=<version> .`), then add both services from
[`compose.example.yml`](../compose.example.yml) to your stack:

1. In the Tailscale admin console, turn on MagicDNS and HTTPS
   Certificates (DNS page), add a tag such as `tag:butaca` to
   `tagOwners`, and create an auth key with that tag. Tagged nodes don't
   expire. Requests from your own devices still carry your login; only
   requests from tagged devices don't.
2. Put `TS_AUTHKEY=<key>` in `butaca/tailscale.env` next to the compose
   file, and copy [`deploy/tailscale/serve.json`](../deploy/tailscale/serve.json)
   into `butaca/serve/`.
3. Run `docker compose up -d butaca butaca-ts`. The sidecar registers as
   `https://<hostname>.<tailnet>.ts.net` and fetches its certificate. It
   keeps its state in the `butaca-ts-state` volume and uses the key only
   once, so you can then revoke the key and empty the env file.

If you don't know your login, leave `BUTACA_ALLOWED_LOGINS` empty, open
the URL from a tailnet device, and copy the login from the `refused login
not in BUTACA_ALLOWED_LOGINS` line in `docker logs butaca`.

### Letting other people in

Share the app's node with them rather than inviting them to your
tailnet: admin console → Machines → `butaca` → Share, with a single-use
invite. Whoever accepts can reach that machine and nothing else of
yours, and it can't connect to their devices. Add their login to
`BUTACA_ALLOWED_LOGINS` from the refused-login log line, as above: it's
the account they accepted the invite with, which may not be the address
you sent it to.

A tailnet *member* can reach whatever the access policy lets `*` reach;
with the default allow-all rule, that's every machine on the tailnet,
including the host's other services. If you keep that rule, narrow it to
your own devices (`autogroup:member`, since `*` includes shared users
too) and allow shared users only the app's port:

```json
"grants": [
  {"src": ["autogroup:member"], "dst": ["*"], "ip": ["*"]},
  {"src": ["autogroup:shared"], "dst": ["*"], "ip": ["443"]}
]
```

### Remote MCP (optional)

Remote MCP lets AI assistants read your library through a public
endpoint ([assistants.md](assistants.md#assistants-on-the-phone-remote-mcp)). It
needs a second sidecar with Tailscale Funnel.

1. In the tailnet policy, add `tag:butaca-mcp` to `tagOwners` and give
   that tag alone the `funnel` node attribute. Grant it access to
   nothing; it only receives Funnel traffic:

   ```json
   "tagOwners": {"tag:butaca-mcp": ["autogroup:admin"]},
   "nodeAttrs": [{"target": ["tag:butaca-mcp"], "attr": ["funnel"]}]
   ```

   If the policy still has the default allow-all rule (`src: ["*"]`),
   the tag can reach every node: narrow that rule so `tag:butaca-mcp` is
   in no rule's `src`.
2. Create an auth key with `tag:butaca-mcp` and put `TS_AUTHKEY=<key>` in
   `butaca/tailscale-mcp.env`; copy
   [`deploy/tailscale/serve-mcp.json`](../deploy/tailscale/serve-mcp.json)
   into `butaca/serve-mcp/serve.json`.
3. Add [`compose.mcp.example.yml`](../compose.mcp.example.yml) on top of
   your stack (`docker compose -f compose.yml -f compose.mcp.yml`), or
   copy its settings, volume and `butaca-mcp-ts` service into yours.
4. Run `docker compose up -d butaca butaca-mcp-ts`. From outside the
   tailnet, check that `curl https://<mcp node>.<tailnet>.ts.net/.well-known/oauth-protected-resource`
   returns JSON and `curl https://<mcp node>.<tailnet>.ts.net/` returns
   404. Then revoke the key and empty the env file, as for the first
   sidecar.
5. Connect from an assistant ([assistants.md](assistants.md#assistants-on-the-phone-remote-mcp)).

## Updating

Point the compose file's `image:` at the new version and run `docker
compose up -d butaca`. If the new version changes the schema, Butaca
takes a snapshot before migrating. To roll back, go back to the previous
image tag, and if a migration ran, restore the snapshot it took: a
binary refuses to open a database migrated by a newer version.

## Backups

The live database is in a Docker named volume, where SQLite's locking is
reliable. Snapshots go to a host folder for your backup tool to pick up:

- Butaca takes one nightly at `BUTACA_SNAPSHOT_TIME`, one at startup if
  the newest is over a day old, and one before applying any migration.
- A snapshot is written with `VACUUM INTO` to a `.tmp` file, opened
  read-only and checked (`PRAGMA integrity_check` and Butaca's
  `application_id`), then renamed to `butaca-YYYYMMDD-HHMMSS.sqlite3`.
  A file with that name is always a complete, verified snapshot in
  rollback-journal mode, so a stock `sqlite3` opens it without
  `-wal`/`-shm` files.
- Only the image's user (uid 65532) can read snapshots. On a Linux host,
  give it the folder (`chown 65532:65532 <backups dir>`) and run your
  backup tool as root.
- Covers are mirrored into `covers/` in the backup folder after each
  snapshot; a cover deleted from the app is deleted there too.
- Butaca keeps the newest snapshot of each of the last 14 days that have
  one and of each of the last 12 months, and deletes the others. It never
  touches files that aren't named like snapshots.

### Restoring

1. Stop the app: `docker compose stop butaca`.
2. Restore a snapshot with a one-off container of the same image, which
   mounts the same volumes:

   ```
   docker compose run --rm --no-deps butaca restore butaca-YYYYMMDD-HHMMSS.sqlite3
   ```

   This verifies the snapshot, moves the current `butaca.db` (and any
   `-wal`/`-shm` files) into `/data/replaced-<time>/`, copies the
   snapshot in, and copies back any backed-up covers that are missing.
   It refuses if `-wal`/`-shm` files exist, since that means the app is
   still running; after a crash, add `-force`.
3. Start it again with `docker compose start butaca`, check that `docker
   ps` shows it healthy, and open the app.

Butaca never removes the `replaced-*` folders; delete them once you're
happy with the restore.

### Restore drill

Test a restore after changing the deployment: stop the app, run `docker
compose run --rm --no-deps butaca snapshot`, `restore` that file, start
the app, and check that every table's row count and the export (apart
from `exported_at`) match the database it replaced. The test suite runs
the same steps on the demo library (`TestRestoreDrill`), so the drill
is about what tests can't see: your volumes, file owners and image.
