# Butaca

Self-hosted, single-binary tracker for everything you watch, read, play and
listen to: Go + SQLite + server-rendered HTML with htmx, installed on a phone
as a PWA, reachable over a tailnet only.

**If `private/` exists, read `private/CLAUDE.md` first.** It holds the
owner's spec, data and machine details, which are deliberately kept out of
this repo.

## Read first

- `docs/decisions.md`: what has been decided and why. Check it before
  re-deciding anything.
- `docs/kickoff.md`: the M0 plan (layout, Dockerfile, compose, CI).
- `docs/research/providers.md`: metadata providers' limits, terms and the
  request budgets Butaca uses.
- `docs/research/infra.md`: SQLite driver choice, deployment behind
  Tailscale Serve, backups, PWA notes.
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
