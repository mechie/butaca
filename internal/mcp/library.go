package mcp

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mechie/butaca/docs"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/pid"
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

// titleLike matches part of any of row l's titles (canonical, original,
// or another language's), in whatever language the user types.
// It takes the pattern three times.
const titleLike = `(l.title LIKE ? ESCAPE '\' OR l.original_title LIKE ? ESCAPE '\'
	OR EXISTS (SELECT 1 FROM json_each(l.titles) WHERE value LIKE ? ESCAPE '\'))`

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
	searchSort = []string{"score", "title", "recent", "added"}
)

func (l *Library) NewServer(version string) *Server {
	return &Server{
		Name: "butaca", Title: "Butaca", Version: version,
		Instructions: l.instructions(),
		Tools:        l.Tools(),
		Resources: []Resource{{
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
// resources, for the remote endpoint.
func (l *Library) NewRemoteServer(version string) *Server {
	tools := slices.DeleteFunc(l.Tools(), func(t Tool) bool { return !slices.Contains(RemoteTools, t.Name) })
	return &Server{
		Name: "butaca", Title: "Butaca", Version: version,
		Instructions: fmt.Sprintf(`Butaca is %s's personal record of what they watched, read, played and listened to, read-only.
search_library, entry, year_summary, person and backlog answer questions about it; each reads only this user's library.
Scores are 1-10. Dates are fuzzy: YYYY, YYYY-MM or YYYY-MM-DD. "dropped" means the user gave up.`, l.User.DisplayName),
		Tools: tools,
	}
}

func (l *Library) instructions() string {
	return fmt.Sprintf(`Butaca is %s's personal record of what they watched, read, played and listened to, read-only.
Prefer the task tools: search_library, entry, year_summary, person and backlog answer most questions in one call.
For anything else, read schema once, then use query (SQL against the v_* views, with user_id = %d).
Scores are 1-10. Dates are fuzzy: YYYY, YYYY-MM or YYYY-MM-DD. "dropped" means the user gave up.`, l.User.DisplayName, l.User.ID)
}

func (l *Library) Tools() []Tool {
	typeProp := map[string]any{"type": "string", "enum": workTypes, "description": "Work type. A show's seasons belong to the show's entry."}
	return []Tool{
		{
			Name:  "search_library",
			Title: "Search the library",
			Description: "Find entries in the library by title, type, status, year, score, tag or backlog. " +
				"Returns one line per entry: entry id, title, type, release year, status, score, the years it was consumed in, and whether it's in the backlog. " +
				"year means consumed in that year (started, finished, in progress, or logged activity). status none = never started.",
			InputSchema: object(map[string]any{
				"title":      map[string]any{"type": "string", "description": "Part of any of its titles (as shown, original, or in another language), case-insensitive."},
				"type":       typeProp,
				"status":     map[string]any{"type": "string", "enum": statuses, "description": "Latest status; none = no passes."},
				"year":       map[string]any{"type": "integer", "description": "Consumed in this year."},
				"min_score":  map[string]any{"type": "integer", "minimum": 1, "maximum": 10},
				"tag":        map[string]any{"type": "string"},
				"in_backlog": map[string]any{"type": "boolean"},
				"sort":       map[string]any{"type": "string", "enum": searchSort, "description": "score (default, best first), title, recent (last consumed first), added (newest first)."},
				"limit":      map[string]any{"type": "integer", "minimum": 1, "maximum": maxListRows, "description": fmt.Sprintf("Default %d.", defaultListRows)},
			}),
			Call: l.searchLibrary,
		},
		{
			Name:  "entry",
			Title: "One entry in detail",
			Description: "Everything about one library entry: status, score, notes, tags, who recommended it, collections, " +
				"and each pass (each time it was consumed: dates, score, companions, format, platform, hours, venue, notes). " +
				"Give id (from another tool) or title; an ambiguous title lists the matches.",
			InputSchema: object(map[string]any{
				"id":    map[string]any{"type": "string", "description": "Entry id, as another tool showed it."},
				"title": map[string]any{"type": "string", "description": "Exact title, or part of it."},
			}),
			Call: l.entry,
		},
		{
			Name:  "year_summary",
			Title: "A year in review",
			Description: "What was consumed in a year: counts, status and average score per type, then each entry with its status, its score in that year " +
				"(the mean of that year's scored passes, per season for shows), finish date in that year and its place in the user's ranking for that year (rank column; empty if unranked).",
			InputSchema: object(map[string]any{
				"year": map[string]any{"type": "integer"},
				"type": typeProp,
			}, "year"),
			Call: l.yearSummary,
		},
		{
			Name:  "person",
			Title: "A person's recommendations and shared passes",
			Description: "What a person recommended (with the user's scores and their average) and what the user watched, read or played with them (and in which years). " +
				"name matches a person's name or alias, case-insensitive; an alias can name a group. Unknown names list the people known.",
			InputSchema: object(map[string]any{
				"name": map[string]any{"type": "string"},
				"type": typeProp,
				"year": map[string]any{"type": "integer", "description": "Only shared passes in this year."},
			}, "name"),
			Call: l.person,
		},
		{
			Name:        "backlog",
			Title:       "The backlog",
			Description: "The backlog (want to watch, read or play) in the user's priority order, top first, with who recommended each.",
			InputSchema: object(map[string]any{
				"type":  typeProp,
				"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": maxListRows, "description": fmt.Sprintf("Default %d.", defaultListRows)},
			}),
			Call: l.backlog,
		},
		{
			Name:  "schema",
			Title: "Database schema guide",
			Description: "The database's tables and views in plain words, its conventions (fuzzy dates, soft delete, year membership) and worked SQL examples. " +
				"Read it before writing SQL for query.",
			InputSchema: object(nil),
			Call:        l.schema,
		},
		{
			Name:  "query",
			Title: "Run read-only SQL",
			Description: fmt.Sprintf("Run one read-only SQLite statement and get a tab-separated table. Use it when the task tools can't answer. "+
				"Read schema first. Filter by user_id = %d and prefer the v_* views (they skip deleted rows). "+
				"Writes, ATTACH and setting pragmas are refused. Long cells are cut; at most %d rows.", l.User.ID, maxSQLRows),
			InputSchema: object(map[string]any{
				"sql":   map[string]any{"type": "string"},
				"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": maxSQLRows, "description": fmt.Sprintf("Rows to return; default %d.", defaultSQLRows)},
			}, "sql"),
			Call: l.query,
		},
	}
}

func object(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

// decodeArgs reads a tool's arguments, refusing unknown ones so a typo
// isn't silently ignored.
func decodeArgs(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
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

// likePattern matches s anywhere, with LIKE's wildcards escaped (use
// ESCAPE '\').
func likePattern(s string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(s) + "%"
}

// eachRow runs a query and calls fn with each row's values as text, ""
// for NULL.
func eachRow(ctx context.Context, d *sql.DB, q string, args []any, fn func(cols, row []string) error) error {
	rs, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rs.Close()
	cols, err := rs.Columns()
	if err != nil {
		return err
	}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	row := make([]string, len(cols))
	for rs.Next() {
		if err := rs.Scan(ptrs...); err != nil {
			return err
		}
		for i, v := range vals {
			switch v := v.(type) {
			case nil:
				row[i] = ""
			case []byte:
				row[i] = string(v)
			case string:
				row[i] = v
			default:
				row[i] = db.CellText(v)
			}
		}
		if err := fn(cols, row); err != nil {
			return err
		}
	}
	return rs.Err()
}

// scan runs a query and reads each row into a T, a struct of string
// fields named after the columns (EntryID for entry_id). A column
// without a field, or a field without a column, is an error, so a
// changed SELECT can't mislabel what a tool shows.
func scan[T any](ctx context.Context, d *sql.DB, q string, args ...any) ([]T, error) {
	typ := reflect.TypeFor[T]()
	var out []T
	var fields []int
	err := eachRow(ctx, d, q, args, func(cols, row []string) error {
		if fields == nil {
			if len(cols) != typ.NumField() {
				return fmt.Errorf("%s has %d fields for %d columns", typ, typ.NumField(), len(cols))
			}
			for _, c := range cols {
				f, ok := typ.FieldByNameFunc(func(name string) bool {
					return strings.EqualFold(name, strings.ReplaceAll(c, "_", ""))
				})
				if !ok || slices.Contains(fields, f.Index[0]) {
					return fmt.Errorf("%s has no field for column %s", typ, c)
				}
				fields = append(fields, f.Index[0])
			}
		}
		var r T
		v := reflect.ValueOf(&r).Elem()
		for i, s := range row {
			v.Field(fields[i]).SetString(s)
		}
		out = append(out, r)
		return nil
	})
	return out, err
}

// column runs a one-column query and returns its values.
func column(ctx context.Context, d *sql.DB, q string, args ...any) ([]string, error) {
	var out []string
	err := eachRow(ctx, d, q, args, func(_, row []string) error {
		out = append(out, row[0])
		return nil
	})
	return out, err
}

// table writes rows as tab-separated lines under a header, with newlines
// and tabs in values escaped so each row stays on one line.
func table(b *strings.Builder, header []string, rows [][]string) {
	b.WriteString(strings.Join(header, "\t"))
	b.WriteByte('\n')
	for _, r := range rows {
		for i, v := range r {
			if i > 0 {
				b.WriteByte('\t')
			}
			b.WriteString(db.CellText(v))
		}
		b.WriteByte('\n')
	}
}

// cut shortens s to at most n runes, saying how much was left out.
func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + fmt.Sprintf("…[+%d chars]", len(r)-n)
}

func span(first, last string) string {
	if first == "" || first == last {
		return first
	}
	return first + "-" + last
}

func status(s, ongoing string) string {
	if s == "" {
		s = "none"
	}
	if ongoing == "1" {
		s += " (ongoing)"
	}
	return s
}

func (l *Library) searchLibrary(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		Title     string `json:"title"`
		Type      string `json:"type"`
		Status    string `json:"status"`
		Year      int    `json:"year"`
		MinScore  int    `json:"min_score"`
		Tag       string `json:"tag"`
		InBacklog *bool  `json:"in_backlog"`
		Sort      string `json:"sort"`
		Limit     int    `json:"limit"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return "", err
	}
	limit, err := listLimit(a.Limit)
	if err != nil {
		return "", err
	}
	if err := errors.Join(checkEnum("type", a.Type, workTypes), checkEnum("status", a.Status, statuses),
		checkEnum("sort", a.Sort, searchSort)); err != nil {
		return "", err
	}
	where := []string{"l.user_id = ?"}
	args := []any{l.User.ID}
	add := func(cond string, v ...any) {
		where = append(where, cond)
		args = append(args, v...)
	}
	if t := strings.TrimSpace(a.Title); t != "" {
		p := likePattern(t)
		add(titleLike, p, p, p)
	}
	if a.Type != "" {
		add("l.type = ?", a.Type)
	}
	switch a.Status {
	case "":
	case "none":
		add("l.status IS NULL")
	default:
		add("l.status = ?", a.Status)
	}
	if a.Year != 0 {
		add("l.entry_id IN (SELECT entry_id FROM v_entry_years WHERE year = ?)", a.Year)
	}
	if a.MinScore != 0 {
		add("l.score >= ?", a.MinScore)
	}
	if a.Tag != "" {
		add(`EXISTS (SELECT 1 FROM entry_tags et JOIN tags t ON t.id = et.tag_id
			WHERE et.entry_id = l.entry_id AND t.deleted_at IS NULL AND t.user_id = l.user_id AND t.name = ?)`, a.Tag)
	}
	if a.InBacklog != nil {
		add("l.in_backlog = ?", *a.InBacklog)
	}
	order := "l.score DESC NULLS LAST, " + l.title() + " COLLATE NOCASE, l.entry_id"
	switch a.Sort {
	case "title":
		order = l.title() + " COLLATE NOCASE, l.entry_id"
	case "recent":
		order = "l.last_year DESC NULLS LAST, l.last_finished DESC NULLS LAST, " + l.title() + " COLLATE NOCASE, l.entry_id"
	case "added":
		order = "l.added_at DESC, l.entry_id DESC"
	}
	type row struct {
		EntryID, Title, Type, ReleaseYear, Status, Ongoing, Score string
		FirstYear, LastYear, InBacklog, Total                     string
	}
	rows, err := scan[row](ctx, l.DB, `
		SELECT l.entry_id, `+l.title()+` AS title, l.type, l.release_year, l.status, l.ongoing, l.score,
		       l.first_year, l.last_year, l.in_backlog, count(*) OVER () AS total
		FROM v_library l
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY `+order+`
		LIMIT ?`, append(args, limit)...)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "No entries match.", nil
	}
	out := make([][]string, len(rows))
	for i, r := range rows {
		backlog := ""
		if r.InBacklog == "1" {
			backlog = "yes"
		}
		out[i] = []string{l.shown(r.EntryID), r.Title, r.Type, r.ReleaseYear, status(r.Status, r.Ongoing), r.Score, span(r.FirstYear, r.LastYear), backlog}
	}
	var b strings.Builder
	table(&b, []string{"entry", "title", "type", "released", "status", "score", "consumed", "backlog"}, out)
	footer(&b, len(rows), rows[0].Total, "entries")
	return b.String(), nil
}

// footer says how many rows were shown out of how many.
func footer(b *strings.Builder, shown int, total, noun string) {
	if strconv.Itoa(shown) == total {
		fmt.Fprintf(b, "%s %s.\n", total, noun)
		return
	}
	fmt.Fprintf(b, "First %d of %s %s; narrow the filters or raise limit.\n", shown, total, noun)
}

func (l *Library) entry(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		ID    json.RawMessage `json:"id"`
		Title string          `json:"title"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return "", err
	}
	var entryID int64
	if len(a.ID) > 0 && string(a.ID) != "null" {
		var err error
		if entryID, err = l.idArg(a.ID); err != nil {
			return "", err
		}
	}
	type row struct {
		EntryID, Title, Type, ReleaseYear, OriginalTitle, Status, Ongoing, Score string
		PassCount, SeasonsTotal, SeasonsDone, InBacklog, Notes, Tags, WorkID     string
		Added, CanonicalTitle                                                    string
	}
	cols := `l.entry_id, ` + l.title() + ` AS title, l.type, l.release_year, l.original_title, l.status, l.ongoing, l.score,
		l.pass_count, l.seasons_total, l.seasons_done, l.in_backlog, l.notes, l.tags, l.work_id,
		substr(l.added_at, 1, 10) AS added, l.title AS canonical_title`
	var rows []row
	var err error
	switch t := strings.TrimSpace(a.Title); {
	case entryID != 0:
		rows, err = scan[row](ctx, l.DB, `SELECT `+cols+` FROM v_library l WHERE l.user_id = ? AND l.entry_id = ?`, l.User.ID, entryID)
	case t != "":
		rows, err = scan[row](ctx, l.DB, `SELECT `+cols+` FROM v_library l WHERE l.user_id = ?
			AND (l.title = ? COLLATE NOCASE OR EXISTS (SELECT 1 FROM json_each(l.titles) WHERE value = ? COLLATE NOCASE))
			ORDER BY l.entry_id LIMIT 21`, l.User.ID, t, t)
		if err == nil && len(rows) == 0 {
			rows, err = scan[row](ctx, l.DB, `SELECT `+cols+` FROM v_library l WHERE l.user_id = ?
				AND `+titleLike+`
				ORDER BY `+l.title()+` COLLATE NOCASE, l.entry_id LIMIT 21`, l.User.ID, likePattern(t), likePattern(t), likePattern(t))
		}
	default:
		return "", errors.New("give id or title")
	}
	if err != nil {
		return "", err
	}
	switch {
	case len(rows) == 0:
		return "", errors.New("no such entry; try search_library")
	case len(rows) > 1:
		var b strings.Builder
		b.WriteString("Several entries match; call entry again with an id.\n")
		out := make([][]string, 0, len(rows))
		for _, r := range rows[:min(len(rows), 20)] {
			out = append(out, []string{l.shown(r.EntryID), r.Title, r.Type, r.ReleaseYear})
		}
		table(&b, []string{"entry", "title", "type", "released"}, out)
		if len(rows) > 20 {
			b.WriteString("More match; use a longer title.\n")
		}
		return b.String(), nil
	}
	e := rows[0]
	id := e.EntryID
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%s", db.CellText(e.Title), e.Type)
	if e.ReleaseYear != "" {
		fmt.Fprintf(&b, ", %s", e.ReleaseYear)
	}
	fmt.Fprintf(&b, "), entry %s\n", l.shown(id))
	line := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%s: %s\n", k, db.CellText(v))
		}
	}
	if e.CanonicalTitle != e.Title {
		line("title in English", e.CanonicalTitle) // the canonical one, when another is shown
	}
	line("original title", e.OriginalTitle)
	line("status", status(e.Status, e.Ongoing))
	line("score", e.Score)
	line("passes", e.PassCount)
	if e.SeasonsTotal != "" && e.SeasonsTotal != "0" {
		line("seasons done", e.SeasonsDone+" of "+e.SeasonsTotal)
	}
	if e.InBacklog == "1" {
		line("in backlog", "yes")
	}
	line("added", e.Added)
	line("tags", e.Tags)
	line("notes", cut(e.Notes, maxNotes))

	recs, err := scan[struct{ Name, Date, Note string }](ctx, l.DB, `
		SELECT coalesce(pe.name, r.free_text, '?') AS name, r.date, r.note
		FROM recommendations r LEFT JOIN people pe ON pe.id = r.person_id AND pe.deleted_at IS NULL
		WHERE r.entry_id = ? AND r.deleted_at IS NULL ORDER BY r.id`, id)
	if err != nil {
		return "", err
	}
	var parts []string
	for _, r := range recs {
		s := r.Name
		var extra []string
		for _, x := range []string{r.Date, r.Note} {
			if x != "" {
				extra = append(extra, x)
			}
		}
		if len(extra) > 0 {
			s += " (" + strings.Join(extra, "; ") + ")"
		}
		parts = append(parts, s)
	}
	line("recommended by", strings.Join(parts, ", "))

	colls, err := column(ctx, l.DB, `
		SELECT c.name || ' (' || c.kind || ')'
		FROM collection_works cw JOIN collections c ON c.id = cw.collection_id
		WHERE cw.work_id = ? AND c.deleted_at IS NULL AND (c.user_id = ? OR c.user_id IS NULL)
		ORDER BY c.name, c.id`, e.WorkID, l.User.ID)
	if err != nil {
		return "", err
	}
	line("collections", strings.Join(colls, ", "))

	acts, err := column(ctx, l.DB, `
		SELECT DISTINCT date FROM activity
		WHERE entry_id = ?1 AND deleted_at IS NULL AND (coalesce(note, '') <> '' OR year NOT IN (
			SELECT year FROM v_entry_years WHERE entry_id = ?1 AND via IN ('started', 'finished', 'play')))
		ORDER BY date`, id)
	if err != nil {
		return "", err
	}
	line("also counted in", strings.Join(acts, ", "))

	plays, err := scan[struct{ Count, First, Last string }](ctx, l.DB,
		`SELECT count(*) AS count, min(date) AS first, max(date) AS last FROM plays WHERE entry_id = ? AND deleted_at IS NULL`, id)
	if err != nil {
		return "", err
	}
	if p := plays[0]; p.Count != "0" {
		line("plays", p.Count+" ("+span(p.First, p.Last)+")")
	}

	type pass struct {
		ID, SortIndex, Status, Ongoing, IsRepeat, Started, Finished, Score string
		Companions, Format, Platform, Completion, Hours, Progress          string
		Details, Notes                                                     string
	}
	passes, err := scan[pass](ctx, l.DB, `
		SELECT p.id, s.sort_index, p.status, p.ongoing, p.is_repeat, p.started, p.finished, p.score,
		  (SELECT group_concat(name, ', ') FROM (SELECT pe.name FROM pass_people pp JOIN people pe ON pe.id = pp.person_id
		     WHERE pp.pass_id = p.id AND pe.deleted_at IS NULL ORDER BY pe.name)) AS companions,
		  p.format, p.platform, p.completion, p.hours, p.progress, p.details, p.notes
		FROM v_passes p LEFT JOIN works s ON s.id = p.season_work_id
		WHERE p.entry_id = ?
		ORDER BY s.sort_index NULLS FIRST, coalesce(p.started, p.finished) NULLS LAST, p.id`, id)
	if err != nil {
		return "", err
	}
	if len(passes) > 0 {
		out := make([][]string, len(passes))
		for i, p := range passes {
			st := status(p.Status, p.Ongoing)
			if p.IsRepeat == "1" {
				st += " (repeat)"
			}
			var det []string
			for _, kv := range [][2]string{{"format", p.Format}, {"platform", p.Platform}, {"completion", p.Completion},
				{"hours", p.Hours}, {"progress", p.Progress}} {
				if kv[1] != "" {
					det = append(det, kv[0]+"="+kv[1])
				}
			}
			det = append(det, detailsText(p.Details)...)
			out[i] = []string{l.shown(p.ID), p.SortIndex, st, p.Started, p.Finished, p.Score, p.Companions,
				strings.Join(det, "; "), cut(p.Notes, maxNotes)}
		}
		b.WriteString("passes:\n")
		table(&b, []string{"pass", "season", "status", "started", "finished", "score", "with", "details", "notes"}, out)
	}
	return b.String(), nil
}

// detailsText flattens a pass's details JSON (city, venue, performers)
// into key=value pairs, keys sorted.
func detailsText(s string) []string {
	if s == "" {
		return nil
	}
	var m map[string]any
	if json.Unmarshal([]byte(s), &m) != nil {
		return []string{"details=" + s}
	}
	var out []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		v := m[k]
		var text string
		switch v := v.(type) {
		case string:
			text = v
		default:
			j, _ := json.Marshal(v)
			text = string(j)
		}
		out = append(out, k+"="+text)
	}
	return out
}

func (l *Library) yearSummary(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		Year int    `json:"year"`
		Type string `json:"type"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return "", err
	}
	if a.Year < 1000 || a.Year > 2999 {
		return "", errors.New("year must be between 1000 and 2999")
	}
	if err := checkEnum("type", a.Type, workTypes); err != nil {
		return "", err
	}
	// Ranks count only entries that are live and in the year, as on the
	// year page; position is per work type.
	type row struct {
		Type, Pos, EntryID, Title, Status, Ongoing, Score, Finished, Plays string
	}
	rows, err := scan[row](ctx, l.DB, `
		WITH y AS (SELECT DISTINCT entry_id FROM v_entry_years WHERE year = ?1),
		ranked AS (
		  SELECT r.entry_id, row_number() OVER (PARTITION BY l.type ORDER BY r.rank, r.entry_id) AS pos
		  FROM year_ranks r JOIN v_library l ON l.entry_id = r.entry_id
		  WHERE r.user_id = ?2 AND r.year = ?1 AND r.entry_id IN (SELECT entry_id FROM y))
		SELECT l.type, rk.pos, l.entry_id, `+l.title()+` AS title, l.status, l.ongoing, ys.score,
		  (SELECT max(p.finished) FROM v_passes p WHERE p.entry_id = l.entry_id AND p.finished_year = ?1) AS finished,
		  (SELECT count(*) FROM plays pl WHERE pl.entry_id = l.entry_id AND pl.deleted_at IS NULL AND pl.year = ?1) AS plays
		FROM v_library l LEFT JOIN ranked rk ON rk.entry_id = l.entry_id
		LEFT JOIN v_year_score ys ON ys.entry_id = l.entry_id AND ys.year = ?1
		WHERE l.user_id = ?2 AND l.entry_id IN (SELECT entry_id FROM y) AND (?3 = '' OR l.type = ?3)
		ORDER BY l.type, rk.pos NULLS LAST, ys.score DESC NULLS LAST, `+l.title()+` COLLATE NOCASE, l.entry_id`,
		a.Year, l.User.ID, a.Type)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return fmt.Sprintf("Nothing recorded in %d.", a.Year), nil
	}
	type group struct {
		typ      string
		rows     [][]string
		statuses map[string]int
		sum      float64
		n        int
	}
	var groups []*group
	for _, r := range rows {
		if len(groups) == 0 || groups[len(groups)-1].typ != r.Type {
			groups = append(groups, &group{typ: r.Type, statuses: map[string]int{}})
		}
		g := groups[len(groups)-1]
		g.statuses[status(r.Status, "")]++
		if s, err := strconv.ParseFloat(r.Score, 64); err == nil {
			g.sum += s
			g.n++
		}
		when := r.Finished
		if r.Plays != "0" {
			when = r.Plays + " plays"
		}
		g.rows = append(g.rows, []string{r.Pos, l.shown(r.EntryID), r.Title, status(r.Status, r.Ongoing), r.Score, when})
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d: %d entries.\n", a.Year, len(rows))
	for _, g := range groups {
		fmt.Fprintf(&b, "%s: %d (", g.typ, len(g.rows))
		for i, st := range slices.Sorted(maps.Keys(g.statuses)) {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%s %d", st, g.statuses[st])
		}
		b.WriteString(")")
		if g.n > 0 {
			fmt.Fprintf(&b, ", average score %.1f of %d scored", g.sum/float64(g.n), g.n)
		}
		b.WriteString("\n")
	}
	for _, g := range groups {
		fmt.Fprintf(&b, "\n%s:\n", g.typ)
		table(&b, []string{"rank", "entry", "title", "status", "score", "finished"}, g.rows)
	}
	return b.String(), nil
}

func (l *Library) person(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		Name string `json:"name"`
		Type string `json:"type"`
		Year int    `json:"year"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return "", err
	}
	name := strings.TrimSpace(a.Name)
	if name == "" {
		return "", errors.New("name is required")
	}
	if err := checkEnum("type", a.Type, workTypes); err != nil {
		return "", err
	}
	people, err := scan[person](ctx, l.DB, `
		SELECT id, name, notes FROM people
		WHERE user_id = ?1 AND deleted_at IS NULL AND (name = ?2 COLLATE NOCASE
		  OR id IN (SELECT person_id FROM person_aliases WHERE user_id = ?1 AND alias = ?2))
		ORDER BY name COLLATE NOCASE, id`, l.User.ID, name)
	if err == nil && len(people) == 0 {
		people, err = scan[person](ctx, l.DB, `
			SELECT id, name, notes FROM people
			WHERE user_id = ? AND deleted_at IS NULL AND name LIKE ? ESCAPE '\'
			ORDER BY name COLLATE NOCASE, id`, l.User.ID, likePattern(name))
	}
	if err != nil {
		return "", err
	}
	if len(people) == 0 {
		known, err := column(ctx, l.DB, `SELECT name FROM people WHERE user_id = ? AND deleted_at IS NULL
			ORDER BY name COLLATE NOCASE, id LIMIT 101`, l.User.ID)
		if err != nil {
			return "", err
		}
		if len(known) == 0 {
			return "", errors.New("no people recorded")
		}
		msg := "no person matches " + strconv.Quote(name) + "; known people: " + strings.Join(known[:min(len(known), 100)], ", ")
		if len(known) > 100 {
			msg += ", …"
		}
		return "", errors.New(msg)
	}
	const maxPeople = 5
	var b strings.Builder
	if len(people) > maxPeople {
		fmt.Fprintf(&b, "%d people match; showing the first %d. Use a full name.\n\n", len(people), maxPeople)
		people = people[:maxPeople]
	}
	for i, p := range people {
		if i > 0 {
			b.WriteString("\n")
		}
		if err := l.writePerson(ctx, &b, p, a.Type, a.Year); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

type person struct{ ID, Name, Notes string }

func (l *Library) writePerson(ctx context.Context, b *strings.Builder, p person, typ string, year int) error {
	id := p.ID
	aliases, err := column(ctx, l.DB, `SELECT alias FROM person_aliases WHERE user_id = ? AND person_id = ? ORDER BY alias`, l.User.ID, id)
	if err != nil {
		return err
	}
	fmt.Fprintf(b, "%s (person %s)\n", db.CellText(p.Name), l.shown(id))
	if len(aliases) > 0 {
		fmt.Fprintf(b, "aliases: %s\n", db.CellText(strings.Join(aliases, ", ")))
	}
	if p.Notes != "" {
		fmt.Fprintf(b, "notes: %s\n", db.CellText(cut(p.Notes, maxNotes)))
	}

	recs, err := scan[struct{ EntryID, Title, Type, Status, Ongoing, Score string }](ctx, l.DB, `
		SELECT l.entry_id, `+l.title()+` AS title, l.type, l.status, l.ongoing, l.score
		FROM v_library l
		WHERE l.user_id = ?1 AND (?2 = '' OR l.type = ?2) AND l.entry_id IN (
		  SELECT r.entry_id FROM recommendations r WHERE r.person_id = ?3 AND r.deleted_at IS NULL)
		ORDER BY l.score DESC NULLS LAST, `+l.title()+` COLLATE NOCASE, l.entry_id`, l.User.ID, typ, id)
	if err != nil {
		return err
	}
	sum, n := 0.0, 0
	out := make([][]string, len(recs))
	for i, r := range recs {
		if s, err := strconv.ParseFloat(r.Score, 64); err == nil {
			sum += s
			n++
		}
		out[i] = []string{l.shown(r.EntryID), r.Title, r.Type, status(r.Status, r.Ongoing), r.Score}
	}
	fmt.Fprintf(b, "recommended: %d", len(recs))
	if n > 0 {
		fmt.Fprintf(b, ", average score %.1f of %d scored", sum/float64(n), n)
	}
	b.WriteString("\n")
	if len(out) > 0 {
		table(b, []string{"entry", "title", "type", "status", "score"}, out)
	}

	// Years come from the shared passes only: v_entry_years rows carry
	// the pass that put the entry in the year.
	shared, err := scan[struct{ EntryID, Title, Type, Score, Years string }](ctx, l.DB, `
		WITH yrs AS (
		  SELECT y.entry_id, group_concat(y.year, ', ') AS years, max(y.year) AS last
		  FROM (SELECT DISTINCT y.entry_id, y.year FROM v_entry_years y
		        JOIN pass_people pp ON pp.pass_id = y.pass_id
		        WHERE pp.person_id = ?3 ORDER BY y.entry_id, y.year) y
		  GROUP BY y.entry_id)
		SELECT l.entry_id, `+l.title()+` AS title, l.type, l.score, yrs.years
		FROM v_library l LEFT JOIN yrs ON yrs.entry_id = l.entry_id
		WHERE l.user_id = ?1 AND (?2 = '' OR l.type = ?2)
		  AND EXISTS (SELECT 1 FROM v_passes p JOIN pass_people pp ON pp.pass_id = p.id
		              WHERE p.entry_id = l.entry_id AND pp.person_id = ?3)
		  AND (?4 = 0 OR EXISTS (SELECT 1 FROM v_entry_years y JOIN pass_people pp ON pp.pass_id = y.pass_id
		              WHERE y.entry_id = l.entry_id AND pp.person_id = ?3 AND y.year = ?4))
		ORDER BY yrs.last DESC NULLS LAST, `+l.title()+` COLLATE NOCASE, l.entry_id`, l.User.ID, typ, id, year)
	if err != nil {
		return err
	}
	if year != 0 {
		fmt.Fprintf(b, "with them in %d: %d\n", year, len(shared))
	} else {
		fmt.Fprintf(b, "with them: %d\n", len(shared))
	}
	if len(shared) > 0 {
		out := make([][]string, len(shared))
		for i, r := range shared {
			out[i] = []string{l.shown(r.EntryID), r.Title, r.Type, r.Score, r.Years}
		}
		table(b, []string{"entry", "title", "type", "score", "years"}, out)
	}

	plays, err := scan[struct{ Count, Won string }](ctx, l.DB, `
		SELECT count(*) AS count, sum(pp.is_winner) AS won FROM play_players pp
		JOIN plays pl ON pl.id = pp.play_id AND pl.deleted_at IS NULL
		JOIN library_entries e ON e.id = pl.entry_id AND e.deleted_at IS NULL
		WHERE pp.person_id = ?1 AND e.user_id = ?2 AND (?3 = 0 OR pl.year = ?3)`, id, l.User.ID, year)
	if err != nil {
		return err
	}
	if p := plays[0]; p.Count != "0" {
		fmt.Fprintf(b, "board game plays together: %s (they won %s)\n", p.Count, p.Won)
	}
	return nil
}

func (l *Library) backlog(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		Type  string `json:"type"`
		Limit int    `json:"limit"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return "", err
	}
	limit, err := listLimit(a.Limit)
	if err != nil {
		return "", err
	}
	if err := checkEnum("type", a.Type, workTypes); err != nil {
		return "", err
	}
	type row struct {
		Pos, EntryID, Title, Type, ReleaseYear, Status, Ongoing, Recommenders, Added, Total string
	}
	rows, err := scan[row](ctx, l.DB, `
		SELECT row_number() OVER (ORDER BY l.backlog_rank, l.entry_id) AS pos, l.entry_id, `+l.title()+` AS title, l.type, l.release_year,
		  l.status, l.ongoing, l.recommenders, substr(l.added_at, 1, 10) AS added, count(*) OVER () AS total
		FROM v_library l
		WHERE l.user_id = ?1 AND l.in_backlog = 1 AND (?2 = '' OR l.type = ?2)
		ORDER BY l.backlog_rank, l.entry_id
		LIMIT ?3`, l.User.ID, a.Type, limit)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "The backlog is empty.", nil
	}
	out := make([][]string, len(rows))
	for i, r := range rows {
		st := ""
		if r.Status != "" {
			st = status(r.Status, r.Ongoing)
		}
		out[i] = []string{r.Pos, l.shown(r.EntryID), r.Title, r.Type, r.ReleaseYear, st, r.Recommenders, r.Added}
	}
	var b strings.Builder
	table(&b, []string{"#", "entry", "title", "type", "released", "status", "recommended by", "added"}, out)
	footer(&b, len(rows), rows[0].Total, "in the backlog")
	return b.String(), nil
}

func (l *Library) schema(_ context.Context, raw json.RawMessage) (string, error) {
	var a struct{}
	if err := decodeArgs(raw, &a); err != nil {
		return "", err
	}
	return fmt.Sprintf("Your user_id is %d: use it where the examples say user_id = 1.\n\n%s", l.User.ID, docs.Schema), nil
}

func (l *Library) query(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		SQL   string `json:"sql"`
		Limit int    `json:"limit"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return "", err
	}
	limit := a.Limit
	switch {
	case limit == 0:
		limit = defaultSQLRows
	case limit < 0 || limit > maxSQLRows:
		return "", fmt.Errorf("limit must be between 1 and %d", maxSQLRows)
	}
	if strings.TrimSpace(a.SQL) == "" {
		return "", errors.New("sql is required")
	}
	res, err := db.QueryLimit(ctx, l.DB, a.SQL, limit)
	if errors.Is(err, sqlite3.AUTH) || errors.Is(err, db.ErrNotReadOnly) {
		return "", fmt.Errorf("refused: this connection only reads (no writes, ATTACH or setting pragmas): %w", err)
	}
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(strings.Join(res.Columns, "\t"))
	b.WriteByte('\n')
	shown := 0
	for _, row := range res.Rows {
		if b.Len() > maxOutput {
			break
		}
		for i, v := range row {
			if i > 0 {
				b.WriteByte('\t')
			}
			b.WriteString(cut(db.CellText(v), maxSQLCell))
		}
		b.WriteByte('\n')
		shown++
	}
	switch {
	case shown < len(res.Rows):
		fmt.Fprintf(&b, "(first %d rows: output too large; select fewer columns or rows)\n", shown)
	case res.More:
		fmt.Fprintf(&b, "(first %d rows; more exist: narrow the query or raise limit)\n", shown)
	default:
		fmt.Fprintf(&b, "(%d rows)\n", shown)
	}
	return b.String(), nil
}
