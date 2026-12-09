# Butaca

![Butaca](docs/banner.png)

Butaca keeps track of what you watch, read, play and listen to: movies,
shows, anime, books, comics, games, board games, podcasts and live events,
in one library with scores, notes, a backlog and a year in review. You run
it on your own server and use it from your phone, installed as a web app,
over [Tailscale](https://tailscale.com).

![Four phone screens: home with what's in progress and the backlog's next titles; a show's page with its status, score, links and seasons; a year's stats by type; home in the dark theme, in Catalan](docs/screenshots/phones.png)

**Who it's for**: people who keep lists of what they've seen and read
and want them in one place they own, and who run a home server with
Docker or are happy to start. Several people can share a server; each
has their own library.

**Status**: version 0.1.0, used daily by its author as their only
library. It's a one-person project, so features follow what that person
needs. Upgrades migrate the database in place after taking a snapshot,
and are tested against every earlier schema version. The interface is in
English and Catalan.

**What you need**:

- An always-on machine with Docker (linux/amd64 or linux/arm64). Butaca
  is a single Go binary with SQLite built in and runs in under 128 MB of
  memory.
- A Tailscale account; the free plan is enough. Butaca has no sign-in
  page: Tailscale tells it who each request comes from, and only devices
  on your tailnet, or ones you share it with, can reach it.
- Optionally, free API keys for metadata providers. Books (Open Library)
  and anime and manga (AniList) need none; movies and shows need a TMDB
  key.

**Get started** with the [quickstart](docs/quickstart.md): a Compose
file, a Tailscale sidecar, your first sign-in and a TMDB key, in about
fifteen minutes.

## What it does

![Home on a wide screen, with the side rail](docs/screenshots/desktop.png)

- **Tracking**: add titles from a provider search or by hand. Log each
  time you watch, read or play something, with dates as precise as you
  remember them, a score, who you were with and who recommended it. Keep
  a backlog in your own order (drag to reorder), filter the library and
  save the filters as views, write notes in a little Markdown, and group
  titles into collections. Most actions can be undone, from the
  notification after them or from a title's history. Deleted titles go
  to a Trash.
- **Metadata and covers** from TMDB (movies, and shows with their
  seasons), Hardcover and Open Library (books), IGDB (games), AniList
  (anime and manga), ComicVine (comics), Podcast Index (podcasts) and
  BoardGameGeek (board games). New seasons and new books or films in a
  series are picked up in the background. An anime found on TMDB is
  moved to its AniList entry, which splits it into seasons the way anime
  fans count them. A wrong match can be fixed from the title's menu.
- **Board games and live events**: plays with winners and win rates;
  concerts, theatre and other events with venue, city and performers.
- **People**: the friends you watch with and who recommend things, with
  aliases and photos, and what each of them recommended.
- **Imports**: podcast history from an AntennaPod backup, with a review
  queue for the matches it isn't sure of, and your Steam library, kept in
  sync with your play time. A quick-rating mode scores imported titles
  one card at a time.
- **Inbox**: new seasons of shows you finished, new entries in series
  you follow, and Steam games you played but don't track yet.
- **Stats**: a year in review for each year and for all time, and your
  own rankings for a year ("my #1 book of 2024").
- **On the phone**: installs as an app; on Android, sharing a link from
  another app adds it to the backlog.
- **Export** of everything, as JSON or as CSV files.
- **AI assistants**: a read-only [MCP](https://modelcontextprotocol.io)
  server, so an assistant such as Claude or ChatGPT can answer questions
  about your library, from an agent on the server or, optionally, from
  an app on your phone.
- **Looks**: light and dark themes, and each title's cover tints its page.

Not built yet: Catalan descriptions, importing an export back, logging
while offline, emptying the Trash, and runtimes, page counts and genres
in stats.

## Documentation

- [Quickstart](docs/quickstart.md): from nothing to Butaca on your phone.
- [Self-hosting](docs/self-hosting.md): commands, configuration,
  deploying, sharing with others, updates and backups.
- [Security](docs/security.md): who can reach what, and how.
- [AI assistants](docs/assistants.md): `butaca sql`, the MCP server and remote MCP.
- [Schema](docs/schema.md): the database tables and views, with example
  queries, and the export format.
- [Development](docs/development.md): building, testing and sending a
  change.
- [Decisions](docs/decisions.md): what was decided, why, and what was
  rejected.
- Research: [providers](docs/research/providers.md) (rate limits and
  terms), [infrastructure](docs/research/infra.md),
  [remote MCP](docs/research/mcp.md), [covers](docs/research/covers.md),
  [AntennaPod](docs/research/antennapod.md).

## Dependencies

| Module | Why |
| --- | --- |
| `github.com/ncruces/go-sqlite3` | SQLite without CGO (SQLite compiled to Wasm and translated to Go), so the binary is static and the image distroless. Chosen over `modernc.org/sqlite` for its smaller dependency tree and per-connection init hook; see `docs/research/infra.md`. |
| `golang.org/x/image` | Shrinking covers (`internal/covers`): WebP decoding and Catmull-Rom scaling, which the standard library lacks. Pure Go, so a malformed image from a provider can't corrupt memory the way it could in a C image library. |
| `golang.org/x/sync` | The byte budget that cover downloads share (`semaphore.Weighted`), which waits in order and respects cancellation. |

Its own dependencies (`ncruces/go-sqlite3-wasm`, `ncruces/julianday`,
`golang.org/x/sys`) come from the same author or the Go project.

The MCP server (`internal/mcp`) and remote MCP's OAuth server
(`internal/oauth`) use only the standard library: the official Go SDK
would add ten modules and still leave the authorization server to write
(`docs/decisions.md`, "MCP").

The interface's typeface, Figtree (SIL Open Font License,
`internal/web/static/fonts/OFL.txt`), is served from `static/fonts/` as
two variable woff2 subsets, Latin and Latin Extended, about 30 KB
together; the Content-Security-Policy allows no other origin.

`internal/covers/jpeg16` is a copy of the standard library's JPEG decoder
(BSD-style licence, in its `LICENSE`), changed to keep a progressive
file's coefficients in half the memory, so large book covers fit the
decoding budget (`docs/decisions.md`, "Covers").

Development tools stay out of the binary, in their own modules:

- `tools/`: staticcheck, gosec and govulncheck, which `make` runs with
  `go tool`. gosec pulls in a large tree (AI SDKs for its autofix, gRPC,
  cloud clients), which its own module keeps out of the app's `go.mod`.
- `e2e/`: `github.com/chromedp/chromedp`, which drives Chrome over the
  DevTools protocol from Go, so the browser tests need no Node. It brings
  `chromedp/cdproto` and `go-json-experiment/json`.
