# Development

You need the project's version of Go, `git`, `make`, and a C compiler
(`gcc` or `clang`), which the race detector needs.
The check tools (staticcheck, gosec, golangci-lint, govulncheck, actionlint, gotestsum) are pinned in
`tools/go.mod` and built by `go tool` on first use, so there is nothing
else to install.

```
git clone https://github.com/mechie/butaca && cd butaca
make check   # should pass on a fresh clone
make demo    # the app on an invented library at http://127.0.0.1:8080
```

`make demo` needs no provider keys and no Tailscale: a small proxy signs
you in as a demo user. Ctrl-C stops it and deletes its scratch folder.
`make demo LONG=1` makes every name, title and note in it long.

```
make check   # no tracked file over 1 MB, gofmt, go mod tidy, vet, staticcheck, gosec, golangci-lint, actionlint, tests with -race, govulncheck
make e2e     # the same for e2e/, then the browser tests
make qa      # screenshots of every page, in five setups, into qa-shots/
make cover   # coverage of the unit and browser tests together, into coverage/; CI sends it to Codecov
make jscover # the lines of internal/web/static/*.js the browser tests run, and which tests, into coverage/js/
make secrets # look for secrets in the git history, or in the commits after SINCE=<commit>
make fuzz    # each fuzz target for FUZZTIME (default 1m), or the one FUZZ=<folder>/<name> names
make test-on DAY=2027-01-01  # the tests with the clock on another day
make mutate  # mutation testing: the changes to each MUTATE package's code its tests don't notice
make live    # the real providers' APIs, with their keys in the environment or .env
make site    # the demo site, the app built for the browser, into _site/
make site-test  # make site, then drive it in Chrome
```

Plain `go test ./...` is fine while working; `make test` adds the race
detector, bar the packages the `Makefile` names and says why.

Once a change to Go code passes its tests, mutation-test what it
changed: `go tool -modfile=$PWD/tools/go.mod gremlins unleash
--test-selection --workers 2 --test-memory-limit 1G --diff main` (or the branch your pull request targets), and
write a test for each mutant that LIVED. Keep the memory limit: a mutant
that never leaves a loop can take all the machine has. The `gremlins` skill (`.claude/skills/gremlins/SKILL.md`) walks
an agent through it.

## What CI checks

On every pull request and push to `main`
(`.github/workflows/ci.yml`): `make check`, `make e2e`, `make site-test`, and a build of
the Docker image, on an amd64 and an arm64 runner, that `deploy/smoke.sh`
then starts, snapshots, restores and restarts. The commands live in the `Makefile`, so a local `make
check` and `make e2e` run what CI runs; typos checks spelling as well (`typos.yml`, `_typos.toml`; a line misspelt on purpose ends with `// typos:ignore-line`). gitleaks and trufflehog scan
each pull request's commits, and daily the whole git history alongside
govulncheck (`security.yml`), which also reviews the dependencies a
pull request adds. lychee checks the links in the Markdown files and the headings they point to, when a pull request changes one and weekly (`links.yml`, `lychee.toml`). Each fuzz target (the parsers of outside input,
`FuzzForms`, which posts every form through the router and fails
on a 500 or on a refused form that wrote anything, `FuzzUndo`, random
taps undone, `FuzzSteamPlay`, random Steam play and answers to it, and
`FuzzWishlistOrder`, wishlists read in random order) runs nightly for 10 minutes in its own job, carrying on from the inputs
earlier nights found (`fuzz.yml`; a failing input lands in the
package's `testdata/fuzz/`, to commit with the fix). `make mutate` runs weekly, each package in its own job (`internal/store` in several, split by its files' first letter), and reports the changes to the code no test notices (`mutation.yml`).
`make test-on` runs the tests weekly with the clock on next 1 January and a year ahead (`onday.yml`), so a test or the demo library that will break as time passes is found before that day. `make live` runs
weekly (`live.yml`) with the providers' keys as repository secrets.
CodeQL scans the Go, JavaScript and workflows on every pull request and
push to `main`, and weekly (`codeql.yml`), OpenSSF Scorecard rates
the repo's supply-chain practices (`scorecard.yml`), and zizmor audits
the workflows themselves (`zizmor.yml`); all three report to the
Security tab. A workflow's checkout keeps no credentials
(`persist-credentials: false`), and a job that publishes builds without
a cache.
Dependabot watches Go modules, Actions and images, a week after each
release; see `SECURITY.md`
for reporting a vulnerability.

## Contributing

Open an issue before a large change, so we can agree on the approach.
Then send a pull request from a branch, with commits in
[Conventional Commits](https://www.conventionalcommits.org/) form
(`fix(web): …`, `feat(store): …`). A PR needs:

- `make check` passing, and `make e2e` too when it touches the UI.
- Tests for what it changes; a new core UI flow gets an e2e test.
- The docs it makes stale fixed: [`decisions.md`](decisions.md) before
  re-deciding anything, [`schema.md`](schema.md) with any migration.
- A new migration with an upgrade fixture, a new route with a line in
  `sweepRoutes`, new UI text in both i18n catalogs, and new features
  shown in the demo library. `CLAUDE.md` at the repo root lists these
  and the other rules that are easy to break; read it before a first PR.
- No personal data in code, fixtures or PR text: use invented names
  and placeholders (`<host>`, `example.ts.net`).

## Tests

`make live`, with the app's keys in the environment or `.env` (a
worktree reads the main checkout's; `STEAM_ID` there is the account
the Steam check reads), calls each real
provider once or twice to check its API still matches the synthetic
fixtures; CI runs it weekly, never on a pull request. Tests
that need a database take a migrated copy from `internal/db/dbtest`, and
imported history from `internal/store/storetest`. Code only tests or the
demo use lives in `_test.go` files or `*test` packages (`dbtest`,
`storetest`, `anilisttest`, `i18ntest`, `providertest`), never in what `cmd/butaca` links.
A test of what the app does when time runs out, or that such a limit
could cut short on a busy machine, runs in a `testing/synctest` bubble,
where time passes only while everything waits; to let something finish
that writes to the database, sleep there rather than only
`synctest.Wait`, since SQLite sleeps too when another connection writes.
Parallel tests of a provider's client import
`internal/provider/providertest`, which says why, if an `httptest` server
of theirs gives an answer with no body.
`go test ./internal/store -run '^$' -bench Waiting` times More's counts
on a library 4,000 entries bigger than the demo, counted and kept.

`TestWriteFaults` sends every form in `sweepRoutes` once for each write it
makes, with that write failing, and fails unless the answer is an error,
nothing was saved and the form sent again saves. A form that saves in several steps takes one transaction
(`store.Shared.Together`), with the jobs it queues in it and its requests to
other sites outside it. Covers are the exception: one that can't be had is
only logged. A route whose form there saves nothing is in `savesNothing`,
with where it's tested instead.

Each page the `internal/web` tests read is checked for a block (a form, a
`<details>`) inside an element that takes only text, such as a `<span>`
(`checkNesting`).

Large libraries are seeded in `internal/web/large_test.go`: the demo's
first user gets thousands of entries more. `TestPagesStayIndexed` runs
every page as the other user and fails on a statement that reads
another user's rows, showing its plan; `knownScans` lists the few
allowed, with why. `TestConnectionPageStaysFast` runs an assistant's
page as the large library's owner: it mustn't read all that changed
since each action. `go test ./internal/web -run '^$' -bench LargeLibrary`
times each page as the large library's owner, with the statements, the
rows read without an index and SQLite's steps per request, which compare
across machines; `-v` names each page's slowest statements.

Browser tests live in `e2e/`, a separate module. They build the app, run
it on scratch data, and tap through the core flows in headless Chrome at
phone size. `make e2e` runs `e2e/getchrome.sh`, which fetches the pinned
Chrome for Testing headless shell that CI uses too (version and checksum
at the script's top), plus any missing libraries, into
`~/.cache/butaca-e2e` (no root; Linux x86-64 only, so elsewhere point
`BUTACA_E2E_CHROME` at a Chrome and run `cd e2e && go test ./...`). The tests use `BUTACA_E2E_CHROME`, else
that copy, else Chrome or Chromium on `PATH`, and skip when none is found
(CI fails instead). Chrome runs sandboxed unless `CI` or
`BUTACA_E2E_NO_SANDBOX=1` is set. A failing test saves a screenshot and
the page's HTML under `$BUTACA_E2E_ARTIFACTS` (default: the temp dir's
`butaca-e2e-artifacts`); CI uploads them. No test reaches a real
provider: the keyless ones (Open Library, AniList) point at a closed
local port unless a test starts a fake.

`make jscover` runs them with V8's block coverage on (`e2e/jscover_test.go`):
`coverage/js/index.html` colours each line of the app's scripts, naming the
tests that ran it, and `js.lcov` has a record per test. A page's counts go
when the tab leaves it, and Chrome answers nothing while a navigation is
under way, so each tab pauses on the Navigation API's `navigate` event and
takes them then; Back and Forward fire it too late, so taps take them
first, and what runs between a tap and going Back is missed. It takes
about twice as long as the plain run. The service worker and `site/`
aren't measured.

The report rests on how Chrome sends coverage, which a new Chrome can
change without anything failing, so the run checks a few lines whose
coverage the tests settle (`jsCanaries`) and fails when the report gets
one wrong. After a Chrome bump, that's the sign to look at
`recordJSCoverage`; a canary whose text moved names itself.

## The demo library

`internal/demo` seeds an invented library that exercises every feature
(provider works in each provider's own shape, history in every state,
imports with the review queue, generated stand-in covers), with dates
relative to today; `features` in `demo_test.go` lists what it must show.
`cmd/butaca-demo` serves it behind the header-adding proxy `make demo`
uses in place of Tailscale Serve. The tour (`e2e/tour_test.go`) starts
there, follows links until it has reached every GET route in
`internal/web/routes.go` (or `tourSkip`), plus the states in
`tourStates`, and on each page opens every sheet, menu and fold in turn,
each kind once: a fold of the same shape (its elements, fields and what's
checked, not its text) on another page of the same route, such as the
sheets of every entry like the first, stays shut, and so do the header's
menus after the first page. It runs with reduced motion, so nothing
slides. It runs with fake TMDB, Wikidata and Steam servers and remote MCP on,
and tours a second, empty library in every setup and the 403, 404 and 500 pages; one
setup tours the library made long (`butaca-demo -long`) on a 320px phone,
signed in with a long name and email, so a chip or button cuts long text short (`.clip`) and running text
wraps. It fails on errors, sideways scrolling (naming what sticks out), unlabelled fields, images without alt text,
pages without an `h1`, tap targets under 44px (counting the hit
areas in `app.css`, "Tap targets"), what's drawn off the device pixel
grid (`app.css`, "Device pixels"), and on what axe-core finds against
WCAG 2.2 A and AA, contrast in both themes included (`e2e/axe_test.go`,
vendored in `e2e/testdata/axe`). With `BUTACA_QA_SHOTS=DIR` (what
`make qa` sets) it also saves screenshots per setup (`page~sheet.png`
for what it opened, on the page it first opened it on), and `report.txt`.
Its phones' 2.625x density is emulated, and emulated Chrome doesn't
round boxes to device pixels as a phone's does, so a soft or uneven edge
in a shot may be sharp on a phone: compare in a Chrome started with
`--force-device-scale-factor=2.625`.

## The demo site

The demo site runs the app in the visitor's browser, on the demo library,
from static files: GitHub Pages, on its own domain, since the app's links
are root-absolute. `make site` writes it to `_site/`:
- the app itself is `cmd/butaca-wasm` built with `GOOS=js GOARCH=wasm`;
- then `cmd/butaca-demo -site` writes the library snapshot (`internal/demosite`'s
  `Build`) with its covers, the app's static files, `site/sw.js`,
  `site/fs.js` and the landing page (`site/index.html`, as `index.html` and
  `404.html` in English and `ca.html` in Catalan, with `site/landing/`),
  and `demo/meta.json` with the schema version and the app's size.

The landing page follows the device's light or dark theme, pictures
included. Its pictures (`site/landing/*.webp`: `-ca` for the Catalan
page, `-dark` for the dark theme) are cut from screenshots of a library
of real, mostly old titles that isn't in the repo; they're made again by
hand, with their sizes in `cmd/butaca-demo/site.go`. Each numbered mark
in its text shows its picture in one slot, the home page's by default:
CSS `:target` without JavaScript, hover, focus or a tap with it. Nothing
of the app downloads until "Open the demo" is pressed (about 9 MB
compressed); while it downloads, the worker tells the page how much has
come, counted against `meta.json`'s size since the host may send it
compressed, and the button fills. Its English page turns to the
browser's language, and a deep link goes along to the other language's
page as `?to=`, kept on this site.

The site also holds the page stores' sign-ins come back through
(`site/landing/connect/`; decision "Store sign-ins come back through one
page"). Released servers use the live one: changes to what it takes and
passes on must keep working with them, and a deploy by hand from a commit
without it breaks their sign-ins.

The service worker (`site/sw.js`) answers every request the static host
can't with the app, through `demosite.Server`, which keeps the app's
cookies and takes the request's mode, time zone and whole URL, which a
worker otherwise hides from it. The site's address stays the landing
page: the worker gives `/` to the app only when the site itself is the
referrer (the app sends `Referrer-Policy: same-origin`), so a typed
address, a bookmark, another site's link or the landing page's language
link (`rel="noreferrer"`) gets the landing page.

After each write the worker keeps the library in IndexedDB, under the
schema version in `demo/meta.json`, so a new schema starts from the
shipped library; the shipped covers are named after their content, so a
library saved from an earlier build still finds them. The app hands the
worker each copy as it makes it, so they arrive in order, and the covers
changed since the last one are kept with it in one transaction; a failed
save shows as an error page, and its covers wait for the next. A new release's worker downloads the
app while it installs and opens the library only once it has taken
over, so it starts from what the last one saved; `sw.js` ends with the
app's hash, so a release that changes only the app still updates the
worker, and a worker of an older release refuses the new app and asks
for its update. The worker and the app
register it with `updateViaCache: "none"`: Pages caches files for 10
minutes, and the worker's imported `wasm_exec.js` must match the app's
Go version. The app embeds `time/tzdata`, since a browser has no
zoneinfo for the visitor's time zone.

The app answers one request at a time on the worker's only thread, so
anything that can be a plain file must not reach it, or pages wait
behind it: static files come from the static host, covers and photos
from the worker, and Add's result pictures (`/add/thumb`) straight from
the provider's image host, through the worker.

The app's covers folder is `/covers` in an in-memory filesystem
(`site/fs.js`, the Node-style `fs` Go's `syscall/js` calls): what the app
writes there is kept in IndexedDB beside the library, and a shipped
cover is fetched from the static host the first time the app opens it.
A filesystem call Go makes that `fs.js` lacks fails as "not implemented
on js".

Providers that need no key run, from the visitor's browser and with no
User-Agent of the app's own (Open Library refuses one set by a page),
and so does the job runner; the library is kept after each job too. `make
site-test` (`e2e/site`, behind the `site` build tag) serves `_site/` as
Pages does and drives it in Chrome; with `-tags site,live`, `TestSiteLive`
adds a book and an anime from the real APIs. `make lint` vets the `js`
build, and `.github/workflows/site.yml` builds, tests and deploys the
site on each `v*` tag or by hand.

## Migrations

Migrations are `internal/db/migrations/NNNN_name.sql`, numbered from
`0001` with no gaps and embedded in the binary; what they define is
described in [`schema.md`](schema.md). Each runs in its own transaction
along with its `schema_migrations` row. A binary refuses to start on a
database migrated by a newer version. `internal/db/testdata/upgrade/`
holds the demo library at each schema version from 13 on, for
`TestUpgrades`.

## Adding a provider

A provider is its package under `internal/provider` (its `Source`,
budget, synthetic fixtures, and an `Info` saying how it is built from
its environment variables, credited, linked to, how its links read,
described, and where its covers come from), a line in
`registry.Sources`, its name as `provider.<id>` in both i18n catalogs,
its variables in `config.go`'s usage, its types in `internal/match`'s
`plan`, a query in `live_test.go`'s `liveQueries`, its limits and terms
in `docs/research/providers.md`, and a sample page in `sharelink`'s
`TestParseProviderPages`.

## Releasing

The version is not kept in the source: `main.version` defaults to `dev`
and the Dockerfile sets it from its `VERSION` build argument
(`butaca version` prints it).

1. Land any notes the release needs in the docs ("use X or later") in a
   PR as usual.
2. `make release V=<version>` (`tools/release.sh`, with `gh` signed in).
   It refuses anything but the next version (the next patch of a
   released line, or the next minor or major) and a branch whose CI
   isn't green. After showing the plan and asking, it points the compose
   files' `image: ghcr.io/<owner>/butaca:<version>` at the new version
   in a PR, waits for that PR's required checks, merges it, waits until
   the merge itself has passed its tests and image runs, and pushes the
   `v<version>` tag on it. Interrupted, it picks up where it stopped when
   run again. If the merge fails, fix the branch and run it again: it
   tags the branch as repaired. The merge is by git's `user.email`, which
   has to be an address of the account `gh` is signed in to.
   `DRY_RUN=1` only shows the plan.
   A new minor or major, or the next patch of the newest line, is cut
   from `main`. A patch of an older line is cut from `release/<x.y>`:
   the first run creates that branch from the line's last tag and stops,
   for the fixes to land there in PRs (cherry-picks from `main`); run it
   again to release. A line tagged before `make release` existed (0.4
   and older) has older workflows: its first PR brings `ci.yml`'s
   `release/**` trigger and the newest-tag checks in `ci.yml` and
   `site.yml` from `main` (the script says so). Once `release/<x.y>` exists, the line's patches
   come from it; `FROM=<branch>` picks another of these.
3. CI runs the tests, the e2e tests and the image smoke run on the tag
   (only `vX.Y.Z`); the `publish` job then pushes a
   `linux/amd64,linux/arm64` image to `ghcr.io/<owner>/butaca` as
   `<version>` and, for its line's newest patch, `<major>.<minor>`, built
   with `VERSION=<version>`, with its SBOM and an attestation of where
   it was built. The `release` job then creates the GitHub release with
   generated notes and the `make dist` binaries, attested too, with the
   attestation bundle as `butaca_<version>.sigstore.json` and its signed
   provenance as `butaca_<version>.intoto.jsonl` (the name Scorecard
   looks for). Nothing is published from branches. Only the newest
   version takes the image's `latest` tag and the release's Latest, and
   deploys the demo site (`site.yml`): a patch of an older line doesn't.
   Tags publish, release and deploy one at a time (`queue: max`), so
   each decides that with the tags before it done.
4. Deploy by pointing the compose file's `image:` at `<version>` and
   running `docker compose up -d butaca`; the previous image tag is the
   rollback (restore the snapshot too if a migration ran).

## Packages

| Package | Holds |
| --- | --- |
| `cmd/butaca` | the subcommands (`butaca help` lists them) |
| `cmd/butaca-demo` | the demo library behind a header-adding proxy; the demo site's files |
| `cmd/butaca-wasm` | the app for the demo site, run by its service worker (`GOOS=js`) |
| `internal/db` | open, read-only hardening, migrations, change-log triggers, snapshots, restore, watching for commits, the transaction a context carries |
| `internal/store` | every read and write the app makes, scoped to the signed-in user |
| `internal/web` | handlers, middleware, templates, static files |
| `internal/provider` | the client every provider call goes through (pacing, backoff, circuit breaker, response cache), and one package per provider |
| `internal/provider/registry` | the list of providers the app builds, credits, links to and takes covers from |
| `internal/covers` | cover downloads from allow-listed hosts, shrunk; cover tints |
| `internal/covers/jpeg16` | the standard library's JPEG decoder, copied, with progressive coefficients in 16 bits |
| `internal/jobs` | the nightly snapshot; the job queue and its runner |
| `internal/health` | what `/healthz` checks beyond the database: backups' age, covers missing from them, free disk, a stuck job runner |
| `internal/refresh` | background refreshes, the sweep and cover retries |
| `internal/match` | matching imported works to providers |
| `internal/titles` | how titles and names are folded to be compared |
| `internal/i18n` | English and Catalan message catalogs and date/number formats |
| `internal/fuzzy` | partial dates |
| `internal/rank` | backlog and year-ranking sort keys |
| `internal/pid` | the opaque row IDs in URLs |
| `internal/antennapod` | reading AntennaPod backups |
| `internal/steamsync` | the Steam sync |
| `internal/storesync` | the libraries on other stores: the connectors' contract, the sync, matching to IGDB |
| `internal/sharelink` | what a shared link points at |
| `internal/export` | one user's data as JSON or CSV |
| `internal/mcp` | the MCP server's read tools (the write tools are in `internal/web`) |
| `internal/wrapbg` | Wrapped's cards: their layout and cut-paper art |
| `internal/storycard` | draws a Wrapped card as a picture, and measures its words |
| `internal/demo` | the sample library |
| `internal/demostores` | its accounts at game stores, and connectors that answer for them without calling the stores |
| `internal/demosite` | the demo site's app: the library in memory, cookies kept for the worker |
| `kit/markdown` | the Markdown subset notes are shown in |
| `kit/mcp` | the MCP protocol, over stdio and HTTP |
| `kit/oauth`, `kit/remote` | remote MCP's OAuth server and public listener |

`kit/` is what other apps import too (decision "Code other apps use lives
in `kit/`"): nothing there knows Butaca's library, and its name is a
setting (`web.OAuthApp`).
