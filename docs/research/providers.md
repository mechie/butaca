# Metadata providers: limits, auth, terms

Researched 2026-10-23. Each section gives the published rules first, then the
budget Butaca will use. Butaca's budgets sit well under the published ceilings
on purpose: the initial Keep import is a burst of ~1,500 calls, and nothing
about it is urgent.

## Summary

| Provider | Published limit | Butaca budget (app) | Exploration budget | Auth |
| --- | --- | --- | --- | --- |
| TMDB | ~40–50 req/s, "could change at any time"; respect 429 | 4 req/s, 4 in flight | 1 req/s | v4 read token, `Authorization: Bearer` |
| IGDB | 4 req/s, max 8 open requests; 429 over | 3 req/s, 4 in flight | 1 req/s | Twitch client-credentials token + `Client-ID` |
| Hardcover | 60/min, burst 10, 5,000/day (Free); 403 if a request has more top-level fields than the burst | 1 req/s, one top-level field per request, obey `RateLimit` header | 1 per 2 s | `authorization: Bearer <PAT>` |
| OpenLibrary | 1 req/s anonymous, 3 req/s with a User-Agent that names the app and a contact | 1 req/s (2 req/s once a contact is set) | 1 req/s | none; User-Agent required |
| OpenLibrary covers | by ISBN/other IDs: 100 per 5 min per IP (403 over); by cover ID or OLID: not rate-limited | cover-ID URLs only | — | none |
| AniList | 90/min nominal, **currently degraded to 30/min**; burst limiter; 429 + 1-minute timeout | 1 per 3 s (20/min), obey `X-RateLimit-Remaining` / `Retry-After` | 1 per 3 s | none for public data |
| ComicVine | 200 req per resource per hour + "velocity detection" (temporary blocks) | 1 per 20 s per resource, 1 req/s global | 1 per 5 s | `api_key` query param; custom User-Agent |
| Podcast Index | no published number; ToS reserves the right to limit | 1 req/s | 1 per 2 s | `X-Auth-Key`, `X-Auth-Date`, `Authorization: sha1(key+secret+date)`, `User-Agent` |
| BoardGameGeek | no official number; usage visible per app at /applications; 202 = queued (collections), 429/503 = back off | 1 per 5 s, 1 in flight; a search is `search` + one batched `thing` (10 IDs) | none | `Authorization: Bearer <app token>` (registration + approval) |
| Steam Web API | 100,000 calls/day | 1 req/s, 1 in flight; a sync is 1 call per user per day | 1 call | `key` query param + SteamID64 |
| Wikidata query service (SPARQL) | 60 s of query time per 60 s per User-Agent and IP, 5 parallel, 30 errors/min; 429 + `Retry-After`, then a temporary ban | 1 query per 5 s, 1 in flight; a linking run is 1 query per ≤ 200 AniList IDs | 1 per 10 s | none; a User-Agent with a contact (403 without) |

## Rules every client follows

- **One limiter per provider**, shared by request handlers and background jobs:
  a minimum interval between requests plus a cap on requests in flight.
- **Obey the server first.** On 429/503: wait `Retry-After` (or the reset
  header) if present, else exponential backoff with jitter starting at 2 s,
  capped at 5 min. Hardcover and AniList return remaining-quota headers; slow
  down before hitting zero rather than after.
- **Circuit breaker.** After 5 consecutive failures, park the provider for
  15 min and surface it on Settings → provider status. The import job pauses,
  it does not skip.
- **Cache before calling.** Every lookup goes through the response cache
  (spec: TTL cache table). Search results: 7 days. Detail fetches: 30 days.
  TMDB data must be refreshed or dropped within 6 months (see TMDB terms).
- **Resumable import.** The Keep matcher persists its queue and each
  provider response, so a crash or restart never repeats a finished call.
- **Identify ourselves.** `User-Agent: Butaca/<version> (+https://github.com/mechie/butaca)`.
  OpenLibrary also wants a contact email for the higher limit; make that an
  env var (`BUTACA_CONTACT`), never hard-coded.
- **Covers are a separate budget** per image host (image.tmdb.org,
  images.igdb.com, assets.hardcover.app, covers.openlibrary.org,
  s4.anilist.co, comicvine.gamespot.com, cf.geekdo-images.com):
  2 req/s each, downloaded once, stored on disk. What each one serves
  (formats, sizes, placeholders for missing covers): `covers.md`.

## Import cost estimate

For a history of roughly 450 watch titles, 170 read titles, 100 games and
45 board games (the size of a decade of yearly lists):

| Provider | Calls (est.) | Time at Butaca budget |
| --- | --- | --- |
| TMDB (searches, and details in English and in Catalan) | ~1,750 | ~8 min |
| Hardcover (search + book fetch) | ~350 | ~6 min; 7% of the daily quota |
| AniList (manga; anime searches and season walks, batched) | ~40 | ~2 min at 20/min |
| IGDB (search + game + covers) | ~250 | ~2 min |
| BGG (search + batched `thing`, then a fetch) | ~150 | ~13 min |

Total wall time is well under an hour; matching runs as background jobs
(`import keep -match`) at these budgets.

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
| Podcast Index | Show the attributions its API docs ask for (none found); a license to show its brand features to promote that you use the API; no implied endorsement ([terms](https://github.com/Podcastindex-org/legal/blob/main/TermsOfService.md), §7) | Name and link (its logo is allowed, not asked for: a lone icon misaligned the list) |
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
  title (`translations` would add 30–45 KB per work; this costs ~1.5 KB).
  `language` also picks `poster_path`, so covers come from the `en-US`
  fetch. The add page's search asks in the viewer's language. Background
  refreshes: the age-cap ones, plus the daily sweep's at most 288 (shows
  in production) and 200 (works added before Catalan titles were
  fetched), each a fetch: ~1,000 requests a day at most, spread out.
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
  - **Must not cache any TMDB information for longer than 6 months.** Butaca
    keeps raw snapshots and covers indefinitely in the spec, so the metadata
    refresh job must re-fetch every TMDB-sourced work at least every ~5
    months (and a work whose refresh keeps failing loses its TMDB snapshot,
    not its user data).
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
  `uid = "<steam appid>"`; the old `category` field is deprecated. Batched
  (measured 2026-10-27): `fields game,uid; where external_game_source = 1 &
  uid = ("620","400",…); limit 500;` maps 500 app IDs in one request
  (~200 ms); 500 is IGDB's maximum `limit`. One row per mapped app; apps
  IGDB doesn't know (tools, redistributables, delisted games) are simply
  missing. A game can have several Steam apps (editions, re-releases), so
  several apps may map to one IGDB game.
- `games` can be filtered by `slug` (`where slug = "…"`), the last part of
  an igdb.com/games/ URL (the share target uses it).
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
- Terms: API is "heavily in flux"; don't use it to train public/commercial
  LLMs; no commercial use of user-owned data; images are user-uploaded (DMCA
  policy needed only for public sites). Send a descriptive User-Agent.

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
  cached as its single search would be (7 days). Each matched show is
  then walked; the per-entry cache makes walks of overlapping chains
  cheap.

## ComicVine

- Limits: 200 requests per resource per hour, plus velocity detection that
  issues temporary blocks for too many requests per second.
  [API terms](https://comicvine.gamespot.com/api/)
- Terms: strictly non-commercial; link back to ComicVine on any page using
  its data; don't redistribute the data in another form.
- Requests with a generic or missing User-Agent are refused; Butaca's own
  works.

## Podcast Index

- Auth headers on every request: `User-Agent`, `X-Auth-Key`, `X-Auth-Date`
  (Unix seconds, 3-minute window), `Authorization` = lowercase hex
  `sha1(key + secret + date)`. Needs `PODCASTINDEX_API_KEY` and
  `PODCASTINDEX_API_SECRET`. [API docs](https://podcastindex-org.github.io/docs-api/)
- Limits: none published. The [Terms](https://github.com/Podcastindex-org/legal/blob/main/TermsOfService.md)
  say they set and enforce limits at their discretion and ask you not to
  circumvent them.
- Useful endpoints: `/search/byterm` (results carry `url` and `originalUrl`,
  compared locally with an AntennaPod import's feed URL), `/search/bytitle`,
  `/podcasts/byitunesid`.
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

## Steam Web API

Checked 2026-10-27 ([terms](https://steamcommunity.com/dev/apiterms),
[IPlayerService](https://partner.steamgames.com/doc/webapi/IPlayerService)).

- Limit: 100,000 calls/day per key. No rate headers (only `X-eresult`);
  responses say `Cache-Control: no-cache`. Butaca: 1 req/s, one in flight,
  and a sync is one call per user per day (plus "Sync now").
- `GET https://api.steampowered.com/IPlayerService/GetOwnedGames/v1/?key=…&steamid=<SteamID64>&include_appinfo=1&include_played_free_games=1`
  returns `{"response": {"game_count": N, "games": [...]}}`, every owned
  game in one call (no paging): `appid`, `name` (with `include_appinfo`),
  `playtime_forever` (minutes, all platforms), per-platform
  `playtime_windows_forever` / `_mac_` / `_linux_` / `playtime_deck_forever`,
  `playtime_2weeks` (only when recent), `rtime_last_played` (Unix seconds,
  0 if never), `img_icon_url`. DLC isn't listed (games only). `appids_filter` narrows
  the result to given apps.
- Privacy: games come back only if the profile's game details are visible
  to the key's owner. A private profile gets `{"response": {}}` with HTTP
  200, not an error (widely reported; not measured here, so the client
  treats a missing `game_count` as private).
- The key is a query parameter: keep it out of cache keys, logs and error
  messages. Steam asks that keys stay confidential. Nothing to cache: each
  sync wants today's playtime.
- Terms: fetch a user's data only when that user asks for it (they set
  their own Steam ID); data for the user's personal use; say which Steam
  data is stored; don't imply any relationship with Valve.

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
  P361, publication date P577 / start time P580. Others exist for
  MyAnimeList (P4086/P4087), AniList manga (P8731), TVmaze (P8600),
  IGDB (P5794, slugs), Steam (P1733; one app can sit on two items), Open
  Library (P648; works, editions and authors share it), ComicVine
  (P5905), BoardGameGeek (P2339), Apple Podcasts (P5842), Podcast Index
  (P11740). None for Hardcover or MangaDex.
- **Grain**: AniList's IDs often sit on per-season items while TMDB's
  and IMDb's sit on the series item, so a season's TMDB ID can be one
  hop up (P179/P361). Some series items carry the first season's AniList
  ID themselves.
- **How Butaca uses it** (`internal/provider/wikidata`): links AniList
  anime to TMDB and IMDb (`works.links`). A daily run (and one a few
  minutes after an anime is added) sends one query per batch of up to
  200 AniList IDs (a show's and its seasons'), each work asked again
  every 90 days; a library of a few hundred anime is two or three
  queries. Sharing a TMDB link to Japanese animation asks which AniList
  entry it is: one query, cached 30 days. Measured: 100–800 IDs in
  1.4–2.8 s.
- Not for covers: a film poster (P3383) is on ~2% of films, almost all
  before 1970, and on no anime, manga, game, book or board game sampled;
  "image" (P18) is a cast photo, location or logo, not a cover.

## What the exploratory calls showed (2026-10-23)

32 calls in total through a paced, caching exploration script (kept out of
the repo, with its cached responses: provider terms forbid redistributing
most of this data).

| Provider | Result | Notes |
| --- | --- | --- |
| TMDB | 200s, ~50 ms | No rate-limit headers at all, so the client must self-pace and rely on 429. `language=ca-ES` returns Catalan overviews and collection names ("Dune - Col·lecció"), but the Catalan `title` was empty for Dune, so keep the English/original title as fallback. `belongs_to_collection` is on movie details. |
| TMDB anime | works, wrong grain | Oshi no Ko is one 35-episode "Season 1" (fans and most trackers count S1 and S2); Frieren S1 has 38 episodes (both cours); Higurashi Gou/Sotsu are separate shows; Monogatari's seasons don't follow the usual watch order. See the anime decision. |
| TMDB matching | festival dates | "Noise", which premiered at a 2024 film festival, is a 2025 release on TMDB. Year proximity must allow ±1, more for festival screenings. |
| IGDB | 200s, 130–450 ms | Token `expires_in` ≈ 64 days. Responses carry `X-Count`. Steam mapping works: `external_games` uid 1145360 → game 113112 (Hades). `collections` populated; `franchises` empty for Hades. A search returns several same-name games (Hades 2020 vs 1995): rank by year, platform and popularity. |
| Hardcover | 200s, ~150 ms | `RateLimit` / `RateLimit-Policy` headers exactly as documented (`"Free";r=9;t=0, "daily";r=4999;…`). The `.env` token works with `authorization: Bearer …`. Search hits carry `series_names`, `author_names`, `release_year`, `users_count`. `book_series` gives position + series counts. Found the web serial *Pact*. Search also returns box sets and previews: filter on `compilation` and low `users_count`. |
| OpenLibrary | 200, ~950 ms | Slowest provider. The top hit for "The Memory Police" was the Japanese original work (`密やかな結晶`); results include `cover_i` for cover-ID URLs. |
| AniList | 200s, 100–200 ms | `X-RateLimit-Limit: 30`: still degraded. Each anime season/cour is its own entry chained by `SEQUEL`/`PREQUEL` (Frieren, Frieren 2nd Season, 3rd Season); manga entries carry `chapters`/`volumes`/`status`. |
| ComicVine | 200, ~1.9 s | Worked with the Butaca User-Agent. `publisher` and `count_of_issues` came back empty in `search` with a `field_list`; fetch the volume resource for details. |
| Podcast Index | 200, ~160 ms | HMAC-style auth works with key + secret. No rate-limit headers. Results include `itunesId` and feed `url`. |
| Steam | 200, ~400 ms | Hundreds of owned games in one call. Playtime is in minutes and split by platform: `playtime_windows_forever`, `_linux_`, `_mac_`, **`playtime_deck_forever`**, plus `rtime_last_played`. Profile game details are visible to the key. The inbox design (don't auto-track every owned game) is essential. |
| BGG | 200, 100–350 ms | Bearer token works; see "BoardGameGeek" above. |

## Catalan metadata (researched 2026-10-28)

23 calls through the exploration script, on well-known titles: three films,
two long-running shows and a season of each, one novel, one game.

| Provider | Catalan data | How to get it |
| --- | --- | --- |
| TMDB | Good for films and shows, little for seasons and episodes | `language=ca-ES`, or `append_to_response=translations` |
| IGDB | None | — |
| Open Library | Poor | `search.json` with `lang=ca`; `language:cat` in `q` |
| Hardcover | None seen | editions with `language_id = 27` ("Catalan; Valencian") |
| AniList | None: `title` is `romaji`/`english`/`native` (+ `synonyms`), descriptions in English | — |
| ComicVine | None: English names, free-text `aliases` | — |
| Podcast Index | None: a feed's own `language` (from its RSS); titles as the feed publishes them | — |
| Wikidata / Viquipèdia (2026-10-31) | Labels and generated one-line descriptions; a Catalan Wikipedia article (CC BY-SA) for ~29% of films, 6% of shows, 9% of anime, 5% of manga and board games, 3% of games and books | `rdfs:label`/`schema:description` with `lang ca` in SPARQL; ca.wikipedia `prop=extracts&exintro&explaintext` (20 pages a request) |

**TMDB.**

- Every sample had a `translations` entry with `iso_639_1: "ca"`,
  `iso_3166_1: "ES"`. Movie fields: `title`, `overview`, `tagline`,
  `homepage`, `runtime` (0); show: `name`, `overview`, `tagline`,
  `homepage`; season: `name`, `overview`.
- An empty Catalan `title` means "same as the original", not missing:
  empty for 2 of 3 films (`Dune`, `Toy Story`), filled for the others
  (`El viatge de Chihiro`, `Amélie`). With `language=ca-ES` the top-level
  `title`/`name` is then filled with the default title, so it is never
  empty. Overviews were present for all films and shows; taglines for all
  films, none for the shows.
- Seasons: the Catalan entry exists but `name` and `overview` were empty for
  both. With `language=ca-ES` season names come back as generated
  `Temporada N`, and episode names as `Episodi N` placeholders where
  nothing is translated (one show) or real Catalan names (the other);
  episode overviews were empty for all 20 episodes.
- Search: `/search/movie?language=ca-ES` returns Catalan titles in
  `title`, and searching by the Catalan title (`El viatge de Chihiro`)
  finds the work as its only hit.
- **`language` changes `poster_path`.** With `ca-ES` it is a Catalan
  poster when one exists (Dune: 1 of 214 posters is `ca`, and it was
  picked), else the same as `en-US` (Toy Story has none). Covers keyed
  only by `poster_path` would follow the fetch language.
  `include_image_language` only filters `/images` (or appended `images`);
  it does not change `poster_path`.
- **Size.** A plain detail response is ~1.5 KB; `translations` adds
  30–45 KB per film or show (41–73 languages) and 11–19 KB per season:
  over 90% of the response. A second detail fetch with `language=ca-ES`
  costs one request and ~1.5 KB instead.

**IGDB.** `regions` has three rows in use (Japan `ja-JP`, Korea `ko-KR`,
Europe `EU`); `game_localizations` carries names only for Japan and Korea.
`alternative_names` are labelled by free text in `comment` ("Polish title",
"Czech title"); no Catalan or Spanish one on the sample.

**Open Library.** The sample novel's main work has 208 editions and no
`cat` among its languages; `lang=ca` (ISO 639-1) then falls back to an
English edition. The Catalan title finds a separate one-edition work with
no author or language. If a Catalan edition is linked, one `search.json`
call with `lang=ca` and `fields=editions,editions.title,editions.language`
returns it as the work's edition (`language` values are MARC codes, `cat`).

**Hardcover.** The book's `alternative_titles` (from search) had none in
Catalan, and `editions(where: {language_id: {_eq: 27}})` returned none.
A Catalan title search returned French records. One request per book
would fetch Catalan editions if there were any.
