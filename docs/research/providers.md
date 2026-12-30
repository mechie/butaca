# Metadata providers: limits, auth, terms

Each section gives the published rules first, then the
budget Butaca uses. The budgets sit well under the published ceilings:
nothing Butaca does is urgent, and a bulk job (matching an
import) takes minutes at these rates, as a background job.

## Summary

| Provider | Published limit | Butaca budget (app) | Auth |
| --- | --- | --- | --- |
| TMDB | ~40–50 req/s, "could change at any time"; respect 429 | 4 req/s, 4 in flight | v4 read token, `Authorization: Bearer` |
| IGDB | 4 req/s, max 8 open requests; 429 over | 3 req/s, 4 in flight | Twitch client-credentials token + `Client-ID` |
| Hardcover | 60/min, burst 10, 5,000/day (Free); 403 if a request has more top-level fields than the burst | 1 req/s, one top-level field per request, obey `RateLimit` header | `authorization: Bearer <PAT>` |
| OpenLibrary | 1 req/s anonymous, 3 req/s with a User-Agent that names the app and a contact | 1 req/s (2 req/s once a contact is set) | none; User-Agent required |
| OpenLibrary covers | by ISBN/other IDs: 100 per 5 min per IP (403 over); by cover ID or OLID: not rate-limited | cover-ID URLs only | none |
| AniList | 90/min nominal, **currently degraded to 30/min**; burst limiter; 429 + 1-minute timeout | 1 per 3 s (20/min), obey `X-RateLimit-Remaining` / `Retry-After` | none for public data |
| ComicVine | 200 req per resource per hour + "velocity detection" (temporary blocks) | 1 per 20 s for each of two clients, `comicvine:search` and `comicvine:volume` | `api_key` query param; custom User-Agent |
| Podcast Index | no published number; ToS reserves the right to limit | 1 req/s | `X-Auth-Key`, `X-Auth-Date`, `Authorization: sha1(key+secret+date)`, `User-Agent` |
| BoardGameGeek | no official number; usage visible per app at /applications; 202 = queued (collections), 429/503 = back off | 1 per 5 s, 1 in flight; a search is `search` + one batched `thing` (10 IDs) | `Authorization: Bearer <app token>` (registration + approval) |
| Steam Web API | 100,000 calls/day | 1 req/s, 1 in flight; a sync is 1 call per user, 1 per 100 played games, 1 per game with something new unlocked and, with the wishlist on, 1 for it and 1 per 100 games IGDB can't name or date. Icons (a CDN): 10 req/s | `key` query param + SteamID64 |
| itch.io | none published; its own client keeps to 8 req/s | 1 per 2 s, 1 in flight; a sync is 1 call per 500 keys and per 500 games of a bundle, an empty page for each list and 1 for the bundles, about daily. Covers: `img.itch.zone` | `Authorization: Bearer <token>`, each user's own |
| GOG (public profiles, unofficial) | none published | 1 per 2 s, 1 in flight; a sync is 1 request per 50 games (500 games: 10, 20 s). Nothing cached | none: a user name, whose games must be public |
| Epic Games (launcher services, unofficial) | none published | account service 1 per 2 s, library and catalog 2 req/s, 1 in flight each; about 620 requests for a first sync of 600 games (5 min), about 25 a day after | the user's refresh token, replaced on each use |
| Wikidata query service (SPARQL) | 60 s of query time per 60 s per User-Agent and IP, 5 parallel, 30 errors/min; 429 + `Retry-After`, then a temporary ban | 1 query per 5 s, 1 in flight; a linking run is 1 query per ≤ 200 AniList IDs | none; a User-Agent with a contact (403 without) |

## Rules every client follows

The pacing, backoff (`Retry-After` first), circuit breaker (5 failures,
15 min) and cache wiring are `internal/provider/client.go`'s package doc:
one `provider.Client` per provider, shared by handlers and background jobs.
What isn't in the code:

- **Slow down before the quota hits zero** where the provider reports it
  (Hardcover, AniList), rather than after.
- **Cache TTLs**: search results 7 days, detail fetches 30 days. TMDB data
  is refreshed before it is 6 months old (see TMDB terms).
- **Identify ourselves.** `User-Agent: Butaca/<version> (+https://github.com/mechie/butaca)`.
  Open Library and Wikidata also want a contact for the higher limit or at
  all: the `BUTACA_CONTACT` env var, never hard-coded. The demo site is the
  exception: it calls Open Library and AniList from the visitor's browser,
  which sends its own User-Agent (Open Library's preflight refuses a set
  one), so Open Library sees an unidentified client at 1 req/s per
  visitor. Both, and the cover hosts behind every redirect, allow
  cross-origin requests (checked 2026-12-10).
- **Covers are a separate budget** per image host (image.tmdb.org,
  images.igdb.com, shared.akamai.steamstatic.com, img.itch.zone, images.gog-statics.com,
  cdn1.epicgames.com, cdn2.unrealengine.com, assets.hardcover.app, covers.openlibrary.org,
  s4.anilist.co, comicvine.gamespot.com, cf.geekdo-images.com):
  2 req/s each, downloaded once, stored on disk. What each one serves
  (formats, sizes, placeholders for missing covers): `covers.md`.

## Assistants' budgets

An assistant connected with write access (`mcp.md`, "Writes") spends the
same clients as the app, so each connection has its own budget
(`internal/web/assist_budgets.go`):

- **Provider lookups: 10 a minute, 200 a day.** A `find_work` searches
  every provider of a type at once and an `add_work` fetches one work:
  one or two requests each. Ten a minute is half of AniList's 20, the
  tightest budget a film or show search touches, so the app's own
  searches still get through while one connection is busy. Several busy
  at once share the clients: the app's searches slow down, and the
  clients still pace every request.
- **Imported titles: 50 a call, 50 a minute, 200 a day.** Each becomes a matching job,
  paced by the providers' clients like an import's; 200 is a few minutes
  of TMDB matching and an hour of AniList's.
- **Writes: 30 a minute, 500 a day**, database only: a cap on an agent
  stuck in a loop, well past what anyone logs by hand.

## Attribution and branding

Checked 2026-10-27. Butaca credits every provider by name with a link in
Settings → About (A–Z, names only), and each provider work's page links to it at its
source ("View on …"; not IGDB, whose pages use slugs Butaca doesn't keep).
Search results and review candidates link to theirs too, by the provider's
name, IGDB's and Hardcover's from the page or slug their search returns.
Under that, "Also on" links its pages at other sites Butaca has IDs for
(IMDb, MyAnimeList, Steam, Apple Podcasts, and TMDB for anime): plain
links, no API use. Beyond that:

| Provider | Requirement | What Butaca shows |
| --- | --- | --- |
| TMDB | An approved logo, unmodified, less prominent than the app's own mark, plus the notice "This product uses the TMDB API but is not endorsed or certified by TMDB." in an About/Credits section ([FAQ](https://developer.themoviedb.org/docs/faq), [logos](https://www.themoviedb.org/about/logos-attribution)) | The "alt short" logo (`static/brands/tmdb.svg`, as downloaded) at text height next to the notice |
| ComicVine | "On any page you use our data, please link back to us"; don't use the ComicVine name to promote your work ([API page](https://comicvine.gamespot.com/api/)) | The link on every ComicVine work's page; no logo |
| Open Library | A courtesy link back "is appreciated" ([covers API](https://openlibrary.org/dev/docs/api/covers)) | The link on each work's page |
| Podcast Index | Show the attributions its API docs ask for (none found); a license to show its brand features to promote that you use the API; no implied endorsement ([terms](https://github.com/Podcastindex-org/legal/blob/main/TermsOfService.md), §7) | Name and link (its logo is allowed, not required) |
| IGDB | User-facing attribution only for commercial partners ([docs](https://api-docs.igdb.com/)); Twitch's brand rules otherwise | Name and link |
| AniList | Naming guidelines only: an app with "AniList" in its name must say it's unofficial ([terms](https://docs.anilist.co/guide/terms-of-use)) | Name and link |
| Hardcover | Nothing published | Name and link |
| BoardGameGeek | Credit by name; the "Powered by BGG" logo only for public-facing apps | Name and link, and the link on each work's page (Butaca isn't public-facing) |
| Wikidata | None: statements, labels and descriptions are CC0 ([licensing](https://www.wikidata.org/wiki/Wikidata:Licensing)). Wikipedia text (CC BY-SA) and Commons files (per-file licences) aren't | Name and link |

## TMDB

- Rate limit: legacy 40 req/10 s was removed in Dec 2019; current ceiling
  "somewhere in the 40 requests per second range" and "could change at any
  time". Respect 429. Unclear whether per IP or per key.
  [developer.themoviedb.org/docs/rate-limiting](https://developer.themoviedb.org/docs/rate-limiting)
- Auth: v4 read access token as `Authorization: Bearer <token>` works on all
  v3 endpoints (`TMDB_READ_ACCESS_TOKEN`).
- Requests: a search is one; a fetch is two, the details in `en-US`
  (`append_to_response=external_ids`) and again in `ca-ES` for the Catalan
  title and overview. `append_to_response=translations` would add 30–45 KB
  per film or show (11–19 KB per season), over 90% of the response; the
  second fetch costs ~1.5 KB. The add page's search asks in the viewer's
  language. Background refreshes are the age-cap ones plus the daily
  sweep's bounded share: `internal/refresh/sweep.go`.
- Episodes: `/tv/<id>/season/<n>`, one request per season, after a show
  is added or refreshed (`internal/refresh/episodes.go`). Each episode has
  `air_date` and `runtime` (null until it airs); the response also lists
  every episode's crew and guest stars, 50–800 KB a season, so it's cut
  to number, air date and runtime before it's cached or stored. The show's
  own `episode_run_time` is mostly empty and isn't read.
- Catalan: an empty `ca` translation `title` means "same as the original",
  not missing; with `language=ca-ES` the top-level `title`/`name` is filled
  with the default title, so it is never empty. Season and episode names
  come back as generated `Temporada N` / `Episodi N` placeholders and
  overviews are mostly empty, so seasons stay English.
- **`language` changes `poster_path`**: with `ca-ES` it is a Catalan poster
  when one exists. Covers therefore come from the `en-US` fetch.
  `include_image_language` only filters `/images`.
- No rate-limit headers: the client self-paces and relies on 429.
- Anime on TMDB come at the wrong grain: a long show can be one "Season 1"
  (Oshi no Ko), cours merge (Frieren S1 has both), related shows are
  separate (Higurashi Gou/Sotsu), season order may not be watch order. Why
  anime go to AniList: the anime decision in `../decisions.md`.
- **A 1 January is mostly a year with no known day**: checked 2026-12-24,
  10 to 50 times more films and shows are dated to it than to the 2nd,
  and `/movie/<id>/release_dates` repeats it. Stored as the year until
  Wikidata has a day (below). Season dates are kept as sent.
- A `runtime` of 0 is unknown.
- Festival premieres carry the festival year on TMDB, a year before the
  release, so matching allows year ±1.
- Images: `https://image.tmdb.org/t/p/<size>/<file_path>`; sizes from
  `/configuration`. Use `w500` for covers.
- `/collection/<id>` lists a collection's films (`parts`, unordered, each
  with `release_date`, announced ones included); `language=ca-ES` gives
  Catalan names. One request.
- `/find/<imdb id>?external_source=imdb_id` maps an IMDb ID to a movie,
  show, or an episode's or season's `show_id` (one request).
  [Image basics](https://developer.themoviedb.org/docs/image-basics)
- Terms ([API terms of use](https://www.themoviedb.org/api-terms-of-use)):
  - Non-commercial use only.
  - **Must not cache any TMDB information for longer than 6 months.** The
    refresher re-fetches TMDB works `Lead` before the `MaxAge` cap
    (`internal/refresh/refresh.go`); a work whose refresh keeps failing
    loses its TMDB snapshot, not its user data.
  - **Must not use TMDB content "in connection with … a machine learning
    (ML) or artificial intelligence (AI) based Application"**, training
    included. How Butaca treats this: `../decisions.md`.
  - Attribution: an approved TMDB logo, less prominent than Butaca's own
    mark, plus the notice "This product uses the TMDB API but is not endorsed
    or certified by TMDB." on an About/Credits page. Link to
    https://www.themoviedb.org. [FAQ](https://developer.themoviedb.org/docs/faq)

## IGDB

- Rate limit: 4 req/s; 429 over. Up to 8 open requests at a time.
  [api-docs.igdb.com](https://api-docs.igdb.com/#rate-limits)
- Auth: `POST https://id.twitch.tv/oauth2/token?client_id=…&client_secret=…&grant_type=client_credentials`
  returns `access_token` + `expires_in` (~60 days). Send `Client-ID` and
  `Authorization: Bearer <token>`. Cache the token (in the DB, not a file),
  refresh on 401 or a week before expiry.
- Requests: `POST https://api.igdb.com/v4/<endpoint>` with an Apicalypse body
  (`fields …; where …; limit …;`). `/multiquery` bundles up to 10 queries in
  one request.
- Steam mapping: `external_games` with `external_game_source = 1` (Steam) and
  `uid = "<steam appid>"`; the old `category` field is deprecated. Batched:
  `fields uid,game.id,game.name,game.first_release_date,game.release_dates.date,game.release_dates.date_format,game.release_dates.platform,game.release_dates.status,game.cover.image_id;
  where external_game_source = 1 & uid = ("620","400",…); limit 500;` maps 500 app IDs in one request;
  500 is IGDB's maximum `limit`; the expanded `game` brings its cover's
  `image_id` in the same request (no cover: `cover` left out). One row per mapped app; apps
  IGDB doesn't know (tools, redistributables, delisted games) are simply
  missing. A search returns several same-name games (Hades 2020 vs 1995),
  so candidates are ranked by year, platform and popularity. A game can have several Steam apps (editions, re-releases), so
  several apps may map to one IGDB game.
- Other stores' games map the same way, by `external_game_source` GOG 5,
  Epic 26 and itch.io 30 (Battle.net has none), 250 IDs a request, as an ID
  can have several rows; how many of each store's IGDB has isn't measured.
  The `uid`s are GOG's product IDs, itch.io's game IDs and Epic's *offer*
  IDs (32 hex digits, older ones a dashed UUID), which aren't the IDs a
  library has.
  Those left are looked up by title, 50 a request: `where slug = (…) |
  name ~ "…" | …`. `=` on a name minds the case and doesn't find names with
  quotes in them; `~` without `*` is the whole name in any case. Slugs keep
  the numerals as written (`baldurs-gate-iii`), so both are asked for; of
  same-named games all but one end in `--1`, `--2`… (past 20 for common
  words). A run asks about 500 games (some 14 requests); one IGDB didn't
  know is asked about again after a month, and a wishlist game that isn't
  out every day, for its date. `/game_types` lists the
  `game_type`s: 0 main, 1 DLC, 2 expansion, 3 bundle, 4 standalone
  expansion, 5 mod, 6 episode, 7 season, 8 remake, 9 remaster, 10 expanded
  game, 11 port, 12 fork, 13 pack, 14 update. A port's `parent_game` is the
  game, and `version_parent` the one an edition is of (some big editions
  have none, and are games of their own).
- `first_release_date` is always a day (Unix seconds, UTC): for a game
  announced for a month, quarter or year, its last one. The
  `release_dates` with that same `date` say which, by `date_format`: 0 a
  day, 1 a month, 2 a year, 3–6 a quarter, 7 to be decided. It's the first
  on any platform, so for a Steam game Butaca reads the `release_dates` with
  `platform` 6 (Windows), leaving out `status` 1 alpha, 2 beta, 4 offline and
  5 cancelled (3 is early access, 6 full; often none is given).
- `games` can be filtered by `slug` (`where slug = "…"`), the last part of
  an igdb.com/games/ URL (the share target uses it).
- Genres: `genres.name` (Role-playing (RPG), Indie, Simulator, …) and
  `themes.name` (Fantasy, Science fiction, Open world, …), expanded in
  the fetch's query; each comes as `{id, name}`, and Butaca maps the ID.
  A game with none of either leaves the field out.
- Catalan: none (`regions` and `game_localizations` cover Japan and Korea
  only; `alternative_names` are free text).
- Images: `https://images.igdb.com/igdb/image/upload/t_cover_big_2x/<image_id>.jpg` (528×704; `t_cover_big` is half that).
- Terms: free for non-commercial use under the Twitch Developer Service
  Agreement. Local caching is explicitly welcome ("we prefer if you store and
  serve the data"). Attribution only required for commercial partners; credit
  it on the About page anyway.

## Hardcover

Source: the docs repo ([Getting Started](https://github.com/hardcoverapp/hardcover-docs/blob/main/src/content/docs/api/Getting-Started.mdx));
docs.hardcover.app itself blocks non-browser clients.

- Endpoint: `POST https://api.hardcover.app/v1/graphql` (Hasura).
- Auth: personal access token, header `authorization: Bearer <token>`. Since
  August 2026 tokens are scoped and have a chosen expiry; tokens may also be
  reset without notice "while in beta". Butaca only needs read scopes.
- Limits (Free plan): 5,000/day, burst 10, refills at 60/min. **Each
  top-level field in a GraphQL request costs one**; a request with more
  top-level fields than the burst is rejected with 403
  `request_exceeds_capacity`. Daily quota resets at midnight UTC.
- Headers: `RateLimit-Policy: "Free";q=60;w=60;burst=10, "daily";q=5000;w=86400`
  and `RateLimit: "Free";r=8;t=0, "daily";r=4231;t=51234`. Wait
  `min(t)` when `r` is 0.
- Other limits: query timeout 30 s, **search timeout 2 s**; `_like`,
  `_ilike`, `_regex` and similar operators are disabled, so title search
  must go through the `search` query, not `where` filters. `_eq` works:
  `books(where: {slug: {_eq: $slug}})` finds a hardcover.app/books/ URL's
  book.
- Status codes: 401 expired/invalid token, 403 scope/capacity, 408 timeout,
  429 throttled, 503 retry.
- Series: `series(where: {id: {_eq: $id}}) { name slug book_series(order_by:
  {position: asc_nulls_last}) { position book { … users_count } } }` is
  one request for a whole series (Discworld: 282 rows, ~150 KB). Each row
  is an edition-level book: translations (0 `users_count`, translators as
  co-authors) and box sets share the real book's position; split editions
  sit at x.1, x.2; novellas at x.5; companions have no position; announced
  books have `release_date: null`. `primary_books_count` counts the main
  entries. `compilation` and `book_category_id` are unreliable (New Spring
  is flagged a compilation). How Butaca filters it: decision "Series fill
  shared collections". A book's `book_series` marks the series it's
  `featured` in.
- Genres: `cached_tags` on a book is a JSON object of reader tags by
  category (`Genre`, `Mood`, `Content Warning`, …), each a list of
  `{tag, tagSlug, category, count}`, most used first; only top-level
  fields count against the budget, so asking for it is free. Butaca
  reads the first five `Genre` tags. Shape not in Hardcover's docs:
  checked against the live API (`make live`).
- Terms: API is "heavily in flux"; don't use it to train public/commercial
  LLMs; no commercial use of user-owned data; images are user-uploaded (DMCA
  policy needed only for public sites). Send a descriptive User-Agent.
- Search also returns box sets and previews: filter on `compilation` and low
  `users_count`. No Catalan data (no Catalan `alternative_titles`, no
  editions with `language_id = 27`).

## OpenLibrary

- Limits: 1 req/s unidentified, 3 req/s when the User-Agent names the app and
  a contact email/phone. Don't spread requests across IPs; don't make
  "hundreds of single-book requests" (use `search.json`); bulk needs go to
  the monthly dumps. [Developers](https://openlibrary.org/developers/api)
- Covers API: lookups by ISBN/OCLC/LCCN are limited to 100 per 5 min per IP
  (403 over); by cover ID (`/b/id/<id>-L.jpg`) or OLID they are not. Search
  results carry `cover_i`, so always use cover-ID URLs.
  [Covers API](https://openlibrary.org/dev/docs/api/covers)
- `search.json` answers a `q` under 3 characters with **HTTP 422** ("Query
  too short", checked 2026-11-06). Butaca doesn't send those: such a title
  can only be found at Hardcover, or picked in review.
- **Search can't return a description** (`fields=description` is ignored,
  checked 2026-11-07); the work record `/works/<id>.json` has it, as a
  string or a `{type, value}` object, often Markdown. Butaca's fetch is a
  `search.json` for `key:/works/<id>` (authors, first year) plus that
  record: two requests per book.
- Genres: the work record's `subjects`, free-text library subjects
  ("Science fiction", "Love stories", "Accessible book", places, people);
  Butaca maps the common genre ones and ignores the rest.
- Slowest provider (~1 s). The top hit can be the original-language work.
  Catalan is poor: don't rely on `lang=ca`.

## AniList

- Limits: 90 req/min nominal; **degraded to 30 req/min "until the API is
  fully restored"**, no raise requests accepted. Over the limit you get a
  1-minute timeout; 429 carries `Retry-After` and `X-RateLimit-Reset`. Normal
  responses carry `X-RateLimit-Limit` / `X-RateLimit-Remaining`. A separate
  burst limiter exists. [Rate limiting](https://docs.anilist.co/guide/rate-limiting)
- Endpoint: `POST https://graphql.anilist.co`, no auth for public data.
- **Batching is free in rate terms** (measured 2026-10-27): each HTTP
  request costs 1 from `X-RateLimit-Remaining` whatever it holds:
  `Page { media(id_in: [...]) }` with 50 IDs, or 10 aliased searches.
  50 entries with two levels of relations came back as ~1.6 MB in 1.5 s
  with no complexity error. 200 responses carry no `X-RateLimit-Reset`.
- **Only two levels of `relations` nest.** A third comes back as
  `"edges": []` with HTTP 200 and no error; never read it as "no
  relations". With `id_in` batching and two levels per request, walking a
  ~15-entry season chain takes 3–6 requests instead of ~15.
- Relations follow story order, not air order, aren't always symmetric
  (A says SEQUEL → B, B says PARENT → A), and branch. PARENT can point at
  another franchise's root. Announced entries can have `format: null`,
  null episodes and no start date. Split cours are separate entries.
- **Lengths**: `duration` is minutes per episode (a film's runtime), null
  until announced. `episodes` is often null while a long show airs;
  `nextAiringEpisode { episode }` gives how many are out (it minus one).
  Both come with the walk's and the fetch's fields, no extra request.
- **Genres**: `genres`, a list of AniList's fixed English names (Action,
  Slice of Life, Mahou Shoujo, Ecchi, …; 19 in all), on the fetch and the
  walk, no extra request. `tags` are user-voted and many; not used.
- **How Butaca uses it for anime** (`internal/provider/anilist/walk.go`):
  a walk asks for the whole frontier at once (`media(id_in)`, up to 50,
  two levels of relations, each entry with its description), at most 10
  requests and 40 entries per walk. Entries are cached one by one for 30 days; the sweep's re-walks (weekly
  while something airs or is announced, monthly otherwise, at most one
  every 20 minutes) skip that cache. Adding a show
  costs one fetch, then its walk (one to a few requests) as a job, and a
  fetch of each film the walk finds that has no snapshot yet.
- **Matching imported anime** (`internal/match/anime.go`): searches go
  10 to a request as aliased `Page` fields (one request per 10 works,
  plus one for the other titles of those still undecided); each answer is
  cached as its single search would be (7 days). A request AniList turns
  down (400) is sent again one title at a time, at most 10 more, paced by
  the limiter; the title it still turns down finds nothing. Each matched show is
  then walked; the per-entry cache makes walks of overlapping chains
  cheap.

## ComicVine

- Limits: 200 requests per resource per hour, plus velocity detection that
  issues temporary blocks for too many requests per second.
  [API terms](https://comicvine.gamespot.com/api/)
- Terms: strictly non-commercial; link back to ComicVine on any page using
  its data; don't redistribute the data in another form.
- Requests with a generic or missing User-Agent are refused; Butaca's own
  works. Slow (~2 s). `search` with a `field_list` returns no `publisher` or
  `count_of_issues`: fetch the volume resource for those.

## Podcast Index

- Auth headers on every request: `User-Agent`, `X-Auth-Key`, `X-Auth-Date`
  (Unix seconds, 3-minute window), `Authorization` = lowercase hex
  `sha1(key + secret + date)`. Needs `PODCASTINDEX_API_KEY` and
  `PODCASTINDEX_API_SECRET`. [API docs](https://podcastindex-org.github.io/docs-api/)
- Limits: none published. The [Terms](https://github.com/Podcastindex-org/legal/blob/main/TermsOfService.md)
  say they set and enforce limits at their discretion and ask you not to
  circumvent them.
- Endpoints used: `/search/byterm` (results carry `url`, `originalUrl` and
  `itunesId`; the feed URLs are compared locally with an AntennaPod import's)
  and `/podcasts/byfeedid`. No rate-limit headers.
- A feed's `categories` is an object of Apple's podcast categories by
  Podcast Index's own ID (`{"55": "News", "59": "Politics"}`), or null.
- Butaca doesn't call `/podcasts/byfeedurl`: feed URLs can hold a token
  (`docs/decisions.md`, "AntennaPod import"). It answers an unknown feed with
  HTTP 400, `"Feed url not found."` (checked 2026-11-06 with invented URLs).

## BoardGameGeek

Checked 2026-10-29 in a browser ([Using the XML API](https://boardgamegeek.com/using_the_xml_api),
version 2025-07-02; [terms](https://boardgamegeek.com/xmlapi/termsofuse));
boardgamegeek.com blocks non-browser fetches of its pages, not of the API.

- Every XML API2 request needs `Authorization: Bearer <token>` from a
  registered, approved application (boardgamegeek.com/applications);
  non-commercial licenses are free, approval is manual (took days).
- No published limits ("still determining"): make requests server-side,
  cache the results, keep requests to a minimum; usage per application is
  on the applications page. Community guidance: one request every 5 s.
  At most 20 IDs per `thing`.
- Terms: strictly non-commercial; credit BoardGameGeek by name; don't
  modify the data; the "Powered by BGG" logo (linked to BGG) only in
  public-facing uses; no training AI or LLM systems on the data.
- Measured: answers in 100–350 ms, `text/xml`, `Cache-Control: max-age=3600`,
  no rate headers. Search hits are in alphabetical order (138 for
  "Catan", the game itself fifth) with only the name that matched, which
  may be `alternate`. `type=boardgame` already includes official
  expansions (typed `boardgameexpansion` in `thing`); fan expansions are
  `boardgame`. A `thing` for 4 popular games is ~120 KB with `stats=0`
  (alternate names in dozens of languages, ~100 links each). `<image>` is
  the original (220–380 KB sampled); `/boardgame/<id>` pages also open
  expansions.
- **How Butaca uses it** (`internal/provider/bgg`): `search?query=…&type=boardgame` (hits: `id`, `name`
  primary or alternate, `yearpublished`; no images), then one
  `thing?id=a,b,…&stats=0` for the first 10 hits; a fetch is
  `thing?id=…&stats=0`. From a thing: the primary name, `yearpublished`
  (0 means unknown), `image` (on `cf.geekdo-images.com`), designers
  (`link type="boardgamedesigner"`, minus "(Uncredited)") and
  `description`, which is HTML-escaped inside the XML. An unknown ID
  comes back as an empty `<items>`; refusals as `<error><message>`.
  Its genres are its `link type="boardgamecategory"` values (Economic,
  Nautical, Napoleonic, …), kept in the snapshot's `links`; mechanics
  (`boardgamemechanic`) aren't genres.

## itch.io

Checked 2026-12-26 against the
[server-side API](https://itch.io/docs/api/serverside) and itch.io's own
client, [go-itchio](https://github.com/itchio/go-itchio), and compared with
one account's answers a day later.

- Auth: a token from [OAuth](https://itch.io/docs/api/oauth) (code and PKCE,
  no secret), through Butaca's one app there, whose registered address is the
  project site's `/landing/connect/`. `profile:me` reads `/profile` and
  `profile:owned` `owned-keys`, and bundles too (seen). Tokens
  don't expire. Signing in again gives the same one.
- `POST https://api.itch.io/oauth/revoke` (a form of `token` and
  `client_id`) ends one, and answers 200 whether or not it existed
  (documented). Users can revoke it themselves in their
  [API keys settings](https://itch.io/user/settings/api-keys).
- Not used: the API keys users make in their settings, which are
  unscoped: they can do anything the account can.
- `GET https://api.itch.io/profile/owned-keys?page=1&per_page=500` (500 is
  the most): `owned_keys[]` with `id`, `game_id` and `game` (`title`,
  `classification`, `cover_url`), newest first. **A short page isn't the
  last**: only an empty one is. itch.io sends some empty lists as `{}`
  ([itch#1549](https://github.com/itchio/itch/issues/1549)).
- The keys are from purchases, claims and gifts, for **published
  games only**: one that's taken down leaves the list. A game can have several.
  Free downloads have none (seen).
- A row without its IDs or `game` fails the sync; one whose `game` is null is
  left out (never seen).
- **A bundle's games have no key until claimed** (seen). They're at
  `/profile/owned-bundles` (`bundle_keys[]`: `bundle_id`; it ignores
  `page`) and
  `/bundles/<id>/bundle-games` (`bundle_games[]`: `game_id`, `game`),
  paged as the keys are (seen), both undocumented.
- `classification` (from go-itchio): `game`, `tool`, `assets`, `game_mod`,
  `physical_game`, `soundtrack`, `other`, `comic`, `book`. Butaca keeps `game`, and
  a key with none.
- A bad key gets 403 with `{"errors": ["invalid key"]}`, none at all 401
  (seen). A 403 that isn't JSON is taken for Cloudflare's, not the key's.
- IGDB's `uid` is `game_id`: all of 200 rows looked at were numbers, and two
  compared with itch.io were the same game. IGDB had 25,021 (2026-12-26).
- Covers are 315 by 250 in the public pages' data, and can be GIFs, of
  which the first frame is kept.

## Steam Web API

Checked 2026-10-27 ([terms](https://steamcommunity.com/dev/apiterms),
[IPlayerService](https://partner.steamgames.com/doc/webapi/IPlayerService)).

- Limit: 100,000 calls/day per key. No rate headers (only `X-eresult`);
  responses say `Cache-Control: no-cache`. Butaca: 1 req/s, one in flight,
  and a sync is one call per user every 6 hours (plus "Sync now"), one per 100
  played games for their achievement counts, and one per game whose count
  changed (again weekly, with a second call for one in a library, while
  Steam won't give its dates). Each game in a library is described again
  monthly (one call). Each year's Replay is one call, weekly until it
  settles.
- `GET https://api.steampowered.com/IPlayerService/GetOwnedGames/v1/?key=…&steamid=<SteamID64>&include_appinfo=1&include_played_free_games=1&skip_unvetted_apps=false`
  returns `{"response": {"game_count": N, "games": [...]}}`, every owned
  game in one call (no paging): `appid`, `name` (with `include_appinfo`),
  `playtime_forever` (minutes, all platforms), per-platform
  `playtime_windows_forever` / `_mac_` / `_linux_` / `playtime_deck_forever`,
  `playtime_2weeks` (only when recent), `rtime_last_played` (Unix seconds,
  0 if never, 86400 if played but Steam doesn't know when), `img_icon_url`.
  Without `skip_unvetted_apps=false` some owned games are left out. DLC isn't listed (games only). `appids_filter` narrows
  the result to given apps.
- Replay, checked 2026-12-24:
  `ISaleFeatureService/GetUserYearInReview/v1/?key=…&steamid=…&year=…`,
  undocumented, 2022 on: `stats.playtime_stats.months[]`, each with
  `rtime_month` and per game (`appid[]`) seconds played and sessions, by
  platform too. The months add up to the year. `{"response": {}}` when
  there's none or the account doesn't share it (Replay has its own privacy
  setting). It comes out in December, before the year ends, so a year is read
  again until a month after it. Never send `force_regenerate`.
  It has its own client (`steam-replay`, 1 req/s, its reads a minute apart),
  so its failures never park the sync's.
- Playtime can lag, miss offline play or drop to 0 in a bad answer (reported),
  so only growth above the highest total seen counts.
- Achievements, checked 2026-12-22:
  - `IPlayerService/GetTopAchievementsForGames/v1/?key=…&steamid=…&language=english&max_achievements=…&appids[0]=…`,
    undocumented, up to 100 apps a call: `total_achievements`, and
    `achievements`, those unlocked (name, icon, `hidden`,
    `player_percent_unlocked`), with neither dates nor internal names.
  - `ISteamUserStats/GetPlayerAchievements/v1/?key=…&steamid=…&appid=…`,
    documented, a game a call: every achievement's `apiname`, `achieved`
    and `unlocktime` (Unix seconds; 0 for some from 2009). HTTP 403 when
    the game's details are private to the key's owner, 400 for a game
    with no achievements.
  - `IPlayerService/GetGameAchievements/v1/?key=…&appid=…&language=english`,
    undocumented: every achievement's `internal_name`, name, description
    (hidden ones' too), icon and `player_percent_unlocked`. Steam shows
    those under 10% as rare.
  - Icons are at `https://steamcdn-a.akamaihd.net/steamcommunity/public/images/apps/<appid>/<icon>`,
    64 pixels square; Butaca downloads each once.
- Wishlist, checked 2026-12-24, both calls undocumented and keyless:
  - `IWishlistService/GetWishlist/v1/?steamid=…`: `items[]`, the whole list in
    one call, each with `appid`, `priority` and `date_added` (Unix seconds),
    no names. A wishlist that can't be seen answers HTTP 200 with nothing in
    it and `X-eresult: 15`; an empty one can't be told from it, so an answer
    without items saves nothing. One call per user per sync, only for users who turned it on.
  - `IStoreBrowseService/GetItems/v1/?input_json=…` (`ids`, `context` with
    `language` and `country_code`, `data_request.include_release` and
    `include_assets`): `store_items[]` with `appid`, `name`, `assets` and `release`:
    `steam_release_date`, `is_coming_soon` and `coming_soon_display`
    (`date_full`, `date_quarter`, `text_tba`, …; `date_month` and
    `date_year` are read too, but weren't seen in an answer).
    The date is always a moment, whatever is known, so only
    `coming_soon_display` says how much of it to show; Butaca takes any other value as no date. Butaca skips an app that comes
    without a name. Butaca asks about 100 at a time (its
    own limit: Steam's isn't known), and only about games IGDB doesn't have or has no date or cover for, owned ones too.
    `assets.asset_url_format` (`steam/apps/<appid>/${FILENAME}?t=…`) takes a
    file name from `assets`, under
    `https://shared.akamai.steamstatic.com/store_item_assets/`; the library
    cover is `library_capsule_2x`, 600 by 900. An app without a store page
    comes back with `success: 15` and none.
  - Details are asked for daily until a week after a game is out, and
    monthly while something is missing; IGDB takes 500 a request.
- Privacy: games come back only if the profile's game details are visible
  to the key's owner. A private profile gets `{"response": {}}` with HTTP
  200, not an error (widely reported; not measured here, so the client
  treats a missing `game_count` as private).
- The key is a query parameter: keep it out of cache keys, logs and error
  messages. Steam asks that keys stay confidential. Nothing to cache: each
  sync wants today's playtime.
- The inbox (not auto-tracking every owned game) is essential: libraries
  run to hundreds of games.
- Terms: fetch a user's data only when that user asks for it (they set
  their own Steam ID); data for the user's personal use; say which Steam
  data is stored; don't imply any relationship with Valve.

## GOG

Not an official API: GOG has none for a library. `internal/provider/gog`
reads the JSON behind a public profile's games page. *Seen* is an answer
Butaca got; *source* is what other open-source clients' code does;
*reported* is one project's notes; *guessed* is untested.

**Terms.** The User Agreement
(<https://support.gog.com/hc/en-us/articles/212632089>) refused automated
fetches, so its text wasn't checked (2026-12-26). Users quoting it on GOG's
forum say it bars bots, scripts and "extraction tools" that interact with
its services, which may well cover this. `robots.txt` leaves `/u/` open.
Butaca asks only for the profile its user named, slowly.

- **Library**: `GET https://www.gog.com/u/<name>/games/stats?page=N`, 50 a
  page, without signing in. GOG says it has all the games one owns (staff,
  2018); games never played are in it (reported). Whether hidden games,
  films or DLC are isn't known.
- **`total` counts more than is listed** (seen), so a page can come back
  short of 50, and some games no longer sold are `"game": null` (source). It and `pages` only tell
  whether the list changed while it was read, which fails the sync.
- **Playtime** is a total in minutes, with the last session's time (seen);
  a game never played has `[]` for its stats, and a missing time is year 0.
- **Goodies** (wallpapers, soundtracks) are listed as games (seen); they're
  dropped by their titles.
- **Refusals**: 403 in JSON, games not public (seen): the default is friends
  only (staff, 2018). A 403 that's a web page is taken for the site turning
  the server away. Only the library has to be open to all visitors, not the
  profile (seen). 404, no such name (seen); a renamed or switched-off profile
  too (guessed).
- **IGDB's `uid`** is GOG's product ID (seen: 11 of 12 found). An edition
  has its own ID; a game sold only in a pack may have none (reported).
- **Covers**: `images.gog-statics.com/<hash>_glx_vertical_cover.jpg`, a
  342×482 JPEG cut from the wide picture the list gives, for games IGDB
  hasn't (seen). Larger cuts are wide.
- **Wishlist**: `GET /u/<name>/wishlist`, a web page (450 KB) with the
  first 100 games in its script, as `var gogData = {…}`, and the account's
  ID; the others are JSON at
  `/public_wishlist/<ID>/search?hiddenFlag=0&page=N&sortBy=date_added`
  (seen). A profile that isn't public and a name GOG doesn't know both
  answer 404 (seen): the library can be open while the wishlist isn't.
  `releaseDate` is midnight in GOG's time zone, so the evening before in
  UTC, and 1970 for none (seen). `isTBA` is on every game not on sale, dated
  or not, and on one GOG took off sale days after its release, which
  `isComingSoon` isn't (seen). Early access counts as out. It doesn't say
  when a game was wished for.
- **Galaxy's sign-in** (`auth.gog.com`, the client every open-source launcher
  uses) would read private libraries, for a token that can do what Galaxy can.

## Epic Games

Not an official API: Epic has none for a library. `internal/provider/epic`
signs in as Epic's launcher, with the client ID and secret every copy of it
holds, as Legendary, Heroic and Playnite do. *Seen* is an answer Butaca
got; *source* is what those projects' code does;
*reported* is one person's word; *guessed* is untested.

**Terms and risk.** Epic's terms license only the uses they list, and this
isn't one. They name no rule against other clients
(<https://legal.epicgames.com/epicgames/tos>, read 2026-12-26), but Epic can
suspend an account or shut the client out at any time. The saved token can
do what the launcher can, not only read the library, and is stored as it is
in the database, though not in its backups.

- **Sign-in**: `/id/login?redirectUrl=…/id/api/redirect?clientId=…` ends on
  a page of JSON with an `authorizationCode` (source). It was refused after
  8 minutes (seen), and works once (seen). Epic asks there for new
  terms or a second factor.
- **Tokens**: access 36 h, refresh a year (seen). Each sync takes a new
  refresh token, and the old one goes on working (seen). Signing in
  here shouldn't sign the launcher out (guessed).
- **Signing out**: `DELETE …/account/api/oauth/sessions/kill/<access token>`
  (source) ends that token's session. The refresh token has to be traded
  for an access token first. Whether that refresh token stops working too,
  or those that earlier syncs replaced, is untested: Butaca tries the first
  again afterwards. Signing out of all devices on Epic's site should end
  them all (guessed).
- **Refusals** are HTTP 400 named in `X-Epic-Error-Name`:
  `…authorization_code_not_found`, `…invalid_refresh_token` (seen; the body
  repeats the token, so it's never read), `…corrective_action_required`
  (source). Only the last two mean signed out.
- **Library**: `library-service…/library/api/public/items`, pages of 100 by
  cursor, games never installed included (seen). The launcher now asks
  `distro-gateway-prod.ol.epicgames.com` for a `v2` with titles and
  categories in it (seen), which would save the catalog's requests.
- **Catalog**: `/shared/bulk/items` names 50 items of any namespace at once
  (seen). Unreal assets (`ue`), private
  sandboxes, add-ons, `software` and `digitalextras` aren't games. Epic files
  some soundtracks, demos, test builds and tools as games, told by their name.
- **Playtime** is a total in seconds per app (seen), with no dates.
- **IGDB's `uid`** is the game's `BASE_GAME` offer, listed by namespace, a
  request each, cached 60 to 119 days. Most games are found so (reported).
  Of IGDB's 11,454 Epic rows, 1,419 have a dashed ID of another kind, though
  most of those games have an offer's too (2026-12-26).
- **Covers**: portraits on `cdn1.epicgames.com` and `cdn2.unrealengine.com`,
  for games IGDB hasn't.
- **Wishlist**: `POST https://store.epicgames.com/graphql`, the store's own,
  with the access token as its `EPIC_EG1` cookie (seen; without it, HTTP
  200 with `errors`). `Wishlist{wishlistItems(start, count){elements{…}}}`
  has any part of it, or all without the two; but then a third of the
  answers were "Timed out after 10000ms", of 160 games, and none of 34 for
  100 at a time (seen, 2026-12-28). Each game comes with when it was added
  and its offer, whose ID is IGDB's `uid`. `effectiveDate` is when it's on
  sale from, 2099 for no day known; `releaseDate` is then the last day of
  the quarter or year announced, or 2099 too (seen). A pre-order is on sale
  already, with `prePurchase` (seen). Add-ons are `DLC`, and a `BUNDLE` of
  them is told by its categories (seen).

## Battle.net

Checked 2026-12-26. The server never calls it: a bookmark, or the user by
hand, brings two pages of `account.battle.net` while signed in
(`internal/provider/battlenet`). Its Content-Security-Policy allows inline
scripts and requests to itself (seen), which the bookmark needs.

- **No official way**: Blizzard's OAuth has profiles of World of Warcraft,
  StarCraft II and Diablo III, which tell of play, not of what is owned
  (from third-party references; the developer portal wasn't read).
  Playnite and the GOG Galaxy plugins replay the browser's session.
- `/api/games-and-subs` → `{"gameAccounts": [...]}`, one per game account, so
  a game repeats by region or licence: `titleId`, `localizedGameName`,
  `gameAccountStatus` (`Good`, `Inactive`, `Trial`, `Free`, `Banned`,
  `Suspended`), `lastPlayedDateMillis`, null for some played games too, and
  `gameAccountRegion`, null with the status for a licence that no game account
  was made with (seen; the statuses from those clients' source).
- `/api/classic-games` → `{"classicGames": [...]}`, those registered by CD
  key: `localizedGameName`, `regionalGameFranchiseIconFilename` and the keys
  themselves, `cdKeys`. No ID (same sources).
- `titleId` is the program's code as big-endian ASCII: `WoW` is 5730135
  (computed; it fits every ID in those clients but Playnite's for Modern
  Warfare III, which repeats Modern Warfare II's).
- **It lists game accounts, not purchases**: another project's notes on one
  account have bought games missing (Diablo, the Warcraft remasters).
  Whether a game bought and never started is listed isn't known.
- Signed out, both answer 401 with an HTML page (seen).
- IGDB's `external_games` has no Battle.net, so the package maps `titleId` to
  IGDB IDs (each checked at IGDB); a title not in it is matched by name.

## Wikidata

Checked 2026-10-31: [User-Agent policy](https://foundation.wikimedia.org/wiki/Policy:Wikimedia_Foundation_User-Agent_Policy),
[API rate limits](https://www.mediawiki.org/wiki/Wikimedia_APIs/Rate_limits),
[robot policy](https://wikitech.wikimedia.org/wiki/Robot_policy),
[WDQS user manual](https://www.mediawiki.org/wiki/Wikidata_Query_Service/User_Manual).

- **User-Agent**: must name the client and a contact (URL or email);
  missing or generic ones get 403. Butaca's names its repository, plus
  `BUTACA_CONTACT` when set.
- **Query service** (`https://query.wikidata.org/sparql`): 60 s timeout;
  60 s of query time per 60 s per User-Agent and IP; 5 parallel queries;
  30 failing queries a minute; over that 429 with `Retry-After`, and
  ignoring 429s gets a temporary ban. No rate-limit headers on success.
  Since the 2025 graph split this endpoint serves the main graph
  (scholarly articles moved elsewhere). Send long `VALUES` lists as a
  form POST: a ~10 KB GET got a 503.
- **Action API** (`wbgetentities`, `haswbstatement` search; not used yet):
  identified bots 200 req/min; robot policy: 1 request in flight,
  < 5 req/s. Leave out `maxlag`: on Wikidata it counts the query
  service's lag and refuses plain reads when that lags.
- **Properties Butaca reads**: AniList anime P8729, TMDB movie P4947,
  TMDB TV series P4983, IMDb P345, part of the series P179 / part of
  P361, publication date P577 / start time P580. Other IDs exist (MyAnimeList,
  IGDB, Steam, Open Library, ComicVine, BoardGameGeek, Apple Podcasts,
  Podcast Index); none for Hardcover or MangaDex.
- **Grain**: AniList's IDs often sit on per-season items while TMDB's
  and IMDb's sit on the series item, so a season's TMDB ID can be one
  hop up (P179/P361). Some series items carry the first season's AniList
  ID themselves.
- **How Butaca uses it** (`internal/provider/wikidata`): links AniList
  anime to TMDB and IMDb (`works.links`). A daily run (and one a few
  minutes after an anime is added) sends one query per batch of up to
  200 AniList IDs (a show's and its seasons'), each work asked again
  every 90 days. Sharing a TMDB link to Japanese animation asks which AniList
  entry it is: one query, cached 30 days. Measured: 100–800 IDs in
  1.4–2.8 s.
- **Dates carry their precision** (`wikibase:timePrecision`: 9 a year, 10 a
  month, 11 a day), so a true 1 January can be told from a year. A daily
  run (and one a few minutes after a film or show is added) asks for the
  days of those TMDB dates to a 1 January, up to 200 a query, cached 30
  days; the first day in TMDB's year is kept. Dates vary by country, so
  it can be another country's than TMDB's.
- Not for covers: film posters (P3383) are rare and old, and "image" (P18)
  is a cast photo, location or logo.

## Catalan metadata (researched 2026-10-28)

| Provider | Catalan data |
| --- | --- |
| TMDB | Good for films and shows (fetched a second time in `ca-ES`, see TMDB), little for seasons and episodes |
| IGDB | None |
| Open Library | Poor |
| Hardcover | None |
| AniList | None: `title` is `romaji`/`english`/`native` (+ `synonyms`), descriptions in English |
| ComicVine | None: English names, free-text `aliases` |
| Podcast Index | None: titles as the feed publishes them, and its own `language` |
| Wikidata / Viquipèdia (2026-10-31) | Labels and generated one-line descriptions (`rdfs:label`/`schema:description` with `lang ca`); a Catalan Wikipedia article (CC BY-SA) for a minority of works, films most often (`prop=extracts&exintro&explaintext`, 20 pages a request) |
