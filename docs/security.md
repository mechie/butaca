# Security model

How Butaca decides who a request is from, what each user can see, and
what is exposed. To report a vulnerability, see
[SECURITY.md](../SECURITY.md).

## Identity

Butaca has no passwords or sessions of its own. Tailscale Serve adds a
`Tailscale-User-Login` header to each request (and strips it from what
clients send), and Butaca answers only logins listed in
`BUTACA_ALLOWED_LOGINS`; anything else gets 403.

That is only safe if nothing but Serve can reach the app, so:

- Serve runs in a Tailscale sidecar container that is its own tailnet
  node, and talks to Butaca over a Unix socket in a volume only the two
  containers mount.
- Butaca listens on no TCP port and publishes none, so other containers
  and processes on the host have nothing to connect to. What you still
  trust is the Docker engine and anyone who can run `docker` on the
  host.
- Don't replace this with a published loopback port and Serve on the
  host: on Docker Desktop every container can reach those
  ([decisions.md](decisions.md#identity-from-serve-through-a-sidecar-and-a-socket-2026-10-23-2026-10-31)).

`/healthz` needs no identity, since the container's healthcheck calls
it. It answers `ok` or names the checks that fail (database, backups,
disk, jobs), with no paths, sizes or times; those go to the log. It is
reachable from the tailnet, but not through remote MCP's listener.

## The container

It runs as a non-root user with a read-only root filesystem, no
capabilities, and a network of its own; the sidecars share only their
socket's volume with it (`compose.example.yml`). Logs are rotated:
Docker keeps them forever by default, and with remote MCP on, anyone on
the internet can add lines to them.

## In the browser

- Cross-origin form posts are refused (`net/http.CrossOriginProtection`).
- Every response has a strict same-origin Content-Security-Policy and
  `Cross-Origin-Resource-Policy: same-origin`, so other sites can't load
  anything from it, not even an image. The policy requires Trusted Types:
  scripts build elements rather than HTML text, and its one policy only
  passes on the app's own pages (decision "Trusted Types").
- Notes go through Butaca's own Markdown renderer (`kit/markdown`).
  The note's text is always escaped and raw HTML shows as typed; the only
  tags are the renderer's own, and links go only to http(s) URLs with a
  host and no credentials. A fuzz test checks the output against that
  list.

## The demo site

The demo site (`make site`) runs the app inside the visitor's browser,
and `internal/demosite` sets the identity header itself. That is only
safe because nothing is behind it: no server, no other users, and only
the invented demo library, kept in that browser. `demosite` must never be
wired into `cmd/butaca`. The app's cross-origin protection still checks
each request against the page's own host. Only providers that need no
key run there: the site is public, so a key built into it would be too.

## Between users

Each user's queries are scoped to their login, and so is what hangs off
the shared catalog of works:

- A work's history shows only your own edits, and provider changes since
  you added it.
- Covers and shared collections reach only users who have the work.
- IDs in URLs, forms and remote MCP are opaque (`internal/pid`), so they
  don't reveal how many rows other users have added.

Two things are shared:

- Provider responses are cached for everyone (searches for 7 days), so a
  search that answers instantly was made recently by someone.
- Deleting an entry removes it from your library but not from the
  catalog, though no one without that work can see it.

`butaca sql` and local `butaca mcp` read the whole database file. They
are for whoever runs the server.

## Sign-ins at stores

Connecting a store saves what its sync signs in with in the database
(`store_accounts.secret`), unencrypted:

| Store | What is saved | What it can do |
| --- | --- | --- |
| Epic Games | a refresh token, good for a year | whatever Epic's launcher can on the account |
| itch.io | a token that doesn't expire | read the profile and the games owned |
| GOG | the name of a public profile | nothing, it's no secret |
| Battle.net | nothing, its games are brought by hand | |

- It's never shown, logged or exported, and `butaca sql` and assistants
  are refused the column. Whoever can read the live database's file can
  read it.
- Snapshots leave out Epic's and itch.io's, so a restored library shows
  both as signed out until they're connected again. Restoring a snapshot
  from v0.7.0 or before drops what it holds.
- Disconnect deletes it and tells the store to stop taking it, and says
  so when it may still work there. That's about the sign-in it had, not
  about ones replaced earlier, by a sync or by signing in again. Epic can
  only be asked to end a session. Whether that ends the saved token too
  isn't known, so Butaca tries it once more.

What can still hold one that works: snapshots taken by v0.7.0 or before,
copies of them elsewhere, the `replaced-*` folders a restore leaves beside
the database, a `butaca.db.*.snapshot.tmp` that a crash left there (the
first snapshot a day later removes it), and the live database's file, until
SQLite reuses the space of what Disconnect deleted. A restore ends nothing
at the stores.

- **Epic Games:** each sync replaces the token, but the old one keeps
  working. Signing out of all devices in the account settings there should
  end them all, though nobody has tested it with Butaca's.
- **itch.io:** there's one token, however often it's connected. Disconnect
  revokes it, and so can you in its
  [API keys settings](https://itch.io/user/settings/api-keys).

## Logs

Logs record the login, method, path and status, and never other
headers, query strings or environment values.

## Remote MCP

When turned on, remote MCP is the only public surface: a second socket,
published by a second sidecar node that alone has Funnel. It answers
`/mcp` and the OAuth routes and returns 404 for everything else. Only a
bearer token counts there, and users give consent on the tailnet.
[research/mcp.md](research/mcp.md) has the design and threat model.
