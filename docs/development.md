# Development

Go 1.27 and `make`. No CGO, no Node, no frontend build step.

```
make check   # no tracked file over 1 MB, gofmt, go mod tidy, vet, staticcheck, gosec, tests with -race, govulncheck
make e2e     # the same for e2e/, then the browser tests
make demo    # the app on an invented sample library, at http://127.0.0.1:8080
make qa      # screenshots of every page, in four setups, into qa-shots/
make cover   # coverage of the unit and browser tests together, into coverage/
make fuzz    # each fuzz target for FUZZTIME (default 1m)
```

Run `make check` before a PR, and `make e2e` too when it touches the UI.
CI runs the same targets; the `Makefile` has the commands and
`tools/go.mod` the tool versions. Plain `go test ./...` is fine while
working; `make test` adds the race detector with the flags that keep it
fast. govulncheck also runs daily on its own
(`.github/workflows/security.yml`), `make fuzz` weekly (`fuzz.yml`) over
the parsers of outside input (`Fuzz*` tests; a failing input lands in the
package's `testdata/fuzz/`, to commit with the fix), and Dependabot
watches Go modules, Actions and images; see `SECURITY.md`.

## Tests

Tests never touch the network: each provider has synthetic fixtures in
its `testdata/`. `go test -tags live -run TestLive -v ./cmd/butaca`, with
the app's keys in the environment, calls each real provider once or twice
to check its API still matches the fixtures; it never runs in CI. Tests
that need a database take a migrated copy from `internal/db/dbtest`, and
imported history from `internal/store/storetest`. Code only tests or the
demo use lives in `_test.go` files or `*test` packages (`dbtest`,
`storetest`, `anilisttest`, `i18ntest`), never in what `cmd/butaca` links.

Browser tests live in `e2e/`, a separate module. They build the app, run
it on scratch data, and tap through the core flows in headless Chrome at
phone size. `make e2e` runs `e2e/getchrome.sh`, which fetches the pinned
Chrome for Testing headless shell that CI uses too (version and checksum
at the script's top), plus any missing libraries, into
`~/.cache/butaca-e2e` (no root). The tests use `BUTACA_E2E_CHROME`, else
that copy, else Chrome or Chromium on `PATH`, and skip when none is found
(CI fails instead). Chrome runs sandboxed unless `CI` or
`BUTACA_E2E_NO_SANDBOX=1` is set. A failing test saves a screenshot and
the page's HTML under `$BUTACA_E2E_ARTIFACTS` (default: the temp dir's
`butaca-e2e-artifacts`); CI uploads them. No test reaches a real
provider: the keyless ones (Open Library, AniList) point at a closed
local port unless a test starts a fake.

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
menus after the first page. It asks for reduced motion, so nothing
slides. It runs with fake TMDB, Wikidata and Steam servers and remote MCP on,
and tours a second, empty library and the 403, 404 and 500 pages. It fails on
errors, sideways scrolling, unlabelled fields, images without alt text,
pages without an `h1`, and tap targets under 44px (counting the hit
areas in `app.css`, "Tap targets"). With `BUTACA_QA_SHOTS=DIR` (what
`make qa` sets) it also saves screenshots per setup (`page~sheet.png`
for what it opened, on the page it first opened it on), and `report.txt`.

## Migrations

Migrations are `internal/db/migrations/NNNN_name.sql`, numbered from
`0001` with no gaps and embedded in the binary; what they define is
described in [`schema.md`](schema.md). Each runs in its own transaction
along with its `schema_migrations` row. A binary refuses to start on a
database migrated by a newer version. `internal/db/testdata/upgrade/`
holds the demo library at each schema version from 13 on; `TestUpgrades`
migrates each to the newest schema and checks no row or exported value
was lost.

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

1. On `main` with CI green, update the image tag the examples name
   (`compose.example.yml`, and the README's "use X or later" notes if the
   release matters to them), and commit it.
2. Tag and push: `git tag v<version> && git push origin v<version>`.
3. CI runs the tests, the e2e tests and the image smoke run on the tag; the
   `publish` job then pushes a `linux/amd64,linux/arm64` image to
   `ghcr.io/<owner>/butaca` as `<version>` and `<major>.<minor>`, built
   with `VERSION=<version>`. Nothing is published from branches.
4. Deploy by pointing the compose file's `image:` at `<version>` and
   running `docker compose up -d butaca`; the previous image tag is the
   rollback (restore the snapshot too if a migration ran).

## Packages

| Package | Holds |
| --- | --- |
| `cmd/butaca` | the subcommands (`butaca help` lists them) |
| `cmd/butaca-demo` | the demo library behind a header-adding proxy |
| `internal/db` | open, read-only hardening, migrations, change-log triggers, snapshots, restore |
| `internal/store` | every read and write the app makes, scoped to the signed-in user |
| `internal/web` | handlers, middleware, templates, static files |
| `internal/provider` | the client every provider call goes through (pacing, backoff, circuit breaker, response cache), and one package per provider |
| `internal/provider/registry` | the list of providers the app builds, credits, links to and takes covers from |
| `internal/covers` | cover downloads from allow-listed hosts, shrunk; cover tints |
| `internal/jobs` | the nightly snapshot; the job queue and its runner |
| `internal/refresh` | background refreshes, the sweep and cover retries |
| `internal/match` | matching imported works to providers |
| `internal/titles` | how titles and names are folded to be compared |
| `internal/i18n` | English and Catalan message catalogs and date/number formats |
| `internal/fuzzy` | partial dates |
| `internal/markdown` | the Markdown subset notes are shown in |
| `internal/rank` | backlog and year-ranking sort keys |
| `internal/pid` | the opaque row IDs in URLs |
| `internal/antennapod` | reading AntennaPod backups |
| `internal/steamsync` | the Steam sync |
| `internal/sharelink` | what a shared link points at |
| `internal/export` | one user's data as JSON or CSV |
| `internal/mcp` | the MCP server |
| `internal/oauth`, `internal/remote` | remote MCP's OAuth server and public listener |
| `internal/demo` | the sample library |
