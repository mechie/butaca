# Decisions

Engineering decisions and why. Newest first. Decisions tied to a particular
owner, dataset or server are recorded privately, not here.

### 2026-12-05: Refresh on demand; covers and photos uploaded
- **A refresh keeps what the provider stops sending.** The details menu's
  "Refresh from <source>" fetches past the response cache (within ten
  minutes of the last fetch the cached response answers, which spares
  the provider a double tap). `store.RefreshWork`, used by the
  background refresh too, keeps a stored value wherever the fresh
  response is empty or silent: each snapshot field, recursively
  (`keepMerge`), the original title, the date and each language's
  title. A description a source deliberately dropped therefore stays;
  Edit or Fix match handles that. A new cover replaces the old one only
  once it has downloaded and differs (`covers.Store.Same`); a failed
  fetch changes nothing and says so. Anime shows walk their AniList
  chain again instead (`Refresher.Rewalk`). Fix match on the work the
  entry already has is a refresh.
- **One image field for a custom title's cover and a person's photo**
  (`image_field`, `images.go`): the picture is the button; with an image,
  it opens Replace and Remove, and Remove waits for Save with a "Keep it".
  Picked alternatives: buttons beside the picture, a drop panel, a + chip,
  actions over the picture, a Settings row (mock "image field
  variations"). Provider titles keep their provider's cover.
- **Framing happens in the browser, cutting on the server.** app.js
  frames a photo in a circle, and a cover that isn't about 2:3 in a 2:3
  box, on a canvas (no blob: URLs, so the CSP stays as it is) and sends
  the original with `image_frame`, fractions of the image as shown; Go
  cuts and shrinks it with the decoding limits downloads have
  (`covers.ShrinkFramed`, `ShrinkPhoto`). Without JavaScript a photo is
  the centre square. A photo is one 320px JPEG, kept with the covers
  (so backups take it) and served at `/photos/` to its user only;
  originals aren't kept, so a photo is changed by picking it again.
  Forms with an image are multipart, up to 21 MB.

### 2026-12-05: Scores are means: of a show's seasons, and of a year's passes
An entry's score was its most recent scored pass, so a season given up
on decided a whole show, and a year's ranking showed a score given in
another year (migration 0022).
- **An item is the work, or a show's season** (or a whole-show pass);
  it is scored by its latest scored pass (`v_item_score`). An entry's
  score is the mean of its items', to one decimal (`v_current_score`).
  For anything without seasons that is the latest pass, as before.
- **A year scores an entry by that year's passes** (`v_year_score`): the
  mean, per item, of its scored passes that count in the year
  (`v_entry_years`), then the mean over items. A rewatch in another
  year leaves the year alone. No scored pass in the year: no score
  there, rather than one from another year.
- Used where a list is a year's: the rankings, the review's best of,
  its score spread (per item, rounded) and MCP's `year_summary`.
  Library, even filtered to a year, shows the entry's score.
- Board games keep the one score on the entry. A score is shown with a
  decimal only when it has one ("7.5", "7,5" in Catalan).

### 2026-12-05: Wide screens get a rail; the inbox previews its sections
- **From 60rem the bottom bar is a rail** down the left: Add first, the
  four places, then More's places with their counts (one template,
  `more_links`, draws both), so the header's ⋯ goes. The page is a
  52rem column beside it, poster grids take six across, and sheets open
  as dialogs in the middle (Material's navigation drawer for expanded
  widths). Home's Recently finished takes six there (four on a phone),
  so it lines up with In progress.
- **Chip strips stay one line; a mouse gets arrows.** At each end a
  strip can scroll to, app.js puts a ‹ or › button, shown when the device
  reports a mouse or one moves (headless Chrome and touch laptops report
  none). Wrapping to a second line was tried and dropped: it reads as two
  rows of options.
- **Cover rows of any length balance** (Best of): CSS counts the items
  (`:has(> li:last-child:nth-child(n))`) and picks three or four columns
  on a phone, four to six on a wide screen, so six is 3 + 3 rather than
  4 + 2.
- **The inbox's All shows three rows a section** with "See all N ›" to
  the section's tab; New, Upcoming and Steam tabs carry counts. Upcoming
  (announced or dated seasons and series entries) left New's tab.
- **Coverless tickets take their type's colour**, in one of five shades
  (hue ±14°, lighter, darker) picked by a hash of the title, so a row of
  them doesn't read as one block. Relative colour syntax; without it,
  the type's own tint.
- **An entry's empty sections fold** into one row of dashed chips at the
  end; a section with something in it keeps its heading.
- **A chip that can be removed holds its ×** at its own end (Tags already
  did; recommenders had it outside): the name still opens the person.
- **Add by hand grows into a card** around its form, its title centred
  where the bar's was and a chevron that turns, so the title reads as
  the way to fold it again.

### 2026-12-04: The log sheet starts on today, and Start asks less
- **A pass's dates each have a Today switch.** On, it fills the picker
  under it with today and greys it out in place (CSS alone; app.js also
  makes it inert), so turning it off moves nothing on the page. The
  server never reads the switch: what the picker shows is what's saved,
  even for a sheet left open past midnight. It starts on for the date the
  sheet was opened for (the start, or the finish when logging one done)
  and off when editing. This replaces "today's month" as the default:
  the done sheet and plays already default to the day.
- **Start is its own sheet** (`/entries/{id}/start`): season, the start,
  people, platform or format, hours only when they're known (Steam),
  "seen before" and notes. A status, the finish, score, completion and
  progress wait for the done sheet or the pass's edit; logging a pass
  directly or editing one shows everything. The done sheet has the
  pass's notes too, filled in and editable, above the score: finishing
  is when most notes get written.
- **Live events are never started**: their title page, Backlog and Home
  offer "Log it", a sheet with one date and no status, ongoing, "seen
  before" or recommender. A Start link to one opens that sheet.

### 2026-11-28: Series fill shared collections
A book's Hardcover series and a film's TMDB collection (their IDs on
works since M2) become shared collections, as AniList chains already did
(`store.ApplySeries`, `internal/refresh/series.go`), and their new
entries are news in the inbox (`store.NewInSeries`).
- **Hardcover's listing needs filtering**: a series holds every
  edition-level book (Discworld: 282 rows for 41 novels). Kept: the
  most-read book at each position, among those with readers, less a
  fractional one whose title starts with the whole-numbered book's (split
  editions, "Part 1 of 2"). Translations, box sets and junk positions
  drop out; novellas and stories between books (2.5) stay, with their
  number in `collection_works.number`. Hardcover's `compilation` flag and
  categories are user-entered and wrong too often to use. Checked against
  five real series: each comes out at Hardcover's own count of main
  entries plus the real in-betweens.
- **One series per book**: the one Hardcover features for it (Discworld,
  not its City Watch subseries).
- **When**: after an add, then in the sweep while a work of the series is
  in someone's library: weekly while an entry is undated or to come,
  monthly otherwise (Hardcover every 10 min, at most 144 a day; TMDB every
  30 min, at most 48). New entries become provider works, fetched 10 s
  apart for their covers and descriptions; entries already in the catalog
  take the series' release date, which is how an announced book's date
  arrives (books aren't refreshed otherwise).
- **IGDB collections are left out**: they mix in ports, remasters and DLC.
- **Your own collections aren't linked to shared ones**: a Keep import's
  series and the shared one coexist, and duplicates are deleted by hand.
- **News, like new seasons**: a series is followed once the user has
  finished one of its works. Its news are the entries after the last one
  they have, in series order, that came out after the later of their
  last finish in it and their last Skip (out: counted on the badge), and
  the next one still to come, unless the catalog knew of it at that
  Skip (one only: Hardcover lists placeholders years ahead). Entries out
  when they last read in the series were their choice. One row per
  series: Start, Already done (both to the log sheet), Backlog, Skip,
  Stop following (`series_follows`; the series' page follows it again).
  Skip and Stop following have no Undo: the toast's Undo reverses an
  entry's changes, and these change none.
- **Shown by where they come from**: a shared collection's row and page
  name its provider in place of its kind (always a series), the page
  links to it there, and numbered entries show their number in place of
  their type (a series' entries share one): "No. 2.5 · 2021".
- **Added from its page**: a shared collection's works the user hasn't
  added open Add's sheet (one template, `add_panel`), described from the
  snapshot the sync fetches after it, no provider asked. Their row's
  score place holds a + in the score's box. Start and Already finished
  go on to the log sheet and back to the page; Backlog and Just add stay
  there, with a toast but no Undo (adding an entry isn't undoable). The
  user's own collections offer none: a work there they don't have is an
  entry they deleted, and the Trash restores it.

### 2026-11-28: The inbox
`/inbox` is where news from outside Butaca waits: Steam games played but
not tracked, new seasons of shows the user had finished, and new entries
in series they read (see "Series fill shared collections"). It replaced
the Steam inbox (`/steam` redirects); the import review queue and quick
rating stay apart in the More menu, being chores, not news.
- **New seasons are derived** (`store.NewSeasons`), like Steam's
  "tracked": a show counts when its latest pass is done, none is in
  progress or paused, and it isn't on the backlog. Its news are the
  provider seasons (not ones added by hand) after the last season with a
  pass that came out after the show was last finished (a done pass with
  no date counts from when it was logged). Seasons already out when the
  user stopped watching were their choice: without this, an imported
  history would fill the inbox with every show left on purpose.
- **Out or coming**: seasons aired by today count on the menu's badge;
  announced ones (no date, or a later one) are listed under Coming,
  uncounted. One row per show.
- **Actions**: Start (the log sheet on the first new season), Watched
  (logged as done), Backlog (the backlog flag, which takes it out), Skip.
  Skip sets `library_entries.news_seen_at`: seasons out before then, and
  announced ones the catalog knew of by then, stop being news; a later
  season brings the show back. Backlog and Skip have the toast's Undo.
- **Ended shows are refreshed too**: the sweep fetches ended TMDB shows
  that are in someone's library monthly, since a cancelled show can come
  back (see "The refresh sweep").
- **No push notifications**: Web Push would need a service worker
  subscription, VAPID keys and payload encryption, and would send each
  item through a browser vendor's push service, off the tailnet. A few
  new seasons a month don't call for it.

### 2026-11-28: A wrong match is fixed from the entry
Providers hold duplicate records (Hardcover editions with no data) and
namesakes, so an accepted match or an add can land on the wrong work.
"Fix match" in an entry's menu (`/entries/{id}/match`) searches the
type's providers or takes a pasted link (resolved as Share resolves it),
and `store.RematchEntry` moves the entry onto the picked work.
- **Only the user's entry moves.** Provider works are shared, so the old
  one stays as it is, with any other user's entries and the shared
  collections; the user's own collections follow the entry. Nothing is
  merged into the old work: it was a different record, not the same one.
- **Seasons by number**: a show's passes go to the new show's seasons of
  the same number; a pass on a season the new work lacks refuses the
  move.
- **Undo** is the toast's, from the entry's history: its work and seasons
  go back (its collections stay on the new work). Onto a work the user already has, the two entries merge as a
  match merge does, and there's no Undo.
- **An imported entry's match** records the new pick as the user's
  (`decided_by`, `source_id`, `into_work_id`). Custom works aren't offered
  it: they're matched through the review queue.
- **Picking the work it's already on** changes nothing, but fetches the
  work's cover if it has none: the way to retry a cover that failed for
  good (only TMDB works get scheduled refreshes).

### 2026-11-27: People fields are chips
- A field that names people (`data-people="role"`: `with`, `recommended`,
  `played`) becomes a chip per person with JavaScript; without it, it's
  the comma-separated field it always was, and with it the form still
  sends that one field (app.js fills it from the chips on `formdata`), so
  the server reads names one way.
- The chips resolve names as `resolvePeople` does: an alias first (one
  for several people makes a chip each), then a person, else someone new,
  shown dashed with "new" before anything is saved.
- The empty field offers the role's usual picks (`store.PeopleChoices`,
  from the latest 100 records): a group alias once its people came along
  together at least twice, then whoever else came most. Share's
  recommender field offers none: its pick chips already are that list.

### 2026-11-24: A saved form leaves the browser's history
- Back from an item after Edit and Save used to reopen the form. app.js now
  sends POST forms itself with a `Butaca-Go` header; `seeOther` answers it
  with 204 and the next page in that header instead of a redirect. The
  page then goes back to where the form was opened, if it's just behind
  (the Navigation API; without it, the form's entry is replaced). A page
  that posts to itself reloads in place.
- `data-task="page"` marks a form that is its whole page (history skips it
  from then on), `data-task` one that's done with once sent, `data-leave`
  its Cancel, `data-gone` the page a deletion removes, and `data-native`
  a form the browser must send itself (OAuth's consent, which leaves the
  site). Any answer but a 204 with a page to go to is shown in place;
  nothing is resent.
- Pages are `no-store`, and one kept by the back/forward cache reloads if
  something was saved since, so going back is never stale.

### 2026-11-13: Two icon marks, and illustrations coloured by class
- **The icon is two marks**: a ticket with the armchair on it at 48px
  and up (the PWA icons, maskable and monochrome, and the touch icon),
  the armchair alone below that (`favicon.svg`), where the ticket's
  detail turns to mush. Nothing picks between them at runtime.
- **Illustrations are inline SVG that colours itself with classes**
  (`templates/art.html`; the rules are under "Art" in `app.css`). The
  CSP allows no inline styles, so `style` attributes and `<style>` in an
  SVG are out, and an `<img>` couldn't follow the theme. Classes on
  tokens let one drawing serve light and dark. They are decoration
  (`aria-hidden`); the sentence beside them carries the meaning.
- **A title without a cover is a blank ticket built in HTML and CSS**
  (`.ph`), with its type's glyph, rather than an image per type. Its
  notches are holes cut by a mask, so it sits on the page and on a card.
- **A 500 is a page too**, which is what a failed template also ends
  in; so `serverError` falls back to plain text when the error page
  itself can't be drawn or the response has started.

### 2026-11-12: The Matinee redesign
The UI moved to one small design system: colour tokens in `light-dark()`
(`users.theme` forces light or dark, else the device decides), Figtree
self-hosted, rows/chips/segmented controls/bottom sheets shared by every
page. What it changed beyond looks:
- **Cover tints are computed, not stored.** `covers.Store.Tint` decodes
  a title's thumbnail once and keeps the colour in memory (OKLab, dark
  and low-chroma); no column, no backfill. The CSP forbids inline styles,
  so per-title colours go in SVG attributes.
- **Sheets are `<details>`** (the summary's `::before` is the scrim), so
  menus, filters and Log a play work without JavaScript; the done sheet
  and the New person / New collection forms are pages that app.js shows
  in a sheet (`a[data-sheet]`).
- **A tap says what it did with a toast, and Undo goes through
  `change_log`.** The handler notes the entry's last change before and
  after, leaves the range in a short-lived cookie, and the next page
  shows it once; Undo reverses that range (`POST /entries/{id}/undo`).
  No new undo bookkeeping, and anything the history can undo, the toast
  can (plays joined the history for it).
- **Whole-show passes**: a dashed row above the seasons sums them up
  and leads to their cards in Your watches (no second copy), where each
  has Split into seasons, by hand: no bulk guess at which seasons an old
  watch covered.
- **No edit mode and no duplicate confirm.** An item's page has a ⋯ menu
  and per-card edit links instead of `?edit=1`; Add shows "Similar in
  your library" as you type and never blocks.
- **The noun is "titles"**, and screens don't explain themselves (no
  captions describing how an element behaves).

### 2026-11-12: Stats takes over the year page
The Stats tab opens on this year's review (`/stats`; other years at
`/stats/{year}`, all time at `/stats/all`), and `/year` and
`/year/{year}` redirect there. The year page's list is Library's:
"Everything from YYYY" is `/library?year_from=Y&year_to=Y&sort=type`,
and the rankings are reached from the review's "Best of YYYY".
- **A stat that stands for a set of titles links to it in Library**
  when Library can filter it (a type's bar, a score, a companion);
  where it can't (revisits, stalled), it doesn't, rather than growing
  filters for Stats.
- **Each year's review shows only what that year adds**; all time keeps
  totals, the years side by side, recommendations and stalled passes.
  Companions over all time, repeats per year and backlog counts were
  dropped: People and the Library filters answer them.
- **Charts are a few shapes** (partials in `templates/partials.html`:
  headline, tile, ranked bar, spread, cover row, progress, not enough
  data) in inline SVG, with their numbers in text; type colours only
  stand for types.

### 2026-11-12: CI on main skips what the PR already tested
A push to main runs `test`, `e2e` and `image` only when the merge's code
wasn't tested on its PR: the `gate` job in `ci.yml` skips them when the
merge commit's tree equals its PR head's (the branch already held main's
tip) and a `pull_request` run of CI passed on that head. Out-of-order
merges, merges that resolve conflicts and squash merges still run
everything; tags always do. The nightly `security.yml` is unchanged.

### 2026-11-07: An item links back to its list
An item's page starts with "‹ Backlog" (the list it was opened from),
not a close button: an X reads as dismissing an overlay and doesn't say
where it leads. app.js keeps, per tab, the last page that isn't an
item's own (its edits, passes, plays…), so the link survives logging and
editing without threading a parameter through every form. Without
JavaScript there's no link; the browser's back still works.

### 2026-11-07: Feedback on taps, and partial updates in plain JavaScript
- **Every form shows it's working** (`app.js`, for all forms, so new ones
  get it free): its button spins, a bar runs along the top after 150ms
  (a quick answer doesn't flicker), and a second tap isn't sent. An
  installed PWA has no browser bar to show a page loading.
- **Partial updates without htmx.** A region is an element with an id. A
  GET form with `data-swap="ids"` fetches the same page and redraws those
  regions (the review search); `data-poll="ids"` marks something under way
  (a provider searching, AniList seasons being found, matches waiting) and
  the page refetches itself until it's gone. The server renders whole
  pages as before, so without JavaScript the same URLs work. That's ~150
  lines; htmx would add a dependency for what two attributes do.
  Revisit if pages need more than swap and poll.
- **By-hand links hide while JavaScript does their job** (`data-fallback`)
  and come back if polling fails or gives up.
- **A step with nothing to decide is skipped.** An anime show picked in
  review whose lists numbered no seasons is accepted once walked, and the
  review moves on. "Match imported items" shows only when it would queue
  something (as "Retry failed matches" when only failures are left), and
  says what it queued.
- **Links to other sites open in a new tab**, with a small arrow; the route
  sweep fails on one that doesn't.

### 2026-11-07: Searching several providers at once
Where a type has more than one provider (films and shows: TMDB and
AniList; books: Hardcover and Open Library; comics: ComicVine and
AniList), the add and review pages' "Search in" chips are checkboxes.
- **The main provider alone by default.** Ticking every source by default
  would double each search's requests against the budgets and mostly add
  noise (AniList's few Western films); the second is one tap away.
- **Searched at once, results in turns**: each provider's own ranking is
  kept and its best come first, whatever the other returns. Scores aren't
  comparable across providers, so there's no merged ranking.
- **One failing leaves the rest's results**, with a line naming it.
- **A result links to its page at the provider by the provider's name**
  in its meta line, not by its title: on a phone the title is where a
  thumb lands to look closer, and leaving the app for another site there
  would surprise; the name says where the link goes.
- **A result that looks like an entry says so.** Providers share no IDs, so
  a work added from one still offers to be added from another. A result
  with a similar title and a year at most one off links to that entry, but
  adding still works: titles repeat, so nothing is merged or blocked. An
  entry marks only its closest result in year, since a common title matches
  many.
- **A slow provider doesn't hold up the others.** The page waits 5s for a
  first answer and 3s more for the rest, then shows what it has and says
  who's still searching. That search finishes in the background (up to a
  minute, joined rather than repeated if the page is fetched again), and
  `app.js` adds its results at the end of the list, so rows don't move
  under a thumb; a link does the same without JavaScript. ComicVine's one
  request per 20s is why.
- **A result's IGDB page is kept** (`igdb_url`) when the game is fetched, as
  ComicVine's is. Games added earlier have no link until they're fetched again.

### 2026-11-06: A custom work's type can be changed
A title can be a different type at its provider than in the list it was
imported from (a film that TMDB has as a miniseries), or simply entered
wrong. The type is a choice on the edit form of custom works, not a choice
in review, because a work with no provider results still needs correcting.
- **Matching follows the type.** An open match (pending, review, failed)
  loses its candidates and is searched again; one kept custom stays kept.
  Accepting a match still refuses a different type, so a provider work's
  type always comes from its provider, and can't be changed here.
- **Nothing gets hidden.** Pages and the pass form only show the fields of
  the work's type, and saving a pass blanks the ones not shown. So the
  change is refused while the entry holds something the new type can't
  (plays, a pass for one season, a game's hours, a live event's venue), with
  a message saying what to clear. A show's empty seasons go to the Trash.
- **Per-type orderings don't carry over.** The entry goes to the bottom of
  the backlog and off its year rankings.

### 2026-11-06: Cover decoding fits the container's memory
`compose.example.yml` gives the app 128 MiB, and it idles around 40. In a
container with that limit, synthetic images under every old cap got it
OOM-killed, the survey's 30-megapixel JPEG shape included (measurements in
`docs/research/covers.md`). Podcast feeds can point at any host, so the
image is untrusted input.
- **A decoded-memory budget of 44 MiB**, worked out from the header before
  decoding (`covers.decodedBytes`): colour model for PNG, plus whether it's
  interlaced; sampling, progressive and RGB or CMYK storage for JPEG, which
  takes its own walk of the markers because `image.DecodeConfig` reports
  none of it. A JPEG header that walk can't follow counts as the worst case.
  Going over is `ErrImage`, so the job gives up at once. 40 megapixels stays
  as the limit on time.
- **Images with a side of 1,600 px or more are box-averaged first**
  (`covers.reduce`, a whole-number factor, longest side 800–1,599). A budget alone
  couldn't work: x/image's Catmull-Rom scaler allocates 32 bytes per output
  column per source row, 60 MB on top of the 45 MB of pixels for the
  30-megapixel JPEG, and 1.3 GB for a 1×40,000,000 PNG of 77 KB. The result
  looks the same and is quicker. Very wide or tall images lose some
  thumbnail resolution, since the factor follows the longest side.
- **Memory goes back to the OS around each large image**
  (`debug.FreeOSMemory`, before decoding and before scaling). With the
  default `GOGC`, the last image's garbage was still there when the next
  decode began, and a plain `runtime.GC()` still got killed in 1 of 20 runs:
  it frees memory without returning it, so a download landing in the gap sent
  the next decode to fresh pages. `GOMEMLIMIT` added nothing on top of this,
  so the deployment's settings don't change.
- **Two images at a time, across all hosts** (`covers.Store` slots, held from
  before the download until the image is shrunk). `decodeMu` only ever
  serialised decoding, so bodies waiting for it piled up in memory, and the
  per-host limits don't help when podcast artwork comes from many hosts.
  Waiting holds no body and respects the caller's context, so in a burst
  some search pictures run out their 10 seconds and show nothing. A slot
  allows a fetch one minute, so a hanging or rate-limited host can't keep it:
  a cover job that would have sat out a long `Retry-After` now fails and
  retries with the usual backoff.
- **Budget, not a bigger limit**: raising `mem_limit` would still leave
  the size of the worst image up to whoever serves it. What the budget gives
  up: RGBA PNGs over about 12.5 megapixels, progressive JPEGs over about 6.7,
  and all WebPs over 12.5, since a WebP's header can't be trusted to say
  lossless or lossy. The survey has no such cover except possibly among
  BoardGameGeek's PNGs, which show up as a failed job and no cover.
- **Attempts are counted before a job runs**, and its `run_after` moves to
  the next retry at the same time. A job that kills the process waits out
  the backoff and gives up after 8 starts, rather than crash-looping on
  every restart. A clean shutdown puts both back, so deploys cost nothing.

### 2026-10-31: A demo library that shows every feature
The demo seed (`internal/demo`) is the data UI and design work use, so it
must show every feature, not only every page:
- **Provider works are built, not fetched**: each provider's builder
  makes the `provider.Work` its Fetch would return (the same external
  IDs, seasons, titles) with a snapshot in the provider's response
  shape, and adds it through `AddFromCatalog`, as picking a search result
  does. Faking HTTP under the real clients was the alternative: more
  machinery for the same hand-written responses. Drift in a response
  shape shows up in the demo's test, which reads every snapshot with its
  provider's `Describe`.
- **Imports, matching and Steam go through the store calls the commands
  use** (`ImportKeep`, `ImportAntennaPod`, `QueueImportMatches`,
  `AcceptMatch`, `SaveSteamGames`…), so their rows look as real ones do.
- **IDs are invented**; links built from them go to whatever the site
  has under that number. Never real titles or descriptions.
- **Descriptions don't need their provider configured**: they are read
  from the stored snapshot by each provider package's `Describe`, a
  plain function, for every provider, so a page shows the same with or
  without keys (the demo and e2e run with none).
- **Kept up to date like e2e**: `features` in `demo_test.go` lists what
  the data must show, one SQL count each.

### 2026-10-31: Moving anime off TMDB
Anime come from AniList, but one can still become a TMDB work: picked
from TMDB in search or review, or a film the lists didn't mark as anime,
accepted automatically. Such works are moved to AniList, not kept twice.
- **Which**: live TMDB shows and films someone has whose snapshot says
  Japanese animation (genre 16, and language `ja` or country `JP`; the
  same test as shared links). The `anime_off_tmdb` job looks daily, a
  minute after a TMDB show or film is added or matched, 20 works a run.
- **As a match**: each user with an entry gets a `matches` row with
  `hints.from_tmdb` (an import's accepted row is reopened, keeping what
  the lists said), matched like imported anime: Wikidata names the
  AniList entry when it can (a film is accepted, a show's chain walked),
  else its titles are searched on AniList. TMDB's season names, unless
  they only say the number, map seasons by title, else by number.
- **Auto-accept** needs what an import's show needs, and a one-to-one
  mapping: as many TMDB seasons as chain seasons, each to a different
  one. TMDB often groups cours into one season or splits differently,
  and a wrong number mapping would move passes to the wrong season.
  Otherwise review, which offers AniList only, or "Keep it on TMDB"
  (`kept_custom`; never proposed again).
- **Moving** is catalog-wide, for everyone who has the work: the TMDB
  ID becomes a link (`works.links`), TMDB's snapshot, titles and covers
  go (TMDB data, so its Catalan titles too; the AniList cover is
  fetched), and the work converts or merges into the AniList one like a
  matched import. Its TMDB seasons that map to nothing and have no
  passes are deleted. Other users' open rows for it are closed.

### 2026-10-31: Pages trimmed to what's used
A round of UI feedback, and what it settled:
- **Search pictures come through Butaca** (`/add/thumb`): the browser
  never talks to an image host, so the CSP stays `'self'` and the phone
  only reaches Butaca. The link is HMAC-signed with a key made at each
  start, so the endpoint fetches only what a search returned (through
  `internal/covers`' host rules); nothing is saved, the browser keeps it
  a day. One image request per result shown, so results come five to a
  page; another page re-reads the cached search, no request.
- **Descriptions are read from the stored snapshot**
  (each provider's `Describe`), not stored apart: every provider work already
  keeps its Fetch in `works.metadata`, so no column, backfill or export
  change, and a description goes when TMDB data must. A walked anime
  show's snapshot is its chain, whose entries carry their descriptions
  (the show's is its root's); Open Library's fetch adds the work record
  to the search it already made, since search can't return one.
- **Settings save as they change** (`data-autosave` in app.js); the
  Save buttons stay for pages without JavaScript. A SteamID that fails
  its pattern isn't sent.
- **Filters and fields fit the types picked** (`data-types`): the
  library hides type-only filters and the server ignores them; Add asks
  for seasons only for shows. "Unscored only" overrides the score range.
- **Quick rating is unscored-only**: going over scored cards again is a
  link where the unscored run out, not a checkbox on every visit.
- **Home and the year page filter by type** with the backlog's strip.
- **Provider credits** are A–Z, names only: TMDB's required logo stays
  in its notice, and no other (Podcast Index's is allowed, not asked
  for; the others grant no use of their marks).

### 2026-10-31: Wikidata links anime to TMDB
Seven second sources were researched (rules first, paced probes, covers,
Catalan, spot-checks against the primaries). Only Wikidata is used, and
only as a linker:
- **Rejected**: Google Books (its terms forbid permanent copies, and
  covers may be kept a day), Jikan (the public API shut down in October
  2026; it scrapes MyAnimeList, whose terms forbid that), Inventaire
  (weaker than Hardcover, slow search), TVmaze (no better than TMDB for
  shows; per-season data maybe later), MangaDex (finds nothing AniList
  lacks; bans an IP quickly), iTunes Search (good podcast lookup, but its
  artwork licence is for promoting Apple's store only). A MyAnimeList ID
  needs no source of its own: AniList's `idMal` already fills
  `external_ids.mal`.
- **`works.links` is its own column**, not more keys in `external_ids`:
  refreshes, adds and "View on …" pick a work's source by the keys in
  `external_ids`, so an AniList show with a `tmdb` key there would be
  refreshed from TMDB. Values are lists (a show can match two TMDB
  shows); a show's are TMDB TV IDs, a film's TMDB movie IDs.
- **What uses them**: `CatalogEntry`, so a TMDB search hit or a shared
  TMDB/IMDb link for an anime already in the library says so. Sharing a
  TMDB link to Japanese animation (genre, language or country) not in
  the library asks Wikidata which AniList entry it is (the earliest
  season by date) and offers that instead: anime are AniList's. Other
  TMDB links never ask. Anime that are TMDB works anyway are moved: see
  "Moving anime off TMDB".
- **SPARQL, not the Action API**: one query answers a whole batch
  (a season's IDs on the series item one hop up included) and the
  reverse lookup. Data is CC0, so links have no age limit; each work is
  asked again every 90 days, as Wikidata gains IDs.
- **"Also on" links** under an item's "View on …": its pages at other
  sites, from IDs already kept (TMDB's IMDb ID, AniList's MyAnimeList ID,
  IGDB's Steam app, Podcast Index's Apple Podcasts ID, the other book
  provider) and from `works.links`. A fixed list of sites people read,
  at most four, never the source again; not Wikidata's own page.
- **Not for Catalan or covers yet**: Catalan Wikipedia has an article for
  only 3–9% of non-film works and its text is CC BY-SA (a credit line
  under it, and in the export); posters are on ~2% of films.

### 2026-10-31: Strips for views, a grid for types, chips for choices
Pills that wrapped did three jobs (switch a view, pick a form value, jump
in the page) and took three or four rows on a phone. Now, by job:
- **Switching between views of one list** (home's, the backlog's, the
  year page's and companions' types, saved views, years, the year page's
  sort, Steam's filter): `nav.strip`
  via the `tab` partial. One row of underlined tabs that never wraps; it
  scrolls sideways, fading at the edge it can scroll to, and app.js
  centres the current tab. Type strips list only types with something in
  them, with counts (the backlog keeps the type being shown even when
  empty). Multi-row tabs break spatial memory, and ten fixed tabs don't
  fit 320px (about five do).
- **Picking a type in a form** (add, the library's filter): the
  `type_choice` partial, a fixed 3×3 grid with each type's chart colour,
  always all nine, in the same places in every language.
- **Jumping within a page** (stats' sections): a closed `<details>` list,
  so it looks like neither tabs nor filters.
- **Other choices in forms** (status, outcome, completion) stay chips.

### 2026-10-31: Larger covers from IGDB and AniList
Their URLs were narrower than covers are shown (264 and ~230 px against
400): IGDB now gives `t_cover_big_2x` (528×704), AniList
`coverImage.extraLarge` (~460 px where it has one). Covers already
downloaded aren't fetched again: deployments start from an empty data
folder (see "Covers are shrunk to the sizes pages show").

### 2026-10-31: Covers are shrunk to the sizes pages show
Providers send anything from 264 px to 6,500 px wide (survey in
`docs/research/covers.md`), and pages showed the same file in a 112 px
cover and a 48 px thumbnail. Now each download is shrunk to two JPEGs:
- **Sizes**: the cover fits 400×800, the thumbnail fills 160×240
  (cropped to the 2:3 the card shows). The largest cover on a page is
  7rem (112 CSS px); 3× phones need 336 px, and rem grows with the
  phone's text size, so 400 leaves room. Nothing is enlarged.
- **Only the small files are kept**, not the original: backups stay
  small, and a provider URL can be fetched again if pages ever want
  more. A JPEG that already fits keeps its own bytes if they're smaller.
- **Pure Go**: the standard library's decoders and JPEG encoder, plus
  `golang.org/x/image` (WebP decoding, Catmull-Rom scaling). Go's
  decoders are memory-safe, so a crafted image can't do what one can to
  a C library; what's left is resource use, so the header is checked
  before decoding (see "Cover decoding fits the container's memory"), and
  one image is decoded at a time.
- **What that costs**: JPEG only (no WebP or AVIF encoder exists in the
  standard library or `golang.org/x`; the C libraries in a Wasm sandbox
  aren't worth ~30% of a 30 KB file), the standard library's encoder is
  plain (no progressive or trellis tricks), colour profiles are dropped,
  and transparency is flattened onto white. EXIF orientation is read
  (a few lines, JPEG only) and applied.
- **No upgrade path**: covers saved before this (any format, named by
  work ID or not) aren't converted or served. Existing deployments start
  over from an empty data folder.
- **Bodies in memory share 20 MiB** (`covers.maxBytes`), so a cover may be
  that big (podcast art can be a 3000 px PNG of over 15 MB) but is then
  the only one held; one of unknown size counts as the whole budget.
  Bodies plus decoding stay within the 64 MiB the first budget allowed
  (two 8 MB bodies and 48 MiB); the measured worst case went down.
- **A download that isn't a usable image** (too big, not an image, too
  much to decode) fails for good rather than being retried.
- **Pages give a cover's width and height** on its `<img>` (with
  `height: auto` in CSS), so text doesn't jump when it loads. They're
  read from the file's header and kept in memory per name, which never
  changes content: no column to keep in step. Thumbnails have a fixed
  box already.
- **Not done**: asking hosts for WebP (only TMDB serves it, and the
  file is re-encoded anyway).

### 2026-10-31: What other users can see of shared data
Works are shared across users, so whatever hangs off a work can show one
user's data to another. Each place is closed separately:
- **A work's history is split by owner.** Custom works record who
  entered them (`works.created_by`), kept once a match brings the work
  into the catalog, and their `change_log` rows are that user's: they
  hold what the user typed (a renamed title, a season's name). Provider
  changes (owner NULL) show in an entry's history only from when the
  entry got the work, so they don't date someone else's add. The cost:
  a later user doesn't see provider refreshes of a work that started as
  someone's import.
- **Covers are served only to users with an entry on their work** (or
  its show), or who can see a shared collection holding it (they're
  shown its works anyway): every page with a cover shows one of those.
  Files get random names (`crypto/rand.Text`, a hard link so a taken
  name is drawn again, and a unique index on `works.cover_path`), so the
  URL says nothing about the work or how many came before; a replaced
  cover's file is deleted. No `Last-Modified` (it dated the first add),
  and `Cross-Origin-Resource-Policy: same-origin` on every response, so
  another site can't probe the catalog with `<img>` tags from a visitor
  on the tailnet (`ts.net` names are in public certificate logs).
- **A shared collection is visible only to users with one of its works**,
  the rule the export already used: it exists because someone added one
  of them, and its page lists titles.
- **IDs leave the app opaque**: a keyed permutation of the 64-bit row ID
  (`internal/pid`: a four-round Feistel network, SHA-256 rounds), as 13
  base32 characters, in every URL, form value and remote MCP tool.
  Sequential IDs counted every user's rows: adding two things an hour
  apart showed how many others had added in between, and the history's
  change IDs sat next to timestamps. Rows keep their integer keys; only
  the edge translates (`pathID`, `formID`, the URL helpers, the `pid`
  template function). The route sweep (`internal/web/sweep_test.go`)
  checks every page for a row ID shown as an integer. Chosen over a random `public_id` column per table,
  which every query feeding a page would have had to select and every
  handler look up. The key is in the database (`app_secrets`, made by its
  migration), so snapshots carry it and there is no secret to manage.
  Fixed width means a raw integer that slips into a page 404s instead of
  naming another row. Local MCP keeps plain IDs, matching what its
  `query` tool returns.

### 2026-10-31: No listening port unless asked, and a locked-down container
The app trusts `Tailscale-User-Login`, so a reachable port is a login
for anyone (Tailscale's Serve docs say as much). A `docker run -p 8080:8080`
of the image used to be exactly that: `:8080` on every interface.
- **The image listens on the Serve socket** (`ENV BUTACA_ADDR=unix:…`,
  no `EXPOSE`); outside it, the default is `127.0.0.1:8080`. A TCP address
  beyond loopback is refused unless `BUTACA_INSECURE_TCP=1`, which still
  warns at startup: no documented setup needs one.
- **Compose**: read-only root filesystem (`/tmp` a tmpfs), no
  capabilities, `no-new-privileges`, rotated logs (the public endpoint
  logs every request, and Docker's default keeps them all); each
  container on its own network, since they talk only through socket
  volumes, so the internet-facing MCP sidecar can reach neither the app
  nor the app's sidecar.
- **Snapshots are 0600**: the backup folder is a host folder, where
  SQLite's 0644 let any account read every user's library.
- **Others get a shared node**, not tailnet membership (README, "Letting
  other people in").

### 2026-10-29: BoardGameGeek
`internal/provider/bgg` uses the XML API2 (`/search`, `/thing`); on when
`BGG_TOKEN` is set. Built from the docs before the token came, then
checked against live responses (docs/research/providers.md).
- **A search is two requests**: `/search` has no images or designers,
  so the first 10 hits (exact names first, then names starting with the
  query: BGG's order isn't by relevance) get one batched
  `/thing?id=…&stats=0`. Both are cached 7 days; a fetch is one `/thing`,
  30 days. At one request per 5 s, an add-page search takes ~5 s.
- **The snapshot is JSON** (`works.metadata` must be): the parsed item,
  names, links and player counts included.
- **202 (queued) is retried** like 429/503, through a client option
  (`RetryAccepted`). An `<error>` document sent with HTTP 200 is an
  error and isn't cached (`Request.Check`).
- **Custom works are never catalog works**: adding from a provider no
  longer reuses a custom work that kept the same ID (BoardGameGeek links
  added by hand before the token keep `bgg`).
- **Text credit, no logo**: BGG's terms ask for the "Powered by BGG"
  logo only in public-facing uses; Butaca is tailnet-only. Data is shown
  as BGG sends it (its terms forbid modifying it).

### 2026-10-28: Catalan titles from TMDB
A viewer whose UI is in Catalan sees TMDB's Catalan title of movies and
shows. Other providers have no Catalan data worth fetching (IGDB, AniList,
ComicVine, Podcast Index none; Open Library and Hardcover next to none).
- **Storage**: `works.titles`, JSON by locale (`{"ca": "..."}`), only
  titles that differ from `works.title`; NULL = never fetched, `{}` =
  nothing different. `title` stays the canonical (English) one.
- **Fetching**: a TMDB fetch asks for the details again with
  `language=ca-ES` (no `append_to_response`): one more request of ~1.5 KB,
  where `translations` would add 30–45 KB. TMDB's empty Catalan title
  means "same as the original" and the top-level title then falls back,
  so a title equal to the English or original one is dropped (unless the
  work was made in Catalan: its original title is its Catalan one). If that
  request fails, the fetch still succeeds without titles and a refresh
  asks again. Seasons get nothing: their Catalan names are generated
  "Temporada N". Covers stay the `en-US` poster (`language` picks
  `poster_path`).
- **TMDB's 6 months**: the titles are TMDB data, so they are refreshed
  with the snapshot, dropped with it at the age limit, left out of
  `change_log` (kept forever) and of the export.
- **Backfill**: works added before this have `titles` NULL; the daily
  sweep queues ordinary refreshes for at most 200 a day, one every ~7
  minutes, oldest first, until none are left.
- **Where they show**: everywhere a work's title is listed or sorted
  (library, home, year, backlog, rankings, people, collections, stats,
  quick rating, Trash, the item page and the share page). The store picks
  the title from the request's language (`i18n.LangFrom`), so a list in
  Catalan also sorts by the Catalan title. The item page heads with it,
  with the canonical and original titles muted under it when they
  differ. Library search matches any of the titles, in either language.
- **Elsewhere**: a provider work's title in the edit form is read-only,
  so it shows the Catalan title too (saving never writes it; a custom work
  has only its own). The MCP tools use the user's language setting
  (`users.locale`; there's no browser to follow, so unset means English)
  and find an entry by any of its titles. Only `butaca sql` has no
  language: the titles are data there (`v_library.titles`).
- **Search language**: the add page's provider search asks TMDB in the
  viewer's language (`provider.WithLang`). The matcher and the review
  page search in English, since match scores compare candidates with the
  import's titles; the review page then asks the same search in the
  viewer's language for display only (one more request, on a search the
  user typed; `provider.Localizer`). Candidates the matcher stored stay
  English. Fetches never follow the viewer's language.

### 2026-10-28: The Keep reconciliation report
`butaca import keep -reconcile` (fates in its help) checks the extraction
against the library as it is now, by `source_ref`, so it can be run again
after matching or edits; every `-commit`, dry run too, ends with it.
- **Text, not JSON**: `-plan` is the JSON. The parser's own skips (other
  notes, empty lines) never reach extraction, so they are counted, not
  listed.
- **Re-imports follow merges**: an imported entry that a match merged into
  another is found through `merged_into`, so running `-commit` again adds
  to that entry instead of making the custom work anew.

### 2026-10-28: Stats pages
An overview and a year in review (laid out anew on 2026-11-12, "Stats
takes over the year page"): read-only queries in
`internal/store/stats.go`, every one scoped by user.
- **What's on them**: items per year by type and lifetime totals; top
  companions, filterable by type (`?with=board_game`); a recommenders
  scoreboard (recommended, got to, average score); repeat share and the
  most revisited; board games (plays per year, win rates with co-op and
  competitive apart, most played; no calendar heatmap); scoring coverage
  and score spread, linking to `/rate`; backlog by type and stalled
  passes. The review shows the year's counts with the change from the
  year before, the best of the year (the ranking where there is one,
  else the top scores), companions, new people, repeats, board games and
  scoring coverage. A separate page rather than sections on existing
  ones, so the year and people pages stay quick to scan.
- **A year counts everything touched** (`v_entry_years`), as the year
  page does; a pass counts in each year it touched. Exceptions: plays
  count by their date; **stalled** uses a pass's start and activity
  rows, not `v_entry_years`, because an in-progress pass spans every
  year up to now and so would never look stalled (stalled = paused, or
  in progress and not ongoing, latest of its work or season, nothing
  logged in the last `store.StalledYears` years).
- **A show counts by season** (a season pass is one item, and one
  "time" with a companion); a show-level row such as an activity row
  counts only when no season of it does. Shows count once where the data
  is per entry: the backlog, recommendations, and the review's best of
  the year (rankings rank entries). Labels say "Show seasons" or
  "Shows" accordingly.
- **Board game co-players are companions**, for plays the user was at.
  Repeats leave board games out (plays are replays by nature). Repeats
  are a pass marked `is_repeat` or one with an earlier pass of the same
  work or season; "times" is passes plus one when the first is marked,
  a lower bound.
- **Shipped before the score backfill**: the spread shows from 10
  scored items, a recommender's average from 3 scored picks; below
  that the page says so and links to `/rate`. Coverage counts what
  quick-rating mode counts (done or given-up passes, played board
  games), so the two agree.
- **Rendering: inline SVG, no exception to the CSP.** Bars are `<svg>`
  with `<rect width=…>` presentation attributes and classes (attributes
  aren't inline styles, so `style-src 'self'` allows them), one
  categorical color per type from a palette checked for colour-blind
  contrast between neighbours, with light and dark steps. Every chart
  has its numbers in text (counts beside bars, `<title>` tooltips,
  `aria-label`s), and every bar
  links into the library, backlog or `/rate`. Options weighed:
  - *SVG (chosen)*: no JavaScript, works without it, no new policy; the
    cost is laying out in Go (offsets, scales) and only simple shapes.
  - *A `style-src` hash or nonce*: hashes only fit fixed strings, so
    per-bar widths would need a nonce on a `<style>` block per response
    (or `'unsafe-hashes'` for attributes): more policy to get right for
    no visual gain over SVG.
  - *A vendored chart library*: interactivity (hover, zoom), but
    JavaScript-only charts break the no-JS rule, most libraries set
    inline styles (the CSP blocks them), and it adds a dependency to
    justify. Worth it only for charts SVG can't draw well (dense time
    series, interactive filtering), which nothing here needs yet.
- **Runtimes, page counts and genres** (wanted, not built). Sources:
  TMDB movie details already hold `runtime` and `genres`, TV details
  `episode_run_time`, `genres` and each season's `episode_count`, all in
  `works.metadata`; Hardcover's query already asks for `pages`; AniList
  has `episodes` but its query would need `duration` and `genres`, IGDB's
  `genres`, Open Library's `number_of_pages_median`. Custom works (the
  Keep import until matched) have none. TMDB snapshots are dropped past
  `BUTACA_TMDB_MAX_AGE_DAYS` when a refresh fails, so TMDB-based totals
  would quietly shrink. Copying the few numbers into columns doesn't
  escape that: a runtime copied from TMDB is still TMDB data held by
  Butaca, and its terms' six-month limit would apply to the column too
  (to confirm against the terms before relying on either reading).
  Recommendation: read them from `works.metadata` with `->>` at query
  time, per provider, show coverage ("runtime known for N of M") as the
  scores do, and let the refresh job keep TMDB's under the limit; ask
  the other providers for the missing fields. Columns only if query time
  becomes a problem, and then only for non-TMDB values. Hours a user
  types on a pass are theirs and stay.

### 2026-10-28: AntennaPod import
`butaca import antennapod` fills in podcast history from AntennaPod's
database export (format: `docs/research/antennapod.md`). Podcasts stay
show-level: per podcast one pass, plus an activity row per year listened.
- **Listened in year Y** = an episode with a last-played or history time
  in Y (local to `TZ`) and at least a minute of it played, or half. The
  backup keeps only each episode's last listen, so a year with only
  replays of older episodes is lost; episodes marked played by hand have
  no date and count for no year.
- **The backup's own time** is the newest timestamp it holds (a listen
  or an episode's publication). "Recent" and "ended" are measured from
  it, not from today, so importing an old backup again gives the same
  answer.
- **The pass**: started on the first dated listen. **Done** (finished on
  the last listen) when every episode is marked played and no new
  episode came out in the 90 days before the backup's time, whatever the
  feed's state (subscribed or archived). Otherwise **in progress and
  ongoing** when still subscribed and heard in the half year before it,
  else **paused**. Ongoing and paused passes don't span years (`v_entry_years`),
  so membership comes only from the listens; a done pass spans first to
  last listen, like any finished work.
- **Skipped**: feeds never listened to (subscribed but unheard, or only
  marked played): listed, not put on the backlog. Local folders. Feeds
  removed in AntennaPod are deleted with their history, so they can't be
  imported; archived ones can.
- **Re-runs add, never overwrite.** They are keyed by `source_ref`: the
  pass is `antennapod:<feed URL>`, each year `antennapod:<feed URL>#<year>`.
  A newer backup adds activity rows for new years, and entries and passes
  for newly heard podcasts. It fills a date that is still empty (the
  start; the finish of a pass already done), but never changes a value
  already stored (status, dates, notes), whether the import or the user
  wrote it. So a podcast finished after its first import isn't marked
  done by a re-import: the user marks it. One transaction after a snapshot; `-dry-run`, `-plan`
  (JSON, no database) and `-rollback` as for the Keep import, which here
  also trashes the passes and years added to entries it didn't create.
- **Existing podcasts are reused**, looked up in the user's library by
  those refs, then by feed URL (a Podcast Index work's
  `external_ids.feed_url`, ignoring scheme, `www.` and a trailing slash),
  then by title (case and spacing ignored). An entry with passes of its
  own only gets the activity rows, so it isn't "consumed twice"; an entry
  without passes gets the pass and leaves the backlog, as logging by hand
  does. A provider work in the catalog with the feed URL gets a new
  entry; anything else is a custom work with `metadata.antennapod` hints
  (author, website, feed URL).
- **Matching** reuses the Keep matching (`-match` on either import queues
  both imports' works): a title search. A result whose feed URL
  (`url` or `originalUrl`) is the podcast's own is the same feed, accepted
  with score 1 even among same-named shows.
- **Feed URLs are never sent to a provider.** Private feeds carry their
  token in user info, the query string or the path, in no fixed shape, and
  a short token looks just like a public feed's short ID, so no check of a
  URL's looks can tell them apart. Comparing search results locally needs
  no such check. On a real backup checked on 2026-11-06, title search found
  nearly every podcast's own feed. The cost is that a renamed podcast, or
  a title too generic for the top results, goes to review rather than
  matching by itself. The URL stays in the database and the export
  (`source_ref`, hints), which are the user's own.
- **Emails in titles aren't sent or stored.** Some private feeds put the
  subscriber's address in their title. The import drops it with its
  "(private feed for ...)", and the work goes to review, since what's left
  may not name it. Matching scrubs it again before searching, for titles
  already stored; it doesn't rewrite them.

### 2026-10-28: The refresh sweep
Beyond the refreshes TMDB's age cap forces, a daily chore queues a small
slice of each provider's budget to keep long-lived works current
(`internal/refresh/sweep.go`):
- **What**: anime shows are walked again (weekly while something in the
  chain is open, monthly otherwise, so a sequel announced years later
  turns up); TMDB shows still in production (`in_production`, or a status
  like Returning Series) are re-fetched weekly for new seasons, and ended
  ones in someone's library monthly (a cancelled show can come back; the
  inbox lists its new seasons); series are read again (see "Series fill
  shared collections"). Films, books and games themselves don't change
  enough to spend requests on.
- **How much**: one job per interval per source, spread over the day
  (AniList every 20 min, at most 72 walks a day; TMDB every 5 min, at
  most 288, plus at most 200 works still lacking Catalan titles; Open
  Library, at most 100 works fetched before their record was),
  stalest first, so background work never bursts and searches
  made while the user waits stay quick. Each job goes through the
  provider's client, which still paces, backs off and obeys AniList's
  remaining-quota header. A source whose breaker is open gets no slice
  that day.

### 2026-10-28: Remote MCP through a Funnel node, Butaca as its own OAuth server
Claude's connectors call from Anthropic's cloud, so the endpoint is
public. Details and the threat model: `research/mcp.md`.
- **A second sidecar node** (`tag:butaca-mcp`), the only tag with the
  `funnel` attribute, proxies to a second Unix socket on which Butaca
  serves `/mcp` and the OAuth routes and 404s the rest. Not Funnel on
  8443 of the app's node: then one wrong key in a shared `serve.json`
  publishes the app, and the two would share cookies.
- **Own authorization server** (`internal/oauth`), not an external
  identity provider: consent happens on the tailnet origin, where
  Tailscale already says who the user is, so there is no password and no
  new party holding the keys. Authorization code + PKCE S256, DCR limited
  to Claude's redirect URI (no CIMD: it would make the server fetch
  client-named URLs), public clients, opaque hashed tokens bound to the
  MCP URL, refresh rotation with reuse detection, lifetimes per RFC 9700
  (1 h access, 30 days idle, 90 days absolute).
- **Opt-in per user**: `BUTACA_MCP_LOGINS` ∩ `BUTACA_ALLOWED_LOGINS`,
  checked at consent and on every request; each grant reads only its
  user's library. Users revoke their own in Settings; the operator any,
  from the CLI. No admin role in the web app.
- **Task tools only remotely**: no `query`, no `schema`.
- **Stateless Streamable HTTP**, no sessions or SSE: quick read-only
  tools never need them. Still no SDK: its HTTP transport is the small
  part, and it has no authorization server.
- **Rate limits in memory**, global for unauthenticated routes: behind
  Funnel and a socket there is no reliable client address yet.
- The consent page's CSP adds the redirect origin to `form-action`:
  browsers apply it to the redirect answering the form (an e2e test
  covers it in Chrome).

### 2026-10-28: A local MCP server, in-house
`butaca mcp` serves the library to Claude Code or Claude Desktop on the
server over stdio (`docker exec -i butaca butaca mcp`). Remote access:
see the entry above.
- **Same connection as `butaca sql`** (`db.OpenReadOnly`; see "`butaca
  sql` hardening"), so nothing sent to it can write, ATTACH or set a
  pragma; a test sends the usual attempts through the `query` tool. No
  port: the client starts the process.
- **No SDK.** The stdio subset (initialize, ping, tools, two resource
  methods) is a few hundred lines on `encoding/json`. The official Go
  SDK (v1.8) would add ten modules from several authors (JWT, JSON
  Schema, URI templates, a JSON encoder, `x/oauth2`, `x/tools`, ...) for
  transports and auth this doesn't use. The remote endpoint stayed
  without it too (above).
- **Protocol versions**: 2025-11-25 down to 2024-11-05, echoing the
  client's when spoken, else the latest. 2026-07-28 (stateless) clients
  try `server/discover` first; its method-not-found error sends them
  back to `initialize`, as that version allows. Batches (2025-03-26
  only) are accepted.
- **Task tools over SQL.** `search_library`, `entry`, `year_summary`,
  `person` and `backlog` answer the common questions in one call, scoped
  to the `-login` user (default: the only user). `schema` and `query`
  remain for the rest. Output is tab-separated text with a header, fixed
  sort orders and row counts, cheaper in tokens than JSON. `query` has a
  row limit (100, at most 1000), a cell and output cap, and a 10-second
  timeout per call (`-timeout`).
- **`query` isn't row-scoped**: it reads the whole file, like `butaca
  sql`, and its description names the user's `user_id`. Locally that adds
  no access (whoever can run it can run `butaca sql`); a remote endpoint
  must not offer it as is.
- **Tool descriptions aren't i18n.** They're written for the model, not
  shown in the UI, so they stay English in the code.
- **TMDB**: as for `butaca sql` (see "TMDB's AI clause needs no special
  handling"); the task tools return titles and the user's own data, not
  provider metadata.

### 2026-10-28: Catalan
- **The UI is fully translated**, and `TestCatalogs` (part of
  `go test ./...`, so CI) fails when `ca.go` lacks an ID from `en.go` or
  has one `en.go` doesn't, or when a translation drops or mistypes one of
  the English message's arguments (each is filled with a sample value
  that must show up). The fallback to English stays for robustness, not
  as a way to ship untranslated text.
- **Every tested page is rendered in Catalan too**: the web tests'
  client fetches each page again with `Accept-Language: ca` and fails on
  `[id]` or on English catalog text, which would mean a page used the
  wrong printer.
- **Language setting**: `users.locale` (from the first schema) is NULL for
  "same as the browser", the default, or `en`/`ca`. Settings has a plain
  select; an unknown value resets to the browser's.
- **Dates**: short month names as CLDR has them (`gen.`, `febr.`, `març`
  …). A month alone is "oct. 2026"; after a day the month takes "de" or
  "d'" ("4 de març 2026", "12 d'oct. 2026"), so `date.format.day` uses
  its own `month.of.N` messages (English repeats the short names).
  Decimal comma; "%d %%" with a space, as Catalan writes it.
- **Wording**: imperative and "tu", as in most Catalan software (Desa,
  Cancel·la, Elimina). A pass is a "vegada"; the backlog is "Pendents";
  given up is "Abandonat". Status labels are masculine ("Acabat"),
  read as agreeing with "element".
- **Provider metadata**: TMDB's Catalan titles (see "Catalan titles from
  TMDB"). Not yet: Catalan descriptions (TMDB has overviews for most
  films and shows).

### 2026-10-28: Android share target
The manifest's `share_target` sends what another app shares to
`GET /share?title=…&text=…&url=…`.
- **GET, not POST**: a plain navigation, so no cross-origin POST for
  `CrossOriginProtection` to refuse, and reloading it is harmless.
  `/share` never writes; saving is an ordinary same-origin `POST /share`.
  The service worker passes navigations through untouched.
- **The link is only parsed, never fetched** (no SSRF). It's the `url`
  field, else the first link in `text`, where many apps put it.
  `internal/sharelink` maps it to a provider reference: TMDB, AniList
  manga, Open Library works, ComicVine volumes, Podcast Index and
  BoardGameGeek carry the provider's ID; IMDb (TMDB `/find`), Hardcover
  and IGDB slugs, and Steam app IDs (IGDB `external_games`) take one
  lookup through that provider's client (`provider.Resolver`).
- **A known work** shows its details with "Recommended by" (the item
  page's fields: names resolve through people and aliases) and "Add to
  backlog", saved in one POST. Already in the library (checked by
  provider ID first, without calling the provider): it says so and
  offers the recommendation, and the backlog if it's not there.
- **Anything else goes to the add page in share mode** (`shared=<link>`),
  with the shared title (site names like " - YouTube" and a trailing
  year dropped) and a type when the site makes it obvious (Letterboxd →
  movie, Goodreads → book, BoardGameGeek → board game, AniList anime →
  show). Its results lead back to `/share` for that work; adding by hand
  takes the recommendation too. Without `BGG_TOKEN`, a BoardGameGeek
  link goes there too, and its ID is kept in the custom work's
  `external_ids` (`bgg`).
- No cover before adding: the CSP allows only same-origin images, and
  covers download when the work is added, as from the add page.

### 2026-10-28: Year rankings
A ranking orders some of what a user consumed in a year, per work type
(`year_ranks`, migration 0011): "Rank" on each type of the year in review.
- **It ranks entries, not passes** (the spec sketched `pass_id`): a
  reread in the same year would otherwise be two items, and board games
  have no passes. The type isn't stored; it's the entry's work's.
- **Membership is `v_entry_years`'s.** A ranked row whose entry is
  trashed or no longer in the year is hidden, not deleted, and comes
  back in its place when that's undone.
- **Fractional keys** (`internal/rank`), as for the backlog: a drag
  rewrites one row, so the change log gets one change per move. Keys that
  collide (hand-edited data) are renumbered on the next move.
- **A link table**: removing an item deletes the row (logged), as for the
  other link tables. Not part of an item's history or undo.
- Drag reuses the backlog's code (each row carries its `data-move` URL);
  top/up/down buttons without JavaScript. New items go to the bottom.
- The year in review's "Best of" shows a type's ranking, with places
  ("#1"), where it has one, and its top scores otherwise (the year's
  scores: decision "Scores are means").

### 2026-10-28: Matching anime
Shows and films whose Keep line the extraction marked `anime` are
matched on AniList only (`internal/match/anime.go`).
- **Batched searches**: `butaca import keep -match` (or the review page's
  button) queues them as `match_anime` jobs of 10 works. A job asks all
  titles in one GraphQL request (10 aliased `Page` searches), then the
  other titles of those still undecided in one more. Each answer is
  cached as its single search would be, so "search again" in review hits
  the cache. Scoring and the 0.9/0.1 rule are the ones above.
- **Films** are accepted or reviewed like any other work; accepting one
  merges into the film work a walked chain already made (same AniList ID).
- **Shows**: a decisive entry, on a line that wasn't `uncertain`, is
  walked by a `match_anime_walk` job (its own job, so a failed walk
  retries without searching again). The imported show's seasons, numbered
  as the lists had them, are mapped onto the chain's:
  - by the season's own name (`season_titles`) when it has one: title
    similarity against each chain season's English and romaji title, as
    is, after the show's title ("Final Season"), and against its subtitle
    ("<show>: Second Arc"). The best at 0.6 or more is proposed;
  - else by number (the lists' S2 is the chain's second season) if the
    chain has that many; else none (the season stays as entered,
    numbered after the chain).
  Several seasons may map to one entry (one long AniList season); they
  become one season, the passes handed over.
- **Auto-accept** needs a sure mapping: every season with passes mapped
  by a title at 0.85 or more and 0.1 ahead of any other chain season, or
  by number with no name given. Otherwise the show waits in review with
  the proposal. Constants in `internal/match/anime.go`.
- **The proposal** (picked entry, the walked chain, the mapping) is kept
  on the match row (`matches.proposal`, migration 0010) until accepted;
  provider data, so not exported. In review, picking an AniList entry
  for any show queues its walk (a walk can take 10–20 s, so no request
  waits on it), the page says it's finding the seasons, and then shows
  each of the lists' seasons (name, passes) with a choice of the chain's
  seasons or none, prefilled. Shows and films can be searched on AniList
  as well as TMDB in review, whatever the lists said.
- **Accepting** keys the custom show by the chain's root, sets each mapped
  season's AniList ID, and stores the chain as a walk does
  (`ApplyAnimeChain`): season works keep their IDs (so passes stay), and
  a show of the chain already in the catalog wins the merge. Passes,
  notes, dates and people are never changed.

### 2026-10-28: Matching imported works
The Keep import's custom works are matched to providers afterwards
(`internal/match`; see "The Keep import commits first, matches later").
- **One `match_work` job per work**, queued by `butaca import keep -match`
  or the review page's button, run by the app's runner, so every request
  goes through the provider's client and budget. A `matches` row
  (migration 0009) per user and work holds the state, the top 5
  candidates for review, and the Keep hints, which leave `works.metadata`
  once a provider snapshot replaces them. Not audited: what accepting does
  is logged on works and entries. Exported per user (minus the
  candidates): it holds the user's picks and keep-custom choices.
- **Sources per type**: TMDB for movies and shows; Hardcover, then Open
  Library only if Hardcover found nothing decisive; IGDB; AniList manga
  and ComicVine both, compared; Podcast Index; BoardGameGeek. A search
  per source with the title, and with the first other title if that
  wasn't decisive. Live events and other aren't matched.
  Works the extraction marked as anime go to AniList instead ("Matching
  anime" below). Other shows get TMDB candidates and always go to review,
  in case the extraction missed an anime show.
- **Scoring** (standard library only): titles are normalized (case,
  accents, punctuation, "&", roman numerals II–IX, a leading article in
  six languages); similarity is the mean of an edit-distance ratio of the
  sorted words and a word-set ratio that doesn't treat a subset as a
  match ("Dune" vs "Dune Messiah" is 0.5). A match on the part before a
  subtitle counts × 0.88. The best pair over the work's titles × the
  candidate's title and original title, then: same year +0.10, one year
  off +0.05, more than two off −0.15; released over a year after the
  user first consumed it −0.30; for books, comics, podcasts and board
  games, the Keep creator's surname in the candidate's hint (author,
  host, designers) +0.10, else −0.10.
- **Auto-accept at 0.9 with a 0.1 lead** over the next candidate from
  the same provider (the same work at another provider isn't a rival).
  So an identical title with no evidence against it is accepted unless
  another work has the same title (a remake: review), and a subtitle
  match needs the year or the author. A line the list itself hedged
  (`uncertain`) always goes to review. Constants in `internal/match/score.go`.
- **Accepting** fetches the work. If a live provider work with that ID
  exists, the custom work merges into it (`internal/store/merge.go`, the
  anime merge generalized): seasons by number, custom seasons with no
  counterpart moved after the provider's; entries, passes, activity,
  recommendations, tags and collections move; a user with entries on
  both ends up with one. Otherwise the work converts in place: provider
  titles, date, IDs and snapshot; its seasons take the provider's by
  number, missing ones are added, extra ones stay. User data is never
  changed. The cover is queued as a job.
- **The review page** (`/review`, linked from Settings and from home when
  something waits) shows one work at a time: the Keep hints, the
  candidates with their scores, a search with the matcher's sources for
  the type (prefilled with the title), "change type", and "keep as
  entered", which stops it being matched again. Candidates show no covers: the CSP keeps
  third-party images off pages, and covers are only downloaded for
  works added.

### 2026-10-28: The portable export
`butaca export` and two links in Settings write one user's data as a JSON
document or a zip of CSV files (format in `docs/schema.md`).
- **One user only**: their rows and the catalog rows they reference,
  never another user's. The CLI resolves `-login` and reads through the
  read-only connection `butaca sql` uses; every table is read in one read
  transaction, so the rows agree even while the app writes.
- **Trashed rows are included**, with `deleted_at`, so nothing recorded is
  lost; the change log isn't (a SQLite snapshot keeps the history).
- **No provider snapshots**: `works.metadata` keeps only the Keep
  import's hints; external IDs are enough to fetch the rest, and TMDB's
  terms limit how long its data may be kept. Covers aren't included.
- **Columns come from the live schema** (minus those few), so a new
  column is exported without a code change; a test fails on a new table
  that is neither exported nor listed as internal. `version` in the header
  is for changes a reader would misread.
- CSV can't tell NULL from an empty string; an empty field is NULL in a
  nullable column (the app stores blanks as NULL). The JSON is exact.
- **No import yet.** The spec's CSV import needs answers first: into an
  empty database or merged into a library, how IDs and shared works are
  matched, what happens to rows that already exist.

### 2026-10-28: Steam import
- **The key is server config, the Steam ID is the user's.**
  `STEAM_API_KEY` turns the sync on; each user sets their own SteamID64
  (or a `/profiles/<id>` link) in Settings, stored in `users.steam_id`.
  An env Steam ID couldn't say which user it belongs to, and Steam's
  terms want a user's data fetched only when that user asks. Vanity
  `/id/<name>` links aren't resolved (another API call for a one-time
  paste).
- **`steam_games` mirrors the library**, one row per user and app,
  rewritten by each sync and not audited (it's Steam's data; the one
  choice in it, ignoring, is undone from the inbox). Rows are never
  deleted; games missing from the latest sync are hidden.
- **Tracked is derived, not stored**: a game is tracked when the user has
  a live game entry whose work names its Steam app or its IGDB game in
  `external_ids`. So games added from the add page, or matched later by
  the review queue, leave the inbox by themselves; trashing the entry
  brings the game back.
- **The inbox** (now part of `/inbox`, see "The inbox") lists untracked
  games from the latest sync: played (most recent first), never played,
  ignored. Track adds the IGDB game (shared
  catalog, cover) or, without a match, a custom game whose
  `external_ids.steam` keeps the link; "Playing"/"Finished" go on to the
  log sheet with Steam's hours filled in, "Backlog" stays in the inbox.
- **Hours** (the sum over the user's apps that map to the entry) are
  copied onto the entry's pass when it is in progress, is the entry's
  only pass, and isn't marked as a repeat; they never go down. Steam only
  reports lifetime playtime, so on a replay it would count every earlier
  playthrough: replays, and finished passes, keep hours by hand.
- **Platform**: what comes from Steam is played on PC: the log sheet
  opened from the inbox says so, and a synced pass without a platform
  gets "PC".
- **Sync**: a `steam_sync` job per user (jobs table), queued by the daily
  chores, on saving a Steam ID, and by "Sync now" (which also pulls a
  waiting retry forward). One Steam call per sync, no response cache.
  Then apps IGDB hasn't been asked about (or didn't know 30 days ago) are
  mapped 500 per `external_games` request; a failed lookup doesn't fail
  the sync. A private profile or a refused key gives up at once and
  Settings says why.

### 2026-10-28: Anime shows from AniList season chains
Built as specified (one season per AniList entry, found by walking
SEQUEL/PREQUEL relations both ways; films in the chain become movie
works). Choices the spec left open:
- **A show can be found by any of its seasons' IDs** (AniList IDs are one
  namespace). Picking "Season 2" of a show already in the catalog adds that
  show and opens the log sheet on that season; no provisional show.
- **The merge** (a provisional show whose chain turns out to hold an
  existing show's seasons) gathers every live AniList show keyed by, or
  holding, one of the chain's seasons. The one keyed by the root wins, else
  the walked show. Seasons move over by AniList ID; a duplicate season
  hands its passes over and is soft-deleted. A user with entries on both
  shows ends up with one: passes, activity, recommendations and tags move,
  notes are joined, and the other entry gets `merged_into` (migration
  0007) and stays out of the Trash, since restoring it would bring back an
  empty entry on a deleted work. Entries already in the Trash move to the
  surviving show.
- **Seasons the chain doesn't name stay**, numbered after it (a season
  added by hand, a stale one): passes may point at them.
- **A picked entry that the walk finds is a recut or a film** stays a
  one-season show of its own; a walk never merges shows that way.
- **Films go into a shared collection** (kind series, keyed by the root's
  AniList ID): the show first, then the films by date, undated last. No
  collection when a chain has no films. A film the walk finds without a
  snapshot is fetched like an added one (one request), for its
  description and cover.
- **Walks again**: weekly for shows whose last walk found something
  airing, on hiatus, announced, without a format, or cut off at the limit
  (`metadata.open`), monthly for the rest, and at once for shows never
  walked (their first walk failed for good) or walked before walks
  fetched descriptions. See "The refresh sweep".

### 2026-10-28: gosec in CI
`make lint` (so CI) runs gosec after staticcheck. Three rules are off (the reasons are next to the command in the
`Makefile`); every other finding is fixed or marked `#nosec G### -- why`
on its line, and a `#nosec` without a rule and a reason fails.
- **The check tools live in `tools/go.mod`** and run with `go tool`,
  not `go run tool@version`. `go run` built them with the local Go
  (staticcheck and gosec then fail on the SQLite driver's generic
  methods) and, since setup-go's cache key is `go.sum`, CI rebuilt any
  tool missing from the cache on every run (about 90 s for gosec). Now
  they build with that module's Go, `go tool` keeps the binaries, and
  `tools/go.sum` is part of CI's cache key.
- **Redirects go through `seeOther`** (or `redirect`, for a form's
  `back`), which sends any target that `localPath` refuses to the home
  page. G710's taint analysis flags every redirect whose target touches
  the request, numeric IDs and checked values alike, so it can't tell a
  bug from a safe page; the helper makes every target safe at run time,
  and G710 stays on to catch a direct `http.Redirect` that skips it. Only
  OAuth's two redirects leave the site, to a redirect URI that is both
  registered and on the server's allow list.
- **`localPath`'s tests cover the bypasses**: a backslash or a tab after
  the slash (browsers read the first as a slash and drop the second).
- **gosec skips dot folders** (added 2026-10-31). It walks the tree
  itself instead of following Go's `./...`, so it read git worktrees
  kept under `.claude/` and failed on their stale copies. Skipping every
  dot folder, as Go does, rather than only `.claude/` covers any tool's
  hidden folder. It still scans `e2e/`, which `e2e-lint` doesn't run it on.

### 2026-10-28: Dependency and vulnerability watch

The repo is private on a free plan, so CodeQL, secret scanning, the
dependency review action and private vulnerability reporting aren't
available. What is: Dependabot alerts and security updates (turned on in
the repo settings), daily grouped version updates (`.github/dependabot.yml`),
and govulncheck in CI plus a daily scheduled run
(`.github/workflows/security.yml`). Revisit CodeQL and private reporting
when the repo goes public; both are free then.

### 2026-10-27: Quick-rating mode
`/rate` shows one card at a time with the finish page's ten score
buttons and a Skip link.
- **A card is a pass that is done or given up**, scored on the pass (a
  season's pass shows the season). Board games are scored on the entry,
  so a board game with at least one play and no score is a card too;
  in-progress and paused passes aren't.
- **Newest first** (a pass's finish, else start; a board game's latest
  play), so the freshest memories come first. Cards are ordered by
  (date, kind, ID), and the page carries the last card's key as `after=`:
  scoring and skipping both move past it, so a skipped card doesn't come
  back until "Start over".
- **Filters**: work type and a year (by pass, through `v_entry_years`, so
  a pass counts in the same years as on the year page); unscored only,
  unless `unscored=0` (the filter form's Unscored chip turned off, or the
  "include scored" link where the unscored ones run out).
- A score is written with `SetPassScore` (or `SetEntryScore`), so the
  change log, history and undo see it like any edit. The next page names
  what was just scored with a link to change it, for mis-taps.
- Reached from the More menu, home ("N finished items have no score") and
  the year page (that year's cards).
- **A game's card also asks for its completion, a book's for its format**
  (chips: print, ebook, audio, plus a format typed before), added
  2026-10-31: imported lines rarely said either, only memory can fill
  them in, and asking while scoring keeps the backfill to one pass.
  Optional, prefilled; nothing ticked leaves the pass as it is. They're
  saved with the score, as one change (`RatePass`), or by Skip, which is
  a button in the same form for that reason. Other cards ask nothing
  more, and the handler ignores those fields for them.

### 2026-10-27: Collections, by hand first
- A user's collections are made from an item's page (typing a name finds
  or creates one, as a series) or the Collections page; kinds are series,
  franchise, creator, custom. A collection page lists its works in order
  with the user's status and score, and "N of M done".
- Positions are integers, renumbered 1, 2, 3… when a work is moved, so
  gaps and ties (an import's series numbers) sort out on the first move;
  until then ties sort by release date, then title.
- The Keep import turns an item's `series` into a collection.
- Shared collections filled from providers: AniList anime chains,
  Hardcover series and TMDB collections (see "Series fill shared
  collections"). They're listed with the user's own, and their page is
  read-only.

### 2026-10-27: The Keep import commits first, matches later
The spec's order was match, review, commit. Instead `import keep -commit`
writes the whole plan at once as custom works, and matching to providers
becomes a later pass over those works (the review queue), so the history
is usable at once and anime can wait for its AniList seasons.
- One transaction, after a snapshot; it refuses a database that needs
  migrating. `-dry-run` rolls the transaction back and reports.
- Every row carries a `source_ref` (see `internal/store/keep.go`), so a
  re-run skips what exists and adds what's new. Rows already imported
  aren't updated from a newer export; works no longer in the extraction
  are reported, not removed.
- What the lines said that matching needs (other titles, creator, series,
  links, doubts) is kept in `works.metadata` under `keep`.
- `-rollback` trashes every entry a Keep import created (not per batch, as
  the spec had it): with idempotent re-runs, "undo the import, fix the
  extraction, run again" is the case that matters.
- `-people` seeds people and aliases first (`alias<TAB>name; name`), so
  group codes name everyone in them.
- A work finished (or given up) and listed again on a later year's list
  goes back on the backlog, keeping its passes: a rewatch to come. The
  backlog is "want to (re)start", not only "no passes".

### 2026-10-27: Unfinished plays
A play can be `unfinished` (ran out of time, a campaign abandoned): it
counts as a play, but has no winner and stays out of the win rate. Same
idea as a pass that's given up, so the notion holds across types. SQLite
can't alter a CHECK, so migration 0006 rebuilds `plays` and
`play_players`, with `legacy_alter_table` on so the views that read
`plays` aren't rewritten to point at the renamed old table.

### 2026-10-27: Drag to reorder, saved views, undo
- **Drag to reorder needs no htmx.** About 60 lines in `app.js` (pointer
  events, so touch and mouse) post "place above entry X" to the same
  endpoint the buttons use, which answers 204 for it.
- **Saved views** store the library's query string in a canonical form
  (known parameters with a value, default sort left out), so the page can
  tell when it's showing one.
- **Undo** works on one change of an entry's history at a time: an
  update's fields go back, an insert is trashed (a link removed), a
  delete restored (a link re-inserted from the log). It's refused when
  those fields have changed again since. Catalog changes and adding or
  deleting the entry itself aren't undoable there (the Trash restores
  entries). The undo is logged like any edit, so it can be undone too.
- **Link tables keep hard deletes**: undo re-inserts a link from the
  change log, so `deleted_at` on them would only add a filter to every
  join.

### 2026-10-27: Browser tests with chromedp, in their own module
`e2e/` drives the built binary in headless Chrome through
`chromedp` (Go, CDP), not Playwright, which needs Node. It is a separate
module so the app's `go.mod` keeps one dependency. Each test gets a fresh
app and browser context; identity comes from an in-test proxy that sets
`Tailscale-User-Login`, as Serve does (an extra header set from the browser
would miss the service worker's fetches). They cover a core of flows, not
every page; handler details stay in `internal/web` tests. The browser is
one pinned Chrome for Testing headless shell, checked by sha256
(`e2e/getchrome.sh`), so local runs and CI test the same build.

### 2026-10-27: The Keep extraction format
Extraction (step two of the Keep migration, done offline) writes one JSON
record per line ref: the items the line describes, or why it describes
none (`keep.Extracted` in `internal/keep/extract.go` documents every
field; `testdata/export.extracted.jsonl` is a worked example).
- **Each record describes its line alone.** Status is that appearance's
  (`done`, `dropped`, `started`, `listed`); whether a `~` item was paused
  across years is decided at import from all of its appearances.
- **Items carry a key** (`<type>:<slug>`) that names the work on every
  line and year it appears on, so the import can chain appearances into
  passes without a provider match. `thread` separates passes of one work
  that run side by side.
- **People stay as written** (aliases); they're resolved at import.
- `butaca import keep -check` refuses unknown fields and requires exactly
  one record per line, so nothing is silently dropped before reconciliation.

### 2026-10-24: Comics and podcasts
- **ComicVine** gets one client per API resource (search, volume), each at
  one request per 20 s, as budgeted. The key is a query parameter, so
  cache keys are built before it's added. Item pages link back to the
  volume on ComicVine, as its terms require.
- **Podcast artwork can be on any host.** Covers from Podcast Index
  (`covers.OpenSources`) may come from any host, always fetched over https
  (an `http://` URL is tried as `https://`), but only through a
  dialer that refuses loopback, private, link-local and CGNAT/tailnet
  addresses after DNS resolution, so a feed can't point the server at the
  tailnet or the LAN. Every other source keeps the host allowlist.

### 2026-10-24: Plays and live events
- **The play form** takes a date (defaults to today, day precision), the
  outcome, "I played", "I won" (competitive), my score, other players and
  who else won, all as typed names resolved through aliases. A winner not
  listed as a player is added as one. A co-op play is won or lost by the
  table, so it counts toward the win rate by its outcome.
- **Live events** keep venue, city and performers in `passes.details`.
  Edits merge into the JSON (`json_patch`), so keys an import adds stay;
  an emptied field is removed, and an empty object is stored as NULL.

### 2026-10-24: Jobs table and the TMDB age limit
- **`jobs`** holds background work that must survive restarts: kind, a
  key (one pending job per kind and key), a JSON payload, `run_after`,
  attempts. One runner in the app works through it, retrying with backoff
  from a minute to a day and giving up after 8 tries, counted as they start
  (the row stays, with `failed = 1` and the error, for 30 days).
- **`works.metadata_at`** records when a provider snapshot was fetched. A
  daily chore queues TMDB works 30 days before `BUTACA_TMDB_MAX_AGE_DAYS`;
  a refresh skips the response cache (`provider.Fresh`), updates titles,
  IDs and the snapshot, and adds new seasons (old ones stay: passes may
  point at them). Past the limit, or when TMDB no longer has the work, the
  snapshot and cover are dropped; titles and user data stay.
- A cover that fails to download while adding is retried as a job.

### 2026-10-24: Books and games
- **Hardcover results are sorted by readers** (`users_count`): its text
  ranking put study guides with 0–3 readers above *Frankenstein* (5,962).
  Its `YYYY-01-01` release dates are placeholders and stored as the year.
- **Open Library is always on** as the keyless book fallback; a fetch is
  a `search.json` query for `key:/works/<id>`, which returns authors and
  the first publication year, plus the work record for its description.
- **IGDB's token lives in `provider_state`**, renewed a week before expiry
  or on a 401 (then the query is retried once). The token request goes
  through its own uncached client because its URL carries the secret.
- **Covers may redirect** only to allow-listed hosts, `archive.org` or
  `*.archive.org` (where Open Library serves covers); a refused redirect
  isn't retried.

### 2026-10-24: Provider plumbing
- **One `provider.Client` per provider** does pacing (minimum interval +
  requests in flight), Retry-After/backoff with a provider-wide pause,
  the 5-failure/15-minute breaker and the response cache
  (`provider_cache`, a table: 7 days for searches, 30 for fetches). Its
  own small limiter rather than `golang.org/x/time/rate`: the budgets are
  one request per interval, so a token bucket adds nothing but a module.
- **Catalog works are shared by provider ID.** Adding a work that any user
  already added from the same provider (`external_ids ->> '$.tmdb'`, same
  type) reuses it and its seasons; custom works stay per add.
- **Covers download when the work is added**, before redirecting (10 s
  cap; a failure just leaves no cover). Hosts are allow-listed in
  `internal/covers`, so provider data can't make the server fetch other
  URLs. Failed downloads are retried in the background (`internal/refresh`).
- **TMDB seasons skip season 0** ("Specials").
- Static files are cache-busted by a hash of their contents, not the
  version, so a dev build ("dev") doesn't serve stale CSS.

### 2026-10-24: M1 UI choices
- **Message catalog is in-house** (`internal/i18n`): a map per locale,
  `fmt` formats with `%[n]v` for reordering, plurals as `ID.one` /
  `ID.other`. English and Catalan both use "one" only for 1, so
  `golang.org/x/text` would add a dependency for nothing yet.
- **No htmx yet.** Every page is a plain form that posts and redirects,
  which already meets "done + score in three taps" (two).
- **"Today" is the phone's date** (revised 2026-10-27; first M1 draft used
  the server's clock). Travel across 6+ hours, around New Year especially,
  would put things in the wrong year. `app.js` writes the device's IANA
  zone to a `tz` cookie; form defaults and quick actions use the current
  time in that zone, falling back to the server's (`TZ`) without
  JavaScript. GET pages carry the zone they were drawn in (`data-tz`), and
  app.js redraws a page once when the zone just changed, e.g. after a
  flight. The server validates the zone with `time.LoadLocation`.
- **Quick "done" sets the finish to today** (the done sheet's date; this
  month if none is sent), and keeps any score already given. A finish that would fall
  before the start falls back to the start date.
- **Each custom add creates its own work.** Works are only shared once
  they come from a provider (M2); a duplicate title gets a warning.
- **Backlog order** is one order across types, changed with top/up/down
  buttons (and by dragging, with JavaScript) on the backlog and on home's
  "Up next", filtered by type or not: up and down step over the rows
  shown (2026-11-07; it was by type only).
- **Edit and delete sit behind an Edit step** on the item page, deletes
  ask for confirmation, and the Trash restores. The change history is
  shown per item, told in words (each column's reading is in
  `historyFields`, `internal/web/history.go`; `TestHistoryInWords` fails
  on a column or operation without one), and single changes can be
  undone from it.
- **A show's status** is its latest pass's, unless every season has a
  done pass (then done): "Done · 1/2 seasons" when the latest season
  watched was finished but an earlier one wasn't (confirmed 2026-10-27).

### 2026-10-24: The change log is written by generated triggers
Every audited table gets `AFTER INSERT/UPDATE/DELETE` triggers that write
`change_log`, generated by `internal/db/audit.go` from the live schema
inside each migration's transaction (dropped before the migration's SQL,
recreated after). So no write path can forget it, including imports and a
stock `sqlite3` shell.
- `change_log.user_id` is the row's owner (works: NULL), not the actor.
  Users only edit their own rows, so these are the same today.
- Not logged: `updated_at` (repeats `change_log.at`), `works.metadata`
  (re-fetchable, large), updates that change nothing else, and a
  migration's own data fixes.
- Link tables (`pass_people`, `entry_tags`, `person_aliases`,
  `play_players`, `collection_works`) have no `deleted_at`: removing a link
  deletes the row, and the log keeps it. Soft-deleting them would put a
  `deleted_at` filter on every join and complicate re-adding a link.

### 2026-10-24: Schema details the spec left open
- A show's seasons are works of type `show` with `parent_id` and
  `sort_index`; only the show gets a library entry.
- One live entry per user and work (a partial unique index), so a trashed
  entry's work can be added again; restoring the old entry then fails.
- `passes.completion` is `beaten`, `100%` or `endless`; `format` and
  `platform` stay free text with suggestions in the UI.
- A pass can't finish before it starts, compared at the coarser of the two
  precisions (`2019-03` → `2019` is fine).
- `v_library`'s per-row subqueries look rows up by entry (about 1 ms for
  one entry, 160 ms for a 2,000-entry list on the M0 host). Joining a
  pre-aggregated or window-function view instead made single lookups cost
  the whole table.

### 2026-10-24: Served by a Tailscale sidecar over a Unix socket
A `tailscale/tailscale` sidecar joins the tailnet as its own tagged node
(`https://<hostname>.<tailnet>.ts.net`) and runs Serve, proxying to
Butaca's Unix socket (`BUTACA_ADDR=unix:/run/butaca/butaca.sock`) in a
volume only the two containers mount. Butaca has no TCP listener.
- Its own origin: separate cookies, CSP, service-worker scope and PWA
  install from anything else on the host; no base-path plumbing.
- Not Serve on the host with a loopback-published port (the first M0
  deployment): on Docker Desktop every container can reach the host's
  loopback ports through `host.docker.internal`, so any of them could
  forge `Tailscale-User-Login`.
- Not a shared network namespace (`network_mode: service:`): when the
  sidecar restarted by itself, Butaca stayed in the dead namespace, passed
  its own healthcheck, and Serve returned 502. With the socket, either
  side restarts independently (tested both ways).
- Identity headers arrive with a tagged serving node (verified); only
  requests *from* tagged devices lack them.
- Cost: a second container (~18 MB RAM) and an auth key used once.

### 2026-10-24: Nightly snapshot on a timer, not a jobs table
The snapshot runs from a wall-clock check once a minute (robust to sleep
and DST), plus a catch-up at startup when the newest snapshot is over a
day old. It stayed there when the jobs table arrived: it's a schedule, not
a queue of work.

### 2026-10-24: TMDB's AI clause needs no special handling
TMDB forbids using its content "in connection with" an AI application.
Butaca itself never sends TMDB data to an AI service. An assistant reading
the owner's already-stored data through `butaca sql` or a snapshot makes
no TMDB requests, which the owner judged equivalent to opening an archived
file. So no columns are blanked for the `sql` hook.

### 2026-10-24: Personal information is never tracked
So the repo can go public without rewriting history. See "Keep this repo
publishable" in `CLAUDE.md`.

### 2026-10-24: TMDB cache age is configurable
TMDB's terms forbid caching its data for more than 6 months.
`BUTACA_TMDB_MAX_AGE_DAYS`, default 180; `0` disables the limit. The docs
and the setting's help text state that anything above ~6 months (or 0)
breaks TMDB's terms. The refresh job re-fetches TMDB works before they hit
the limit; a work that keeps failing to refresh loses its TMDB snapshot and
cover, never user data.

### 2026-10-24: Anime comes from AniList
TMDB's seasons don't match how anime is usually tracked: it merges cours
into one season (e.g. 【OSHI NO KO】 seasons 1 and 2 are one 35-episode TMDB
season; Frieren likewise), and franchises like Monogatari are numbered
differently. AniList has one entry per season/cour, chained by
SEQUEL/PREQUEL. Anime shows take their seasons from those entries;
movies/OVAs in the chain become movie works in the show's collection
(their TMDB IDs come from Wikidata: "Wikidata links anime to TMDB"). Cost: AniList is at 30 req/min, so
large anime imports are slow (~3 s per call).

### 2026-10-24: Keep-import rules
- A list for year Y+1 is usually a copy of Y's with in-progress markers
  (`~`) removed. So `~` in Y and plain in Y+1 means "started in Y, not
  touched in Y+1": one pass started in Y, status `paused` (paused passes
  don't extend into later years). Only a `~` on the latest list means
  `in_progress`.
- A checked line whose text says it was given up imports as `dropped`,
  shown in the UI as "Gave up" (the intentionally-unfinished state).
- One line may describe several works ("S1, S2, S3", "Movies 1-3"); it is
  split into one entry per season/work. Templates and summary lines produce
  none. Reconciliation counts lines, each with the items it produced.
- Loans and "ask X" annotations become both a recommendation and a note.
- No scores are invented; sentiment stays in notes, which quick-rating mode
  shows next to the score picker.
- The position of a line in its list is kept as `source_order`; checked
  items appear roughly in the order they were finished.

### 2026-10-23: Keep import identity uses text hashes, not line indices
Takeout JSON has no note or item IDs, and live lists keep changing between
exports, so indices drift. Key: list kind + year + hash of the normalised
line + repeat count. Provenance keeps note title, created timestamp, index
and raw text. Normalising drops the leading `~`, case and spacing
(2026-10-24), so starting an item on a live list keeps its identity; the
`~` is recorded separately.

### 2026-10-23: `passes.is_repeat`
Lists say "rewatch"/"reread" for items whose earlier pass was never
recorded. A flag keeps that fact without inventing a pass, and "consumed
more than once" counts it. It only means something on the first recorded
pass of a work or season: saving a pass with an earlier one clears it,
and the log sheet shows "A rewatch · last watched <date>" there instead
of the checkbox, which invited marking every rewatch and counting it
twice (2026-10-31). A whole-show pass is an earlier time for each of the
show's seasons, but a season's pass isn't one for a whole-show pass
(2026-12-04).

### 2026-10-23: Aliases can name groups
Shorthand like "parents" or a friend-group code means several people, and
the same letter can mean different people in different codes, so codes are
whole tokens. `person_aliases(user_id, alias, person_id)`, one alias → many
people, instead of `people.aliases JSON`.

### 2026-10-23: Identity from `Tailscale-User-Login`, from M0
Serve sets it and strips client-supplied copies; nothing but Serve can
reach the app (see the sidecar entry), and it allow-lists logins
(`BUTACA_ALLOWED_LOGINS`). Real per-user
identity at no cost, so multi-user later is a data change. Fallback
(passkeys/argon2id) only if Serve is ever replaced.

### 2026-10-23: SQLite driver = ncruces/go-sqlite3
Parity with modernc on every spike check; smaller dependency tree (3
modules from one author + `x/sys`, vs 7 from 5) and a per-connection init
hook. modernc stays the fallback; DSNs are identical.

### 2026-10-23: `butaca sql` hardening
`mode=ro`, `query_only=1`, `SQLITE_LIMIT_ATTACHED=0`, an authorizer that
allows only reads, functions and read-only pragmas, one statement per
call, and a refusal of anything `sqlite3_stmt_readonly` rejects. The spike
showed ro + query_only alone still allows ATTACH (which can create files
and read other databases); `VACUUM INTO` also works on a read-only
connection and writes a new file.

### 2026-10-23: Go 1.27
For `net/http.CrossOriginProtection` (1.25+), verified in the spike.
The `go` lines in `go.mod`, `tools/go.mod`, `e2e/go.mod` and
`research/spike/go.mod` name the patch release (as the Dockerfile's image
does), so CI's setup-go and local `GOTOOLCHAIN=auto` build with the same
standard library. A bare `go 1.27` let them use 1.27.0, which `make vuln`
fails on. When govulncheck flags
the standard library, bump all five together.

### 2026-10-23: Snapshots as `.sqlite3` files on a host bind mount
`VACUUM INTO` output is in rollback-journal mode, so stock `sqlite3` opens
it with no `-wal`/`-shm`. The live database stays in a named volume (see
`research/infra.md`).

### 2026-10-23: Provider pacing well below published limits
See `research/providers.md`. Self-pace TMDB (no rate headers), obey
Hardcover's `RateLimit` and AniList's `X-RateLimit-*`, circuit-break after
5 failures, resumable import queue.
