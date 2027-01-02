# Butaca

Self-hosted, single-binary tracker for everything you watch, read, play and
listen to: Go + SQLite + server-rendered HTML (a little plain JavaScript,
no htmx), installed on a phone as a PWA, reachable over a tailnet only.

## Where things stand

v0.1.0 holds real libraries, so changes to the schema or to imported
data must keep them intact (`TestUpgrades`, the restore drill). `README.md`
lists what the app does and what isn't built yet;
`docs/development.md` has the checks, tests and packages, and
`docs/self-hosting.md` how the app is deployed.

Where things live that the package names don't say:

- Anime shows are built from AniList season chains
  (`internal/store/anime.go`); imported works map onto them
  (`internal/match/anime.go`), TMDB works that are anime move there
  (`internal/match/anime_move.go`), and Wikidata links them to TMDB and
  IMDb (`works.links`, `internal/provider/wikidata`).
- Catalog works merge in `internal/store/merge.go`; a wrong match is
  fixed from the entry (`store.RematchEntry`, with the seasons asked about
  in `store.RematchSeasons`), a title in the library
  twice merges from Library health, Fix match or Review matches (`store.MergeEntries`,
  `internal/web/entry_merge.go`), and a refresh keeps what
  the source stops sending (`store.keepMerge`, `internal/web/refresh.go`).
- Shared collections come from AniList chains, Hardcover series and TMDB
  collections (`store.ApplySeries`, `internal/refresh/series.go`); their
  works not in the library are added through Add's sheet (`add_panel`).
- The demo site (`make site`, `site/`) runs the app in a browser's
  service worker: `cmd/butaca-wasm` on `internal/demosite`
  (`docs/development.md`, "The demo site").
- The inbox (`internal/web/inbox.go`) holds Steam play to place
  (`internal/store/steam_play.go`), untracked games on Steam and other
  stores (`internal/store/untracked.go`),
  wishlist games (`internal/store/wishlist.go`: Steam's and the other
  stores'), new
  seasons of finished shows (`store.NewSeasons`) and new entries in
  followed series (`store.NewInSeries`).

The UI is the "Matinee" design (decision "The Matinee design"; from 60rem the bottom bar is a side rail and sheets are dialogs):
tokens in `light-dark()` at the top of `app.css` (`users.theme` picks
light or dark), a few shared components (rows, chips, segmented
controls, `<details>` bottom sheets that work without JavaScript, the
toast with Undo in `internal/web/toast.go`, people fields as chips:
`data-people` with the `people_list` datalist, avatars (`avatar`, a
person's photo or initial), the image field for a custom title's cover
or a person's photo (`image_field`, `internal/web/images.go`, framed by
image.js), the header's back link on every page below another
(`named_heading`), a list's add button beside its title (`block
"action"`), optional fields as + chips that open into them
(`details.extra`), long lists that load as they're scrolled, searched on
the server (`grow`, `list_search`, `growing` in `internal/web/grow.go`)),
cover tints computed from thumbnails
(`internal/covers/tint.go`), and illustrations for empty states and
error pages (`templates/art.html`: inline SVG coloured by classes, never
`style`; decision "Two icon marks"). New pages use those components
rather than new styles.

## Read first

- `docs/decisions.md`: what has been decided and why. Check it before
  re-deciding anything.
- `docs/schema.md`: the tables and views in plain words, with example
  queries. Keep it in step with the migrations (a test runs its examples).
- `docs/research/providers.md`: metadata providers' limits, terms and the
  request budgets Butaca uses.
- `docs/research/infra.md`: why the deployment, storage and SQLite driver
  look the way they do.

## No personal data

The repo is public. Tracked files, code comments, test fixtures, commit
messages and PR text hold no personal information, numbers from running
code on someone's real library included: no real names or nicknames,
hostnames, tailnet names, IPs, local paths or excerpts from real lists.
Use placeholders (`<host>`, `example.ts.net`) and invented data
("watched with Alex"); leave out anything in doubt.

## Rules that are easy to break

- **Provider rate limits.** Every outbound call goes through that
  provider's `provider.Client` (limiter, backoff, breaker, cache), with the
  budgets in `docs/research/providers.md`. No loops calling a provider
  directly; tests never hit the network (synthetic fixtures in each
  provider's `testdata/`), except `-tags live` (`cmd/butaca/live_test.go`,
  `make live`), run weekly by CI and by hand.
- **Secrets** live in `.env` (gitignored). Never copy values into docs,
  logs, fixtures or commits.
- **Dependencies.** Standard library and `golang.org/x` first; each direct
  dependency is justified in the README; SQLite is
  `github.com/ncruces/go-sqlite3`.
- **No Node, no npm, no build step** for the frontend. Pages must work
  without JavaScript.
- **No tap looks dead.** With JavaScript, forms show they're working on
  their own; a search that keeps most of the page redraws its regions
  (`data-swap`), and anything under way refreshes itself (`data-poll`,
  with its by-hand link marked `data-fallback`). Every attribute the
  scripts read is in the table at the top of app.js. Skip a step that
  has nothing to decide rather than showing it. Links to other sites take
  `target="_blank" rel="noreferrer"` (the route sweep checks).
- **Forms show what they change.** A form over existing data is filled
  with it (`filled`, the `was` template) and saves the fields changed in
  it (`editFields.merged`); merges and overwrites say what they will do
  and did (decision "Forms over existing data show it and save what they
  show"). A refused form (422) shows its form page again with
  what was sent and the error by its field, a sheet's form through a page
  of its own (`entry_form`, `view_save`).
- **Saved forms don't stay behind Back.** app.js sends POST forms; mark a
  page that is one form `data-task="page"` and its Cancel `data-leave`.
- **A form sent again saves once.** One that changes something more each
  time it's sent (adds it, moves it a step) has `{{template "once"}}` in it
  (`internal/web/once.go`; `TestSentAgain` names the forms that need it).
- **No hard-coded UI text.** Templates call `t "id"` / `tn "id" n`; add
  the English message to `internal/i18n/en.go` and its Catalan
  translation to `ca.go` (tests fail on unknown IDs, on an ID missing
  from either catalog, and on `[id]` or English text in pages rendered
  in Catalan).
- **gosec runs in `make lint`.** Fix a finding, or mark a false positive with
  `// #nosec G### -- why` on its line (the rule and reason are required).
  Redirect with `seeOther` (or `redirect`), never `http.Redirect`.
- **Every `store.Store` method takes the user ID** and scopes its query
  by it, including lookups by ID from a URL (`TestStoreMethodsTakeUserID`).
  What no user owns (shared works for background jobs, the users
  themselves) is on `store.Shared`, each method listed in that test with
  why it's safe; handlers pass it only IDs the store gave them.
- **A form saves all or nothing.** One that writes in several steps, or
  queues a job for what it saves, does it in `s.shared.Together` with no
  request to another site inside (`TestWriteFaults` fails each write of
  every form in `sweepRoutes`, but for covers).
- **Page data is typed.** `pageData` (`internal/web/render.go`) names
  each page's `.Data` type; `TestPageData` fails on a page missing there
  or a field its templates name that the type lacks.
- **Row IDs never leave as integers.** Templates write `{{pid .ID}}`;
  handlers read `s.pathID`/`s.formID` and link with `s.entryURL` and
  friends (`internal/pid`). A raw number in a URL is a 404. Provider IDs
  (TMDB, AniList, Steam) stay as they are.
- **A new route gets a line in `sweepRoutes`** (`internal/web/sweep_routes_test.go`):
  how to call it on the demo library. The sweep then checks it as another
  user (their IDs in the path or form act like missing ones; path IDs
  404), that a GET or a 404 writes nothing, and that no row ID or `back`
  link from the query leaks into the page. A form that can be refused
  also gets an `invalid` body, which `TestFormErrors` checks is refused
  in the user's language, writes nothing and comes back as typed.
- **A new migration adds an upgrade fixture**: `go test ./internal/db -run
  TestUpgrades -update` writes the demo library at the new version into
  `internal/db/testdata/upgrade/`; commit it. `TestUpgrades` migrates every
  fixture to the newest schema and fails on lost rows or changed exported
  values; a migration that changes data on purpose says so in
  `upgradeChanges` or `upgradeShrinks`.
- **User rows are never hard-deleted**: set `deleted_at`. Link rows
  (`entry_tags`, `pass_people`, …) are deleted, and the change log keeps
  them. `change_log` is written by triggers generated in
  `internal/db/audit.go`; a new table must be listed there as audited or
  not (a test checks).
- **Pull requests** go one at a time, through the `pull-request` skill
  (`.claude/skills/pull-request/SKILL.md`): checks, CodeRabbit's
  allowances, and where a review's findings hide.
- **Checks before a PR**: `make check`, plus `make e2e` (browser tests)
  for UI changes, as CI runs. New UI flows get an e2e test
  when they are core; keep selectors on `href`/`name`/`value`, not on
  text or style classes. Where none fits (a menu's `<summary>`, a form
  page's save button), the template gives the element `data-hook="…"`.
- **Mutation-test Go changes.** Once a change to Go code passes its
  tests, run Gremlins on the diff and kill what lives (the `gremlins`
  skill, `.claude/skills/gremlins/SKILL.md`).
- **Keep the demo library complete.** UI and design work rely on
  `internal/demo`: a change that adds a feature, a state or something a
  page shows adds data showing it to the seed (provider works through
  `catalog.go`'s builders, in the provider's own response shape) and a
  line to `features` in `demo_test.go`.
  Invented data only.
- **Device pixels.** What stretches to a box (percentages, flex, a
  viewBox) lands between a phone's device pixels and looks out of line:
  straight-edged SVG shapes take `shape-rendering: crispEdges`, a gap
  between drawn boxes is a border, and a badge with text centred in it
  goes on its own layer (`app.css`, "Device pixels"; the tour checks the
  first two).
- **Looking at the UI.** `make qa` screenshots every page on the demo
  library (phone, dark Catalan, Catalan at 320px, desktop, and every
  name and title long at 320px, the signed-in user too) into `qa-shots/`; read the images to
  review a UI change. `make demo` serves that library for poking by
  hand. Drive pages with chromedp as `e2e/` does: Playwright's injected
  styles (screenshot `style`, caret hiding) trip the CSP and look like
  the app's own console errors.
- **Docs before a PR.** Before opening any non-trivial PR, reread the docs
  it touches. Fix what the change made stale, and
  cut finished plans, one-off incidents, history `git log` keeps, and
  anything that repeats the code or another doc. Every session reads
  these files, so each line should help someone act or avoid a mistake.
