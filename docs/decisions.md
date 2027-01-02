# Decisions

Engineering decisions, why, and what was rejected, grouped by area; the
date each was made or last revised ends its heading. The terms (work,
entry, pass, season, collection) are those of [schema.md](schema.md).

## Hosting and security

### Identity from Serve, through a sidecar and a socket (2026-10-23, 2026-10-31)
Butaca runs behind Tailscale Serve. The app trusts the
`Tailscale-User-Login` header, which Serve sets and strips from client
requests, and allow-lists logins. That gives per-user identity with no
login code, and is safe only while nothing but Serve can reach the app.
Passkeys or passwords would come in only if Serve were replaced.
- **A Tailscale sidecar**, its own tagged node, proxies to Butaca's Unix
  socket in a volume only the two mount; its own origin means separate
  cookies, CSP, service-worker scope and PWA install. Rejected: Serve on
  the host with a loopback port (on Docker Desktop every container reaches
  it through `host.docker.internal`, so any could forge the header); a
  shared network namespace (when the sidecar restarted, Butaca stayed in
  the dead namespace, passed its healthcheck, and Serve returned 502).
- **No TCP port unless asked**: a reachable port is a login for anyone.
  Beyond loopback it needs `BUTACA_INSECURE_TCP=1`.
- **A locked-down container**, each on its own network (they talk only
  through socket volumes), so the internet-facing MCP sidecar reaches
  neither the app nor its sidecar. The sidecars are locked down too, but
  as root (`research/infra.md`, "Deployment shape"). Snapshots and new
  databases are 0600 (one that's there keeps its mode): SQLite's 0644
  let any host account read every library.
- **Other people reach Butaca through node sharing**, without joining
  the tailnet.

### What other users can see of shared data (2026-10-31)
Works are shared, so whatever hangs off one can leak a user's data. Each
place is closed separately:
- **A work's history is split by owner**: custom works record who entered
  them (`works.created_by`), and their `change_log` rows are that user's.
  Provider changes show in an entry's history only from when the entry
  got the work. Cost: a later user doesn't see refreshes of a work that
  started as someone's import.
- **Covers are served only to users with an entry on the work** (or who
  see a shared collection holding it), under random names, without
  `Last-Modified`, and with `Cross-Origin-Resource-Policy: same-origin`
  everywhere, so another site can't probe the catalog with `<img>` tags
  (`ts.net` names are in public certificate logs).
- **A shared collection is visible only to users with one of its works.**
- **IDs leave the app opaque** (`internal/pid`, a keyed permutation of
  fixed width): sequential IDs counted every user's rows. Rejected: a
  `public_id` column per table, which every query and handler would
  carry. The key is in the database (`app_secrets`), so snapshots carry
  it and there's no secret to manage. Fixed width makes a leaked raw
  integer 404 instead of naming another row. Local MCP keeps plain IDs,
  matching its `query` tool.

### Trusted Types, with one policy for the server's pages (2026-12-16)
The CSP requires Trusted Types, so no script can hand the DOM HTML text:
the scripts build elements (app.js's `el`, `svg`, `icon`).
- **One policy, `butaca`, passes HTML through unchanged** (app.js
  `pages`), used only for pages fetched from the app itself: a page shown
  in place after a POST (`document.write`, which has no element-built
  equivalent that runs the page's scripts) and pages parsed for sheets
  and redraws. Its only script URL is `/sw.js`. Rejected: no policy at
  all, which would mean reloading every refused form and redrawn region.
- **The policy lives on `window`**, since `document.write` reruns app.js
  in the same window and a second policy by the name is refused.
  Rejected: `'allow-duplicates'`, which lets any script make one.
- **Every e2e tab reports CSP violations** (`securitypolicyviolation`),
  and `TestScriptsBuildElements` rejects HTML sinks in the static
  scripts, so a new script or inline SVG builder fails before it ships.

### Gzip in the app, and only for its own requests (2026-12-16)
Tailscale Serve proxies responses as they come, so the app compresses
them (`internal/web/compress.go`): pages and other text from about one
packet up, on the fly; static files once, the first time each is asked
for, with an ETag per encoding. That cuts a first visit's CSS and
scripts from about 180 KB to 48 KB, and a library page by about 80 %.
- **Pages are gzipped only when `Sec-Fetch-Site` is `same-origin` or
  `none`.** BREACH reads a secret from a compressed page by loading it
  many times with guesses reflected beside it and watching sizes on the
  wire. There are no CSRF tokens or session cookies to steal, but a page
  can show a token just made or private notes beside a search the URL
  fills in, and Serve signs in any request from the user's device, so
  another site's `<img>` or link would load it as them (CORP blocks the
  answer, not the request). Those requests say `cross-site` and go out
  plain. Static files hold nothing secret and are always compressed.
- **Gzip only.** Brotli or zstd would shave a little more but need a
  dependency outside the standard library.
- **Nothing precompressed in the repo or a build step**: the copies are
  made in memory, so they can't drift from the files.
- **The demo site never gets compressed bodies** (`demosite.Do` drops
  `Accept-Encoding`): a service worker's `Response` isn't decoded.

### TMDB's AI clause needs no special handling (2026-10-24)
TMDB forbids using its content "in connection with" an AI application.
Butaca never sends TMDB data to an AI service, and an assistant reading
stored data (`butaca sql`, `butaca mcp`, a snapshot) makes no TMDB
requests; we treat that like opening an archived file. So no columns
are blanked for it.

### The health check covers what fails quietly (2026-12-16)
The snapshot job and the job runner only log their failures, so
`/healthz` also fails on a stale snapshot, covers missing from the
backups, a nearly full disk and a runner that stopped passing
(`internal/health`, `docs/self-hosting.md`).
- **Names only on `/healthz`**: the tailnet can call it, so reasons
  (paths, sizes, ages) go to the log, on each change of state.
  Rejected: a detailed view for signed-in users, a page for something
  `docker inspect` and the log already show.
- **One endpoint, no liveness/readiness split**: Docker has one
  healthcheck and doesn't restart on unhealthy, and nothing waits on
  Butaca being ready (Serve proxies regardless).
- **Failed jobs don't count**: a provider's 404 gives up a job for good,
  and the work's page shows it. A runner that hasn't finished a pass in
  an hour does.
- **Backups pass for an hour after a start**, while the startup snapshot
  runs, then go by the newest snapshot's real age: counting the start as
  a snapshot let a restart hide one days old. For the job runner the
  start does stand in for its first pass.

## Data and storage

### Snapshots (2026-10-23, 2026-12-29)
- **`.sqlite3` files from `VACUUM INTO` on a host bind mount**; the live
  database stays in a named volume (why: `research/infra.md`).
- **On a wall-clock timer rather than the jobs table**: a check once a
  minute (which copes with sleep and DST changes) plus a catch-up at
  startup. Snapshots are a schedule, not a queue of work.
- **The one taken before migrating has a name of its own** and stays as
  long as its day's does: the night's, with the new schema, is no use to
  the version one rolls back to.
- **A replaced picture's copy goes with the last snapshot that names it**
  if the user uploaded it (a custom title's cover, a person's photo), as
  no provider has it and the export leaves it out. Providers' covers go
  from the backup the same night, under their terms. The snapshots are
  asked, rather than a copy's age: how long one is kept depends on which
  days have others.
- **No empty library where a restore was cut off**: a restore renames the
  database twice, and one killed in between leaves it only in its
  `replaced-*` folder. `serve` and `migrate` then stop and say where it is
  (`db.MovedAside`). They don't move it back: which of the two libraries
  is wanted is the operator's to say.
- **The data and backup folders are full paths** (`fullPath`), as the
  socket is: from a folder reached through a link, the system took
  `../data` from the folder itself and SQLite from the link, so a restore
  could replace the wrong file. Rejected: settling on either place, which
  starts an empty library for who has theirs in the other. The setups that
  have to work are the rows of `TestSetups`.

### Snapshots leave out the sign-ins at stores (2026-12-28)
Epic's token does what its launcher can, itch.io's never expires, and
backups are copied elsewhere and kept for a year.
- **The secret is replaced by a fixed text** (`db.NoSignIn`) and the
  account marked signed out, so a restored library says to connect it
  again and keeps its games. A NULL would make it a file's games. GOG's
  stays: it's a public profile name. A new store's is left out unless
  `publicSecrets` lists it.
- **It never reaches the backup folder**: it's taken out of a first copy
  beside the database, and the snapshot is a second `VACUUM INTO` from
  that, since an update leaves the old bytes in the file. Cost: twice the
  writing, and room for a copy in the data folder.
- **Restoring signs out too**, the same way, for snapshots from before
  this. Those aren't rewritten: a backup is never touched once verified.
- **Disconnect ends the sign-in at the store**, on a best effort after
  forgetting it here, and says when it may still work. A sync under way is
  stopped and waited for first, as the store may have just replaced the
  secret. It isn't retried: a job would have to keep the secret. For the
  same reason it says nothing of sign-ins replaced earlier, which nothing
  here remembers.
- Rejected: encrypting it with a key kept outside the backups, one more
  secret to manage and to lose.

### The change log is written by generated triggers (2026-10-24)
Every audited table gets triggers writing `change_log`, generated by
`internal/db/audit.go` from the live schema in each migration, so no
write path can forget it, a stock `sqlite3` shell included.
- `change_log.user_id` is the row's owner (works: NULL), not the actor;
  users only edit their own rows.
- `change_log.entry_id` is the entry the row belonged to when logged,
  so an entry's history is read by index: a companion goes with its pass's
  entry then, and stays there if a merge later moves the pass.
- Not logged: `updated_at`, `works.metadata` (re-fetchable, large),
  no-op updates, migrations' own data fixes.
- **Link tables have no `deleted_at`**: removing a link deletes the row
  and the log keeps it (undo re-inserts it). Soft deletes would filter
  every join and complicate re-adding.

### Undo goes through the change log (2026-10-27, 2026-11-12)
- **One change of an entry's history** is undone, refused when those
  fields changed since; the entry's own add and delete are the Trash's.
  An undo is logged, so it can be undone. The history page leaves out the
  Undo of a change a newer one in the same history rewrote, told from
  the changes it already reads (no query per change). A pass a merge
  moved has its later changes in the other entry's history, so its Undo
  still shows there and is refused.
- **The toast's Undo** carries the entry's change range and reverses it
  in one transaction, all or nothing. No new bookkeeping: anything the
  history can undo, the toast can. A backlog move that renumbered the
  list puts the other entries' places back with it, and is refused once
  the backlog changed since (an entry placed among the new keys would
  land elsewhere among the old ones).
- **A save of a play is one change** (2026-12-30), whoever it adds, drops
  or makes the winner: a line for each player would say little and undo by
  halves. The log doesn't say which transaction wrote a change, so the
  history tells a save by the order `UpdatePlay` writes in (`tellPlays`).
  Undoing a play just logged leaves its players on it, for the Trash to
  bring back.
- **A restore's undo trashes the row again as of when it was trashed**,
  so that trash can still be undone after it.
- **Checked by a model test**: `FuzzUndo` (`internal/store`) undoes
  random taps on a library and compares the export with the one before,
  checks the history offers Undo just where it would work, and that
  every table logging an entry's changes is undone or listed in
  `notUndone` with why.
- **A rematch's moves are undone together** (the toast) or not at all:
  alone, one would leave the rest behind. A pass's season picked within
  the same show is the exception. An undo is refused if it would leave
  the entry merged away, on a work gone since or one the user holds
  again, a pass off its work's live seasons, or a winner on a play that
  its outcome says nobody won.
- **Back from the Trash** (restored or undone), a pass whose season has
  gone since is a whole-show pass; a recommender the entry lists again
  since is refused, as adding them again is.
- **Merges have no Undo**: a rematch onto a work the user already has
  merges two entries, and a person merge spans people, so neither fits
  one entry's history.

### Entries, passes and scores (2026-10-23 to 2026-12-05)
- **A show's seasons are works** with `parent_id`; only the show gets an
  entry. **Rejected for `v_library`**: pre-aggregated or window views,
  which made single lookups cost the whole table.
- **A show's status** is its latest pass's, unless every season has a
  done pass (passes logged out of date order still end as done) and the
  latest pass isn't in progress or paused (a rewatch shows as one).
  Collections count what was ever finished (`v_library.finished`), so a
  rewatch doesn't take a work out of a series' progress.
- **Scores are means**, so a season given up on doesn't decide a whole
  show, and a year's ranking shows that year's score. An item (the work,
  a season, or a whole-show pass) is scored by its latest scored pass,
  an entry by the mean of its items', and a year by that
  year's passes, where a list is a year's (rankings, the review, MCP's
  `year_summary`); Library, even filtered to a year, shows the entry's
  score. Board games keep the one score on the entry.
- **"No score" is an answer** (`score_declined`), not the lack of one:
  what's too long ago or too incomplete to judge isn't asked about again,
  nor counted against a year's scored titles. **Rejected**: a special
  value in `score`, which every average would have to leave out.
- **Two filters**: Unscored is any title without a score, Pending rating
  any with a pass left to rate, so a show with a score can be in it.
- **Rate later is a choice in a form with a Save button, and a link where
  a tap saves.** **Rejected**: tapping a score again to clear it, which
  nothing on the page would say.
- **The backlog has one manual order across all types.**
- **Year rankings rank entries, not passes**: a reread in the year would
  be two items, and board games have no passes. A row whose entry leaves
  the year or is trashed is hidden, not deleted, and comes back in place.
- **Manual orders use fractional keys** (`internal/rank`): a move
  rewrites and logs one row.

### `passes.is_repeat` (2026-10-23)
Lists say "rewatch" or "reread" for items whose earlier pass was never
recorded. A flag keeps that fact without inventing a pass, and "consumed
more than once" counts it. It only means something on the first recorded
pass of a work or season: saving a pass with an earlier one clears it,
and the log sheet doesn't offer it there (it invited marking every
rewatch and counting it twice). A whole-show pass is an earlier time for
each of its seasons, but a season's pass isn't one for a whole-show pass.
Reading a pass ignores the flag when an earlier pass exists, so data
saved before that rule shows no stray Repeat badge.

### Aliases can name groups (2026-10-23)
An alias such as "parents" or a group's initials means several people,
and the same letter can mean different people in different groups, so
aliases are whole tokens: `person_aliases`, one alias to many people,
rather than `people.aliases JSON`.
A name, a tag's and a collection's too, is one whatever its capitals, in
any alphabet (`store.SameName`: SQLite's `NOCASE` knows only A to Z), but
its accents tell it apart. The suggestions as people are typed set accents
aside, the name spelled as typed first.

### Plays and live events (2026-10-24)
- A co-op play is won or lost by the table, so it counts toward the win
  rate by its outcome; an unfinished play has no winner and is out of the
  win rate, like a given-up pass.
- **A play is edited in the sheet it's logged in** (2026-12-30), opened by
  its pencil, with Delete inside as in a pass's form, not a bin beside the
  pencil. A play known by its year or month gets the fields that can say
  so, as a calendar would make up a day. The form has only the user's
  score: anyone else's, from an import, stays as it was.
- **Live events** keep venue, city and performers in `passes.details`;
  edits merge (`json_patch`), so keys an import adds stay.

### Collections (2026-10-27, 2026-11-28)
- **Own collections are by hand**: positions are integers, renumbered on
  a move, so an import's gaps and ties sort out on the first move.
  One made on its own page starts as a plain collection, as series
  mostly come from providers; one named on a title's page is a series.
- **Series fill shared collections**, read-only, like AniList chains: a
  book's Hardcover series and a film's TMDB collection. Refreshed by the
  sweep while a work of the series is in a library; this is also how an
  announced book's date arrives (books aren't refreshed otherwise).
  A member sent without a title is left out, not the whole series; a
  series sent without a name waits for its next sync.
  - **Hardcover's listing needs filtering**: a series holds every
    edition-level book. Kept: the most-read book at each position, less
    fractional ones titled like the whole-numbered book (split editions).
    In-between novellas (2.5) stay. Hardcover's `compilation` flag and
    categories are user-entered and wrong too often to use.
  - **One series per book**: the one Hardcover features, not a subseries.
  - **Rejected: IGDB collections**, which mix in ports, remasters and DLC.
- **Own collections aren't linked to shared ones**; duplicates are
  deleted by hand. The list tells them apart with All / Yours / Linked
  tabs, shown when there are both.
- **A shared collection's missing works can be added from its page**;
  the user's own collections offer none (a work there they lack is a
  deleted entry: the Trash restores it).
- **An own collection is filled from its page** (2026-12-28): a sheet
  searches the library and adds all that's ticked at once. What's ticked
  goes along with each search and stays in sight above what it finds, so
  one round can take titles from several. The server draws it from the
  request (`entry`), so it works without JavaScript.

### Notes render a Markdown subset (2026-12-06)
- **Stored as typed**; only their display changes, so the export, MCP
  and history keep the raw text. The editor is a plain textarea.
- **A small subset** (`kit/markdown` lists it): a newline is a line
  break, unlike CommonMark, so notes written line by line look as
  typed. No headings (they'd outrank the page's own), code, images,
  tables or raw HTML: they show as typed.
- **Links are http(s) only**; relative paths show as text. Links between
  entries, if ever, would be their own syntax rather than pasted paths.
- **Spoilers are a focusable `<span>`**: a `<details>` can't sit inside a
  paragraph.
- **Our own renderer**: the subset is small, and a full CommonMark engine
  brings raw-HTML options to switch off.

### The portable export (2026-10-28)
One user's data as JSON or CSVs (format in `docs/schema.md`), read in one
transaction, trashed rows included. No change log (snapshots keep it), no
provider snapshots or covers: external IDs fetch the rest, and TMDB's
terms limit how long its data may be kept.

### Importing an export: empty libraries only (2026-12-16)
An export comes back into an **empty** library (`schema.md`, "Import"):
nothing existing is merged or overwritten, so no conflict rules. Rows get
new IDs, remapped through the schema's foreign keys, so new tables need
no import code; provider works and shared collections the server has are
reused, as Add would find them. Merging into a library in use is left for
later: it would make this a bulk import (an entry of a work already there
gains the export's passes, people and tags join by name), and `Read` and
the per-column checks are apart from `Import` so it can reuse them.
It's offered by a notice on Home while the library is brand-new, not in
Settings, where it would sit useless once anything is added; anything
ever added counts, Trash, Steam and follows included, so there is one
plain rule to explain. Replacing a library (trash it, then import) was
rejected: Trash would be the only undo. The web import has no Undo either; the CLI snapshots first.

### The menu's counts are kept until the database changes (2026-12-16)
Every page shows More's counts (review, inbox, to rate), and counting
reads most of the library: about 40 ms a page with 4,000 entries
(`BenchmarkWaiting`). `store.Waiting` keeps each user's counts with the
day and the database's version (`db.Changes`: `PRAGMA data_version` on a
read-only connection of its own, which moves on any commit, by this
process or another, such as an import run beside the server), and
counts again when either moves.
- **The version is read before counting**, so a commit during a count
  leaves that count behind it; counts read in a transaction, which may
  roll back, aren't kept.
- **Rejected: invalidating from the writes.** They are spread over the
  store, the jobs and the importers, and a forgotten one would show a
  wrong count until the next day. Rejected too: counts kept up by
  triggers, since the inbox's depend on today's date.
- **Any commit counts**, the provider cache's and the job queue's too, so
  while a refresh or a sync writes, pages count as they did before; an
  idle server writes nothing. A version kept by triggers on just the
  tables the counts read would skip those, for a migration and a test
  that no table is missed.
- **Requests take turns on the watcher's one connection.** One that gives
  up while waiting leaves the line and counts without it; one whose turn
  came finishes, since cutting it short would close the connection and
  drop every kept count.

### To change a CHECK, rebuild the table (2026-10-27)
SQLite can't alter a CHECK constraint, so a migration rebuilds the table
with `legacy_alter_table` on; otherwise renaming the old table rewrites
the views that read it to point at the renamed one.

## Providers and covers

### Provider plumbing (2026-10-24)
- **Pacing well below published limits** (`research/providers.md`):
  self-paced for TMDB (no rate headers), obeying Hardcover's and
  AniList's headers.
- **`provider.Client` has its own limiter**, not `golang.org/x/time/rate`:
  budgets are one request per interval, so a token bucket adds a module.
- **Catalog works are shared by provider ID**; custom works stay per add,
  and adding from a provider never reuses a custom work with the same ID.
- **TMDB's season 0 ("Specials") is skipped.**
- **Descriptions are read from the stored snapshot**: no column, backfill
  or export change, and they go when TMDB data must.

### TMDB's age limit and the jobs table (2026-10-24)
- **`jobs`** holds background work that must survive restarts, one
  pending job per kind and key, retried with backoff.
- **TMDB's terms forbid keeping its data over 6 months.** A daily chore
  refreshes TMDB works ahead of `BUTACA_TMDB_MAX_AGE_DAYS`; past it, or
  when TMDB drops the work, snapshot and cover go, titles and user data
  stay, and the chore keeps asking for it again. Refreshes add seasons but never remove them: passes may point at
  them.

### The refresh sweep (2026-10-28)
Beyond TMDB's age limit, a daily chore queues a small slice of each
provider's budget: anime chains are walked again (so a sequel announced
years later turns up), TMDB shows refetched for new seasons (ended ones
too, less often: a cancelled show can come back), series read again,
games in a library refetched until they're out (their dates move).
Films, books and games that are out don't change enough to spend
requests on. Jobs are
spread over the day, stalest first, so background work never bursts and
searches stay quick; a source whose breaker is open gets no slice.

### Refresh on demand (2026-12-05)
- **A refresh keeps what the provider stops sending**: a stored value
  stays wherever the fresh response is empty or silent, so a dropped
  description stays; Edit or Fix match handles that. A new cover replaces
  the old only once downloaded and different; a failed fetch changes
  nothing.
- **Fix match onto the entry's own work is a refresh.**

### Books, games, comics, podcasts and board games (2026-10-24 to 2026-10-29)
- **Hardcover results are sorted by readers**: its text ranking put study
  guides above *Frankenstein*. Its `YYYY-01-01` dates are placeholders,
  stored as the year. **Open Library is always on** as the keyless book
  fallback.
- **IGDB's token lives in `provider_state`**; the token request uses an
  uncached client because its URL carries the secret.
- **ComicVine** gets one client per API resource, each with its budget.
  Its key is a query parameter, so cache keys are built before it's
  added. Item pages link back, as its terms require.
- **BoardGameGeek**: `/search` lacks images and designers, so the top
  hits get one batched `/thing` (exact names first: BGG's order isn't by
  relevance). 202 (queued) is retried like 429. Data is shown as sent
  (its terms forbid modifying it).
- **Provider credits are names only**: TMDB's required logo stays in its
  notice; the others grant no use of their marks (BGG asks for its logo
  only in public-facing uses).

### Wikidata links works across sites; other second sources rejected (2026-10-31)
- **Rejected**: Google Books (terms forbid permanent copies), Jikan
  (public API shut down; it scrapes MyAnimeList, whose terms forbid
  that), Inventaire (weaker than Hardcover, slow), TVmaze (no better than
  TMDB for shows), MangaDex (nothing AniList lacks; bans IPs quickly),
  iTunes Search (artwork licence is for promoting Apple's store only).
  MyAnimeList IDs come from AniList's `idMal`.
- **`works.links` is its own column**, not keys in `external_ids`:
  refreshes and adds pick a work's source by those keys, so an AniList
  show with a `tmdb` key would be refreshed from TMDB.
- **SPARQL, not the Action API**: one query answers a batch and reverse
  lookups. CC0, so links have no age limit.
- **It dates what TMDB can't**: a TMDB 1 January is shown as the year,
  or as the day Wikidata has for that year.
- **"Also on" links** come from IDs already kept, never the source again.
- **Not for Catalan or covers yet**: Catalan Wikipedia covers few
  non-film works and is CC BY-SA (a credit line); posters are rare.

### Covers: small files, decoded within a budget (2026-10-24 to 2026-11-06)
Images are untrusted: podcast art can come from any host, and some
providers send thousands of pixels (`research/covers.md` has the
measurements).
- **Downloaded when the work is added**, from allow-listed hosts
  (redirects too), so provider data can't make the server fetch other
  URLs. Podcast art may be on any host, over https, through a dialer that
  refuses loopback, private and tailnet addresses after DNS resolution.
- **Only a cover and a thumbnail are kept**, at the sizes pages show:
  backups stay small, and providers can be asked again.
- **Pure Go and JPEG only**: memory-safe decoders; no WebP or AVIF
  encoder in the standard library or `golang.org/x`, and running a C
  encoder in a Wasm sandbox isn't worth the smaller files. WebP and PNG
  are still decoded.
- **A memory budget, not a bigger container limit**: raising `mem_limit`
  would still leave the worst image up to whoever serves it. The cost is
  worked out before decoding (next point), and two downloads run at a
  time across all hosts (per-host limits don't help when podcast art comes
  from many). Very large PNGs, GIFs, progressive JPEGs and WebPs get no
  cover, nor does an image over 32768 pixels on a side (row buffers grow
  with the width).
- **A WebP's cost is read from its stream** (`internal/covers/webp.go`),
  the others' from headers and markers. A small lossless one can hold over
  100 MB of tables of codes, and only reading up to its pixels tells.
  Watching the heap while it decodes would be less code, but other
  requests' memory would count too, and a cover refused for that isn't
  tried again. What it reads follows x/image's decoder, which a test and a
  fuzz target compare it with.
- **Uploads have a budget too**: images and exports being sent share
  21 MB (`takeUpload`, `internal/web/forms.go`), taken before a file is
  read, since images wait in memory to be decoded. The others wait, and
  one slow upload can hold them up; an export larger than that goes
  alone, and is imported a row at a time from its file. Large files go to
  the data folder (`upload-tmp`), not the container's `/tmp`, which is
  memory: a file there counts against `mem_limit`. SQLite's
  temporary files go there too.
- **`GOMEMLIMIT` below `mem_limit`**: Go doesn't read the container's
  limit, so garbage from a run of ordinary covers fills it. It's set in
  the Compose example, not the image, since it only means something
  beside `mem_limit`. The cost is CPU when several very large covers
  arrive together.
- **Progressive JPEGs decode with 16-bit coefficients**
  (`internal/covers/jpeg16`, a copy of `image/jpeg` under Go's licence):
  Go keeps them as int32, twice what libjpeg does, which refused ordinary
  1600×2400 book covers saved progressive at full colour resolution.
  Nothing in the standard library or `golang.org/x` decodes them in less.
  Its output is `image/jpeg`'s, which tests and a fuzz target check; the
  cost is redoing the copy when Go fixes something in its decoder. Unlike
  `image/jpeg`, it refuses a file whose scans go over its blocks more
  than 32 times (encoders use about 5), as libjpeg limits scans.
- **Job attempts are counted before a job runs**, so one that kills the
  process gives up instead of crash-looping.

## Anime

### Anime comes from AniList (2026-10-24 to 2026-10-31)
TMDB's seasons don't match how anime is tracked: it merges cours into one
season (【OSHI NO KO】 seasons 1 and 2, Frieren), and franchises like
Monogatari are numbered differently. AniList has one entry per season or
cour, chained by SEQUEL/PREQUEL. Cost: AniList is paced slowly, so large
anime imports are slow.
- **A show is a season chain**, walked both ways; films in it become
  movie works in a shared collection. Any season's ID finds the show, so
  picking "Season 2" adds it. Chains that overlap merge into the one
  keyed by the root; a user's second entry gets `merged_into` and stays
  out of the Trash (restoring it would bring back an empty entry).
  Seasons the chain doesn't name stay: passes may point at them.
- **Imported anime is matched on AniList only**, in batched searches (a
  batch AniList turns down is searched one title at a time); seasons map
  by name, else by number, else not at all (the season stays, after the
  chain).
- **Auto-accept needs a sure mapping** of every season with passes, since
  a wrong one would move passes to the wrong season; otherwise review.
  Accepting keeps season works' IDs, so passes stay. User data is never
  changed.
- **Moving anime off TMDB**: an anime can still become a TMDB work (picked
  from TMDB, or a film the lists didn't mark). Rather than keep it twice,
  each user with an entry gets a match, Wikidata first, else a title
  search; TMDB groups and splits cours differently, so only a one-to-one
  season mapping moves by itself. "Keep it on TMDB" is never proposed
  again. Moving is catalog-wide: the TMDB ID becomes a link, TMDB's data
  goes, and the work converts or merges into the AniList one.
- **Wikidata links anime to TMDB**, so a TMDB result or shared link for
  an anime finds its AniList show.

## Imports and matching

### Matching imported works (2026-10-28)
Imported custom works are matched afterwards (`internal/match`).
- **One job per work**, so every request goes through the provider's
  client and budget. `matches` isn't audited (accepting is logged on
  works and entries) and is exported without candidates, since it holds
  the user's picks.
- **Anime go to AniList** (see "Anime comes from AniList"); other shows
  always go to review, in case the import didn't mark an anime show.
- **Scoring** (standard library, and `golang.org/x/text` for Unicode
  normalization): a word-set ratio that doesn't treat a subset as a
  match ("Dune" vs "Dune Messiah"), adjusted by year and the imported
  creator; released over a year after the user first consumed it counts
  against.
- **Accents fold however they're written**: titles are decomposed with
  `x/text/unicode/norm`, so "é" and "e" with a separate acute both fold
  to "e", Vietnamese and pinyin included; marks on other scripts are
  kept. It was already in `go.sum`, and adds about 150 KB to the server.
  Rejected: a hand-made table of accented letters, which missed every
  letter it didn't list.
- **Auto-accept at 0.9 with a 0.1 lead** over the next candidate from the
  same provider, so an identical title is accepted unless another work
  shares it (a remake), and a subtitle match needs the year or author. A
  match marked `uncertain` (a hedged import line, a title or other title
  an email or URL was taken out of, or a podcast named for its feed's host)
  always goes to review. Provider titles are trimmed as they come in; a
  work without one is never stored, and a season without one is named
  by its number, as TMDB names them ("Season 2").
- **Accepting** merges into an existing provider work or converts the
  custom work in place. Where the user has an entry for that work, or one
  linked to it, their pick doesn't merge the two at once: it opens the page that merges
  the two (see "A wrong match is fixed from the entry"), which leads back to
  the queue. For an anime show that's after its seasons are placed, as the
  page then has them so, or at the pick when there are none to place. The
  matching job's own accepts still merge, but for imports kept apart. User data is never changed. A custom season
  keeps its number where the provider's show has none, and becomes the
  provider's season once the provider sends that number.
- **The review queue shows no candidate covers**: covers are only
  downloaded for works added.
- **No match waits without a job.** Match imported titles, and a new
  type for a title, make a match pending in the transaction that queues
  its job (jobs join the one their context carries, `db.InTx`), and so
  does an import on the web. One from the command line or an assistant,
  and the move of TMDB anime to AniList, queue theirs after, so at startup
  and daily a job (`match_stuck`) looks for pending matches that none is
  left for: it queues them, or, when their job gave up, fails them with
  its reason, for Retry in Review.
  Rejected: queueing those again too, which would hide that a provider
  hasn't answered for days, and bring back a job that crashes the app.

### A wrong match is fixed from the entry (2026-11-28)
Providers hold duplicates and namesakes. Fix match moves the entry onto
another work.
- **It opens with the title searched**, at the source the match came from
  only, and waits a second for it at most: a slower one's results come in
  once the page is there. What "AntennaPod import" keeps from providers
  isn't sent, nor put in the search box: an email or URL in the title is
  left out, and a podcast named for its feed's host isn't searched for.
- **Only the user's entry moves.** Provider works are shared, so the old
  one stays as it is, and nothing is merged into it: it was a different
  record.
- **Seasons by number**, unless either is AniList's or the new show lacks
  a season logged: then a page asks which is which before
  anything moves, as merging two does ("Library health merges a title in
  the library twice"), with Undo after. The show picked goes in the
  catalog first, for its seasons, and stays there if the user cancels. A
  pass in the Trash whose season has no counterpart stays where it is
  (see "Back from the Trash"). Rejected: refusing a show that lacks a
  season.
- **Onto a work the user already has**, also as AniList's that is linked to
  the TMDB one picked, the two merge on the page that merges Library
  health's pairs, as the same watch may be on both and there's no Undo (see
  "Undo goes through the change log"): everything moves, year ranks
  included (the rank shown wins, else the kept entry's), each recommender is
  kept once, and notes are joined; the entry's form asks to shorten notes
  over the limit. An entry by hand that keeps the pick's ID (a BoardGameGeek
  link) isn't one to merge into, as a provider's is the one kept: Fix match
  on that one merges the two. Rejected: merging at once, which nothing
  takes back.
- **The pick decides the user's match** for the old work, open or
  accepted. Matches and collections aren't in the change log, so the
  toast's Undo leaves them on the new work. It settles nothing for other
  users still on the work.
- **A work entered by hand becomes the one picked**, as accepting a
  match does ("Accepting"). Its
  open match, if imported, is accepted as the user's pick. No Undo, as the page says: the custom work is gone.
  A cover uploaded for it is deleted, here and on accepting a match: the work is now
  shared, and other users would see the upload; its source's cover is
  fetched instead. AniList isn't
  offered for a show entered by hand, whose seasons need the review
  queue's mapping; types no provider has (events, others) get no Fix
  match.

### A custom work's type can be changed (2026-11-06)
On the custom work's edit form, not in review, because a work with no
provider results still needs correcting. An open match is searched
again. A provider work's type always comes from its provider. The change
is refused while the entry holds something the new type can't show
(plays, a season's pass, hours, a venue): pages show only the type's
fields, so it would be hidden.

### AntennaPod import (2026-10-28)
Podcasts stay show-level: one pass, plus an activity row per year
listened (`docs/research/antennapod.md` has the format).
- **Listened in a year** = an episode last played then, for a minute or
  half of it. The backup keeps only each episode's last listen, so years
  of only replays are lost. The backup's newest timestamp is "now", so an
  old backup imported again gives the same answer.
- **Never-heard feeds are skipped**, not put on the backlog.
- **Re-runs add, never overwrite**: a podcast finished later is marked
  done by the user. An entry with its own passes only gets activity rows,
  so it isn't consumed twice. A podcast is found by the refs its earlier
  imports left (under any spelling of its feed's URL, so one renamed
  since is still found), then by feed URL, then by title (but one that
  held a URL neither finds nor is found: what's left can be any
  podcast's, until the user renames it). Rows in the Trash aren't looked
  at: a re-import after a rollback imports afresh.
- **A rollback keeps the user's own work**: an entry the import made
  that has since had a pass or activity logged by hand stays, and only
  the import's rows go.
- **A podcast named for its feed's host isn't searched for**: the host
  is part of the feed URL. It goes to review with no search offered.
- **Feed URLs are never sent to a provider.** Private feeds carry their
  token in no fixed place, and a short token looks like a public feed's
  ID, so no check of a URL can tell them apart. Matching searches by
  title and compares feed URLs locally; the cost is that a renamed or
  generic podcast goes to review. A URL in a title is taken out of what's
  searched too, and so is the feed's own address without its "https://",
  its host as "xn--…" or in its own letters (`golang.org/x/net/idna`).
- **Emails and addresses in titles aren't sent or stored**: some private
  feeds put the subscriber's email or the feed's address there.

### Steam import (2026-10-28)
- **The key is server config, the Steam ID the user's**: an env ID
  couldn't say whose it is, and Steam's terms want a user's data fetched
  only when that user asks.
- **`steam_games` mirrors Steam**, not audited; rows are never deleted,
  missing games are hidden.
- **Tracked is derived, not stored**: a game is tracked when a live
  entry's work names its Steam app or IGDB game, so games added or
  matched any other way leave the inbox by themselves.
- **Sync** is a job per user every 6 hours, plus on demand: Steam gives
  only totals, so telling one day's play from the next's takes several a day. A private profile or
  refused key gives up at once and Settings says why.
- **Inbox covers are IGDB's** (2026-12-07), and Steam's own where IGDB
  has none (2026-12-24), which the game keeps when it's added; one at a new
  URL replaces the one downloaded. IGDB's are
  named in the same request that maps apps to games and downloaded like
  any cover, one job each. A game without one shows no thumbnail, only its
  width kept blank so the text lines up: a placeholder ticket would claim
  a type's art it doesn't have.
- **Its page is the other stores'** (2026-12-31): an account is connected
  by its ID and disconnected with a button, and changing it is doing both.
  Disconnected, its games leave Owned on and the inbox. What was ignored
  and the wishlist's setting stay for the next account connected; what was
  skipped in the wishlist, and recorded play, for the same one.

### Steam playtime (2026-12-24)
- **Play is the growth of Steam's total**, recorded by sync in
  `steam_playtime`. Totals can lag or come back wrong, so only growth above
  the highest one seen counts, and an account's first sync, or a game's when
  it brings old play, is just where recording starts. So is 0 minutes of a
  game that has been played.
- **Each row names its Steam account**: a mistyped Steam ID, put right, loses
  no recorded play, which Steam couldn't give again.
- **New play goes to the Steam playthrough that was open when the game was
  last played**, paused or finished since or not (`playGoesTo`,
  `internal/store/steam_play.go`). Wherever that isn't one playthrough,
  or it started since, it waits for the user, in the inbox's "Played again" and on the game's
  page. Offers are worked out from the playthroughs as they are, so none
  goes stale.
- **Typed hours include the play up to that moment**; play after it adds on
  top. Of play on both sides of it, at most the time since is new. Hours that
  are Steam's own total, as the log sheet offers, include only what the last
  sync saw. A game's only Steam playthrough with no hours gets Steam's whole
  total, less what was skipped.
- **An answer and its hours are one change to undo**, from the toast or the
  history (Skip changes no playthrough, so only from the toast). Undoing hours the sync added counts that play as included, or
  the next sync would add it again; undoing typed hours doesn't.
- **Hours are kept to the minute** (two decimals), so that many small
  additions don't drift. `FuzzSteamPlay` checks no minute is lost or
  counted twice.
- **Past months come from Steam's Replay**, undocumented and by month, back to
  2022. A failure or a lower answer never replaces what was read, and one
  whose months don't add up to its year is asked for again.

### Play history (2026-12-24)
- **Replay and the syncs tell the same play twice, so each month has one
  source** (`mergeMonths`, `internal/store/play_history.go`), per Steam app.
  A month that was over when its year's Replay was read is Replay's, unless
  the game isn't in that Replay at all. Any other is what syncs saw, or
  Replay's figure plus what syncs saw since it was read, whichever is more;
  so is a December until January is over, as Steam may still be adding to it.
  Replay's months are taken as the user's own, though Steam's may start some
  hours off.
  Play seen across the start of a month gives Replay's month its share first.
  Sessions are only shown where the minutes are Replay's.
- **"Before 2022" is Steam's total less the months**, from an hour up. It
  says so only when every month since is known (`PlayRecord.Complete`),
  which a game that turned up with old play isn't until then, and
  the game was out by then; else it's "Undated": until a year's Replay is
  out, what was played that year before syncs began is in there too.
  It goes with days or months: a game with neither has no history, only the
  hours of its playthroughs.
- **Skipped play is left out** of days, months and total.
- **A day is the one the game was last played on**; syncs over 36 hours
  apart make one pale block of all the days between, which takes in any
  other play on them.
- **Fewer than 3 days or months is a list, from 3 a chart** of up to 42
  days back from the last play, or of a row per year. Every year has one
  scale; after 5 rows the rest fold, unless it's only one. Rejected: a
  shaded square per month (relies on colour alone), one folded line for all
  years (bars too thin to tap).

### Wishlists (2026-12-24, other stores 2026-12-28)
- **Off until turned on**, store by store: a whole wishlist would
  arrive at once.
- **IGDB says what a game is and when it's out on PC**, the store only what
  IGDB can't, and that it's out: fewer undocumented calls, and the entry added comes from IGDB.
- **A date is shown as precisely as it's known**: a quarter is a quarter,
  and the game is out once it's over.
- **Out now is for games released since a sync first listed them**; others
  are offered for the backlog. It's worked out from `seen_at` and the
  user's today, so nothing has to run on the day. A wished game on the backlog
  without a playthrough shows there too, even bought or off the wishlist by then.
- **An empty Steam wishlist changes nothing**: Steam answers a hidden one the
  same, which other stores don't. So the last game taken off a wishlist stays until another is added.
- **Skipping is for good**, for every edition of the game and on every
  wishlist that has it; it's undone from the toast or under Ignored.
- **One list for every store** (`store.Wishlist`): a game on several is one
  row with their logos, out if any store has it out, and gone once it's owned
  on any. Copies are one game by IGDB's ID or, where IGDB doesn't know one of
  them, by title: never two on one store. One out somewhere before it was
  wished for isn't news when it reaches another store.
- **Steam's stays in its own table**: it's keyed by account, and what Steam
  gives (no names, no word for hidden) needs asking about apart. Moving it
  would risk what users skipped for nothing they'd see.
- **A wishlist that can't be read doesn't fail the sync**: the library is
  what counts as owned.

### Time played (2026-12-24)
Stats and Wrapped count the time on a year's games the same way
(`store.Played`, `internal/store/played.go`).
- **On Steam, Steam's word counts, by month**, as in Play history
  (`mergeMonths`). Games in Steam's library and not in the user's are left out.
- **Elsewhere, a playthrough's hours count whole in the year it ended**, as
  a book's pages do: how they spread over years isn't known, and dividing
  them by its dates would make numbers up. One still open counts only while
  the year it began in lasts; one with no dates, only over all time. The
  Time played card says how many hours are from playthroughs begun in an
  earlier year, and how many games it knows the time of.
- **A Steam playthrough's typed hours only stand in for what Steam can't
  say**: a year whose Replay was never read, or a playthrough Steam has no
  play in any year of. They're often Steam's whole total, so never for more
  than what it hasn't told of other years.
- **A month's game** needs its month: hours by hand have one only when the
  playthrough began and ended in it.
- **A break is only told when it's known**: every Replay of it was read, and
  playthroughs count for all the months they may have been played in.
- **A year with only Steam's hours has a page in Stats, and no Wrapped**: its
  cards tell what was logged.
- **All time is the playthroughs' hours**, and what Steam's total has beyond
  them.

### Service (2026-12-24)
- **Service is the store or launcher, platform the device**: Steam on PC,
  the eShop on Switch. Services are a fixed list (`store.Services`), as the sync
  has to know which playthroughs are Steam's; platforms stay as typed.
- **Steam is the default** for a game started from the inbox or that's in
  the user's Steam library, else the one store a game is owned on
  (decision "Owned on"). The sync leaves a playthrough on another
  service, or none, alone.
- **A tag is the logo alone**, named for screen readers and on hover
  ("Other" has no logo, so its tag is its name). A
  `<select>` can't show logos, so the dropdown is radio buttons in a
  `<details>` (`service_field`).

### Owned on (2026-12-26)
- **A game is owned on any number of stores**, kept apart from its
  playthroughs: owning says where it can be played, a playthrough where
  it was.
- **Most of it is worked out, not stored** (`v_owned`): the lists of
  Steam and the other stores as last read, and any store with a
  playthrough on it. Only what the user
  says besides is a row (`entry_owned`), so games logged before this
  needed no migration, and a game that leaves Steam's list leaves here too.
- **A playthrough counts as owning.** Unticking its store says otherwise
  (`not_owned`: sold, borrowed), until another playthrough goes on it.
  Adding one somewhere new says so in its toast.
- **What a store says itself is locked** in the sheet: the next sync would
  bring it back. What a file says isn't (decision "Libraries on other
  stores").
- **A subscription isn't owning** (Game Pass, a monthly vault): what it
  offers changes, and nothing says when. `state` has no fixed list, so
  "available" can join `owned` later.
- **Only games** for now: that's the pages' rule, as neither the table nor
  the view names a type.
- **Shown as logos alone**, under the genres and on backlog
  rows. The log form lists the stores it's owned on first.
- **Library's filter is any of the stores ticked**, with None for games
  owned nowhere. Its chip names two at most, then counts.

### Libraries on other stores (2026-12-26)
- **One pair of tables for every store but Steam** (`store_accounts`,
  `store_games`), with no list of services: a new store is a connector
  (`storesync.Account`, or `File`) and no migration. Steam keeps its own,
  for its play by date, achievements and wishlist.
- **An account's list is whole; a file's may be a part.** A sync takes away
  what's no longer listed, down to nothing, and a failed one changes
  nothing. An import only adds, as Battle.net's games are on two pages;
  the user can untick any, which later imports leave so.
- **No read-only connection can read a secret** (`readOnlyAuthorizer`), so
  no assistant with SQL ends up with one.
- **Games in an export come back as if brought in a file**, since how to
  sign in isn't in it: they can be removed, or the account connected.
- **Disconnecting ends the sign-in and drops the games**, from Owned on and the
  inbox: nothing would keep them right. What was ignored is remembered.
  An account with another name starts afresh.
- **Signed out is a state, not an error to retry**: only the user can sign
  in again. Secrets that stores replace on use are saved before anything
  else happens, even as the server stops.
- **A game is matched by the store's ID at IGDB, else by title**, and by
  title only when one whole game for computers is called exactly that, or
  one of them is listed at that store. A wrong match says the user owns a
  game they don't; an unmatched one can still be added. Fixing one from
  its entry moves the store's copy too, for good (`igdb_picked`). Undoing
  that puts back the copies it moved, as they were (`store_game_moves`). On
  itch.io, where anyone publishes, only the ID counts. An edition is its
  base game.
- **The same game on several stores is one untracked game**: by IGDB game,
  or by title when IGDB has none. Steam's apps keep IGDB's editions, as
  they always did, so an edition on both shows twice: joining by title
  would make one of any two games called the same. Ignoring it ignores it
  everywhere, on stores connected later too. Two Steam apps stay two, as before.
- **Games owned only in a bundle count as owned but aren't offered**: a
  charity bundle has a thousand nobody chose.
- **Playtime is offered when logging, never recorded.** These stores give a
  total at best, not when it was played.
- **Syncs run beside other jobs** (`jobs.Runner.Slow`): a store that has to
  be asked game by game takes minutes.
- **A row per store in Settings, and a page each** (`/settings/stores/…`),
  Steam's too: signing in leaves the app, and a phone that drops it
  meanwhile comes back to a page, where a sheet would be gone. Connect
  skips the page of a store that's signed in to on its own site, which
  would only have the same button. Rejected:
  five forms on one page, folded or not.
- **One plain form, that stores add words to** (`storeForms`): the pages to
  open, one field, and with JavaScript the paste sends it. Connecting asks
  the store first, so a bad paste is refused where it was made.
- **What's typed is taken for a secret** unless the store's form says it
  isn't (`Shown`): a refused form comes back without it, and a store that
  doesn't answer leaves it in the page that sent it.
- **itch.io is signed in to on its own site**, for a token that only reads
  the profile and the games owned. A sign-in keeps nothing here: its state
  and PKCE verifier are made from the server's key and the user
  (`store_signin.go`). Rejected: an API key as a second way in, which can do
  anything the account can; the project's site being down only delays
  connecting, not syncs. Only games come, not the assets, tools and books
  itch.io also sells; a bundle's unclaimed ones come as bundled.
- **Demos never call a store**: `BUTACA_DEMO_STORES` and the demo site put
  the sample library's own accounts (`internal/demostores`) in place of
  every connector.
- **GOG is read from the public profile**, by name: nothing secret to keep
  and nothing that expires. The price is that the games must be visible to
  everyone, which GOG doesn't start with, so a private profile connects and
  its page links to the setting. Rejected: Galaxy's sign-in, a token to the
  whole account for games the profile already lists.
- **Epic is read as its own launcher would**, for want of an API: the user
  brings the code its sign-in page shows, once. The form says it's
  unofficial; the terms, the risk to the account and what's only guessed
  are in `research/providers.md`. Rejected: the code to type at
  epicgames.com/activate, easier on a phone, but only given to game
  consoles' clients, which would mean posing as a second app.
- **Battle.net's games are brought by hand**: its OAuth has no list of them,
  and its account site's needs the browser's session, which is as good as
  the account. A bookmark (`bringGames` in app.js) reads the two pages of JSON
  the site draws its own list from, on the site, and opens Butaca with them in
  the address's `#` part, which no server sees; it carries a key, so that
  another site's link can't import by itself. Pasting the pages is the
  fallback. One has CD keys, which are never read, kept or logged. Rejected: a
  browser extension, which could sync alone, but is another thing to install,
  keep and publish; and saving the site's cookies.
- **Battle.net lists what has been played there, not what was bought**, so
  only what it proves counts. Free games are listed once started, as Steam's
  are; trials and betas never; nor Modern Warfare (2019), which was
  also the first Warzone's app and mostly had only that. The Call of Duty app
  stands for Warzone, and StarCraft for the free game, Remastered or not.

### Library finds what's missing (2026-12-26)
- **None sits next to Any** for a pass's service, platform, completion,
  format and city, with No finish date and No hours as checkboxes. One
  pass without the value is enough, even if another has it, so a gap
  never hides behind a complete pass.
- **Only where the field belongs**: None lists only types that have the
  field, whatever types are picked, and never what has no pass. A finish
  date and hours are missing once a pass is finished or given up,
  completion once it's finished, and not on a game with the 100% medal
  (Library health lists those no playthrough marks). Board games are left
  out: they have plays, and no page shows a pass one was given.
- **Filters combine by entry, not by pass**, as the others do: Finished in
  2024 with No service finds a title finished in 2024 with any pass that
  has none.
- **Always offered**, unlike values, which are only those in use: nothing
  filled in is when None helps most. Typed, "none" counts as None.
- **Rejected**: None for tags, people and notes, where empty is usually
  the right answer; and for genres, which mostly come from providers.

### Steam achievements (2026-12-23)
- **100% is every Steam achievement unlocked, or any playthrough marked
  100%**, on any platform. Such a game has the medal wherever it's named
  outside Library health, and is in Library's 100% filter; its
  achievements row has it only when Steam's are all unlocked. **The sync marks no playthrough**: Library
  health lists the games nobody marked, finished or not, and dismissing
  one keeps its medal. It's listed again only if the game gains
  achievements and those are unlocked too.
- **The inbox infers, and says so**: Started is the first unlock's day,
  and Completion 100% on a finish, each with a note under it that goes
  when the field changes. One unlock without a date and nothing is
  inferred, as it may be the first.
- **Rare is Steam's own line, under 10% of players**, in gold; under 1%
  is foil. It's shown to one decimal, as Steam sends it, and its 0.0 as
  "<0.1%": someone has it. Hidden locked achievements stay folded away,
  and are never named elsewhere.
- **The achievements are the game's, the unlocks the user's**: names,
  rarity and icons are read once for everyone, and only for games in a
  library. They stay in English: Steam has no Catalan.
- **Each step stands alone**: the sync counts, a job per game reads what
  was unlocked, another what the achievements are. When a call fails, or
  a game's answer is empty, what's known is kept. Another Steam account
  starts from nothing.

### Quick-rating mode (2026-10-27)
One card at a time, a done or given-up pass (board games once played),
newest first, while memories are freshest. Only those left to rate, unless
filtered otherwise; a link adds the scored where they run out. **Games
also ask completion, books format**: imported lists rarely said either,
and asking while scoring keeps the backfill to one pass. **Notes show
beside the picker**: imports invent no scores, so what a list said of a
title stays in its notes. **The scores rest just above the tab bar**, in
the thumb's reach, however little the card holds; toasts float higher on
this page, clear of them (2026-12-28).

### Android share target (2026-10-28)
- **GET, not POST**: a plain navigation, so no cross-origin POST for
  `CrossOriginProtection` to refuse; `/share` never writes.
- **The link is only parsed, never fetched** (no SSRF): it maps to a
  provider ID directly or through one lookup in that provider's client.
- Anything unknown goes to Add with the shared title. No cover before
  adding: the CSP allows only same-origin images.

## UI and frontend

### The Matinee design (2026-11-12)
The UI is one small design system, Matinee: tokens in `light-dark()` at
the top of `app.css`, Figtree self-hosted, shared components. Beyond
looks:
- **Cover tints are computed, not stored**: no column, no backfill.
  Per-title colours go in SVG attributes, since the CSP forbids inline
  styles.
- **Sheets are `<details>`**, so they work without JavaScript, sharing
  only the wrapper (`details.sheet-menu`) and `.grab` handle. Rejected: a
  sheet partial, as each body reads its page's own variables.
- **Whole-show passes are split into seasons by hand**: no bulk guess at
  which seasons an old watch covered.
- **No edit mode, no duplicate confirm**: Add shows similar titles as you
  type and never blocks. They take one line kept for them under the
  title, the rest in a popover, so the buttons below never move as they
  arrive and a tap lands where it was aimed.
- **The UI calls works "titles"**, and screens don't caption their own
  behaviour.

### Two icon marks, and illustrations coloured by class (2026-11-13)
- **The icon is two marks**: ticket with armchair from 48px up, the
  armchair alone below, where the ticket turns to mush.
- **Illustrations are inline SVG coloured by classes**: the CSP allows no
  inline styles, and an `<img>` couldn't follow the theme.
- **A coverless title is a blank ticket in HTML and CSS**, not an image
  per type.
- **A 500 is a page too**, falling back to plain text when that page
  can't be drawn or the response has started.

### Wide screens get a rail (2026-12-05)
- **From 60rem the bottom bar is a rail** and sheets are dialogs
  (Material's navigation drawer for expanded widths).
- **Chip strips stay one line**, with arrow buttons for a mouse.
  Rejected: wrapping, which reads as two rows of options.
- **Cover rows balance** (CSS picks the column count from the item
  count), so six is 3 + 3, not 4 + 2.

### Strips for views, a grid for types, chips for choices (2026-10-31)
Switching views of one list is a one-row scrolling strip (multi-row tabs
break spatial memory; ten fixed tabs don't fit 320px); picking a type is
a fixed 3×3 grid, same places in every language; jumping within a page is
a closed `<details>` list; other form choices stay chips. Rejected:
wrapping pills, which did three jobs and took several rows on a phone.

### Partial updates in plain JavaScript (2026-11-07, 2026-12-08)
- **Every form shows it's working** and isn't sent twice: forms are sent
  with fetch, and not every browser shows a page loading in an installed
  PWA. Chrome on Android does, with a bar of its own over the page that a
  site can only tint: the manifest's `theme_color` is the page's
  background, so that bar and the gesture area blend in.
- **No htmx**: the server renders whole pages, so URLs work without
  JavaScript, and app.js redraws regions of them. htmx would be a
  dependency for what two attributes do; revisit if pages need more.
- **A script per feature, no build step**: add.js, people.js, image.js
  and reorder.js load deferred after app.js, which holds what they share
  (`window.butaca`) and the one table of every attribute they read.
- **Settings save as they change**; Save buttons stay for no-JS. A
  store's page stays as it saves: only its regions are drawn again
  (`data-autosave="id…"`), by a sync's polls too, and never the form, so
  what the user set stays put. A change that wasn't saved goes back to
  what the server has, with a message. One still being saved as the page
  is left is sent all the same. Only choices and boxes save so: what is
  typed, as a store's account, has a button.

### Long lists grow as you scroll; search replaces find-in-page (2026-12-08)
Every list the user's own actions grow without limit (Library, the
backlog, Collections, People, the Steam tabs, Trash, the review queue, a
connection's activity) is drawn the same way: the first 50 rows
(`?n=`), the full count, and a Show more link to the same page with 50
more.
- **Loaded before it's reached**: app.js fetches the next rows when the
  end is two screens away, so the list just keeps going; Show more is
  only seen while a batch is late, after a failed load (no automatic
  retry), or without JavaScript. Rejected: pages, which split a list
  that's read by scrolling; drawing everything, which a library of
  thousands makes slow on a phone.
- **The address keeps the length**, so Back and a reload come back to
  the same rows at the same place, and so do forms sent from the list.
- **No Show all**: a long list's search runs on the server, finding rows
  not loaded yet, where find-in-page couldn't.
- **A list sorted by hand grows too** (the backlog): the rows a batch
  adds drag like the first ones, and a row dropped under the last row
  loaded goes just below it, not to the bottom of rows not loaded yet.

### Searching a list finds words however they're typed (2026-12-28)
Library, People, Collections, the inbox's games and the assistants'
`search_library` find "Història d'una Ànima" from "anima historia", with
either apostrophe (`titles.Search`).
- **Each word may be anywhere in the title**, inside another too ("anima"
  in "L'Ànima"), but all in the same title: the Catalan one or the
  original, not some in each.
- **What's typed without a space stays together**: "x-men" isn't an "x"
  and a "men". Punctuation folds away as in matching; a search of nothing
  else ("?") looks for it as typed. Marks on letters that aren't Latin
  count, as in matching: they can tell two words apart.
- **The assistants' `entry` and `person` want the words together, in
  order** (`titles.NewPhrase`): they answer with the one match they find,
  and "The Thing" would have been "Something in the Water". The same title
  or name but for capitals comes first (`titles.Caseless`), then but for
  accents and punctuation (`titles.Same`), then as part of a longer one.
  Those last two say it isn't exactly what was asked: folding makes
  "Alien³" "Alien".
- **A SQL function, `holds`, folds on the way** (`db.Functions`), rather
  than a folded column every write of a title would have to keep: with
  10,000 entries, Library's page for a search took about 0.2 s, 0.08 s
  more than with `LIKE`. Only queries call it, so a snapshot still opens
  in any SQLite.

### Pages' data is typed (2026-12-08)
Each page's `Data` is the type `pageData` names: `writePage` refuses
another, and `TestPageData` checks every field the templates name, on
every branch rather than the one a render takes. Rejected: maps, where a
mistyped or missing key rendered as nothing.

### A saved form leaves the browser's history (2026-11-24)
So Back after Save doesn't reopen the form, app.js sends POST forms with a
`Butaca-Go` header; `seeOther` answers 204 with the next page in that
header, and the page goes back to where the form was opened when it's
just behind (Navigation API; else the form's entry is replaced). Nothing
is resent. Pages are `no-store`; one restored from the back/forward cache
reloads if something was saved since.

### A form sent again saves once (2026-12-28)
On a bad connection a save can arrive and its answer not come back;
app.js says to try again, and the same watch was logged twice. Chrome
even resends a form by itself when a connection it had kept open drops.
- **A form that changes something more each time it's sent carries a key
  of its own** (`{{template "once"}}`). `internal/web/once.go` answers one
  that has saved already as it did the first time, toast included. A page
  drawn again has a new key, so logging the same twice on purpose works.
- **Changed before it was sent again, it isn't saved**: it goes where the
  first try led, with a toast that says so. Rejected: saving it as another
  one, which is the duplicate again; making the change to what the first
  try saved, which each form would need code for.
- **Once saved, it's done with**: undone or deleted since, it doesn't come
  back by sending the same form again.
- **Kept in memory for a day or two after they're last sent**: a restart
  forgets them, so a save whose answer was lost before one and is only
  tried again after it is saved twice. Rejected: a table, whose rows would
  be in every backup, for that.
- **Forms that leave the library the same when sent twice have none**:
  `TestSentAgain` sends every route's form twice and names the ones that
  need it. A store's Disconnect has one all the same: only the first try
  knows whether the sign-in may still work there.

### An item links back to its list (2026-11-07)
An item's page starts with "‹ <list>", not an X, which reads as
dismissing an overlay and doesn't say where it goes. app.js remembers the
last list per tab, so no parameter is threaded through every form;
without JavaScript the link goes Home. A person or a collection is both:
it links back to the list it was opened from, and its own entries link
back to it (`data-back="also"`); without JavaScript it goes to People or
Collections.

### People fields are chips (2026-11-27)
With JavaScript a people field shows chips, but the form still sends the
one comma-separated field, so the server reads names one way. Chips
resolve names as the server does and show new people before anything is
saved.

### Forms over existing data show it and save what they show (2026-12-07)
- **A form that edits a record shows every field it can change,
  filled in, and saving stores what was changed in it**, a field
  emptied included: no keep-if-blank.
  A field it won't honour isn't shown (a provider work's release date).
  A field the request leaves out stays (the done sheet's Enter).
- **What the user left alone stays as the record has it by then**
  (2026-12-23), so a form left open doesn't undo what another tab, the
  phone or an assistant did since. The form carries the values it was
  filled with (`was`), and saving compares and writes in one transaction
  (`internal/web/edit_form.go`). A field changed in both places takes the
  form's. Left out: refusing the save, which would ask about changes that
  don't conflict.
- **Fields that add to a list show what's there**: people as removable
  chips, recommenders and tags listed or suggested; adding one again
  adds nothing (people chips flash `again`).
- **Anything that merges or overwrites says what will happen before
  saving and what happened after**: a confirm page or notice first,
  then a toast naming the result (`toast.Summary`), with Undo when the
  entry's history can reverse it (merges can't: see "Undo goes through
  the change log").

### The log sheet starts on today, and Start asks less (2026-12-04)
- **Each date has a Today switch** that greys the picker in place. The
  server never reads it: what the picker shows is saved, even for a
  sheet left open past midnight.
- **Picking Done or Gave up turns it on** for a finish date still empty,
  and off again if the status goes back. Not from one of those to the
  other: a pass that had ended already didn't end today. A day of the
  user's own stays, whatever is picked.
- **"Today" is the phone's date**: travel, around New Year especially,
  would put things in the wrong year. Without JavaScript, the server's
  `TZ`.
- **Start is its own sheet** asking only what's known at the start; the
  done sheet has the notes, since finishing is when most get written.
- **Live events are logged, never started.**

### Finishing, giving up and rating are sheets where a tap saves (2026-12-28)
- **Already finished is the done sheet**, for a pass never started here
  (`/entries/{id}/finish`): most are logged the day they end, and the log
  form asked six things before Save. All details leads there with what's
  known, and what was typed on the sheet, filled in; notes and names go
  by the tab's storage, so the address (and the browser's history) holds
  none. What the sheet takes from a store (the service, the
  platform, a start inferred from Steam) it shows, as it can't be changed
  there. A live event needs its place, so it gets the whole form.
- **A show's sheet asks which season**, unless a season's own button
  opened it.
- **Log another keeps the whole form**: past times rarely ended today, and
  the sheet takes only whole days.
- **It comes back to the inbox or collection it was opened from.** An
  inbox row goes once its title is added, even if the sheet is closed, so
  a toast says so. From Add's search, saving goes to the title and
  closing back to the results; from adding by hand or sharing, both go to
  the title, which was added.
- **A wishlist's Finished names no store**: a game still wished for there
  was played somewhere else.
- **Give up is in the title's menu**, not beside Done: it's rare, and next
  to it would be tapped by mistake. It opens the same sheet, so it's
  dated, and so does Give up on a game not played for long.
- **A Rate badge opens the title with the score sheet up** (`?rate=`),
  drawn open by the server so it works without JavaScript; app.js then
  drops the query, so Back and a reload don't bring the sheet up again.

### Searching several providers at once (2026-11-07)
Where a type has two providers, "Search in" chips are checkboxes.
- **The main provider alone by default**: both would double requests
  against the budgets for mostly noise.
- **Results in turns**, not merged: scores aren't comparable across
  providers. One failing leaves the rest's results.
- **A result links out by the provider's name**, not its title, which is
  where a thumb lands to look closer.
- **A result like an entry says so** but can still be added: providers
  share no IDs and titles repeat.
- **A slow provider doesn't hold up the others** (ComicVine allows one
  request per 20 s): late results are appended, so rows don't move under
  a thumb.
- **Result pictures come through Butaca** (`/add/thumb`), so the CSP
  stays `'self'` and the phone only reaches Butaca. Links are HMAC-signed
  with a per-start key, so the endpoint fetches only what a search
  returned; nothing is saved.

### Covers and photos are uploaded through one field (2026-12-05)
- **One image field** for a custom title's cover and a person's photo;
  provider titles keep their provider's cover.
- **Framing in the browser, cutting on the server**: image.js frames on a
  canvas (no blob: URLs, so the CSP stays) and sends the original with
  the frame; Go cuts it under the limits downloads have. Photos live
  with the covers (backups take them), served to their user only;
  originals aren't kept.

### Drag to reorder, and saved views (2026-10-27)
- **Drag needs no library**: pointer events post to the buttons' endpoint.
- **Saved views** store the library's query string in canonical form, so
  the page can tell when it shows one.

### History is told in words (2026-10-24)
No change reads as a bare "Changed" (the route sweep checks every
route's changes). A move between rows (a rematch's work, a merge's entry
or person) is named, never shown as an ID.

### The inbox (2026-11-28)
`/inbox` holds news from outside Butaca: Steam play to place,
untracked games from Steam and the other stores, wishlist games, new seasons, new series entries. The review queue and quick rating stay in
More: chores, not news.
- **New seasons are derived** for shows whose latest pass is done and
  that aren't on the backlog: only seasons that came out after the show
  was last finished. Seasons already out then were the user's choice;
  otherwise an imported history would fill the inbox. Series news is
  followed the same way, once the user finished a work in it.
- **A season is announced** while its date is to come, or whatever its
  date when the show's snapshot says it isn't out. Announced seasons wait
  under Upcoming, and the entry page dashes them. Only a series' next
  unreleased entry shows (Hardcover lists placeholders years ahead).
- **Games a store knows were played wait; the rest are only listed**
  (2026-12-26), under Others: hundreds nobody means to log would bury the
  news, so they're in no count and never under All. Others, not Never
  played: some stores don't say. Their rows are one line with Backlog in
  one tap. Rejected: a tab per store, which would show a game owned on two
  twice; a store's page leads to its own instead (`store=`).
- **A store that signed the user out says so on top**, as its sync would
  otherwise stop without a word.
- **Skip** hides the news until a later season. Skip and Stop following
  have no Undo: they change no entry.
- **Rejected: push notifications**: Web Push needs VAPID keys, payload
  encryption and a browser vendor's service off the tailnet, for a few
  items a month.

### Library health lists what to fix by hand (2026-12-16)
`/health`, in More, lists problems in the user's own library, each with
a link to where it's fixed; the page itself writes only what the user
says isn't a problem, and what Steam knows. A check earns its
place only if a healthy Butaca can show it, nothing fixes it on its own,
and the user would want it fixed:
- **Dates**: a pass dated after today, or in a year before the work (or
  its season) came out. Within the release year a pass can be early (a
  festival, a preview), so only the year counts.
- **People**: names that fold alike (case, accents, punctuation), or one
  named like another's alias. Merge keeps the one used more.
- **Twice**: two entries of a type whose titles fold alike and whose
  known years agree. They merge from the row (below).
- **Covers**: titles entered by hand, of a type that has covers. A
  provider work's cover comes with it.
- **100%**: a game with every Steam achievement unlocked and
  playthroughs, none marked so (decision "Steam achievements").
- **Not logged**: a game played on Steam, or with an achievement there,
  and no playthrough, at 100% or not. One outside the library is the
  inbox's. Dismissed, it's listed again if it's taken to 100%.
- **Playtime**: hours logged on Steam an hour or more off Steam's own,
  less what was skipped or waits, or a playthrough with none. One on no
  service counts as Steam's, unless its platform is a console; one on
  another service doesn't. Fill in all gives a game's only playthrough
  Steam's hours, with one Undo for all (`store.UndoRange`).
- **From Steam**: a start or finish month a game's only playthrough
  lacks. Only when Steam's months make up its playtime, give or take 5%:
  before 2022 there are none, so the first one may not be the start, and
  they still count play that was skipped. Under an hour long before or
  after the rest was only a look, not the start or the finish.
- **No store**: a playthrough that doesn't say its store, of a game owned
  on one that sells for its platform (`mayBeOn`: a Switch's isn't Steam's
  nor PlayStation's; a physical copy is for the consoles it's known on).
  On a platform it doesn't know, no such store is guessed. On "Other" it
  has said. When it can only be one, Fill in gives it that, or all of them
  at once with one Undo; owned on several, on "Other" alone, or on a disc
  for another console of the same maker, the user picks.
- **Breaks**: a finished playthrough with six months or more in a row
  without play, and an hour or more on each side, may be two. It suggests, and the user splits: a long
  break isn't always a new playthrough. One in progress or paused is
  only having its break, and play that waits in the inbox is answered
  first. The new one takes its months' hours; the dates,
  score and notes stay with the first, or with the second if the
  playthrough started after the break. The backlog is left as it is.
- **Not a problem, for good**: those three keep no fingerprint, as each
  sync changes the numbers, and follow the game when entries merge.
- **Local only**: each check reads only the user's rows. Comparing
  against the catalog would need a title index for little gain.
- **Rejected: provider data that ran out.** A refresh fetches it back on
  schedule; when it can't, there's nothing for the user to do.
- What waits in the review queue is left to it.
- **Not a problem** is said per problem, not per row: a pass can show
  under Dates while its entry shows under Covers, and dismissing one
  leaves the other. The dismissal keeps the values that made it a
  problem, so it comes back when they change (a new year, a renamed
  person); a missing cover has none. Dismissed lists them, with Show again; that's the undo, as
  the toast's Undo belongs to an entry's history and these aren't in it.

### Library health merges a title in the library twice (2026-12-30)
Merge, on a pair's row, opens a page that says which entry is kept, what
moves over and that there's no Undo, before anything does
(`store.MergeEntries`). It merges only pairs Library health finds, or
that Fix match or Review matches is told are one (`MergeMatchedPreview`).
- **Kept**: a provider's over one entered by hand, always. Of two alike,
  AniList's, the one with all the other's seasons, the one with more
  logged, or the older; the page can swap them.
- **Seasons** go by number, unless either is AniList's, which numbers them
  its own way, in each chain from its start, or a provider's season logged
  has none to go to. Then the page asks where each season with something
  logged goes, with the likeliest picked (`match.MapMerged`: the one of the
  same name, else, with one of the two AniList's, the one that started
  nearest or it aired during, unless that's the last of several and over a year older,
  else of the same number). A new season is as one entered by hand, by its
  number if that's free, else, or with one of the two AniList's, after the
  others. A season with only watches in the Trash isn't asked about: with
  one of the two AniList's, they're of the whole show if restored.
- **A pass on both counts once** unless unticked: same season, both
  finished, both given up or both still open, and dates that don't
  contradict each other (two open ones may have started on other days of
  a year), nor change the years they count in. The kept one takes the
  finer dates, what it lacks, and everyone and the notes of both; the
  other goes to the Trash. Two different scores are the user's pick;
  the page says what else they differ in, and the kept one's stays.
- **What's owned stays owned**: Steam's games follow onto the kept
  game, and a service only the counted-once pass named is kept by hand.
- **The work entered by hand goes** with its cover, unless the kept one
  is by hand too and has none; such a one takes its date, original title,
  genres and store links where it has none. A provider's stays in the catalog.
- **Not from here**: two games entered by hand that go by different IDs
  at one store. The page says so and offers Not a problem.
- **Nothing the page didn't say**: the form carries a hash of what moves
  over and what it joins (`EntriesMerge.Plan`), and is refused, shown again as things are
  now, if that has changed since.
- **Rejected: merging in one tap**, as nothing takes it back; and **Merge
  all**, as two films can share a title.

### Stats is the year in review (2026-11-12)
Stats opens on this year's review; a year's list is Library's year
filter.
- **A stat links to its titles in Library** only when Library can filter
  it, rather than growing filters for Stats.
- **A year's review shows only what that year adds**; all time keeps
  totals and stalled passes.
- **Counting**: a year counts everything touched, plays by date; stalled
  uses a pass's start and activity, since an in-progress pass spans every
  year up to now. A game in progress on Steam is stalled after two months
  unplayed, and its page asks then: not the inbox, which is for news, nor
  Home, where In progress goes by last played and lets it sink. A show counts by season where data allows. Repeats are
  a lower bound and leave out board games, replays by nature.
- **Charts are inline SVG, no CSP exception**, numbers in text too.
  Rejected: a `style-src` nonce, more policy for no gain; a chart
  library, which breaks the no-JS rule, sets inline styles and adds a
  dependency.
- **Page counts**, when built, are read from `works.metadata` at query
  time, showing coverage: copying TMDB's into columns wouldn't escape its
  six-month limit. Runtimes and genres went another way (below).
- **When in the year** (2026-12-16): months count done finishes that
  have a month, and say the undated ones in a line rather than spread
  them; a streak is a run of Monday-to-Sunday weeks with anything dated
  to the day, cut at the year's ends (logging is by the day a thing
  ended, so days measure logging, not watching). Scores by type show
  from 3 scored items, as recommenders' averages do. Pages read are
  Hardcover's counts only, so their coverage is shown when partial,
  unlike runtimes.
- **Wrapped is shared as pictures** (2026-12-16): Butaca is tailnet-only,
  so a card leaves as a 1080×1920 JPEG the server draws
  (`internal/storycard`, Figtree under the OFL), the same from every
  phone and with no canvas code; names are hidden as initials by default.
  The page is a tap-through story with JavaScript and stacked cards
  without; cards look the same in either theme so the page matches the
  pictures (`docs/specs/wrapped.md`).
- **The story goes on by itself** (2026-12-20), 8 seconds a card, with a
  pause button and a held finger to stop it. It closes to the year in
  review. Rejected: waiting for a tap, which people don't expect of a
  story; closing onto the stacked cards, a second version of the same
  page to keep working.

### Wrapped cards (2026-12-18)
Each Wrapped card is cut paper: its own numbers as shapes over the whole
card, with its words among them, every card composed its own way
(`internal/wrapbg`). Rejected: one layout for all, the words in a block
at the top and the art in a band under them, which made ten cards look
like one.
- **One shape is one thing**: a mark per title, a tally mark per hour, a
  tile per title, a ring per time together, so anyone can count them.
  Past what can be seen, tiles become solid pieces as long as their
  counts; past 2,500 tally marks the card says what each stands for, and
  past 3,000 titles a mark is several, as a stripe of the snake is past 750
  hours, unsaid.
- **Laid out once, by the server** (`wrapbg.Draw`), at the picture's
  1080×1920, measured in the cards' font. The page shows that layout: the
  shapes as inline SVG, the words as text and the covers and photos over
  it, each placed by its id in `/stats/{year}/wrapped.css`, in shares of
  the card's width, as the CSP lets a page carry no style of its own.
  Words shrink, wrap and then end in "…" to fit their room, and the art
  keeps clear of them; the first card's marks follow the letters' outline
  (`hug.go`), as a box round the words shows in a full year. Tests lay
  out a nearly empty year and an overfull one in both languages
  (`TestWrappedLayout`).
- **Words keep 4.5:1, shapes 3:1**, through the grain. Words go on the
  ground, or on a halo or a patch of it where they cross art; type
  colours and white paper that would fade into a light ground have an
  edge in a deeper shade of their own colour (of the ground's, for
  white). The streak's stubs for weeks with nothing are faint on
  purpose: they count nothing. Rejected: a dark outline, which looks like a comic; deeper
  fills, which lose the white paper.
- **A shadow on other paper darkens that paper**; only on the ground is it
  the ground's shade (`cast`, `shade`).
- **Columns reach the card's foot**, their letters on discs of the ground
  over them. Rejected: a strip along the foot for the letters.
- **On a phone with room for more than 9:16 below the story's marks the
  page's card fills the screen**: laid
  out at the screen's shape (the "screen" cookie app.js writes, read on
  the server), the picture's layout with the words that hang from its
  top under the story's marks and those that stand on its foot over the
  phone's bar, and the art grown into the room between them. Pictures
  stay 1080×1920, what stories take. Rejected: the 9:16 card under the
  marks with a band of page left below it, which looked like the wrong
  size; and scaling the art, which stretches its shapes.
- **The brand is on pictures only**, the year's name over the armchair
  and "butaca" at the top right, in one shade of the ground and of one
  width; on the page, where anyone knows the app, that corner has the
  share button.
- **Seeded by user, year and card**, so each Wrapped looks its own, and
  pinned by tests (`testdata/*.svg`). It ignores the theme: the year and
  Best of are on navy, the others take four grounds in turn, no two in a
  row alike.
- **Pictures are JPEG** (quality 80): the grain makes a PNG about four
  times the size. They're cached in memory by what they show,
  except one whose cover or photo couldn't be read.

### Runtimes and episode counts (2026-12-12)
- **Columns kept by triggers**: `works.minutes`, `episodes` and
  `aired_episodes` follow `metadata` in the database, so every write path,
  restore and migration agrees, and data dropped at TMDB's age limit takes
  them along. Rejected: reading `metadata` at query time, as planned for
  Stats; sorting a list by length parses every work's snapshot (~8 ms per
  1,000 works), and an anime season's length sits in its show's walk.
- **Counted as of the fetch**: a season's minutes are its aired episodes'
  runtimes (AniList: episodes out × duration); aired counts lag until the
  next refresh (weekly while a show airs).
- **TMDB episodes are a request per season**, trimmed to number, air date
  and runtime: crew and guest stars make a season 50–800 KB. Rejected:
  `append_to_response=season/N`, which brings those into the show's fetch.
- **Watched time is done passes**: a film's runtime, a season's (the
  whole show's for a whole-show pass), rewatches again. In progress and
  given up add nothing, and unknown lengths count as nothing, without a
  coverage line (it read as noise).
- **Durations read "2h 12min"** in both languages, a no-break space
  between hours and minutes; from 10h, whole hours. Game playtime too.

### Fits tonight and Surprise me (2026-12-30)
The backlog narrows to what fits in the time there is (`?fits=`, in
minutes), and picks a title at random (`internal/store/fits.go`).
- **What counts is a sitting**: a film's runtime, a show's usual episode,
  a board game's playing time. The assistants' `backlog` counts the same
  way (`store.SittingSQL`); `search_library` keeps a show's whole length,
  which is what a library is searched by. Rejected: a show's episodes in
  all, by which next to none fits an evening.
- **A show's episode is worked out as asked**, from the runtimes of the
  episodes out: `works.minutes` over `aired_episodes` would run short
  while some have none yet. Only the backlog's rows pay for it.
- **Titles of no known length show only under Any length** (books, games,
  films with no runtime): a time's list says how many it leaves out.
  Rejected: a choice of their own among the times.
- **What isn't out yet shows only under Any length** too, a provider's
  film, show or game with no date included: it can't be watched tonight.
  One known only by its year or month is out once that's over, as a
  wishlist game is; or all that's announced for a year would show from
  1 January.
  Assistants asking for a length don't get it either, by the UTC day.
- **Every title is as likely to be picked**, wherever it is in the
  backlog, so its bottom comes up too. Live events and what isn't out yet
  are left out, under Any length as well.
- **A pick's address holds its seed and place**: Another one goes on in
  that order, so none repeats until all have come up, and nothing is
  written for it.

### Genres (2026-12-16)
- **One vocabulary for every provider**, Butaca's own (`genre_names`,
  migration 0035): each provider's genre maps to none, one or several
  of ~50 genres (TMDB's "Sci-Fi & Fantasy" is both),
  named in both catalogs (`genre.<id>`). Story genres are shared across
  types; a type's own kinds (a game's role-playing, a podcast's news)
  sit in the same list and show only where they occur. Rejected:
  providers' own names, which split one genre three ways ("Sci-Fi",
  "Science Fiction", "Sci-Fi & Fantasy") and stay English.
- **Matched by ID where there is one**: TMDB's genre ID and IGDB's
  genre or theme ID, so a renamed genre keeps its mapping; the live
  test reports a name that changed. The others by name in lower case.
- **What maps to none**: game mechanics (Open world, Sandbox), formats
  (TV Movie, Talk), labels too broad to filter by (Fiction, Classics)
  and adult tags. Indie, Arcade and Stealth are genres. Those names stay
  in the snapshots, and `v_unmapped_genres` counts them across works, so
  the list grows from what libraries actually hold: a new mapping is a
  migration adding `genre_names` rows and rerunning 0035's first fill,
  since the triggers only fire on a write.
- **Kept by triggers like lengths**: `works.genres`, a sorted JSON list
  of genre IDs, follows `metadata` (`v_metadata_genres`), so every write
  path, restore and migration agrees, and TMDB's age limit takes it
  along. A season carries its show's. Not audited, not exported.
- **A custom work's are picked by hand** when it's added and on its
  edit form (`works.custom_genres`, audited and exported; an import
  keeps the known IDs of it, as the form would); a provider's work
  shows what its provider says. Matched to a provider later, it
  takes the provider's.
- **What each provider gives**: TMDB `genres`, BoardGameGeek
  `boardgamecategory` links, Podcast Index `categories` and Open
  Library `subjects` were already in stored snapshots; AniList
  `genres`, IGDB `genres` and `themes`, and Hardcover's top five "Genre"
  reader tags (`cached_tags`) are asked for in the same requests as
  before. ComicVine has none. An AniList anime is also Animation.
- **Backfill in the sweep's slices**: works fetched before their
  provider was asked for genres are refreshed a bounded number a day,
  as lengths were (`store.WorksWithoutGenres`, `internal/refresh/sweep.go`);
  anime chains are walked again. A work refreshed since then isn't
  asked again (its refresh job is the record, pruned after a month); one
  whose refresh failed is, after the works not yet tried, the oldest
  failure first, so a provider that was down doesn't leave it without
  genres and one that no longer has it doesn't hold up the rest; three
  failures and it's left until those jobs are pruned.
- **Shown on the entry and filtered in Library**: the entry's header
  lists its genres A to Z under its type and date, each a plain link to
  Library filtered by it and the entry's type. Rejected: chips at the
  top of About, which read as the provider link chips below them. Library's filter lists only genres some entry of the
  types picked has (of any type when none is), plus any picked;
  it peeks out: the six most common (a tie by name) and the picked
  ones, a dashed chip opening the rest, A to Z (a checkbox and `:has()`,
  so no JavaScript; without `:has()` all show). An entry must have all
  of those picked: a genre narrows, as "science fiction and comedy"
  means. Rejected: any of them, which grows the list with each pick.
  Names sort with case and accents set aside (`titles.Plain`), which
  covers Catalan without a collation library. Stats builds on
  `works.genres`.
- **Counts kept by triggers**: `genre_counts` holds each user's entries
  per type and genre, so the filter reads a few hundred rows at most
  instead of every entry's genres (on 50,000 works, 0.6 ms against
  63 ms; `BenchmarkGenres`).
  `TestUpgrades` and the store tests check it against counting afresh,
  and every upgrade rebuilds it (`db.Migrate`), so drift lasts one
  release at most. Genres a newer mapping knows and this version doesn't
  are left out wherever genres show (the filter, the entry, history).

### Catalan (2026-10-24, 2026-10-28)
- **Fully translated, enforced by tests**. The English fallback only
  covers a message missing at run time; the tests keep any from
  shipping.
- **The message catalog is in-house** (`internal/i18n`): English and
  Catalan both use "one" only for 1, so `golang.org/x/text/message` adds
  nothing yet. Dates as CLDR has them ("4 de març 2026", "12 d'oct. 2026").
- **Wording**: imperative and "tu". A pass is a "vegada", the backlog
  "Pendents"; status labels are masculine, agreeing with "element". The
  terms and typography are listed at the top of `ca.go`; new messages
  use them.
- **Titles from TMDB** for movies and shows; other providers have next to
  no Catalan data. One more small request (`language=ca-ES`) rather than
  `translations`, which adds tens of KB; a title equal to the English or
  original one is TMDB falling back, and dropped. Seasons get none;
  covers stay the `en-US` poster. They're TMDB data: dropped at the age
  limit, kept out of `change_log` (kept forever) and the export.
- **The store picks the title by the request's language**, so lists sort
  by the title shown. **The matcher searches in English**, since scores
  compare with the import's titles; fetches never follow the viewer.

### A demo library that shows every feature (2026-10-31)
- **Provider works are built, not fetched**: builders return what Fetch
  would, with a snapshot in the provider's response shape. Rejected:
  faking HTTP under the real clients, more machinery for the same
  hand-written responses; the demo test reads every snapshot with its
  provider's `Describe`, catching shape drift.
- **Imports, matching and Steam use the commands' store calls**, so their
  rows look real.

### A demo site runs the app in the browser (2026-12-10)
- **The real app, built for the browser**: `cmd/butaca-wasm` runs in a
  service worker and answers the site's requests from the demo library in
  memory, so the demo is the app itself on GitHub Pages, with no server.
  Rejected: a crawled static copy (forms, search and Undo dead); a hosted
  demo server (a public server to run and keep safe).
- **Only the providers that need no key** (Open Library, AniList), called
  from the visitor's browser with its own User-Agent and IP, with the job
  runner that follows up on what they add; Add says the others "aren't
  set up on this server", as for a self-hoster without keys. Rejected:
  keyed providers (the keys would ship with the site); stubs that answer
  nothing, which would claim a provider found no results.
- **Covers are files in memory**: the worker gives the app a filesystem
  for its covers folder (`site/fs.js`) and keeps what it writes in
  IndexedDB beside the library.
- **Edits stay in the visitor's browser**, in IndexedDB under the schema
  version; a new schema starts from the shipped library. No reset.
- **The worker gives the app what a worker hides**: it keeps the app's
  cookies (toasts, Undo) and passes the request's mode, time zone and
  whole URL (cross-origin protection checks the real host).
- **Plain files skip the app**: it answers one request at a time on one
  thread, so a page of cover 404s rendered by the app once kept the next
  page waiting over a second. The worker serves covers itself.
- **Its own domain**: the app's links are root-absolute, and a project
  page under `/butaca/` would need a base path in every template.
- **Built on release tags or by hand**, not on every push: `make lint`
  vets the `js` build so it can't rot in between.

### Store sign-ins come back through one page (2026-12-27)
A store that signs users in sends them back to one registered address,
but every Butaca has its own, often only reachable on a tailnet.
- **`/landing/connect/` on the project's site passes the answer on**: the Butaca
  sends the browser there first, the page asks whether that Butaca is the
  user's, and remembers its address in that browser for the answer. It's
  good for an hour, and cleared on the next visit after that. The store never needs to reach the Butaca.
- **What passes through is worth nothing alone**: the code needs the PKCE
  verifier, which stays on the Butaca, and the address travels after the
  `#`, which no server is sent.
- **It always asks**: a link could name someone else's Butaca, which would
  then get to read the user's games.
- **Under `/landing/`**, which the workers of every released demo leave to
  the site: another path would open the demo for those who tried it.
- Rejected: an app registered by every self-hoster (setup for each);
  loopback (it's the phone in hand, not the server); a code to paste (no
  easier than an API key).

## MCP

### A local MCP server, in-house (2026-10-28)
`butaca mcp` serves the library over stdio, on the same locked-down
connection as `butaca sql`, so nothing sent can write; the client starts
the process, so there's no port.
- **No SDK**: the stdio subset is a few hundred lines; the official SDK
  would add about ten modules from several authors for transports and
  auth this doesn't use.
- **Task tools over SQL** answer common questions in one call, scoped to
  one user, as tab-separated text (cheaper in tokens than JSON); `schema`
  and `query` cover the rest.
- **`query` isn't row-scoped**: locally that adds no access over `butaca
  sql`; a remote endpoint must not offer it.

### Remote MCP: a Funnel node of its own, Butaca as the OAuth server (2026-10-28)
Hosted assistants (Claude's connectors, ChatGPT's) call from their
vendor's cloud, so the endpoint is public; the design and threat model are in `research/mcp.md`.
- **A second sidecar node** is the only one with Funnel. Rejected: Funnel
  on the app's node, where one wrong key in a shared `serve.json` would
  publish the app, and the two would share cookies.
- **Butaca is its own authorization server**, not an external identity
  provider: consent happens on the tailnet, where Tailscale already says
  who the user is, so no password and no new party holding keys.
  Rejected: CIMD, which would make the server fetch client-named URLs.
- **Every allowed login can connect**: remote MCP is a feature like any other,
  and each connection still takes its user's consent on the tailnet. A
  login taken off `BUTACA_ALLOWED_LOGINS` loses its grants on next use.
- **Task tools only remotely**: no `query`, no `schema`.
- **Stateless Streamable HTTP, no SDK**: its transport is the small part,
  and it has no authorization server.
- **Both protocol eras, picked per request** (2026-12-08): 2026-07-28
  drops `initialize` for a version in every request, the spec's way for
  stateless servers like this one; older clients still need the
  handshake. Serving both costs a branch in the dispatcher, and clients
  that probe the new era first (Claude) connect without a failed request.
- **Any MCP client, callbacks opted in** (2026-12-09): nothing is
  specific to one assistant. Hosted assistants' callbacks are allowed by
  the operator, one by one, since each widens consent phishing; loopback
  callbacks are always allowed, since their code stays on the consenting
  device. Rejected: the Gemini app's wildcard callbacks and unrotated
  refresh tokens (RFC 9700).
- **Each connection's user picks how long it lasts** (2026-12-09):
  30 days, 90 days, a year or until revoked, on the consent page (the
  last choice offered first). No idle limit: "until revoked" wouldn't be,
  and "last seen" in Settings shows a connection forgotten. Rejected: a
  per-user setting, since an assistant in a vendor's cloud and a script
  on the user's laptop deserve different answers.
- **Tokens for clients that take a pasted one** (2026-12-09): a grant
  with no client and one long-lived access token, so revocation, limits
  and listing are the connections'. Shown once; the last four characters
  tell tokens apart.
- **Rate limits in memory**, global for unauthenticated routes: there's no
  reliable client address behind Funnel and a socket.

### Assistants may write, when the user allows it (2026-12-14)
A connection can act for its user (add works, log passes, drop from the
backlog), and everything it does can be undone; the design and threat
model are in `research/mcp.md`, "Writes".
- **One more scope, `library:write`, picked per connection** on the
  consent page and when a token is made, read-only first. The 401 names
  both scopes, since Claude asks for exactly what it names; a read-only
  connection isn't offered the write tools. Rejected: a scope per action,
  which turns consent into a checklist for little gain.
- **Only what Undo reverses**: rows of the user's entries (entries,
  passes, their companions, who recommended them). Not settings,
  connections, users, export, people, collections, merges, rematches or
  purges. A pass or a recommendation links existing people and never
  creates one: people have no Undo.
- **A recommender the entry has stays as it is**, as on its form: the
  answer says so, and a note or date sent with it is dropped.
- **Ambiguity is refused with candidates**, never guessed: a title, a
  season, a person.
- **Bulk adds go through matching**: a list of titles is matched as
  imports are, doubtful rows wait in the review queue, and a dry run says
  what would happen. Rejected: the agent adding works one by one,
  spending tokens and provider budget on choices Butaca makes better.
- **Each call is recorded** in `agent_actions`: the grant, the tool, what
  it acted on and the `change_log` range its transaction wrote
  (contiguous, since SQLite has one writer). Entry history says which
  connection made a change; Settings lists a connection's actions, each
  with an Undo that reverses its range entry by entry and sends entries
  it added to the Trash, all or nothing. An action changed since, even
  by a change later undone, can't be undone: the user's latest call
  stands, and its Undo isn't shown. Rejected: an actor column set by
  the triggers, which can't see the request; "undo everything since",
  whose conflicts with the user's later edits need UI of their own.
- **Retries change nothing twice**: adding a work the library has
  returns its entry; finishing a finished pass does nothing.
- **Writes have their own limits per grant**, provider searches
  included, so an eager agent can't spend the shared provider budgets.
- **The tools live with the app (`internal/web`)**, not with the read
  tools: they add works as Add does, through its providers, matcher and
  refresher. The store runs a call's methods in one transaction carried
  by its context (`store.Record`).
- **`butaca mcp` stays read-only.**

## Tooling

### Code other apps use lives in `kit/` (2026-12-22)
Remote MCP's sign-in and listener, the MCP protocol and the Markdown
renderer hold no knowledge of a library, and are the parts where a fix
must reach every app that has them. They are public packages of this
module; an app imports it at a tagged version.
- **What names Butaca is a setting**: `oauth.App` (the name clients show,
  the prefix of tokens and client IDs, the scopes' noun) and
  `remote.Config.Server`, which makes the MCP server for a grant.
- **`kit/oauth` brings no tables**: an app has `users` and the `oauth_*`
  tables of this one's migrations.
- **An exported name there is an interface**: changing one breaks other
  apps when they update, so say so in the release notes.
- Rejected: a repository of its own (each fix a release there, then a
  bump here), and copies (security fixes made twice). The store, its
  migrations and the web layer stay in `internal/`: they are the app.

### Go 1.27 (2026-10-23)
For `net/http.CrossOriginProtection`. Every `go.mod` names the patch
release, as the Dockerfile does, so CI and local `GOTOOLCHAIN=auto` build
with the same standard library (a bare `go 1.27` allowed 1.27.0, which
`make vuln` fails on). Bump them all together; a bump that changes
`image/jpeg` fails `TestUpstreamUnchanged` until `internal/covers/jpeg16`
is redone from it.

### gosec, and check tools in their own module (2026-10-28)
- **Check tools live in `tools/go.mod`**, run with `go tool`. Rejected:
  `go run tool@version`, which built them with the local Go (failing on
  the driver's generics) and rebuilt them every CI run.
- **Redirects go through `seeOther`** (or `redirect`), which sends any
  target `localPath` refuses to home. G710 flags every redirect touching
  the request, safe or not; the helper makes all safe at run time, and
  G710 stays on to catch a direct `http.Redirect`.

### Browser tests with chromedp, in their own module (2026-10-27)
`e2e/` uses `chromedp`. Rejected: Playwright, which needs Node. Its own
module keeps the app's `go.mod` small. Identity comes from an in-test
proxy, as Serve sets it (a header set from the browser would miss the
service worker's fetches). One pinned, checksummed Chrome, so local runs
and CI test the same build. Core flows only.
