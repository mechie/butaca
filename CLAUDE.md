# Butaca

Self-hosted, single-binary tracker for everything you watch, read, play and
listen to: Go + SQLite + server-rendered HTML with htmx, installed on a phone
as a PWA, reachable over a tailnet only.

**If `private/` exists, read `private/CLAUDE.md` first.** It holds the
owner's spec, data and machine details, which are deliberately kept out of
this repo.

## Where things stand

M0 (skeleton, deployment, backups, CI) is done; see `README.md` for what
exists and how it runs. M1 is next: the schema in the spec plus the
amendments in `docs/decisions.md` (`person_aliases`, `passes.is_repeat`,
`source_order`). The year-membership view in `research/spike/schema.sql`
passes its tests and is the starting point for `v_entry_years`.

## Read first

- `docs/decisions.md`: what has been decided and why. Check it before
  re-deciding anything.
- `docs/research/providers.md`: metadata providers' limits, terms and the
  request budgets Butaca uses (needed from M2).
- `docs/research/infra.md`: why the deployment, storage and SQLite driver
  look the way they do.
- `research/spike/`: driver spike (`go test ./...` there).

## Keep this repo publishable

The repo is meant to go public later without rewriting history. Tracked
files, code comments, test fixtures and commit messages must contain no
personal information: no real names or nicknames, no hostnames, tailnet
names, IPs or local paths, no excerpts from anyone's real lists. Use
placeholders (`<host>`, `example.ts.net`) and invented sample data
("watched with Alex"). Personal material goes in `private/` (gitignored).
When in doubt, put it in `private/`.

## Rules that are easy to break

- **Provider rate limits.** Every outbound call goes through that
  provider's limiter and the response cache, with the budgets in
  `docs/research/providers.md`. No loops calling a provider directly; tests
  never hit the network (recorded or synthetic fixtures only).
- **Secrets** live in `.env` (gitignored). Never copy values into docs,
  logs, fixtures or commits.
- **Dependencies.** Standard library and `golang.org/x` first; each direct
  dependency is justified in the README. SQLite driver:
  `github.com/ncruces/go-sqlite3`.
- **No Node, no npm, no build step** for the frontend.
- **Nothing is hard-deleted**; every write also writes `change_log` in the
  same transaction (from M1).
- **Docs before a PR.** Before opening any non-trivial PR, reread the docs
  it touches, here and in `private/`. Fix what the change made stale, and
  cut what no longer helps: finished plans, one-off incidents, history
  that `git log` already keeps, and anything that repeats the code or
  another doc. Every session reads these files, so each line should help
  someone act or avoid a mistake.
