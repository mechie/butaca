package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/docs"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/kit/mcp"
	"github.com/ncruces/go-sqlite3"
)

// Library is one user's library, read through a connection from
// db.OpenReadOnly. Its task tools only ever return that user's rows; the
// query tool runs any read-only SQL on the whole file, like `butaca sql`.
type Library struct {
	DB   *sql.DB
	User User
	// IDs, when set, turns the IDs the tools show and take into opaque
	// ones (internal/pid), as remote MCP does: sequential ones would say
	// how much other users add. nil: plain row IDs, matching what query
	// returns (local MCP).
	IDs *pid.Codec
}

// shown is how the tools write row ID id (as text, from rows).
func (l *Library) shown(id string) string {
	n, err := strconv.ParseInt(id, 10, 64)
	if l.IDs == nil || err != nil {
		return id
	}
	return l.IDs.Encode(n)
}

// idArg reads an ID the caller got from a tool: a number or a string.
func (l *Library) idArg(raw json.RawMessage) (int64, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		s = string(raw)
	}
	if l.IDs != nil {
		if id, ok := l.IDs.Decode(s); ok {
			return id, nil
		}
	} else if id, err := strconv.ParseInt(s, 10, 64); err == nil && id > 0 {
		return id, nil
	}
	return 0, errors.New("no such entry id; use one from another tool")
}

// User is the person whose library the tools read.
type User struct {
	ID          int64
	DisplayName string
	// Lang is the user's language setting (users.locale): titles show
	// in it where a provider gave one. "" (follow the browser) means the
	// default, as there is no browser here.
	Lang string
}

// title is the SQL for the title v_library row l shows: its title in
// the user's language if there is one, else the canonical one. The
// language is i18n's own string, never the caller's, so it is safe in
// SQL.
func (l *Library) title() string {
	lang := i18n.LangFrom(i18n.WithLang(context.Background(), l.User.Lang))
	if lang == i18n.Default {
		return "l.title"
	}
	return "coalesce(l.titles ->> '$." + lang + "', l.title)"
}

// titleHolds finds a search in any of row l's titles (canonical,
// original, or another language's), in whatever language the user types.
// It takes the search three times. fn is how (db.Functions): holds for a
// list; same_but_case, same_title and then holds_phrase to look one entry
// up.
func titleHolds(fn string) string {
	return `(` + fn + `(l.title, ?) OR ` + fn + `(l.original_title, ?)
	OR EXISTS (SELECT 1 FROM json_each(l.titles) WHERE ` + fn + `(value, ?)))`
}

// FindUser returns the user with this login (users.auth_subject), or with
// no login the only user, if there is exactly one.
func FindUser(ctx context.Context, d *sql.DB, login string) (User, error) {
	var u User
	if login != "" {
		err := d.QueryRowContext(ctx, `SELECT id, display_name, coalesce(locale, '') FROM users WHERE auth_subject = ?`, login).Scan(&u.ID, &u.DisplayName, &u.Lang)
		if errors.Is(err, sql.ErrNoRows) {
			return u, fmt.Errorf("no user with login %q", login)
		}
		return u, err
	}
	rows, err := d.QueryContext(ctx, `SELECT id, display_name, coalesce(locale, '') FROM users ORDER BY id LIMIT 2`)
	if err != nil {
		return u, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		if err := rows.Scan(&u.ID, &u.DisplayName, &u.Lang); err != nil {
			return u, err
		}
		n++
	}
	if err := rows.Err(); err != nil {
		return u, err
	}
	switch n {
	case 0:
		return u, errors.New("the database has no users yet")
	case 1:
		return u, nil
	}
	return User{}, errors.New("the database has several users: pass -login")
}

// Limits on what the tools return, to keep answers small.
const (
	defaultListRows = 50
	maxListRows     = 500
	defaultSQLRows  = 100
	maxSQLRows      = 1000
	maxSQLCell      = 2000      // runes per cell in query results
	maxNotes        = 4000      // runes of a pass's notes in entry
	maxOutput       = 100 << 10 // bytes of one query result
)

var (
	workTypes  = []string{"movie", "show", "book", "comic", "game", "podcast", "live_event", "board_game", "other"}
	statuses   = []string{"in_progress", "paused", "done", "dropped", "none"}
	searchSort = []string{"score", "title", "recent", "added", "length"}
)

func (l *Library) NewServer(version string) *mcp.Server {
	return &mcp.Server{
		Name: "butaca", Title: "Butaca", Version: version,
		Instructions: l.instructions(),
		Tools:        l.Tools(),
		Resources: []mcp.Resource{{
			URI: "butaca://docs/schema.md", Name: "schema.md", Title: "Butaca schema",
			Description: "The database's tables and views in plain words, with example queries.",
			MIMEType:    "text/markdown", Text: docs.Schema,
		}},
	}
}

// RemoteTools are the tools offered over the remote endpoint: the task
// tools, each scoped to the library's user. Not query, which reads the
// whole file, nor schema, which only serves query.
var RemoteTools = []string{"search_library", "entry", "year_summary", "person", "backlog"}

// NewRemoteServer returns an MCP server offering only RemoteTools, with no
// resources, for the remote endpoint, followed by writes: the write
// tools of a connection the user allowed to change the library.
func (l *Library) NewRemoteServer(version string, writes []mcp.Tool) *mcp.Server {
	tools := slices.DeleteFunc(l.Tools(), func(t mcp.Tool) bool { return !slices.Contains(RemoteTools, t.Name) })
	access, more := "read-only", ""
	if len(writes) > 0 {
		access = "which this connection may also change"
		more = `
find_work looks works up at providers, to add one; it changes nothing. The other tools change it, each in one step the user can undo: a call that changed something answers with what and its action id (undo_action takes it back), one that changed nothing says so.
Act only on what the user asked for. A tool that can't tell which entry, pass or person is meant lists the candidates: ask the user rather than guess.`
	}
	srv := &mcp.Server{
		Name: "butaca", Title: "Butaca", Version: version,
		Instructions: fmt.Sprintf(`Butaca is %s's personal record of what they watched, read, played and listened to, %s.
search_library, entry, year_summary, person and backlog answer questions about it; each reads only this user's library.%s
Scores are 1-10. Dates are fuzzy: YYYY, YYYY-MM or YYYY-MM-DD. "dropped" means the user gave up.`, l.User.DisplayName, access, more),
		Tools: append(tools, writes...),
	}
	// The database's own errors say nothing an assistant can act on, and
	// the server's log only that a call failed.
	for i, t := range srv.Tools {
		srv.Tools[i].Call = func(ctx context.Context, args json.RawMessage) (string, error) {
			out, err := t.Call(ctx, args)
			var broken *sqlite3.Error
			if errors.As(err, &broken) && ctx.Err() == nil {
				srv.Log.Error("mcp tool", "tool", t.Name, "err", err)
				return "", errors.New("something broke in Butaca; its log says what")
			}
			return out, err
		}
	}
	return srv
}

func (l *Library) instructions() string {
	return fmt.Sprintf(`Butaca is %s's personal record of what they watched, read, played and listened to, read-only.
Prefer the task tools: search_library, entry, year_summary, person and backlog answer most questions in one call.
For anything else, read schema once, then use query (SQL against the v_* views, with user_id = %d).
Scores are 1-10. Dates are fuzzy: YYYY, YYYY-MM or YYYY-MM-DD. "dropped" means the user gave up.`, l.User.DisplayName, l.User.ID)
}

func (l *Library) Tools() []mcp.Tool {
	typeProp := map[string]any{"type": "string", "enum": workTypes, "description": "Work type. A show's seasons belong to the show's entry."}
	return []mcp.Tool{
		{
			Name:  "search_library",
			Title: "Search the library",
			Description: "Find entries in the library by title, type, status, year, score, tag, backlog or the stores a game is owned on. " +
				"Returns one line per entry: entry id, title, type, release year, status, score, the years it was consumed in, whether it's in the backlog, and minutes (a film's runtime; a show's aired episodes in all; empty when unknown), and the stores a game is owned on. " +
				"year means consumed in that year (started, finished, in progress, or logged activity). status none = never started.",
			InputSchema: mcp.Schema(map[string]any{
				"title":       map[string]any{"type": "string", "description": "Words from any one of its titles (as shown, original, or in another language), in any order; case and the accents on Latin letters don't matter."},
				"type":        typeProp,
				"status":      map[string]any{"type": "string", "enum": statuses, "description": "Latest status; none = no passes."},
				"year":        map[string]any{"type": "integer", "description": "Consumed in this year."},
				"min_score":   map[string]any{"type": "integer", "minimum": 1, "maximum": 10},
				"tag":         map[string]any{"type": "string"},
				"in_backlog":  map[string]any{"type": "boolean"},
				"owned_on":    ownedProp,
				"max_minutes": map[string]any{"type": "integer", "minimum": 1, "description": "Only films and shows this long or shorter (a show's aired episodes in all; for what fits in an evening, ask backlog)."},
				"sort":        map[string]any{"type": "string", "enum": searchSort, "description": "score (default, best first), title, recent (last consumed first), added (newest first), length (shortest first, unknown last)."},
				"limit":       map[string]any{"type": "integer", "minimum": 1, "maximum": maxListRows, "description": fmt.Sprintf("Default %d.", defaultListRows)},
			}),
			Call: l.searchLibrary,
		},
		{
			Name:  "entry",
			Title: "One entry in detail",
			Description: "Everything about one library entry: status, score, notes, tags, who recommended it, collections, the stores a game is owned on, its length (a film's runtime; a show's episodes and minutes aired, per season), " +
				"and each pass (each time it was consumed: dates, score (\"no score\": the user chose to give none; empty: not rated yet), companions, format, service (the store or launcher), platform (the device), hours, venue, notes). " +
				"Give id (from another tool) or title; an ambiguous title lists the matches.",
			InputSchema: mcp.Schema(map[string]any{
				"id":    map[string]any{"type": "string", "description": "Entry id, as another tool showed it."},
				"title": map[string]any{"type": "string", "description": "Exact title, or part of it; case and the accents on Latin letters don't matter."},
			}),
			Call: l.entry,
		},
		{
			Name:  "year_summary",
			Title: "A year in review",
			Description: "What was consumed in a year: counts, status and average score per type, then each entry with its status, its score in that year " +
				"(the mean of that year's scored passes, per season for shows), finish date in that year and its place in the user's ranking for that year (rank column; empty if unranked). " +
				"Also the time spent on films and shows finished that year: each done pass's runtime (a season's aired episodes, rewatches again), " +
				"and the pages of books finished that year where the page count is known (rereads again).",
			InputSchema: mcp.Schema(map[string]any{
				"year": map[string]any{"type": "integer"},
				"type": typeProp,
			}, "year"),
			Call: l.yearSummary,
		},
		{
			Name:  "person",
			Title: "A person's recommendations and shared passes",
			Description: "What a person recommended (with the user's scores and their average) and what the user watched, read or played with them (and in which years). " +
				"name matches a person's name or alias, or part of one; case and the accents on Latin letters don't matter; an alias can name a group. Unknown names list the people known.",
			InputSchema: mcp.Schema(map[string]any{
				"name": map[string]any{"type": "string"},
				"type": typeProp,
				"year": map[string]any{"type": "integer", "description": "Only shared passes in this year."},
			}, "name"),
			Call: l.person,
		},
		{
			Name:        "backlog",
			Title:       "The backlog",
			Description: "The backlog (want to watch, read or play) in the user's priority order, top first, with who recommended each and how long one sitting of each takes (minutes: a film's runtime, a show's usual episode, a board game's playing time; empty when unknown), and the stores each game is owned on.",
			InputSchema: mcp.Schema(map[string]any{
				"type":        typeProp,
				"max_minutes": map[string]any{"type": "integer", "minimum": 1, "description": "Only what fits in this long at a sitting: films, shows whose episodes do, and board games, those that are out."},
				"owned_on":    ownedProp,
				"limit":       map[string]any{"type": "integer", "minimum": 1, "maximum": maxListRows, "description": fmt.Sprintf("Default %d.", defaultListRows)},
			}),
			Call: l.backlog,
		},
		{
			Name:  "schema",
			Title: "Database schema guide",
			Description: "The database's tables and views in plain words, its conventions (fuzzy dates, soft delete, year membership) and worked SQL examples. " +
				"Read it before writing SQL for query.",
			InputSchema: mcp.Schema(nil),
			Call:        l.schema,
		},
		{
			Name:  "query",
			Title: "Run read-only SQL",
			Description: fmt.Sprintf("Run one read-only SQLite statement and get a tab-separated table. Use it when the task tools can't answer. "+
				"Read schema first. Filter by user_id = %d and prefer the v_* views (they skip deleted rows). "+
				"Writes, ATTACH and setting pragmas are refused. Long cells are cut; at most %d rows.", l.User.ID, maxSQLRows),
			InputSchema: mcp.Schema(map[string]any{
				"sql":   map[string]any{"type": "string"},
				"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": maxSQLRows, "description": fmt.Sprintf("Rows to return; default %d.", defaultSQLRows)},
			}, "sql"),
			Call: l.query,
		},
	}
}

func checkEnum(name, v string, allowed []string) error {
	if v != "" && !slices.Contains(allowed, v) {
		return fmt.Errorf("%s must be one of %s", name, strings.Join(allowed, ", "))
	}
	return nil
}

func listLimit(n int) (int, error) {
	switch {
	case n == 0:
		return defaultListRows, nil
	case n < 0 || n > maxListRows:
		return 0, fmt.Errorf("limit must be between 1 and %d", maxListRows)
	}
	return n, nil
}
