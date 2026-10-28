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

**Where the public listener lives**
1. *A second sidecar node* (`butaca-mcp`), Funnel on 443, proxying to a
   second Unix socket on which Butaca serves only the MCP and OAuth token
   routes. The app's own node and socket stay tailnet-only and unchanged.
2. *The existing node, Funnel on 8443*, with only those routes behind
   that port. One container fewer, but one Serve config now mixes public
   and private, and a mistake there exposes the app.

**Who authenticates the user**
1. *Butaca is its own authorization server, with the consent page on the
   tailnet.* Only the user's browser visits the authorization endpoint;
   Anthropic's cloud only calls the token endpoint. So the authorization
   endpoint can live on the tailnet origin
   (`https://butaca.example.ts.net/oauth/authorize`), where
   `Tailscale-User-Login` already identifies the user: no password, no
   new identity. The phone must be on the tailnet when connecting (and
   when a refresh token runs out). Token, registration and metadata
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

## Recommendation

Build it when the data model has settled (as the spec says), as:
- a **second sidecar node with Funnel**, proxying to a **second socket**
  that serves only `/mcp`, the token, registration and metadata routes;
- **Butaca as its own OAuth 2.1 authorization server with the consent page
  on the tailnet origin** (identity from Tailscale, as now), PKCE,
  resource-bound opaque tokens, registration limited to Claude's redirect
  URI;
- **Streamable HTTP, stateless**, reusing `internal/mcp`'s dispatcher;
  at that point, weigh the official Go SDK again (its auth and HTTP
  transport code would then be used);
- **task tools only** at first; a scoped `query` later if they fall short;
- per-token and global rate limits (e.g. 60 calls a minute per token, 2
  at a time overall) and a Settings page listing connections.

## Open questions for the owner

1. Is joining the tailnet on the phone once per connection (and when a
   refresh token expires, e.g. every 30 days) acceptable, or should
   consent work off the tailnet (which needs a password or passkey)?
2. A second Tailscale node and auth key for the public side, or Funnel
   on the existing node's port 8443?
3. Is losing raw SQL from the phone acceptable at first?
4. Does the prompt-injection risk change which other connectors you'd
   use in the same Claude conversations?
5. How long may a phone stay connected without re-consenting (refresh
   token lifetime)?
6. Should other users of the same Butaca be able to connect their own
   Claude, or only the owner at first?
