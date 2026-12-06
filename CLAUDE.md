# Butaca

Self-hosted, single-binary tracker for everything you watch, read, play and
listen to: Go + SQLite + server-rendered HTML (a little plain JavaScript,
no htmx), installed on a phone as a PWA, reachable over a tailnet only.

**If `private/` exists, read `private/CLAUDE.md` first.** It holds the
owner's spec, data and machine details, which are deliberately kept out of
this repo.

## Where things stand

M0 and M1 (core tracking by hand) are done; see `README.md` for what
exists and how it runs. M2 (metadata) is in progress: the provider client,
response cache, covers, TMDB, Hardcover, Open Library, IGDB and AniList
(manga, and anime shows built from season chains: `internal/store/anime.go`)
are in, with the jobs table and the refresh that keeps TMDB data under
its age limit.
M3: `butaca import keep` reads the export (`-lines`), checks the offline
extraction (`-check`, format in `internal/keep/extract.go`), plans
(`-plan`), commits it as custom works (`-commit`, `-rollback`) and
accounts for every line afterwards (`-reconcile`).
Quick-rating mode (`/rate`) backfills scores for that history (and games'
completion, books' format).
Matching those works to providers is in (`-match`, `internal/match`, the
`/review` queue; merges in `internal/store/merge.go`); anime works go to
AniList, with seasons mapped onto the chain (`internal/match/anime.go`). A wrong
match is fixed from the entry (`/entries/{id}/match`, `store.RematchEntry`),
and a title is refreshed from its source on demand (`internal/web/refresh.go`;
a refresh keeps what the source stops sending: `store.keepMerge`). Of M4, board
game plays, live event details, ComicVine and Podcast Index are in; all
twelve acceptance questions have a UI path. Wikidata links AniList anime to TMDB and IMDb (`works.links`,
`internal/provider/wikidata`; decision "Wikidata links anime to TMDB",
which also records the other second sources researched and rejected),
and anime that end up TMDB works are moved to AniList
(`internal/match/anime_move.go`).
Collections are in (by hand
and from the Keep import; shared ones from AniList anime chains, Hardcover
series and TMDB collections: `store.ApplySeries`, `internal/refresh/series.go`;
their works not in the library are added from the page through Add's
sheet, `add_panel`). The Steam
import is in (daily sync, hours onto first playthroughs), its untracked
games waiting in the inbox (`/inbox`, `internal/web/inbox.go`) with new
seasons of shows you'd finished (`store.NewSeasons`) and new entries in
series you read (`store.NewInSeries`), and so is
the full export (`butaca export`, Settings; its CSV import isn't built).
BoardGameGeek (`internal/provider/bgg`) completes M4. Of M6, year rankings, the Android share target
(`/share`, `internal/sharelink`), the AntennaPod import of podcast history
(`butaca import antennapod`, `internal/antennapod`), and `butaca mcp`
(`internal/mcp`), a local read-only MCP server over stdio, and remote MCP
(opt-in: a Funnel sidecar, `internal/remote` and `internal/oauth`; not
deployed yet; `docs/research/mcp.md`) are in, as are the first stats pages (`/stats`,
`/stats/{year}`, `/stats/all`, `internal/store/stats.go`). M5: the UI is fully in Catalan
(Settings → Language), and so are TMDB's movie and show titles
(`works.titles`, chosen per request in the store; decision "Catalan
titles from TMDB"); Catalan descriptions are still to do.
The UI is the "Matinee" design (decided in `private/design/visual-design.md`;
from 60rem the bottom bar is a side rail and sheets are dialogs):
tokens in `light-dark()` at the top of `app.css` (`users.theme` picks
light or dark), a few shared components (rows, chips, segmented
controls, `<details>` bottom sheets that work without JavaScript, the
toast with Undo in `internal/web/toast.go`, people fields as chips:
`data-people` with the `people_list` datalist, avatars (`avatar`, a
person's photo or initial), the image field for a custom title's cover
or a person's photo (`image_field`, `internal/web/images.go`, framed by
app.js), the header's back link
on every page below another (`named_heading`), a list's add button
beside its title (`block "action"`), optional fields as + chips that
open into them (`details.extra`)), cover tints computed
from thumbnails (`internal/covers/tint.go`), and illustrations for empty
states and error pages (`templates/art.html`: inline SVG coloured by
classes, never `style`; decision "Two icon marks"). New pages use those
components rather than new styles.

## Read first

- `docs/decisions.md`: what has been decided and why. Check it before
  re-deciding anything.
- `docs/schema.md`: the tables and views in plain words, with example
  queries. Keep it in step with the migrations (a test runs its examples).
- `docs/research/providers.md`: metadata providers' limits, terms and the
  request budgets Butaca uses (needed from M2).
- `docs/research/infra.md`: why the deployment, storage and SQLite driver
  look the way they do.
- `research/spike/`: driver spike (`go test ./...` there).

## Keep this repo publishable

The repo is meant to go public later without rewriting history. Tracked
files, code comments, test fixtures, commit messages, and PR titles,
descriptions and comments must contain no personal information (that
includes numbers from running code on the owner's data): no real names
or nicknames, no hostnames, tailnet names, IPs or local paths, no
excerpts from anyone's real lists. Use
placeholders (`<host>`, `example.ts.net`) and invented sample data
("watched with Alex"). Personal material goes in `private/` (gitignored).
When in doubt, put it in `private/`.

## Rules that are easy to break

- **Provider rate limits.** Every outbound call goes through that
  provider's `provider.Client` (limiter, backoff, breaker, cache), with the
  budgets in `docs/research/providers.md`. No loops calling a provider
  directly; tests never hit the network (synthetic fixtures in each
  provider's `testdata/`). The one exception is opt-in: `-tags live`
  (`cmd/butaca/live_test.go`) checks the real APIs still match, by hand.
- **Secrets** live in `.env` (gitignored). Never copy values into docs,
  logs, fixtures or commits.
- **Dependencies.** Standard library and `golang.org/x` first; each direct
  dependency is justified in the README. SQLite driver:
  `github.com/ncruces/go-sqlite3`.
- **No Node, no npm, no build step** for the frontend. Pages must work
  without JavaScript.
- **No tap looks dead.** With JavaScript, forms show they're working on
  their own; a search that keeps most of the page redraws its regions
  (`data-swap`), and anything under way refreshes itself (`data-poll`,
  with its by-hand link marked `data-fallback`). Skip a step that has
  nothing to decide rather than showing it. Links to other sites take
  `target="_blank" rel="noreferrer"` (the route sweep checks).
- **Saved forms don't stay behind Back.** app.js sends POST forms; mark a
  page that is one form `data-task="page"` and its Cancel `data-leave`
  (decision "A saved form leaves the browser's history").
- **No hard-coded UI text.** Templates call `t "id"` / `tn "id" n`; add
  the English message to `internal/i18n/en.go` and its Catalan
  translation to `ca.go` (tests fail on unknown IDs, on an ID missing
  from either catalog, and on `[id]` or English text in pages rendered
  in Catalan).
- **gosec runs in `make lint`.** Fix a finding, or mark a false positive with
  `// #nosec G### -- why` on its line (the rule and reason are required).
  Redirect with `seeOther` (or `redirect`), never `http.Redirect`.
- **Every store method takes the user ID** and scopes its query by it,
  including lookups by ID from a URL. `TestStoreMethodsTakeUserID` lists
  the exceptions (background jobs on shared works) with why each is safe.
- **Row IDs never leave as integers.** Templates write `{{pid .ID}}`;
  handlers read `s.pathID`/`s.formID` and link with `s.entryURL` and
  friends (`internal/pid`). A raw number in a URL is a 404. Provider IDs
  (TMDB, AniList, Steam) stay as they are.
- **A new route gets a line in `sweepRoutes`** (`internal/web/sweep_test.go`):
  how to call it on the demo library. The sweep then checks it as another
  user (their IDs in the path or form act like missing ones; path IDs
  404), that a GET or a 404 writes nothing, and that no row ID or `back`
  link from the query leaks into the page.
- **A new migration adds an upgrade fixture**: `go test ./internal/db -run
  TestUpgrades -update` writes the demo library at the new version into
  `internal/db/testdata/upgrade/`; commit it. `TestUpgrades` migrates every
  fixture to the newest schema and fails on lost rows or changed exported
  values; a migration that changes data on purpose says so in
  `upgradeChanges` or `upgradeShrinks`.
- **Nothing is hard-deleted**: set `deleted_at`. `change_log` is written by
  triggers generated in `internal/db/audit.go`; a new table must be listed
  there as audited or not (a test checks).
- **Checks before a PR**: `make check`, plus `make e2e` (browser tests)
  for UI changes; CI runs the same targets. New UI flows get an e2e test
  when they are core; keep selectors on `href`/`name`/`value`, not on
  text.
- **Keep the demo library complete.** `internal/demo` is what UI and
  design work rely on, so treat it like the e2e tests: a change that
  adds a feature, a state or something a page shows adds data that shows
  it to the seed (provider works through the builders in `catalog.go`,
  in the provider's own response shape) and a line to `features` in
  `demo_test.go`. Invented data only.
- **Looking at the UI.** `make qa` screenshots every page on the demo
  library (phone, dark Catalan, Catalan at 320px, desktop) into `qa-shots/`, with
  `report.txt`; read the images to review a UI change. `make demo` serves
  that library for poking by hand. Drive pages with chromedp as `e2e/`
  does: Playwright's injected styles (screenshot `style`, caret hiding)
  trip the CSP and look like the app's own console errors.
- **Docs before a PR.** Before opening any non-trivial PR, reread the docs
  it touches, here and in `private/`. Fix what the change made stale, and
  cut what no longer helps: finished plans, one-off incidents, history
  that `git log` already keeps, and anything that repeats the code or
  another doc. Every session reads these files, so each line should help
  someone act or avoid a mistake.
