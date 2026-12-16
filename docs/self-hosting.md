# Self-hosting

How to run, configure, update and backup Butaca.
For a first install, see the [quickstart](quickstart.md).

## Commands

```
butaca serve                               run the app (applies pending migrations first)
butaca migrate                             apply pending migrations and exit
butaca sql QUERY                           run one read-only query and print the rows
butaca mcp                                 serve the library read-only to an MCP client (MCP over stdio)
butaca mcp grants [-all]                   list every user's remote MCP connections and tokens
butaca mcp revoke ID                       revoke the given remote MCP connection or token
butaca snapshot                            write a verified snapshot to the backup folder, prune old ones
butaca restore FILE                        replace the database with a snapshot (app must be stopped)
butaca export -login L [-format json|csv]  L's data as JSON, or a zip of CSVs
butaca import antennapod -login L BACKUP   import L's podcast history (-plan previews)
butaca import export -login L FILE         import an export into L's empty library (-dry-run previews)
butaca version                             print the version
butaca help                                list every command, flag, and environment variable
butaca <command> -h                        explain <command>
```

## Configuration

Butaca uses environment variables for configuration.

The main variables:

| Variable | Default | Notes |
| --- | --- | --- |
| `BUTACA_ALLOWED_LOGINS` |  | Comma-separated Tailscale logins allowed in. Empty refuses everyone. |
| `BUTACA_DATA_DIR` | `/data` | Holds `butaca.db` and any images Butaca stores (covers, portraits). |
| `BUTACA_BACKUP_DIR` | `/backups` | Where snapshots go. |
| `BUTACA_ADDR` | `127.0.0.1:8080` when running standalone <br/> `unix:/run/butaca/butaca.sock` in Docker | Anything that can connect gets full access, so Butaca refuses a TCP address other than loopback. |
| `BUTACA_SNAPSHOT_TIME` | `03:30` | Local time of the nightly snapshot. |
| `BUTACA_HEALTH_BACKUP_HOURS` | `36` | The health check fails when the newest snapshot is older than this. `0` turns that check off. |
| `BUTACA_HEALTH_MIN_FREE_MB` | `256` | The health check fails when the data or backup folder's disk has less free than this, or than twice the database. `0` turns that check off. |
| `TZ` | UTC | Time zone for snapshot names, the snapshot schedule, and the dates the AntennaPod import reads. |
| `BUTACA_CONTACT` |  | An email address to put in the User-Agent sent to providers. Open Library allows more requests with one. |
| `TMDB_READ_ACCESS_TOKEN` |  | TMDB v4 read access token. Enables movie and show search via TMDB. |
| `BUTACA_TMDB_MAX_AGE_DAYS` | `180` | How long TMDB data may be kept. Works are re-fetched 30 days before; metadata that isn't refreshed in time is deleted. **TMDB's terms allow at most 6 months, so a value above about 180, or 0 (no limit), breaks them.** |
| `HARDCOVER_API_KEY` |  | Hardcover token. Enables book search via Hardcover. |
| `IGDB_CLIENT_ID`, `IGDB_CLIENT_SECRET` |  | Twitch application credentials. Enables game search via IGDB. |
| `COMICVINE_API_KEY` |  | ComicVine API key. Enables comics search via ComicVine. |
| `PODCASTINDEX_API_KEY`, `PODCASTINDEX_API_SECRET` |  | PodcastIndex API key. Enables podcast search via Podcast Index. |
| `BGG_TOKEN` |  | BoardGameGeek application token. Enables board game search via BGG. |
| `STEAM_API_KEY` |  | Steam API key. Enables Steam sync for users that set their SteamID. |
| `BUTACA_MCP_ADDR` |  | `unix:/path` of remote MCP's public socket. Enables the remote MCP. |
| `BUTACA_MCP_URL` |  | Remote MCP's public origin, usually `https://butaca-mcp.<tailnet>.ts.net` (the Funnel sidecar's name). Required with `BUTACA_MCP_ADDR`. |
| `BUTACA_APP_URL` |  | The app's tailnet origin, usually `https://butaca.<tailnet>.ts.net`. Required with `BUTACA_MCP_ADDR`, and must differ from `BUTACA_MCP_URL`. |
`https://claude.ai/api/mcp/auth_callback` | Comma-separated OAuth callback URIs that assistants may register (see [assistants.md](assistants.md#remote-mcp)). Loopback (`http://127.0.0.1:<any port>/...`) is always allowed. |

Additional variables that are seldom used, or only for testing,
can be listed using the `butaca help` command.

## Deploying

Butaca uses Tailscale as its authentication layer,
so it must only be reachable through Tailscale Serve.
The default Docker Compose setup does this with a tagged Tailscale sidecar container,
which proxies traffic to and from Butaca over a unix socket.

Pull the image (`ghcr.io/mechie/butaca`, published from `v*` tags;
`gh attestation verify oci://ghcr.io/mechie/butaca:<version> --repo mechie/butaca`
checks it was built here from that tag)
or build it (`docker build --tag butaca:<version> --build-arg VERSION=<version> .` from the repo),
then add both services from [`compose.example.yml`](../compose.example.yml) to your stack:

1. In the [Tailscale admin console](https://login.tailscale.com/admin),
   turn on MagicDNS and HTTPS Certificates,
   add a tag such as `tag:butaca` to `tagOwners`,
   and create a one-use auth key with that tag.
1. Put `TS_AUTHKEY=<key>` in `butaca/tailscale.env` next to the compose file,
   and copy [`deploy/tailscale/serve.json`](../deploy/tailscale/serve.json) into `butaca/serve/`.
1. Run `docker compose up --detach butaca butaca-ts`.
   The sidecar registers as `https://<hostname>.<tailnet>.ts.net` and fetches its certificate.
   It keeps its state in the `butaca-ts-state` volume and uses the key only once.

### Letting other people in

Anyone else on your tailnet,
or that has the `butaca` node shared with them,
can be given access to Butaca by setting their username in `BUTACA_ALLOWED_LOGINS`.

### Remote MCP (optional)

Remote MCP lets AI assistants read your library through a public
endpoint ([assistants.md](assistants.md#remote-mcp)). It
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
5. Connect from an assistant ([assistants.md](assistants.md#remote-mcp)).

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
   snapshot in, expires all remote MCP sign-in codes,
   and copies back any backed-up covers that are missing.
   It refuses if `-wal`/`-shm` files exist, since that means the app is
   still running; after a crash, add `-force`.
3. Snapshots include assistant connections/tokens,
   so if any were revoked in the intervening period this may be undone.
   If you're unsure of their status as of when the application went down,
   we recommend nuking all of them when restoring a database
   and asking any users to re-authenticate with the MCP:
   ```
   docker compose run --rm --no-deps butaca migrate
   docker compose run --rm --no-deps butaca mcp grants
   docker compose run --rm --no-deps butaca mcp revoke ID  # for each ID returned by `butaca mcp grants`
   ```
4. Start it again with `docker compose start butaca`,
   check that `docker ps` shows it healthy, and open the app.

Butaca never removes the `replaced-*` folders; delete them once you're
happy with the restore.

### The health check

The snapshot job and the job queue only log their failures, so the
image's healthcheck (`butaca healthcheck`, which calls `/healthz`) marks
the container unhealthy when any of these is true:

- **database:** the database doesn't answer.
- **backups:** the newest snapshot is older than
  `BUTACA_HEALTH_BACKUP_HOURS` (36 by default: one missed night shows the
  next afternoon; at most 8760), there is none, or the backup folder
  can't be read. For an hour after Butaca starts this check passes, so
  the startup snapshot has time to finish; after that a restart doesn't
  hide an old snapshot.
- **disk:** the data or backup folder's disk has less free than
  `BUTACA_HEALTH_MIN_FREE_MB`, or than twice the database: room for a
  snapshot and for SQLite's write-ahead log. The covers mirrored into
  the backup folder aren't counted in that.
- **jobs:** the job runner hasn't finished a job, or a look for one, in
  an hour: it's stuck in a job or stopped. A long wait on a provider's
  rate limit or retry-after inside one job can trip it too, and it
  clears once the job ends.

`/healthz` answers `ok`, or 503 and the names of what fails
(`unhealthy: backups, disk`); anyone on the tailnet can call it, so the
reasons, with paths and sizes, go to the log, once when a check starts
failing and once when it passes again. The other checks are looked at
at most every 30 seconds, one look at a time; a check that hangs (a
stalled network mount, say) counts as failing until it returns. `docker ps` shows the state, and `docker
inspect --format '{{json .State.Health}}' butaca` shows which checks fail.

Docker doesn't restart an unhealthy container, and a restart wouldn't
fix any of these. Don't hand the check to an auto-restart tool (or run
Butaca under Swarm, which replaces unhealthy containers); point a
monitor or notifier at the health state instead.

### Restore drill

Test a restore after changing the deployment: stop the app, run `docker
compose run --rm --no-deps butaca snapshot`, `restore` that file, start
the app, and check that every table's row count and the export (apart
from `exported_at`) match the database it replaced. The test suite runs
the same steps on the demo library (`TestRestoreDrill`), so the drill
is about what tests can't see: your volumes, file owners and image.
