# A remote MCP endpoint (design, not built)

`butaca mcp` serves the library to an MCP client on the server, over
stdio. This page is about the next step: Claude on the phone (claude.ai
and the Claude apps) asking the same questions. Nothing here is built, and
nothing in the code opens a public endpoint. Facts about Claude and
Tailscale below were true when written; check each one again before
building (marked *verify*).

## What it takes

**Claude's custom connectors run in Anthropic's cloud.** A connector is
added once (on the web, Settings → Connectors, by URL) and then works in
every Claude app, but the MCP traffic goes from Anthropic's servers to
the URL, never from the phone. So the endpoint must be reachable from the
public internet with a publicly trusted certificate; a tailnet-only name
can't work. Connectors support servers without auth and OAuth servers,
with Dynamic Client Registration or a client ID and secret entered by
hand; the OAuth redirect goes to Claude's callback
(`https://claude.ai/api/mcp/auth_callback`, *verify*). Anthropic publishes
the IP ranges its outbound requests come from (*verify* they cover
connectors).

**Transport: Streamable HTTP.** One path (say `/mcp`) taking `POST`ed
JSON-RPC messages and answering with `application/json` (or an SSE stream,
which a server with only quick read-only tools never needs). Up to
2025-11-25 a session ID (`Mcp-Session-Id`) and the `MCP-Protocol-Version`
header follow `initialize`; 2026-07-28 makes the protocol stateless
(`server/discover`, the version and client info in each request's
`_meta`), which suits a server that keeps no state per client. The
server must check `Origin` when present (DNS rebinding). The JSON-RPC
handling in `internal/mcp` is transport-independent and carries over;
only the framing changes.

**Authorization: OAuth 2.1, as MCP's authorization spec requires for
HTTP servers that need auth.** The MCP endpoint is a resource server:
- it answers an unauthenticated request with `401` and a
  `WWW-Authenticate` header pointing at its Protected Resource Metadata
  (RFC 9728, `/.well-known/oauth-protected-resource`), which names the
  authorization server;
- the authorization server publishes RFC 8414 metadata, requires PKCE
  (S256), and issues tokens bound to this resource (RFC 8707 `resource`
  parameter; the server rejects tokens minted for anything else);
- clients register by Dynamic Client Registration (RFC 7591) or, from
  2025-11-25, Client ID Metadata Documents (the client ID is an HTTPS URL
  describing the client). Which of these Claude uses: *verify*.

**Exposure: Tailscale Funnel.** Funnel publishes a node's Serve
configuration to the internet on 443, 8443 or 10000, with a public
certificate for `<node>.<tailnet>.ts.net`. It is enabled per port, not per
path, so "only the MCP path" means a port (or a node) whose Serve config
has nothing else. Funnel requests carry no Tailscale identity headers,
and `*.ts.net` certificates appear in Certificate Transparency logs, so
the name will be found and scanned. Funnel adds no rate limiting or
filtering of its own.

## Options

**Where the public listener lives**: a second sidecar node, or Funnel on
port 8443 of the existing one. Compared in "Second node or port 8443"
below; the second node is recommended.

**Who authenticates the user**
1. *Butaca is its own authorization server, with the consent page on the
   tailnet.* Only the user's browser visits the authorization endpoint;
   Anthropic's cloud only calls the token endpoint. So the authorization
   endpoint can live on the tailnet origin
   (`https://butaca.example.ts.net/oauth/authorize`), where
   `Tailscale-User-Login` already identifies the user: no password, no
   new identity. The phone must be on the tailnet when connecting (and
   when re-consenting, at most every 90 days). Token, registration and metadata
   routes go on the public listener. Needs three small tables (clients,
   codes, tokens; tokens stored hashed) and a Settings page to see and
   revoke connections.
2. *An external identity provider* (a hosted OAuth server, or a self-hosted
   one in another container). Less code here, but a new party holding
   the keys to the library, or another service to run and patch.
3. *No auth, secret URL.* Connectors allow it, but the URL is the only
   secret, ends up in logs and screenshots, and can't be revoked per
   device. No.

**What the remote tools are**
1. *The local tool set minus `query`.* The task tools are scoped to the
   token's user; `query` reads the whole file, so it can't go out as is.
2. *Plus a scoped `query`*: run it against a per-user copy holding only
   that user's rows (`internal/export` already defines them), rebuilt
   when stale. Raw SQL for every user, at the cost of building copies.
3. *Plus `query` only while the database has one user*, refused
   otherwise.

Chosen with the owner: 1. Revisit 2 if the task tools fall short.

## What changes in the threat model

Today the defense is not being reachable: no public endpoint, no published
port, identity from Tailscale. With a remote endpoint:
- **Anyone on the internet can reach** the public listener: Go's HTTP
  server, the OAuth token/registration routes and the MCP route. Each
  needs body-size limits, timeouts and rate limits; registration must be
  capped (or limited to Claude's redirect URI) so it can't fill the
  database. Everything else (the app, `/healthz`) must stay off that
  listener.
- **A bearer token reads the whole library** of its user: names of
  friends, notes, history. Short-lived access tokens (an hour), rotating
  refresh tokens, a read-only scope, revocation in Settings, and tokens
  never logged. A leaked token can't write: the connection can't.
- **Identity headers must mean nothing** on the public listener: it
  authenticates by token only, and the app's listener is never funneled
  (the rule in the sidecar decision still holds).
- **Prompt injection through data.** Titles and descriptions from
  providers, and imported notes, reach the model. Read-only tools cap the
  harm, but a conversation with other connectors (or web access) could be
  steered to send library data elsewhere. Worth stating to the owner; not
  solvable here.
- **Anthropic's cloud sees the results**, as it already does when Claude
  Code on the server runs `butaca mcp`. The TMDB judgment ("TMDB's AI
  clause needs no special handling" in `decisions.md`) is unchanged by
  where Claude runs, and the task tools don't return provider metadata.
- **Denial of service**: read-only SQLite can't be corrupted, and each
  call has a timeout; a global concurrency limit (one or two calls at a
  time) keeps the app responsive.
- Optional defense in depth: accept MCP and token requests only from
  Anthropic's published ranges, if Funnel passes the client address
  reliably (*verify* `X-Forwarded-For` behavior).

## Second node or port 8443

Both put a public Funnel listener in front of a **second Unix socket** on
which Butaca serves only `/mcp`, the token, registration and metadata
routes; the app's socket (`/run/butaca/butaca.sock`) is never funneled.
They differ in which Tailscale node carries it.

*A. A second node* (`butaca-mcp`, its own sidecar container, tag and
auth key). Its `serve.json` has one Web entry, `:443` with `AllowFunnel`,
proxying to `unix:/run/butaca-mcp/mcp.sock` in a volume only it and
Butaca mount; it doesn't mount the app's socket volume.
- *Isolation and blast radius*: the app's node never has Funnel. Funnel
  needs the `funnel` node attribute in the tailnet policy; grant it to
  `tag:butaca-mcp` only, and no mistake in the app's `serve.json` can
  publish the app. A mistake in the MCP node's config can only publish
  what its container can reach: the MCP socket.
- *Origins and cookies*: a different host, so a different origin and a
  different cookie jar (cookies ignore ports, not hosts). The app sets no
  cookies today, but that stays true by construction rather than by care.
- *Certificates*: its own `butaca-mcp.<tailnet>.ts.net` certificate,
  issued and renewed by its sidecar like the app's. Both names are in
  Certificate Transparency logs either way.
- *What a finder of the URL reaches*: port 443 of that name, and only
  the MCP routes behind it. The consent page lives on the app's tailnet
  name, which stays unreachable from the internet.
- *Operational cost*: one more container (~18 MB, as the first sidecar),
  one more state volume and a one-time auth key, one more image to keep
  updated; the connector URL is a plain `https://` name on 443.
- *Failure modes*: if it is down, only remote MCP fails; the app and its
  sidecar restart independently of it (the socket pattern again). If
  Butaca restarts, Claude gets a 502 until the socket is back.
- *Fit*: the existing pattern, repeated: sidecar node + socket volume.

*B. Funnel on 8443 of the existing node.* Its `serve.json` gains a
`:8443` Web entry to the MCP socket and `"AllowFunnel": {"<host>:8443":
true}`.
- *Isolation and blast radius*: the app's node needs the `funnel`
  attribute, and one config file mixes public and private. One wrong key
  (`AllowFunnel` on `:443`, or `/` added under `:8443`) puts the app on the
  internet. Requests from Funnel carry no identity, so the app would
  still answer 403, but its HTTP surface would be public.
- *Origins and cookies*: `:8443` is another origin but the same host and
  site: cookies set by either port go to both, and `SameSite` doesn't
  separate them. Go's `CrossOriginProtection` still refuses same-site
  posts, so the app stays safe from CSRF, but anything the MCP listener
  ever serves shares the app's cookie jar.
- *Certificates*: the app's certificate, nothing new.
- *What a finder of the URL reaches*: port 8443 only (Funnel answers
  only funneled ports), but the public DNS name is the app's own.
- *Operational cost*: none new; the connector URL carries `:8443`
  (*verify* that connectors accept a port).
- *Failure modes*: one sidecar for both; a bad edit to `serve.json` or a
  sidecar restart takes the app and remote MCP down together.
- *Fit*: one more handler in the existing config.

**Recommendation: A, the second node.** It costs a small container and a
key once. In return, the app's node never gets Funnel, and that is
enforced by the tailnet policy, not by care with a config file. It also
gets its own origin and cookie jar and fails on its own.

## Tokens and consent

Opaque random tokens (256 bits), stored hashed, looked up on every
request, so revocation is immediate. The numbers below follow the IETF's
OAuth 2.0 Security Best Current Practice (RFC 9700, 2025): short-lived,
audience- and scope-restricted access tokens, and refresh tokens that
rotate on use with reuse detection. They also follow OAuth 2.1 (draft),
which requires rotation or sender-constraining for public clients, and
MCP's authorization spec, which asks for short-lived access tokens and
for rotating public clients' refresh tokens. The lengths are in line with
large providers' defaults for comparable delegated read access (*verify*
before building): Google's access tokens last an hour; GitHub Apps'
user tokens last 8 hours with 6-month refresh tokens; Auth0's default
refresh tokens are absolute 30 days, idle 15 days.

| What | Value | Why |
| --- | --- | --- |
| Authorization code | 60 s, single use, PKCE S256 | RFC 9700; a code is redeemed at once |
| Access token | 1 hour, scope `library:read`, audience = the MCP URL | short-lived and bound (RFC 9700, RFC 8707) |
| Refresh token | rotated on every use; reuse of an old one revokes the whole grant | RFC 9700 §4.14 |
| Idle limit | 30 days without a refresh ends the grant | a phone that stopped asking needs no access |
| Absolute limit (re-consent) | 90 days from consent, however active | caps a stolen refresh chain; consent is one tap on the tailnet |
| Revocation | per grant in Settings, plus the RFC 7009 endpoint; immediate | tokens are looked up, not self-contained |

A grant also ends when its login leaves the allow-list or loses remote
access (checked on every request and refresh). Revoked and expired rows
get `revoked_at`/`expires_at`, not deleted, per the soft-delete rule;
expired ones are pruned with the provider cache.

## Several users

Nothing changes in the transport or exposure; identity flows from the
consent step.
- **Identity at consent**: the authorization page is on the tailnet
  origin, so `Tailscale-User-Login` identifies the person, and the login
  must be allowed. The login maps to `users.auth_subject` → `user_id`, as
  the app does today (creating the row on first visit). The consent
  screen names the user and the read-only scope. The grant stores that
  `user_id`; the token never carries one the client chose.
- **Per-user tokens and scoping**: every request resolves token → grant →
  `user_id`, and builds the tools for that user (`mcp.Library{User}`, as
  `-login` does locally). No tool takes a user ID as an argument. One
  Claude client registration serves every user; grants are per user and
  client.
- **Shared catalog vs. per-user data**: `works` and shared collections
  are common to all users, and custom works (including Keep-imported
  ones) are made from one user's own words. So remote tools reach works
  only through the user's own entries, and shared collections only
  through those works, as the local task tools already do. A
  catalog-wide search tool would leak other users' custom titles: don't
  add one remotely. People, tags, passes, rankings and notes are
  per-user rows and filtered by `user_id`. No `query` remotely; if it
  comes later, it runs on a per-user copy.
- **Revocation per user**: each user sees and revokes only their own
  grants in Settings. The operator lists and revokes any grant from the
  CLI (`butaca mcp-grants`, say), not from the web.
- **Rate limits per user**: per grant (e.g. 60 calls a minute), per user
  across their grants, one call at a time per user, and two at a time
  overall, so one user can't starve the others or the app.
- **No admin role** in the web app: the operator already has the shell,
  which is stronger. That keeps the web app's model flat.
- **`BUTACA_ALLOWED_LOGINS`** stays the one list of who may use Butaca at
  all. Remote access is opt-in on top: `BUTACA_MCP_LOGINS`, a subset, empty
  by default. Turning remote MCP on for the owner doesn't turn it on for
  everyone else, and the operator can switch one person off without
  removing their account.

## Recommendation

Build it when the data model has settled (as the spec says), as:
- a **second sidecar node with Funnel** (`tag:butaca-mcp`, the only tag
  with the `funnel` attribute), proxying to a **second socket** that
  serves only `/mcp`, the token, registration and metadata routes;
- **Butaca as its own OAuth 2.1 authorization server with the consent page
  on the tailnet origin** (identity from Tailscale, as now), PKCE,
  resource-bound opaque tokens with the lifetimes above, registration
  limited to Claude's redirect URI;
- **Streamable HTTP, stateless**, reusing `internal/mcp`'s dispatcher;
  at that point, weigh the official Go SDK again (its auth and HTTP
  transport code would then be used);
- **task tools only**, no raw SQL;
- per-grant, per-user and global rate limits, a Settings page listing a
  user's connections, and `BUTACA_MCP_LOGINS` to opt users in.

## The owner's answers (2026-10-28)

1. Being on the tailnet when connecting is fine: the phone always is.
2. Second node or port 8443: asked for a comparison; see "Second node or
   port 8443" (recommended: the second node).
3. No raw SQL from the phone at first: fine.
4. The prompt-injection risk changes nothing for them.
5. Token and consent lifetimes: current best practice; see "Tokens and
   consent".
6. Other users: asked how the design changes; see "Several users".

Still open: whether to enable it for anyone besides the owner at first
(`BUTACA_MCP_LOGINS`), and the items marked *verify*.
