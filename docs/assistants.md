# AI assistants and SQL

Three read-only ways into your library: `butaca sql` for queries by
hand, `butaca mcp` for an AI agent on the server, and remote MCP for
assistants on your phone or computer, such as Claude or ChatGPT.
[schema.md](schema.md) describes the tables and views.

## `butaca sql`

```bash
docker exec butaca butaca sql "SELECT * FROM v_library"
```

It runs one statement per call. It opens the database with `mode=ro` and
`query_only`, sets `SQLITE_LIMIT_ATTACHED` to 0, installs an authorizer
that allows only reads, functions and read-only pragmas, and refuses any
statement SQLite doesn't consider read-only (such as `VACUUM INTO`, which
would write a new file).

## `butaca mcp`

A read-only [Model Context Protocol](https://modelcontextprotocol.io)
server on stdin and stdout, for an MCP client on the server itself, such
as Claude Code or Codex. It opens the database the same way as
`butaca sql`, so it can't write, attach other files or change settings,
and it opens no port. To register it with Claude Code, for example:

```bash
claude mcp add butaca -- docker exec -i butaca butaca mcp
```

or in a project's `.mcp.json`:

```json
{
  "mcpServers": {
    "butaca": {"command": "docker", "args": ["exec", "-i", "butaca", "butaca", "mcp"]}
  }
}
```

With several users, add `-login <login>`. To read a snapshot instead,
run `butaca mcp -db <snapshot>`.

| Tool | Answers |
| --- | --- |
| `search_library` | entries by title, type, status, year, score, tag or backlog |
| `entry` | one entry in full: passes, companions, notes, recommenders, collections |
| `year_summary` | a year by type: counts, average scores, the year's ranking |
| `person` | what someone recommended (with the average score) and what you shared with them |
| `backlog` | the backlog in priority order |
| `schema` | `docs/schema.md`, for writing SQL |
| `query` | one read-only SQL statement (100 rows by default, at most 1000; 10 s) |

Titles come in the user's language (Settings → Language) where TMDB has
one, and a title in any language finds an entry. Every tool but `query`
returns only the `-login` user's rows; `query` reads the whole file, as
`butaca sql` does. Output is tab-separated text in a stable order, and
logs go to stderr.

## Assistants on the phone: remote MCP

Off unless `BUTACA_MCP_ADDR` is set; [self-hosting.md](self-hosting.md#remote-mcp-optional)
has the setup, and [research/mcp.md](research/mcp.md) the design, threat
model, token lifetimes and rate limits.

- **Connecting**: add the URL shown in Butaca's Settings,
  `https://<mcp node>.<tailnet>.ts.net/mcp`, to the assistant as a remote
  MCP server (often called a custom connector). The assistant opens
  Butaca's consent page, which is on the tailnet, so the device must be
  on it too. Choose how long the connection lasts and allow it; it then
  appears in Butaca under Settings → Assistant connections, where you can
  revoke it.
- **Which assistants**: any MCP client that signs in with OAuth and
  Dynamic Client Registration, once its callback is allowed. CLI agents
  (Codex CLI, Kimi CLI and others) use loopback callbacks, which are
  always allowed. Hosted assistants call from their vendor's cloud and
  need their callback in `BUTACA_MCP_REDIRECT_URIS`. Each callback you add
  lets anyone with an account at that assistant try to get one of your
  users to approve a connection for them, so add only the ones your users
  need:

  | Assistant | Callback |
  | --- | --- |
  | Claude (add it on the web; every Claude app then has it) | `https://claude.ai/api/mcp/auth_callback` (the default) |
  | ChatGPT (developer mode, on the web) | `https://chatgpt.com/connector_platform_oauth_redirect` |
  | Antigravity | `https://antigravity.google/oauth-callback` |
  | Others (Grok, Le Chat, …) | not published: Butaca logs the callback a refused registration asked for |

  The Gemini app can't connect, because it needs wildcard callbacks.
- **Tokens**: some clients take a pasted bearer token instead of signing
  in (the OpenAI, xAI and Gemini APIs, your own scripts). Settings →
  Assistant connections → New token makes one, shown only once. It reads
  what a connection reads; send it as `Authorization: Bearer <token>` to
  the same URL.
- **Who can connect**: logins in both `BUTACA_MCP_LOGINS` and
  `BUTACA_ALLOWED_LOGINS`. Each connection reads only its own user's
  library. Removing a login from either list ends its connections the
  next time they're used.
- **Tools**: the ones above except `query` and `schema`, which read
  every user's rows.
- **Expiry**: each connection or token lasts as long as its user chose
  when making it: 30 days, 90 days, a year, or until revoked. Going
  unused doesn't end it; Settings shows when each was last used.
- **For the server's operator**: `butaca mcp grants` lists every user's
  connections and tokens, and `butaca mcp revoke ID` ends one.
