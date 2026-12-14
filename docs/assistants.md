# AI assistants and SQL

Butaca provides 3 ways for AI assistants to query with your library:

1. `butaca sql` for queries by hand on the machine running Butaca
1. `butaca mcp` for MCP queries on the machine running Butaca
1. (Optional) Remote MCP for assistants on other devices

[schema.md](schema.md) describes the tables and views available.

## `butaca sql`

```sh
docker exec butaca butaca sql "SELECT * FROM v_library"
```

Limitations:

- One statement per call
- Opens the database in read-only mode
- Only allows read-only statements to run (SQLite's judgement)

## `butaca mcp`

A local [Model Context Protocol](https://modelcontextprotocol.io) (MCP) server.
Effectively works the same way as `butaca sql` as far as the limitations go.

For example, to register it on Claude Code:

```bash
claude mcp add butaca -- docker exec --interactive butaca butaca mcp
```

or in a project's `.mcp.json`:

```json
{
  "mcpServers": {
    "butaca": {"command": "docker", "args": ["exec", "--interactive", "butaca", "butaca", "mcp"]}
  }
}
```

To filter down to one user, add `-login <login>`.
To read a snapshot instead, add `-db <snapshot>`.

| Tool | Answers |
| --- | --- |
| `search_library` | search entries by their attributes |
| `entry` | pull up an entry's information |
| `year_summary` | stats for a year |
| `person` | recommendations and shared entries |
| `backlog` | backlog in priority order |
| `schema` | `docs/schema.md`, for writing SQL |
| `query` | equivalent to `butaca sql` |

## Remote MCP

Off unless `BUTACA_MCP_ADDR` is set, see [Self-hosting](self-hosting.md).

Once the MCP sidecar is running,
go to your Butaca's Settings page and follow the instructions under **Assistant Connections**.
Note that the device that registers the assistant must be on the tailnet.

### Assistants supported

This functionality is only tested/maintained via Claude (mobile and desktop),
but the MCP server is written and configured to allow a wide range of assistants.
MCP clients that use OAuth+DCR or bearer tokens are expected to work.

Functionality is the same as `butaca mcp`,
except both `schema` and `query` are unavailable (not filtered by user).

#### Read only, or read and change

Connecting (or making a token) asks for **Access**: *Read only*, the
default, or *Read and change*. A connection allowed to change the
library also gets these tools:

| Tool | Does |
| --- | --- |
| `find_work` | searches the providers for works to add |
| `add_work` | adds a work by link, or by source and id, to the backlog unless told not to |
| `import_works` | adds up to 50 titles at once and matches them in the background; doubtful ones wait in Review matches |
| `start_pass`, `finish_pass`, `edit_pass`, `delete_pass` | log starting or finishing something, change or delete a pass; companions must already be people in Butaca |
| `drop_from_backlog` | takes an entry off the backlog (to the Trash if never started) |
| `undo_action` | undoes one of the connection's own actions |

Everything such a connection does is listed under it in Settings
(**Activity**), each action with Undo, and an entry's history names the
assistant that made a change. To change a connection's access, connect
again and revoke the old one.

#### OAuth with DCR

If the MCP client uses OAuth+DCR and their callback URI is not a localhost/loopback,
their callback URI will need to be added to `BUTACA_MCP_REDIRECT_URIS` (see [Self-hosting](self-hosting.md)).

##### Known callback URIs 

| Assistant | Callback |
| --- | --- |
| Claude | `https://claude.ai/api/mcp/auth_callback` |
| ChatGPT | `https://chatgpt.com/connector_platform_oauth_redirect` |
| Antigravity | `https://antigravity.google/oauth-callback` |

The Gemini app is not supported, as it requires wildcard callbacks.

#### Tokens

Some clients/scripts ask for a bearer token instead.
In that case, generate a token via Butaca's Settings page,
and give it to them.
