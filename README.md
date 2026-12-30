# Butaca

[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/mechie/butaca/badge)](https://scorecard.dev/viewer/?uri=github.com/mechie/butaca)

![Butaca banner: "Watch, read, play, listen, log."](docs/banner.png)

A self-hosted media library meant as a one-stop shop for reading, watching, playing, and listening lists.
Also tracks recommendations, scores, notes, and stats.
Integrates with various media info providers.
Supports English and Catalan.

![Four Butaca mobile screenshots: the home screen, a game's play history and achievements from Steam, a show's seasons, and a year in Stats, in the alternative theme (dark) and language (Catalan).](docs/screenshots/phones.png)

**Requirements**:

- An always-on machine with Docker and enough RAM for two 128MB containers.
- A [Tailscale](https://tailscale.com) tailnet (free plan is enough).
- Optional: free API keys from metadata providers and game stores that require them.
- Optional: additional RAM for a third 128MB container to enable the remote MCP service.

See the [quickstart](docs/quickstart.md) to get up and going.

## Features

![Butaca desktop screenshot showing the home screen.](docs/screenshots/desktop.png)

- **Tracking**: of media (backlog, in progress, library),
  with optional fields to give as much detail as you care to
  (who you were with, who recommended it, a score, thoughts...).
- **Searching**: of media, both in the local library and through free external providers.
  The latter provide descriptions, cover art, runtimes, genres, and other metadata.
  The currently supported providers are:
  - AniList (anime and manga)
  - BoardGameGeek\* (board games)
  - ComicVine\* (comics)
  - Hardcover\* (books)
  - IGDB\* (games)
  - Open Library (books)
  - Podcast Index\* (podcasts)
  - TMDB\* (movies and shows)
- **Updating**: providers are polled regularly for new seasons, sequels, wishlists, and so on.
- **Syncing**: your game libraries from Epic Games\*, GoG\*, itch.io\*, and Steam\*.
  Also pulls in game activity and achievements from Steam,
  and your wishlists from Epic Games, GoG, and Steam.
- **Importing**: podcast history can be pulled via AntennaPod backups,
  and your Battle.net library via bookmarklet or copy-paste.
- **Owned games**: remembers which stores you own each game on, so you can tell at a glance where to play it.
  Stores you sync or import are read for you, and the others are filled in from your playthroughs or by hand.
- **Stats**: crawls your history for neat insights (hours watched and played, scoring curve, companions, etc),
  both by year and all-time, and generates the obligatory (and shareable) Wrapped slideshow (below).
- **Mobile**: meant primarily for mobile use (desktop fully supported),
  and installable as a [progressive web application (PWA)](https://web.dev/learn/pwa/installation).
- **Querying**: optionally can run as an [MCP](https://modelcontextprotocol.io) server,
  so AI assistants (local or remote) can search and answer questions about your library
  as well as help with updates such as adding or removing works from your backlog, logging passes, and so on.

\*: these providers require registering an account with them to access their API,
    and are thus disabled by default.
    To enable them, provide working credentials to Butaca.

![Five cards from a Butaca Wrapped: titles this year, the mix of types, achievements, hours played, and the year's top six.](docs/screenshots/wrapped.webp)

### Planned Features

- more Catalan metadata
- logging while offline
- additional providers

## Human-facing Documentation

Written by human maintainers:

- [README](README.md)
- [Quickstart](docs/quickstart.md): setting Butaca up.
- [Self-hosting](docs/self-hosting.md): companion to the Quickstart guide with more info.
- [AI assistants](docs/assistants.md): tooling for letting AI read your info on Butaca.

## AI-facing Documentation

Written mostly by AI, with incomplete human proofreading.
Not recommended for direct reading by humans:

- [Security](docs/security.md): who can reach what, and how.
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

## License

- The project is [MIT](LICENSE) licensed.
- The Figtree, Atkinson Hyperlegible and Atkinson Hyperlegible Mono typefaces are used under the SIL Open Font License.
- Go's image/jpeg library is forked under their BSD-3-Clause license.
-  All trademarks, logos, and brand names are the property of their respective owners and are used for identification purposes only.
