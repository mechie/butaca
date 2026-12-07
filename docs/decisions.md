# Decisions

Engineering decisions and why. Newest first. Decisions tied to a particular
owner, dataset or server are recorded privately, not here.

### 2026-12-06: Notes render a Markdown subset
- **Notes are stored as typed**; only their display changes, so the
  export, MCP and history keep the raw text.
- **The subset**: paragraphs, a newline as a line break (unlike
  CommonMark, so notes written line by line look as before), flat `-`/`*`
  and numbered lists, one level of `>` quotes, `*em*`/`_em_`, `**strong**`,
  `~~strike~~`, `||spoilers||`, `[label](url)`, `<url>` and bare URLs, and
  backslash escapes. No headings (they'd outrank the page's own), code,
  images, tables or raw HTML: all of that shows as typed.
- **Links are http(s) only**, parsed and written back from `net/url`,
  with no credentials and a host; anything else, relative paths
  included, shows as text. Links between entries, if ever, would be
  their own syntax rather than pasted paths.
- **Spoilers are a focusable `<span>`**, revealed on tap (`:focus-within`)
  without JavaScript; a `<details>` can't sit inside a paragraph.
- **Our own renderer** (`internal/markdown`) instead of a library: the
  subset is small, and a full CommonMark engine brings raw-HTML options
  to switch off. Inline spans render recursively from the text between
  their delimiters, so tags always close in order; it's linear in the
  note's length (`TestLinear`), and `FuzzRender` checks every output
  against the allowed tags.
- **Notes are capped at 10,000 characters** (`store.MaxNotes`, and
  `maxlength` on the fields). Imports aren't capped.
- **The editor is a plain textarea**: no toolbar, no preview.

### 2026-12-05: Refresh on demand; covers and photos uploaded
- **A refresh keeps what the provider stops sending.** `store.RefreshWork`
  (on demand and in the background) keeps a stored value wherever the
  fresh response is empty or silent (`keepMerge`, per snapshot field),
  so a dropped description stays; Edit or Fix match handles that. A new
  cover replaces the old only once downloaded and different; a failed
  fetch changes nothing. Fix match onto the entry's own work is a
  refresh.
- **One image field** (`image_field`) for a custom title's cover and a
  person's photo; provider titles keep their provider's cover.
- **Framing in the browser, cutting on the server**: app.js frames on a
  canvas (no blob: URLs, so the CSP stays) and sends the original with
  the frame; Go cuts it under the limits downloads have. Photos live
  with the covers (backups take them), served to their user only;
  originals aren't kept.

### 2026-12-05: Scores are means: of a show's seasons, and of a year's passes
An entry's score was its latest scored pass, so a season given up on
decided a whole show, and a year's ranking showed a score from another
year.
- **An item is the work, or a show's season** (or a whole-show pass),
  scored by its latest scored pass (`v_item_score`); an entry's score is
  the mean of its items' (`v_current_score`).
- **A year scores an entry by that year's passes** (`v_year_score`); no
  scored pass in the year means no score there. Used where a list is a
  year's (rankings, the review, MCP's `year_summary`); Library, even
  filtered to a year, shows the entry's score.
- Board games keep the one score on the entry.

### 2026-12-05: Wide screens get a rail; the inbox previews its sections
- **From 60rem the bottom bar is a rail** and sheets are dialogs
  (Material's navigation drawer for expanded widths).
- **Chip strips stay one line**, with arrow buttons for a mouse.
  Wrapping was tried and dropped: it reads as two rows of options.
- **Cover rows balance** (CSS picks the column count from the item
  count), so six is 3 + 3, not 4 + 2.

### 2026-12-04: The log sheet starts on today, and Start asks less
- **Each date has a Today switch** that greys the picker in place. The
  server never reads it: what the picker shows is saved, even for a
  sheet left open past midnight.
- **Start is its own sheet** asking only what's known at the start; the
  done sheet has the notes, since finishing is when most get written.
- **Live events are logged, never started.**

### 2026-11-28: Series fill shared collections
A book's Hardcover series and a film's TMDB collection become shared
collections, like AniList chains (`store.ApplySeries`,
`internal/refresh/series.go`); new entries are inbox news
(`store.NewInSeries`).
- **Hardcover's listing needs filtering**: a series holds every
  edition-level book. Kept: the most-read book at each position, less
  fractional ones titled like the whole-numbered book (split editions).
  In-between novellas (2.5) stay, numbered in `collection_works.number`.
  Hardcover's `compilation` flag and categories are user-entered and
  wrong too often to use.
- **One series per book**: the one Hardcover features, not a subseries.
- **Refreshed by the sweep** while a work of the series is in a library;
  this is also how an announced book's date arrives (books aren't
  refreshed otherwise).
- **IGDB collections are left out**: they mix in ports, remasters and DLC.
- **Own collections aren't linked to shared ones**; duplicates are
  deleted by hand.
- **News, like new seasons**: followed once the user finished a work in
  it; entries already out when they last read in the series were their
  choice. Only the next unreleased entry shows (Hardcover lists
  placeholders years ahead). Skip and Stop following have no Undo: they
  change no entry.
- **A shared collection's missing works can be added from its page**;
  the user's own collections offer none (a work there they lack is a
  deleted entry: the Trash restores it).

### 2026-11-28: The inbox
`/inbox` holds news from outside Butaca: untracked Steam games, new
seasons, new series entries. The review queue and quick rating stay in
More: chores, not news.
- **New seasons are derived** (`store.NewSeasons`) for shows whose latest
  pass is done and that aren't on the backlog: only seasons that came out
  after the show was last finished. Seasons already out then were the
  user's choice; otherwise an imported history would fill the inbox.
- **A season is announced** while its date is to come, or whatever its
  date when the show's snapshot says it isn't out (`store.unreleasedSQL`:
  TMDB's with no air date or no episodes, AniList's `NOT_YET_RELEASED`).
  Announced seasons wait under Upcoming, and the entry page dashes them.
- **Skip** sets `library_entries.news_seen_at`; a later season brings the
  show back. Ended TMDB shows are refreshed monthly: a cancelled show can
  come back.
- **No push notifications**: Web Push needs VAPID keys, payload
  encryption and a browser vendor's service off the tailnet, for a few
  items a month.

### 2026-11-28: A wrong match is fixed from the entry
Providers hold duplicates and namesakes. Fix match
(`/entries/{id}/match`, `store.RematchEntry`) moves the entry onto
another work.
- **Only the user's entry moves.** Provider works are shared, so the old
  one stays as it is, and nothing is merged into it: it was a different
  record.
- **Seasons by number**; a pass on a season the new work lacks refuses
  the move. Onto a work the user already has, the entries merge, with no
  Undo.
- Custom works go through the review queue instead.

### 2026-11-27: People fields are chips
With JavaScript a people field (`data-people`) shows chips, but the form
still sends the one comma-separated field, so the server reads names one
way. Chips resolve names as `resolvePeople` does and show new people
before anything is saved.

### 2026-11-24: A saved form leaves the browser's history
- Back after Save used to reopen the form. app.js sends POST forms with
  a `Butaca-Go` header; `seeOther` answers 204 with the next page in
  that header, and the page goes back to where the form was opened when
  it's just behind (Navigation API; else the form's entry is replaced).
- `data-task="page"` marks a form that is its whole page, `data-task`
  one done with once sent, `data-leave` its Cancel, `data-gone` the page
  a deletion removes, `data-native` a form the browser must send itself
  (OAuth consent, which leaves the site). Nothing is resent.
- Pages are `no-store`; one restored from the back/forward cache reloads
  if something was saved since.

### 2026-11-13: Two icon marks, and illustrations coloured by class
- **The icon is two marks**: ticket with armchair from 48px up, the
  armchair alone below (`favicon.svg`), where the ticket turns to mush.
- **Illustrations are inline SVG coloured by classes**
  (`templates/art.html`): the CSP allows no inline styles, and an
  `<img>` couldn't follow the theme.
- **A coverless title is a blank ticket in HTML and CSS** (`.ph`), not an
  image per type.
- **A 500 is a page too**; `serverError` falls back to plain text when
  that page can't be drawn or the response has started.

### 2026-11-12: The Matinee redesign
One small design system (tokens in `light-dark()`, Figtree self-hosted,
shared components). Beyond looks:
- **Cover tints are computed, not stored** (`covers.Store.Tint`): no
  column, no backfill. Per-title colours go in SVG attributes, since the
  CSP forbids inline styles.
- **Sheets are `<details>`**, so they work without JavaScript.
- **Undo goes through `change_log`**: a toast carries the entry's change
  range, and Undo reverses it in one transaction, all of it or none. No
  new bookkeeping: anything the history can undo, the toast can.
- **Whole-show passes are split into seasons by hand**: no bulk guess at
  which seasons an old watch covered.
- **No edit mode, no duplicate confirm**: Add shows similar titles as you
  type and never blocks.
- **The noun is "titles"**; screens don't caption their own behaviour.

### 2026-11-12: Stats takes over the year page
Stats opens on this year's review (`/stats`, `/stats/{year}`,
`/stats/all`; the old `/year` pages are gone), and a year's list is
Library's year filter. Queries in `internal/store/stats.go`, all scoped by user.
- **A stat that stands for titles links to them in Library** when
  Library can filter it; otherwise it doesn't, rather than growing
  filters for Stats.
- **A year's review shows only what that year adds**; all time keeps
  totals and stalled passes.
- **Counting**: a year counts everything touched (`v_entry_years`), plays
  by date. Stalled uses a pass's start and activity instead, since an
  in-progress pass spans every year up to now. A show counts by season,
  except where data is per entry (backlog, recommendations, best of).
  Repeats (`is_repeat` or an earlier pass) are a lower bound and leave
  out board games, which are replays by nature.
- **Charts are inline SVG, no CSP exception** (presentation attributes
  aren't inline styles). A `style-src` nonce is more policy for no gain; a
  chart library breaks the no-JS rule, sets inline styles and adds a
  dependency. Numbers are in text too.
- **Runtimes, page counts and genres** (wanted): read them from
  `works.metadata` at query time, showing coverage. Copying TMDB's into
  columns wouldn't escape its six-month limit.

### 2026-11-12: CI on main skips what the PR already tested
A push to main skips `test`, `e2e` and `image` (`gate` in `ci.yml`) when
the merge's tree equals its PR head's and CI passed there. Out-of-order,
conflict-resolving and squash merges still run everything; tags always
do.

### 2026-11-07: An item links back to its list
An item's page starts with "‹ <list>", not an X, which reads as
dismissing an overlay and doesn't say where it goes. app.js remembers the
last list per tab, so no parameter is threaded through every form.
Without JavaScript there's no link; back still works.

### 2026-11-07: Feedback on taps, and partial updates in plain JavaScript
- **Every form shows it's working** (app.js, all forms) and isn't sent
  twice: an installed PWA has no browser bar to show loading.
- **Partial updates without htmx**: `data-swap` redraws regions of the
  same page, `data-poll` refetches until the work under way is gone. The
  server renders whole pages, so the URLs work without JavaScript. htmx
  would be a dependency for what two attributes do; revisit if pages need
  more.
- **By-hand links hide while JavaScript does their job**
  (`data-fallback`).
- **A step with nothing to decide is skipped.**

### 2026-11-07: Searching several providers at once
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

### 2026-11-06: A custom work's type can be changed
On the custom work's edit form, not in review, because a work with no
provider results still needs correcting. An open match is searched
again. A provider work's type always comes from its provider. The change
is refused while the entry holds something the new type can't show
(plays, a season's pass, hours, a venue): pages show only the type's
fields, so it would be hidden.

### 2026-11-06: Cover decoding fits the container's memory
The example compose file gives the app 128 MiB. Synthetic images under
the old caps got it OOM-killed (`docs/research/covers.md`), and podcast
feeds can point at any host, so images are untrusted.
- **A decoded-memory budget** (`maxDecodedBytes`), worked out from the
  header before decoding (`covers.decodedBytes`; JPEG needs its own
  marker walk, as `image.DecodeConfig` reports neither sampling nor
  progressive). An unreadable header counts as the worst case; over
  budget is `ErrImage`, not retried. `maxPixels` bounds time.
- **Large images are box-averaged first** (`covers.reduce`): x/image's
  Catmull-Rom scaler allocates per output column per source row, so a
  budget alone couldn't work.
- **Memory goes back to the OS around each large image**
  (`debug.FreeOSMemory`): `runtime.GC()` frees without returning memory
  and still got killed now and then; `GOMEMLIMIT` added nothing.
- **Two downloads at a time across all hosts** (`covers.Store` slots):
  per-host limits don't help when podcast art comes from many hosts. A
  slot bounds a fetch's time, so a hanging host can't keep it.
- **Budget, not a bigger limit**: raising `mem_limit` would still leave
  the worst image up to whoever serves it. Very large PNGs, progressive
  JPEGs and WebPs (whose header can't be trusted to say lossless or
  lossy) get no cover.
- **Job attempts are counted before a job runs**, so one that kills the
  process gives up instead of crash-looping; a clean shutdown puts the
  count back.

### 2026-10-31: A demo library that shows every feature
`internal/demo` is what UI and design work use, so it shows every
feature, not only every page.
- **Provider works are built, not fetched**: builders return what Fetch
  would, with a snapshot in the provider's response shape. Faking HTTP
  under the real clients was more machinery for the same hand-written
  responses; the demo test reads every snapshot with its provider's
  `Describe`, catching shape drift.
- **Imports, matching and Steam use the commands' store calls**, so their
  rows look real.
- **Invented data only.** `features` in `demo_test.go` lists what it
  must show.

### 2026-10-31: Moving anime off TMDB
An anime can still become a TMDB work (picked from TMDB, or a film the
lists didn't mark). Such works are moved to AniList, not kept twice.
- **Which**: TMDB works whose snapshot says Japanese animation (the test
  shared links use), found by the `anime_off_tmdb` job.
- **As a match**: each user with an entry gets a `matches` row with
  `hints.from_tmdb`, matched like imported anime (Wikidata first, else a
  title search). Seasons map by TMDB's season names, else by number.
- **Auto-accept needs a one-to-one season mapping**: TMDB groups and
  splits cours differently, and a wrong mapping would move passes to the
  wrong season. Otherwise review (AniList only), or "Keep it on TMDB"
  (`kept_custom`, never proposed again).
- **Moving is catalog-wide**: the TMDB ID becomes a link (`works.links`),
  TMDB's data goes, and the work converts or merges into the AniList one.

### 2026-10-31: Pages trimmed to what's used
- **Search pictures come through Butaca** (`/add/thumb`), so the CSP
  stays `'self'` and the phone only reaches Butaca. Links are
  HMAC-signed with a per-start key, so the endpoint fetches only what a
  search returned; nothing is saved.
- **Descriptions are read from the stored snapshot** (each provider's
  `Describe`): no column, backfill or export change, and they go when
  TMDB data must.
- **Settings save as they change** (`data-autosave`); Save buttons stay
  for no-JS.
- **Provider credits are names only**: TMDB's required logo stays in its
  notice; the others grant no use of their marks.

### 2026-10-31: Wikidata links anime to TMDB
Seven second sources were researched; only Wikidata is used, and only as
a linker.
- **Rejected**: Google Books (terms forbid permanent copies), Jikan
  (public API shut down; it scrapes MyAnimeList, whose terms forbid
  that), Inventaire (weaker than Hardcover, slow), TVmaze (no better than
  TMDB for shows), MangaDex (nothing AniList lacks; bans IPs quickly),
  iTunes Search (artwork licence is for promoting Apple's store only).
  MyAnimeList IDs come from AniList's `idMal`.
- **`works.links` is its own column**, not keys in `external_ids`:
  refreshes and adds pick a work's source by those keys, so an AniList
  show with a `tmdb` key would be refreshed from TMDB. Values are lists.
- **Uses**: a TMDB result or shared link for an anime in the library
  says so; a shared TMDB anime link not in it is offered as its AniList
  entry. TMDB anime works are moved (see "Moving anime off TMDB").
- **SPARQL, not the Action API**: one query answers a batch and reverse
  lookups. CC0, so links have no age limit.
- **"Also on" links** come from IDs already kept: a short fixed list,
  never the source again.
- **Not for Catalan or covers yet**: Catalan Wikipedia covers few
  non-film works and is CC BY-SA (a credit line); posters are rare.

### 2026-10-31: Strips for views, a grid for types, chips for choices
Wrapping pills did three jobs and took several rows on a phone. Now:
switching views of one list is a one-row scrolling strip (`tab`
partial; multi-row tabs break spatial memory, ten fixed tabs don't fit
320px); picking a type is a fixed 3×3 grid (`type_choice`), same places
in every language; jumping within a page is a closed `<details>` list;
other form choices stay chips.

### 2026-10-31: Covers are shrunk to the sizes pages show
Providers send covers from a few hundred to thousands of pixels wide
(`docs/research/covers.md`). Each download becomes a cover and a
thumbnail (sizes in `internal/covers/shrink.go`, room for 3× screens and
larger text). IGDB and AniList are asked for their larger sizes.
- **Only the small files are kept**: backups stay small, and providers
  can be asked again if pages want more.
- **Pure Go** (standard library plus `golang.org/x/image`): memory-safe
  decoders, so what's left is resource use (see "Cover decoding fits the
  container's memory"), and one image is decoded at a time.
- **JPEG only**: no WebP or AVIF encoder in the standard library or
  `golang.org/x`, and C libraries in a Wasm sandbox aren't worth ~30%.
  Colour profiles are dropped, transparency flattened; EXIF orientation
  is applied.
- **Bodies in memory share one budget** (`covers.maxBytes`), so one big
  cover (podcast art) may come, but alone.
- **A download that isn't a usable image fails for good.**
- **Pages give a cover's width and height**, read from the file and kept
  in memory (names never change content), so text doesn't jump; no
  column.

### 2026-10-31: What other users can see of shared data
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
- **IDs leave the app opaque** (`internal/pid`, a keyed Feistel
  permutation, fixed width): sequential IDs counted every user's rows.
  Chosen over a `public_id` column per table, which every query and
  handler would carry. The key is in the database (`app_secrets`), so
  snapshots carry it and there's no secret to manage. Fixed width makes a
  leaked raw integer 404 instead of naming another row. Local MCP keeps
  plain IDs, matching its `query` tool.

### 2026-10-31: No listening port unless asked, and a locked-down container
The app trusts `Tailscale-User-Login`, so a reachable port is a login for
anyone; `docker run -p 8080:8080` used to be exactly that.
- **The image listens on the Serve socket**; outside it, loopback. A TCP
  address beyond loopback needs `BUTACA_INSECURE_TCP=1`, and still warns.
- **Compose**: read-only root, no capabilities, `no-new-privileges`,
  rotated logs; each container on its own network (they talk only through
  socket volumes), so the internet-facing MCP sidecar reaches neither the
  app nor its sidecar.
- **Snapshots are 0600**: SQLite's 0644 let any host account read every
  library.
- **Others get a shared node**, not tailnet membership.

### 2026-10-29: BoardGameGeek
XML API2, on when `BGG_TOKEN` is set.
- **A search is two requests**: `/search` lacks images and designers, so
  the top hits get one batched `/thing` (exact names first: BGG's order
  isn't by relevance).
- **202 (queued) is retried** like 429 (`RetryAccepted`); an `<error>`
  document sent with 200 is an error, not cached.
- **Custom works are never catalog works**: adding from a provider
  doesn't reuse a custom work with the same ID.
- **Text credit, no logo**: the logo is asked for only in public-facing
  uses. Data is shown as sent (its terms forbid modifying it).

### 2026-10-28: Catalan titles from TMDB
A Catalan UI shows TMDB's Catalan titles of movies and shows; other
providers have next to no Catalan data.
- **`works.titles`**: JSON by locale, only titles that differ from
  `works.title` (the canonical one); NULL means never fetched.
- **One more small request** (`language=ca-ES`), where `translations`
  would add tens of KB. TMDB falls back when it has no Catalan title, so a
  title equal to the English or original one is dropped (unless the work
  is Catalan). Seasons get none; covers stay the `en-US` poster.
- **TMDB data**: dropped with the snapshot at the age limit, kept out of
  `change_log` (kept forever) and the export.
- **The store picks the title by the request's language**
  (`i18n.LangFrom`), so lists sort by the title shown. MCP uses
  `users.locale`; `butaca sql` has none.
- **The matcher searches in English**, since scores compare with the
  import's titles; review re-asks in the viewer's language for display
  only (`provider.Localizer`). Fetches never follow the viewer.

### 2026-10-28: The Keep reconciliation report
`butaca import keep -reconcile` checks the extraction against the
library as it is now, by `source_ref`, so it can rerun after matching or
edits; every `-commit` ends with it. Entries merged away are followed
through `merged_into`, so `-commit` again adds to the survivor.

### 2026-10-28: AntennaPod import
`butaca import antennapod` fills in podcast history from AntennaPod's
export (`docs/research/antennapod.md`). Podcasts stay show-level: one
pass, plus an activity row per year listened.
- **Listened in a year** = an episode last played then, with a minute or
  half of it played. The backup keeps only each episode's last listen,
  so years of only replays are lost.
- **The backup's newest timestamp is "now"**, so importing an old backup
  again gives the same answer.
- **Done** when every episode is played and none is recent; else in
  progress and ongoing while subscribed and heard recently, else paused.
- **Never-heard feeds are skipped**, not put on the backlog.
- **Re-runs add, never overwrite** (keyed by `source_ref`): they fill
  empty dates but never change a stored value, so a podcast finished
  later is marked done by the user. An existing podcast entry with its
  own passes only gets activity rows, so it isn't consumed twice.
- **Feed URLs are never sent to a provider.** Private feeds carry their
  token in no fixed place, and a short token looks like a public feed's
  ID, so no check of a URL can tell them apart. Matching searches by
  title and compares feed URLs locally; the cost is that a renamed or
  generic podcast goes to review.
- **Emails in titles aren't sent or stored**: some private feeds put the
  subscriber's address there. The import drops it and sends the work to
  review; matching scrubs it again.

### 2026-10-28: The refresh sweep
Beyond TMDB's age limit, a daily chore queues a small slice of each
provider's budget (`internal/refresh/sweep.go`): anime chains are walked
again (so a sequel announced years later turns up), TMDB shows refetched
for new seasons (ended ones too, less often), series read again. Films,
books and games don't change enough to spend requests on. Jobs are spread
over the day, stalest first, so background work never bursts and
searches stay quick; a source whose breaker is open gets no slice.

### 2026-10-28: Remote MCP through a Funnel node, Butaca as its own OAuth server
Claude's connectors call from Anthropic's cloud, so the endpoint is
public. Threat model: `research/mcp.md`.
- **A second sidecar node** (`tag:butaca-mcp`, the only tag with
  `funnel`) proxies to a second socket that serves only `/mcp` and OAuth.
  Not Funnel on the app's node: one wrong key in a shared `serve.json`
  would publish the app, and the two would share cookies.
- **Own authorization server** (`internal/oauth`), not an external
  identity provider: consent happens on the tailnet, where Tailscale
  already says who the user is, so no password and no new party holding
  keys. PKCE S256, DCR limited to Claude's redirect URI (no CIMD: it
  would make the server fetch client-named URLs), hashed tokens bound to
  the MCP URL, refresh rotation with reuse detection, RFC 9700 lifetimes.
- **Opt-in per user** (`BUTACA_MCP_LOGINS` ∩ `BUTACA_ALLOWED_LOGINS`,
  checked on every request); users revoke their own grants, the operator
  any from the CLI. No admin role in the app.
- **Task tools only remotely**: no `query`, no `schema`.
- **Stateless Streamable HTTP, no SDK**: its transport is the small part,
  and it has no authorization server.
- **Rate limits in memory**, global for unauthenticated routes: there's no
  reliable client address behind Funnel and a socket.
- The consent page's CSP adds the redirect origin to `form-action`:
  browsers apply it to the redirect answering the form.

### 2026-10-28: A local MCP server, in-house
`butaca mcp` serves the library over stdio.
- **Same connection as `butaca sql`** (see "`butaca sql` hardening"), so
  nothing sent can write. No port: the client starts the process.
- **No SDK**: the stdio subset is a few hundred lines; the official SDK
  would add about ten modules from several authors for transports and
  auth this doesn't use.
- **Task tools over SQL** answer common questions in one call, scoped to
  one user, as tab-separated text (cheaper in tokens than JSON); `schema`
  and `query` cover the rest.
- **`query` isn't row-scoped**: locally that adds no access over `butaca
  sql`; a remote endpoint must not offer it.
- **TMDB**: as for `butaca sql` (see "TMDB's AI clause needs no special
  handling").

### 2026-10-28: Catalan
- **Fully translated, enforced by tests** (both catalogs, arguments, and
  every tested page rendered in Catalan). The English fallback is for
  robustness, not for shipping untranslated text.
- **`users.locale`**: NULL follows the browser.
- **Dates as CLDR has them** ("4 de març 2026", "12 d'oct. 2026"), so the
  day format has its own month messages.
- **Wording**: imperative and "tu". A pass is a "vegada", the backlog
  "Pendents"; status labels are masculine, agreeing with "element".

### 2026-10-28: Android share target
`share_target` sends shares to `GET /share`.
- **GET, not POST**: a plain navigation, so no cross-origin POST for
  `CrossOriginProtection` to refuse; `/share` never writes.
- **The link is only parsed, never fetched** (no SSRF):
  `internal/sharelink` maps it to a provider ID, directly or through one
  lookup in that provider's client (`provider.Resolver`).
- Anything unknown goes to Add with the shared title. No cover before
  adding: the CSP allows only same-origin images.

### 2026-10-28: Year rankings
Per year and work type (`year_ranks`).
- **It ranks entries, not passes** (the spec had `pass_id`): a reread in
  the year would be two items, and board games have no passes.
- **Membership is `v_entry_years`'s**: a row whose entry leaves the year
  or is trashed is hidden, not deleted, and comes back in place.
- **Fractional keys** (`internal/rank`), as for the backlog: one row
  rewritten, one logged change per move.
- A link table: not part of an item's history or undo.

### 2026-10-28: Matching anime
Shows and films the Keep extraction marked `anime` are matched on AniList
only (`internal/match/anime.go`).
- **Batched searches**: one GraphQL request for several works (aliased
  `Page` searches), each answer cached as its single search, so review's
  search hits the cache.
- **Shows are walked by their own job** (`match_anime_walk`), so a failed
  walk retries without searching again. Imported seasons map onto the
  chain's by their own name when they have one, else by number, else
  none (the season stays, after the chain). Several may map to one long
  AniList season.
- **Auto-accept needs a sure mapping** of every season with passes;
  otherwise review, with the proposal (`matches.proposal`; provider data,
  not exported). A walk never makes a request wait.
- **Accepting** stores the chain as a walk does (`ApplyAnimeChain`):
  season works keep their IDs, so passes stay. User data is never
  changed.

### 2026-10-28: Matching imported works
The Keep import's custom works are matched afterwards (`internal/match`;
see "The Keep import commits first, matches later").
- **One job per work**, so every request goes through the provider's
  client and budget. `matches` holds state, candidates and hints; not
  audited (accepting is logged on works and entries), exported without
  candidates since it holds the user's picks.
- **Sources per type** in `match.go`. Anime go to AniList ("Matching
  anime"); other shows always go to review, in case the extraction missed
  an anime show.
- **Scoring** (standard library only, `score.go`): a word-set ratio that
  doesn't treat a subset as a match ("Dune" vs "Dune Messiah"), adjusted
  by year and the Keep creator; released over a year after the user
  first consumed it counts against.
- **Auto-accept at 0.9 with a 0.1 lead** over the next candidate from the
  same provider, so an identical title is accepted unless another work
  shares it (a remake), and a subtitle match needs the year or author. A
  line the list hedged (`uncertain`) always goes to review.
- **Accepting** merges into an existing provider work
  (`internal/store/merge.go`) or converts the custom work in place. User
  data is never changed.
- **The review queue** (`/review`, from More and home) shows no candidate
  covers: covers are only downloaded for works added.

### 2026-10-28: The portable export
`butaca export` and Settings write one user's data as JSON or CSVs
(format in `docs/schema.md`).
- **One user only**, read in one transaction.
- **Trashed rows included**; the change log isn't (snapshots keep it).
- **No provider snapshots or covers**: external IDs fetch the rest, and
  TMDB's terms limit how long its data may be kept.
- **Columns come from the live schema**; a test fails on a table neither
  exported nor listed as internal.
- In CSV an empty field is NULL in a nullable column (the app stores
  blanks as NULL).
- **No import yet**: it needs answers first (empty database or merge, how
  IDs and shared works are matched, what happens to existing rows).

### 2026-10-28: Steam import
- **The key is server config, the Steam ID the user's**
  (`users.steam_id`): an env ID couldn't say whose it is, and Steam's
  terms want a user's data fetched only when that user asks.
- **`steam_games` mirrors Steam**, not audited; rows are never deleted,
  missing games are hidden.
- **Tracked is derived, not stored**: a game is tracked when a live
  entry's work names its Steam app or IGDB game, so games added or
  matched any other way leave the inbox by themselves.
- **Hours are copied only onto an in-progress, only, non-repeat pass**,
  and never go down: Steam reports lifetime playtime, so a replay would
  count every earlier playthrough.
- **Sync** is a daily `steam_sync` job per user, plus on demand. A private
  profile or refused key gives up at once and Settings says why.

### 2026-10-28: Anime shows from AniList season chains
One season per AniList entry, walking SEQUEL/PREQUEL both ways; films in
the chain become movie works in a shared collection.
- **A show is found by any of its seasons' IDs** (one namespace), so
  picking "Season 2" adds the show; no provisional show.
- **Merging** shows whose chains overlap keeps the one keyed by the root.
  A user with entries on both ends up with one; the other gets
  `merged_into` and stays out of the Trash (restoring it would bring
  back an empty entry).
- **Seasons the chain doesn't name stay**: passes may point at them.
- **A picked recut or film** stays its own one-season show.

### 2026-10-28: gosec in CI
`make lint` runs gosec; the rules off are explained in the `Makefile`,
and a `#nosec` without rule and reason fails.
- **Check tools live in `tools/go.mod`**, run with `go tool`: `go run
  tool@version` built them with the local Go (failing on the driver's
  generics) and rebuilt them every CI run.
- **Redirects go through `seeOther`** (or `redirect`), which sends any
  target `localPath` refuses to home. G710 flags every redirect touching
  the request, safe or not; the helper makes all safe at run time, and
  G710 stays on to catch a direct `http.Redirect`.
- **gosec skips dot folders**: it walks the tree itself and read stale
  worktree copies.

### 2026-10-28: Dependency and vulnerability watch
On a private free-plan repo, CodeQL, secret scanning and private
vulnerability reporting aren't available. Used: Dependabot alerts and
updates, and govulncheck in CI plus daily (`security.yml`). Revisit when
the repo goes public.

### 2026-10-27: Quick-rating mode
`/rate` shows one card at a time.
- **A card is a done or given-up pass**; board games, scored on the
  entry, once played.
- **Newest first**: freshest memories first. The page carries the last
  card's key (`after=`), so a skipped card doesn't come back until
  "Start over".
- **Unscored only** by default; scored cards are a link where the
  unscored run out, not a checkbox on every visit.
- **Games also ask completion, books format**: imported lines rarely said
  either, and asking while scoring keeps the backfill to one pass.

### 2026-10-27: Collections, by hand first
Positions are integers, renumbered on a move, so an import's gaps and
ties sort out on the first move. The Keep import turns `series` into
collections. Shared ones come from providers (see "Series fill shared
collections") and are read-only.

### 2026-10-27: The Keep import commits first, matches later
The spec's order was match, review, commit. Instead `-commit` writes the
whole plan as custom works and matching comes later, so the history is
usable at once and anime can wait for its AniList seasons.
- One transaction after a snapshot.
- Every row carries a `source_ref`, so a re-run adds only what's new;
  imported rows aren't updated, works gone from the extraction are
  reported, not removed.
- `-rollback` trashes everything a Keep import created, not per batch as
  the spec had it: with idempotent re-runs, "undo, fix the extraction,
  run again" is the case that matters.
- A done work listed again on a later list goes back on the backlog: the
  backlog is "want to (re)start".

### 2026-10-27: Unfinished plays
A play can be `unfinished`: a play, but no winner and out of the win rate,
like a given-up pass. SQLite can't alter a CHECK, so the migration
rebuilt `plays` with `legacy_alter_table` on, so the views reading it
weren't rewritten to point at the renamed old table.

### 2026-10-27: Drag to reorder, saved views, undo
- **Drag needs no library**: pointer events post to the buttons' endpoint.
- **Saved views** store the library's query string in canonical form, so
  the page can tell when it shows one.
- **Undo** reverses one change of an entry's history, refused when those
  fields changed since; the entry's own add and delete are the Trash's.
  An undo is logged, so it can be undone. A rematch's or merge's moves
  are undone together (the toast) or not at all: alone, one would leave
  the rest behind. A pass's season picked within the same show is the
  exception.

### 2026-10-27: Browser tests with chromedp, in their own module
`e2e/` uses `chromedp`, not Playwright, which needs Node; its own module
keeps the app's `go.mod` small. Identity comes from an in-test proxy, as
Serve sets it (a header set from the browser would miss the service
worker's fetches). One pinned, checksummed Chrome (`e2e/getchrome.sh`),
so local runs and CI test the same build. Core flows only.

### 2026-10-27: The Keep extraction format
Offline extraction writes one JSON record per line
(`keep.Extracted`, `internal/keep/extract.go`).
- **Each record describes its line alone**; pausing across years is
  decided at import from all appearances.
- **Items carry a key** (`<type>:<slug>`) naming the work everywhere, so
  appearances chain into passes without a provider match; `thread`
  separates passes running side by side.
- **People stay as written**, resolved at import.
- `-check` refuses unknown fields and requires one record per line, so
  nothing is silently dropped.

### 2026-10-24: Comics and podcasts
- **ComicVine** gets one client per API resource, each with its budget.
  Its key is a query parameter, so cache keys are built before it's
  added. Item pages link back, as its terms require.
- **Podcast artwork can be on any host** (`covers.OpenSources`), over
  https only, through a dialer that refuses loopback, private,
  link-local and CGNAT/tailnet addresses after DNS resolution. Every
  other source keeps the host allowlist.

### 2026-10-24: Plays and live events
- A co-op play is won or lost by the table, so it counts toward the win
  rate by its outcome.
- **Live events** keep venue, city and performers in `passes.details`;
  edits merge (`json_patch`), so keys an import adds stay.

### 2026-10-24: Jobs table and the TMDB age limit
- **`jobs`** holds background work that must survive restarts, one
  pending job per kind and key, retried with backoff.
- **TMDB's terms forbid keeping its data over 6 months.**
  `BUTACA_TMDB_MAX_AGE_DAYS` (default 180; 0 disables it, and anything
  above ~6 months breaks the terms, as the docs say). A daily chore
  refreshes TMDB works ahead of the limit (`works.metadata_at`); past it,
  or when TMDB drops the work, snapshot and cover go, titles and user
  data stay. Refreshes add seasons but never remove them: passes may
  point at them.

### 2026-10-24: Books and games
- **Hardcover results are sorted by readers** (`users_count`): its text
  ranking put study guides above *Frankenstein*. Its `YYYY-01-01` dates
  are placeholders, stored as the year.
- **Open Library is always on** as the keyless book fallback.
- **IGDB's token lives in `provider_state`**; the token request uses an
  uncached client because its URL carries the secret.
- **Covers may redirect** only to allow-listed hosts and archive.org
  (Open Library's).

### 2026-10-24: Provider plumbing
- **Pacing well below published limits** (`research/providers.md`):
  self-paced for TMDB (no rate headers), obeying Hardcover's and
  AniList's headers.
- **One `provider.Client` per provider**: pacing, backoff, breaker and
  response cache (`provider_cache`). Its own limiter, not
  `golang.org/x/time/rate`: budgets are one request per interval, so a
  token bucket adds only a module.
- **Catalog works are shared by provider ID**; custom works stay per add.
- **Covers download when the work is added**, from allow-listed hosts
  (`internal/covers`), so provider data can't make the server fetch other
  URLs; a failure is retried as a job.
- **TMDB's season 0 ("Specials") is skipped.**
- Static files are cache-busted by a content hash, so a dev build doesn't
  serve stale CSS.

### 2026-10-24: M1 UI choices
- **The message catalog is in-house** (`internal/i18n`): English and
  Catalan both use "one" only for 1, so `golang.org/x/text` adds nothing
  yet.
- **"Today" is the phone's date**: travel, around New Year especially,
  would put things in the wrong year. app.js sends the device's zone
  (`tz` cookie); without JavaScript, the server's `TZ`.
- **Backlog order** is one order across types.
- **History is told in words** (`historyFields`; `TestHistoryInWords`):
  no change reads as a bare "Changed" (the route sweep checks every
  route's changes). A move between rows (a rematch's work, a merge's
  entry or person) is named, never shown as an ID.
- **A show's status** is its latest pass's, unless every season has a
  done pass (passes logged out of date order still end as done) and the
  latest pass isn't in progress or paused (a rewatch shows as one).
  Collections count what was ever finished (`v_library.finished`), so a
  rewatch doesn't take a work out of a series' progress.

### 2026-10-24: The change log is written by generated triggers
Every audited table gets triggers writing `change_log`, generated by
`internal/db/audit.go` from the live schema in each migration, so no
write path can forget it, a stock `sqlite3` shell included.
- `change_log.user_id` is the row's owner (works: NULL), not the actor;
  users only edit their own rows.
- Not logged: `updated_at`, `works.metadata` (re-fetchable, large),
  no-op updates, migrations' own data fixes.
- **Link tables have no `deleted_at`**: removing a link deletes the row
  and the log keeps it (undo re-inserts it). Soft deletes would filter
  every join and complicate re-adding.

### 2026-10-24: Schema details the spec left open
- A show's seasons are works with `parent_id`; only the show gets an
  entry.
- One live entry per user and work (a partial unique index).
- `format` and `platform` are free text with suggestions.
- A pass can't finish before it starts, at the coarser precision.
- `v_library` uses per-entry subqueries: a pre-aggregated or window view
  made single lookups cost the whole table.

### 2026-10-24: Served by a Tailscale sidecar over a Unix socket
A `tailscale/tailscale` sidecar joins the tailnet as its own tagged node
and runs Serve, proxying to Butaca's Unix socket in a volume only the two
mount. Butaca has no TCP listener.
- Its own origin: separate cookies, CSP, service-worker scope and PWA
  install; no base-path plumbing.
- Not Serve on the host with a loopback port: on Docker Desktop every
  container reaches the host's loopback through `host.docker.internal`,
  so any could forge `Tailscale-User-Login`.
- Not a shared network namespace (`network_mode: service:`): when the
  sidecar restarted, Butaca stayed in the dead namespace, passed its
  healthcheck, and Serve returned 502. With the socket, either side
  restarts independently.
- Identity headers arrive with a tagged serving node; only requests
  *from* tagged devices lack them.

### 2026-10-24: Nightly snapshot on a timer, not a jobs table
A wall-clock check once a minute (robust to sleep and DST), plus a
catch-up at startup. It's a schedule, not a queue of work.

### 2026-10-24: TMDB's AI clause needs no special handling
TMDB forbids using its content "in connection with" an AI application.
Butaca never sends TMDB data to an AI service. An assistant reading
already-stored data through `butaca sql` or a snapshot makes no TMDB
requests, which the owner judged equivalent to opening an archived file.
So no columns are blanked for it.

### 2026-10-24: Personal information is never tracked
So the repo can go public without rewriting history. See "Keep this repo
publishable" in `CLAUDE.md`.

### 2026-10-24: Anime comes from AniList
TMDB's seasons don't match how anime is tracked: it merges cours into one
season (【OSHI NO KO】 seasons 1 and 2, Frieren), and franchises like
Monogatari are numbered differently. AniList has one entry per season or
cour, chained by SEQUEL/PREQUEL, so anime shows take their seasons from
those (see "Anime shows from AniList season chains"). Cost: AniList is
paced slowly, so large anime imports are slow.

### 2026-10-24: Keep-import rules
- A list for year Y+1 is usually a copy of Y's with in-progress markers
  (`~`) removed. So `~` in Y and plain in Y+1 means "started in Y, not
  touched in Y+1": one pass started in Y, status `paused` (paused passes
  don't extend into later years). Only a `~` on the latest list means
  `in_progress`.
- A checked line whose text says it was given up imports as `dropped`.
- One line may describe several works ("S1, S2, S3", "Movies 1-3"); it is
  split into one entry per season or work. Templates and summary lines
  produce none.
- Loans and "ask X" annotations become both a recommendation and a note.
- No scores are invented; sentiment stays in notes, which quick rating
  shows next to the score picker.
- A line's position is kept (`source_order`): checked items appear
  roughly in the order they were finished.

### 2026-10-23: Keep import identity uses text hashes, not line indices
Takeout JSON has no note or item IDs, and live lists change between
exports, so indices drift. Key: list kind + year + hash of the normalised
line + repeat count. Normalising drops the leading `~`, case and spacing,
so starting an item keeps its identity.

### 2026-10-23: `passes.is_repeat`
Lists say "rewatch" or "reread" for items whose earlier pass was never
recorded. A flag keeps that fact without inventing a pass, and "consumed
more than once" counts it. It only means something on the first recorded
pass of a work or season: saving a pass with an earlier one clears it,
and the log sheet doesn't offer it there (it invited marking every
rewatch and counting it twice). A whole-show pass is an earlier time for
each of its seasons, but a season's pass isn't one for a whole-show pass.
The Keep import marks only a season's first pass, and reading a pass
ignores a mark that has an earlier pass, so older data shows no stray
Repeat badge.

### 2026-10-23: Aliases can name groups
"parents" or a friend-group code means several people, and the same
letter can mean different people in different codes, so codes are whole
tokens. `person_aliases`, one alias to many people, instead of
`people.aliases JSON`.

### 2026-10-23: Identity from `Tailscale-User-Login`, from M0
Serve sets it and strips client copies; nothing but Serve can reach the
app (see the sidecar entry), and it allow-lists logins
(`BUTACA_ALLOWED_LOGINS`). Real per-user identity at no cost. Fallback
(passkeys/argon2id) only if Serve is ever replaced.

### 2026-10-23: SQLite driver = ncruces/go-sqlite3
Parity with modernc on every spike check, a smaller dependency tree and a
per-connection init hook. modernc stays the fallback; DSNs are identical.

### 2026-10-23: `butaca sql` hardening
`mode=ro`, `query_only=1`, `SQLITE_LIMIT_ATTACHED=0`, an authorizer that
allows only reads, functions and read-only pragmas, one statement per
call, and a refusal of anything `sqlite3_stmt_readonly` rejects. The
spike showed ro + query_only alone still allows ATTACH (which can create
files and read other databases); `VACUUM INTO` also works on a read-only
connection and writes a new file.

### 2026-10-23: Go 1.27
For `net/http.CrossOriginProtection`. Every `go.mod` names the patch
release, as the Dockerfile does, so CI and local `GOTOOLCHAIN=auto` build
with the same standard library (a bare `go 1.27` allowed 1.27.0, which
`make vuln` fails on). Bump them all together.

### 2026-10-23: Snapshots as `.sqlite3` files on a host bind mount
`VACUUM INTO` output is in rollback-journal mode, so stock `sqlite3`
opens it with no `-wal`/`-shm`. The live database stays in a named
volume (see `research/infra.md`).
