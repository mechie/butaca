# Decisions

Engineering decisions and why. Newest first. Decisions tied to a particular
owner, dataset or server are recorded privately, not here.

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
The spec's `jobs` table has no design yet and M0 has one job, so the
snapshot runs from a wall-clock check once a minute (robust to sleep and
DST), plus a catch-up at startup when the newest snapshot is over a day
old. The jobs table arrives with M2's first provider job; the snapshot can
move onto it then.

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
movies/OVAs in the chain become movie works in the show's collection; the
TMDB ID is kept as a secondary link. Cost: AniList is at 30 req/min, so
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
and raw text.

### 2026-10-23: `passes.is_repeat`
Lists say "rewatch"/"reread" for items whose earlier pass was never
recorded. A flag keeps that fact without inventing a pass, and "consumed
more than once" counts it.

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

### 2026-10-23: Snapshots as `.sqlite3` files on a host bind mount
`VACUUM INTO` output is in rollback-journal mode, so stock `sqlite3` opens
it with no `-wal`/`-shm`. The live database stays in a named volume (see
`research/infra.md`).

### 2026-10-23: Provider pacing well below published limits
See `research/providers.md`. Self-pace TMDB (no rate headers), obey
Hardcover's `RateLimit` and AniList's `X-RateLimit-*`, circuit-break after
5 failures, resumable import queue.
