# Remote MCP

`butaca mcp` serves the library to an MCP client on the server, over
stdio. The remote endpoint lets assistants on the phone (Claude,
ChatGPT, …) ask the same questions. It is built and off by default
(`BUTACA_MCP_ADDR`); how to turn it on is in
[self-hosting.md](../self-hosting.md#remote-mcp-optional).
Code: `kit/remote` (the public listener), `kit/oauth` (the
authorization server), `kit/mcp` (the protocol, over stdio and HTTP),
`internal/mcp` and `internal/web/assist.go` (the tools), the consent page
and Settings section in `internal/web/oauth.go`.

## What clients need

Hosted assistants run their MCP client in the vendor's cloud, so the
endpoint must be public with a publicly trusted certificate; a
tailnet-only name can't work. Only the user's browser visits the consent
page, so that can stay on the tailnet. CLI agents call from the user's
machine and redirect to loopback.

### Claude (checked 2026-10-28)

From Anthropic's connector docs ("Authentication for connectors"):
- **Custom connectors run in Anthropic's cloud.** One is added once (on
  the web, Settings → Connectors, by URL) and then works in every Claude
  app; the MCP traffic comes from `160.79.104.0/21`.
- **Discovery**: a `401` with `WWW-Authenticate: Bearer
  resource_metadata="…"` starts sign-in (a header on a `200` is
  ignored). The protected resource metadata's `resource` must equal the
  URL as the user typed it, path included; only the first
  `authorization_servers` entry is used. A `scope` in the header is what
  Claude asks for; `offline_access` is added only if the server's metadata
  lists it (Butaca does, for ChatGPT, and issues refresh tokens either way).
- **Registration**: Dynamic Client Registration, as a public client
  (`none`), unless the server advertises Client ID Metadata Documents
  (`client_id_metadata_document_supported` plus `none`). Butaca doesn't:
  CIMD would have it fetch URLs a client names.
- **Redirect**: `https://claude.ai/api/mcp/auth_callback` for the hosted
  apps; Claude Code redirects to loopback on any port.
- **Protocol version**: Claude tries MCP 2026-07-28 first
  (`server/discover`, version and capabilities in each request's `_meta`,
  `Mcp-Method`/`Mcp-Name` headers) and falls back to `initialize` on a
  400 it doesn't recognize. Butaca answers both, so it connects at once.
- **PKCE S256** on every request; the token endpoint gets
  `application/x-www-form-urlencoded`; refresh errors must be
  `invalid_grant`; public clients' refresh tokens must rotate. Claude
  waits 10 s for discovery, registration and token requests, 30 s for a
  refresh.

### Other assistants (checked 2026-12-09)

From each vendor's docs unless marked otherwise:
- **ChatGPT** (developer mode; added on the web only; the docs list
  Business and Enterprise/Edu plans): OAuth with CIMD, DCR or a static
  client. Its stable callback,
  `https://chatgpt.com/connector_platform_oauth_redirect`, is used only
  for servers that send `iss` (RFC 9207) and advertise
  `authorization_response_iss_parameter_supported`, as Butaca does;
  otherwise the callback differs per server. Asks for `offline_access`
  to get refresh tokens when the metadata lists it. Tools without
  `readOnlyHint` need confirmation on every call.
- **Grok** (grok.com): public URL; auth and callback undocumented. Users
  report DCR, a new registration on every reconnect, and
  `https://grok.com/connectors-oauth-exchange-code/`.
- **Mistral Le Chat**: Streamable HTTP, OAuth 2.1 with DCR; callback
  unpublished.
- **Gemini app** (US, personal accounts): DCR, callbacks
  `https://oauth-redirect.googleusercontent.com/r/*` and `/a/*`, and asks
  servers not to rotate refresh tokens. Both go against RFC 9700, so it
  isn't supported.
- **CLI agents**: Codex CLI and Kimi CLI register by DCR (Codex prefers
  CIMD) with a loopback callback on a port of their own;
  Antigravity CLI (Gemini CLI's successor) redirects to
  `https://antigravity.google/oauth-callback`.
- **API tools** (OpenAI Responses, xAI, Gemini, Kimi hosted agents):
  call from the vendor's cloud with a bearer token the caller pastes in;
  none runs an OAuth flow.
- **DeepSeek**, the Kimi chat app and consumer Copilot don't take
  user-added MCP servers.

## How it's built

**Exposure: a second Tailscale node with Funnel.** `butaca-mcp-ts`, its
own sidecar container, tag (`tag:butaca-mcp`) and auth key, publishes
`https://butaca-mcp.<tailnet>.ts.net` to the internet with Funnel,
proxying to a second Unix socket (`/run/butaca-mcp/mcp.sock`) in a
volume only it and Butaca mount. On that socket Butaca serves only
`/mcp`, `/.well-known/oauth-protected-resource[/mcp]`,
`/.well-known/oauth-authorization-server` and `/oauth/{register,token,revoke}`;
anything else, `/healthz` included, is 404. The app's socket is never
funneled, and the app's node never has the `funnel` attribute: the
tailnet policy gives it to `tag:butaca-mcp` only.

Why a second node rather than Funnel on port 8443 of the app's: `../decisions.md`,
"Remote MCP: a Funnel node of its own, Butaca as the OAuth server".

**Transport: Streamable HTTP, stateless.** Each `POST /mcp` carries one
JSON-RPC message and gets `application/json` (or 202 for
notifications). No `Mcp-Session-Id`, no SSE (`GET` is 405). An `Origin`
other than the endpoint's own is refused; an unknown
`MCP-Protocol-Version` is 400. The dispatcher is `kit/mcp`'s, shared
with stdio, and picks the protocol era per request: one whose `_meta`
names a version follows 2026-07-28 (which has no handshake, so it was
stateless already), with its headers checked against the body; anything
else follows what `initialize` negotiated, 2025-11-25 or older.

**Authorization: Butaca is its own OAuth 2.1 server, with consent on the
tailnet.** Only the user's browser visits the authorization endpoint, so
it lives on the app's tailnet origin (`/oauth/authorize`), behind the
same `Tailscale-User-Login` check as every page.
No password, no new identity. The phone must be on the tailnet to
connect. The consent page names the client, the user and where the
code goes (the redirect host, which the client registered), asks whether
it may change the library and how long the connection lasts, and warns to allow only a connection the user just
started. Opened again after an answer, with the same client and PKCE
challenge, it says the connection was allowed or denied instead of
asking again: no second, unused grant is made, and a denial can't be
turned into a grant by going back to the page. The user has 10 minutes
from when the page was first shown to answer: the client's link
redirects to itself with a `started` parameter (the time, signed with a
key made at startup, so a restart ends requests under way), which the
form posts back. After that the page, reloaded, gone back to or sent
from a tab left open, says the request expired and gives out no code;
an answer given in time is still shown as allowed or denied (kept as
long as a spent code, a day until the daily prune). Opening the
client's link again starts a new request, as signing in afresh would.
Its POST passes
`CrossOriginProtection` like every form; its Content-Security-Policy adds the redirect origin to
`form-action`, which browsers apply to the redirect that answers the form.

- Authorization code with PKCE S256 only; exact redirect URI match,
  against both what the client registered and the allow-list
  (`BUTACA_MCP_REDIRECT_URIS`, Claude's callback by default), except
  loopback callbacks (RFC 8252 §7.3): `http` to `127.0.0.1`, `[::1]` or
  `localhost`, registered once and matched on any port.
- DCR accepts only allowed redirect URIs, at most 100 clients at once;
  clients that never got a grant are pruned after a day.
- Tokens are opaque 256-bit strings, stored as SHA-256 hashes, looked up
  on every request, so revocation is immediate. Each is bound to the
  resource `https://butaca-mcp.<tailnet>.ts.net/mcp` (RFC 8707); a token
  for anything else is refused.
- The redirect carries `iss` (RFC 9207).

| What | Value | Why |
| --- | --- | --- |
| Authorization request | 10 minutes to answer, from when the consent page was first shown | long enough to read the page and pick, short enough that a tab left open can't grant later |
| Authorization code | 60 s, single use, PKCE S256; a second use revokes what it granted | RFC 9700 |
| Access token | 1 hour, scope `library:read` (plus `library:write` if the user allowed changes), audience = the MCP URL | short-lived and bound (RFC 9700, RFC 8707) |
| Refresh token | rotated on every use; reuse of an old one revokes the whole grant (rotated-out ones are kept 30 days to catch it) | RFC 9700 §4.14 |
| Grant | 30 days, 90 days, a year (the default) or until revoked, as the user picks at consent; being unused doesn't end it | the user weighs convenience against a stolen refresh chain; Settings shows when each was last seen |
| Token the user made | one access token, 90 days by default, otherwise as a grant | for clients that take a pasted token; shown once |
| Revocation | per grant in Settings, `butaca mcp revoke`, and RFC 7009; immediate | tokens are looked up, not self-contained |

**Tokens.** API tools (OpenAI's, xAI's, Gemini's) call from the
vendor's cloud with a bearer token the caller pastes in, and run no
OAuth flow. A user makes one in Settings: a grant with no client, whose
one access token (`butaca_p_…`) lasts as long as the grant. It goes
through the same checks, scope, rate limits and revocation as an OAuth
connection. The page it's made on shows it once: it's held in memory
for ten minutes until that page takes it, and the page isn't stored
(`no-store`), so Back, a reload or a restart only say it was shown.
Settings tells tokens with one name apart by their last four
characters. A grant's last-seen time is written at most once a minute.

A grant also ends when its login leaves either list (checked on every
request and refresh; `revoked_by = 'access'`). Grants are never deleted:
an ended one stays at the end of its list in Settings, with its activity
and Undo, until the user deletes it there (`deleted_at`, which only hides
it); expired codes and tokens are pruned daily.

**Several users.** Identity flows from consent: the grant stores the
`user_id` of the Tailscale login that consented, and every request goes
token → grant → user and builds the tools for that user. No tool takes a
user ID. Users see and revoke only their own grants (Settings → Assistant
connections); the operator lists and revokes any from the CLI. There is
no admin role in the web app. `BUTACA_ALLOWED_LOGINS` is the list of
who may use Butaca, remotely too: a login taken off it loses its grants
on their next use.

**Tools: the task tools only** (`search_library`, `entry`,
`year_summary`, `person`, `backlog`), each reading only the grant's user's
entries. Works and shared collections are reached only through that
user's entries, so another user's custom titles never show. No `query`
(it reads the whole file) and no `schema` (it only serves `query`). Serving raw SQL remotely would need a per-user copy of the database, built from `internal/export`'s row selection.

**Limits** (in memory; a restart resets them): 60 MCP requests a minute
per grant, 120 per user, one at a time per user and two overall (a
request waits up to 15 s for a slot), 10 s per tool call; 60 token or
revocation requests a minute and 10 registrations an hour overall; after
120 refused MCP requests a minute, further refusals are 429. Bodies: 256
KB for MCP, 16 KB for OAuth requests; 16 KB of headers; read timeout 10 s.

## Writes

Why: `../decisions.md`, "Assistants may write, when the user allows it".

**Scope.** `library:write` joins `library:read`. The consent page asks
whether the connection may only read (the default) or also make
changes, whatever the client requested, and the token response says
what was granted; the Settings form that makes a token asks the same.
The 401's `WWW-Authenticate` and the metadata list both scopes. A grant's
scope is fixed: to change it, the user reconnects (or makes a new token)
and revokes the old one. `tools/list` shows a read-only grant only the
read tools.

**Tools** (`internal/web/assist*.go`: they add works as Add does, through
the app's providers, matcher and refresher). A tool acting on an entry
finds it by id, or by title (and season number), and refuses an
ambiguous title, listing the candidates with the ids to retry with;
passes and actions are named by id. Companions and recommenders must be
people already in the library, by alias (which may be a group's) or
name, as `titles.Plain` folds them: accents don't count, and a hyphen is
a space ("jean luc" is "Jean-Luc", "jeanluc" isn't). A name nobody has is
refused with those there are, and one several could have with those. Each answers with what
it changed, in words, as an entry's history tells it, and the action's
id. Dates default to today in UTC (the server knows no time zone), but a
recommendation's to none.

| Tool | Does | Annotations |
| --- | --- | --- |
| `find_work` | searches the providers for works to add, marking those in the library | read-only, open world |
| `add_work` | adds a work by provider ID or link, to the backlog or not, with who recommended it and what they said; a work in the library returns its entry, its new recommenders added | idempotent, open world |
| `import_works` | up to 50 titles (type, year, creator, a link when known), as imports do: each is added as a custom entry with a match row, matched by the background job; sure matches are taken, doubtful ones wait in the review queue, as does a sure one that would merge into an entry the user has (`KeepApart`: Undo couldn't take that back); titles in the library are skipped; `dry_run` says what would happen | open world |
| `set_owned` | up to 200 games by title or entry ID, marked owned on one store (`platform` for a physical copy); a title several games share, or none in the library, is listed and left; it takes no store away and adds nothing to the library, but a `platform` replaces the console known; `dry_run` says what would happen | idempotent |
| `start_pass`, `finish_pass`, `edit_pass` | a pass's status, dates, score, notes and companions; `finish_pass` marks the pass in progress done (with no season named, whichever season's it is), or adds a done one; companions left out stay as they are | idempotent |
| `delete_pass` | deletes a pass | destructive |
| `take_off_backlog` | takes an entry off the backlog; it stays in the library | idempotent |
| `add_recommender` | who recommended an entry, with what they said and when, if told; one it has already stays as it is, note and date too | idempotent |
| `undo_action` | undoes an action of this connection's | destructive |

**Recording** (`store.Record`). A write tool's call runs in one
transaction, which every store method called with its context joins and
which first checks the connection is still live, so a revoke stops a
write that hasn't committed; it ends by inserting an `agent_actions` row: user, grant, tool, what it
acted on, and the first and last `change_log` IDs the transaction wrote.
A call that changed nothing leaves no row, nor one that only filled in
the catalog (`store.RecordAs`). Provider fetches happen before
the transaction, never inside it. Entry history marks the changes inside
an action's range with the connection's name. A write connection's row
in Settings → Assistant connections links its activity: its actions,
newest first, each with Undo (`store.UndoAction`): in one transaction,
entries the action added go to the Trash (their matching stops: kept
custom), entries it trashed come back, and `UndoChanges` runs over the
range for every other entry it touched. It's refused, as an entry's Undo
is, when the user changed those fields since, or a row the action added
(a pass), or logged anything on an entry it added or trashed and
restored it, or accepted a match that merged one or merged another
entry into one. `undo_action` does
the same for the connection's own actions, while the connection is
live; the rows its undo writes are kept on the action, so entry history
credits them to the connection too.
An ended connection keeps its page and Undo until the user deletes it.
After that, its changes are reversed by hand: what it added is deleted
from the entry (to the Trash), what it trashed is restored from the
Trash, and its edits are undone one by one from entries' history.
`agent_actions` isn't audited (it is a log) and isn't exported.

**Limits**, per grant, in memory like the read limits, on top of them (a
request's context ends 35 seconds after it arrives, its wait for a slot
included: a batch's calls past it don't start, and a write not yet
committing is rolled back (one whose commit has begun may still finish). Queueing the jobs `add_work` starts after its write (a cover, a
walk) can run up to 10 seconds past it; one queued late is still done,
and a retry finds the entry):
30 writes a minute and 500 a day; 10 provider lookups (`find_work`,
`add_work`) a minute and 200 a day; 50 imported titles a minute and 200
a day. The numbers and why: `providers.md`, "Assistants' budgets".

## Threat model

Without remote MCP, Butaca is reachable only on the tailnet. With it:
- **Anyone on the internet can reach** the public socket: Go's HTTP
  server, the OAuth routes and `/mcp`, with the limits above.
  Registration is capped and limited to the allowed and loopback
  callbacks; a refused callback is logged, to find a new assistant's.
  `*.ts.net` certificates are in Certificate Transparency logs, so the
  name will be found and scanned; Funnel adds no filtering of its own.
- **A bearer token reads its user's whole library**: names of friends,
  notes, history. Hence the short access tokens, rotation, the read-only
  scope, revocation, and tokens never logged (requests log method, path
  and status only). A connection or token without an end, once leaked,
  works until revoked: the user picks that risk, and Settings shows when
  each was last seen to spot one in use that shouldn't be.
- **Identity headers mean nothing** on the public socket: it
  authenticates by token only (tested).
- **Consent phishing.** Anyone can register a client with an allowed
  hosted callback and get a user on the tailnet to open its consent link;
  if they allow it, the attacker's account at that assistant gets the
  connection. The consent page's warning is the defense, as with any
  OAuth provider, and each callback allowed widens it. Loopback callbacks
  don't: their code goes to the device the user consented on. A write
  connection gets the attacker the writes too; the consent page says
  so when it asks.
- **Prompt injection through data.** Titles and descriptions from
  providers, and imported notes, reach the model; a conversation with
  other connectors or web access could be steered to send library data
  elsewhere. Read-only connections cap the harm; we accept the rest.
- **Prompt injection with writes.** The same text could steer a write
  connection to change or drop entries, or to write notes that steer the
  next conversation. In the library, writes reach only what Undo
  reverses, one entry or list at a time (no tool acts on the whole
  library), under their own limits; each is listed under its connection
  with an Undo. The matching and refreshes they start or queue
  (`import_works` queues every pending match of the user's) aren't part
  of the action: the catalog data they bring and the merges of sure
  matches stay, as after an Add or an import. The
  read-only default leaves the risk to those who pick it.
- **The assistant's vendor sees the results**, as it does when an agent
  on the server runs `butaca mcp`; the reasoning in `decisions.md`, "TMDB's
  AI clause needs no special handling", applies here too.
- **Denial of service**: a read-only connection can't corrupt
  anything, and a write connection's changes are undone from Settings; the global concurrency limit keeps the app responsive. A
  flood of token requests can delay refreshes (the limit is global, since
  behind Funnel and a Unix socket there is no client address to key on).

## Known limits

- Write tools are idempotent by state, not by request: a retry changes
  nothing while the entry is as the first call left it. A retry after a
  lost reply, once the user has changed that entry's passes meanwhile,
  can act again (Undo takes it back). Request keys would close that.

- Remote MCP is on or off for the whole deployment: every allowed login
  can connect. Turned off, Settings still lists what each user had
  connected, with its activity, Undo, Revoke and Delete, but offers no
  address or new tokens.
- **Not restricted to any vendor's addresses**: users may connect any MCP
  client, self-hosted ones included. The OAuth flow, the
  tailnet-only consent and the rate limits are the protection. The limits
  are global, not per client (`kit/remote/remote.go`).
- A refresh token retried after a lost response counts as reuse and ends
  the grant; reconnecting takes one tap on the tailnet.
