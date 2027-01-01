// Package export writes one user's data in a portable form: a JSON
// document, or a zip of one CSV file per table. The SQLite file is the
// primary export; this one is for reading without SQLite and, later, for
// an import. docs/schema.md describes the format.
//
// Only the user's own rows go out, plus the shared catalog rows they
// reference. Trashed rows are included with their deleted_at. Internal
// tables (change log, jobs, provider cache and state) and raw provider
// snapshots, titles and links (works.metadata, works.titles, works.links)
// are left out.
package export

import (
	"archive/zip"
	"bufio"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/db"
)

// Format names the export in its header; Version changes when its shape
// changes in a way a reader must know about (not for a column a
// migration adds: readers look columns up by name).
const (
	Format  = "butaca-export"
	Version = 1
)

// ErrUnknownLogin is returned by UserID for a login with no user.
var ErrUnknownLogin = errors.New("no user with that login")

// table is one exported table. where selects the user's rows of it (alias
// t; ?1 is the user ID), using the CTEs in scope.
type table struct {
	name  string
	where string
}

// scope names the user's rows that other tables hang off. my_works is the
// catalog the export references: the works of the user's entries, the
// seasons their passes name, the works in their collections (and in shared
// collections holding any of their works), and each of those works'
// parent and seasons, and the work it was merged into. A shared series
// the user follows or muted comes too, holding their works or not, and so
// do the works the user's matches name (an imported work a match merged
// away, trashed).
// my_entries reads live and deleted entries apart, so that an index
// serves each half.
const scope = `WITH RECURSIVE
  my_entries(id) AS (SELECT id FROM library_entries WHERE user_id = ?1 AND deleted_at IS NULL
    UNION ALL SELECT id FROM library_entries WHERE user_id = ?1 AND deleted_at IS NOT NULL),
  my_passes(id) AS (SELECT id FROM passes WHERE entry_id IN my_entries),
  my_plays(id) AS (SELECT id FROM plays WHERE entry_id IN my_entries),
  my_collections(id) AS (
    SELECT c.id FROM collections c
    WHERE c.user_id = ?1 OR (c.user_id IS NULL AND (EXISTS (
      SELECT 1 FROM collection_works cw JOIN library_entries e ON e.work_id = cw.work_id
      WHERE cw.collection_id = c.id AND e.user_id = ?1)
      OR c.id IN (SELECT collection_id FROM series_follows WHERE user_id = ?1)))),
  my_works(id) AS (
    SELECT work_id FROM library_entries WHERE id IN my_entries
    UNION SELECT season_work_id FROM passes WHERE entry_id IN my_entries AND season_work_id IS NOT NULL
    UNION SELECT work_id FROM collection_works WHERE collection_id IN my_collections
    UNION SELECT work_id FROM matches WHERE user_id = ?1
    UNION SELECT into_work_id FROM matches WHERE user_id = ?1 AND into_work_id IS NOT NULL
    UNION SELECT w.parent_id FROM works w JOIN my_works m ON w.id = m.id WHERE w.parent_id IS NOT NULL
    UNION SELECT w.merged_into FROM works w JOIN my_works m ON w.id = m.id WHERE w.merged_into IS NOT NULL
    UNION SELECT w.id FROM works w JOIN my_works m ON w.parent_id = m.id)
`

// tables are exported in this order, which is also an order an import
// could insert them in (a row's references come before it).
var tables = []table{
	{"users", "t.id = ?1"},
	{"works", "t.id IN my_works"},
	{"people", "t.user_id = ?1"},
	{"person_aliases", "t.user_id = ?1"},
	{"tags", "t.user_id = ?1"},
	{"library_entries", "t.id IN my_entries"},
	{"passes", "t.entry_id IN my_entries"},
	{"pass_people", "t.pass_id IN my_passes"},
	{"activity", "t.entry_id IN my_entries"},
	{"recommendations", "t.entry_id IN my_entries"},
	{"entry_tags", "t.entry_id IN my_entries"},
	{"entry_owned", "t.entry_id IN my_entries"},
	{"plays", "t.entry_id IN my_entries"},
	{"play_players", "t.play_id IN my_plays"},
	{"collections", "t.id IN my_collections"},
	{"collection_works", "t.collection_id IN my_collections"},
	{"saved_views", "t.user_id = ?1"},
	{"year_ranks", "t.user_id = ?1"},
	{"series_follows", "t.user_id = ?1"},
	// What the user said the health page shouldn't list.
	{"health_dismissals", "t.user_id = ?1"},
	// The Steam mirror: re-fetchable, but which games were ignored is the
	// user's call.
	{"steam_games", "t.user_id = ?1"},
	{"steam_unlocks", "t.user_id = ?1"},
	{"steam_wishlist", "t.user_id = ?1"}, // which were skipped is the user's call too
	// Steam can't say again when something was played.
	{"steam_playtime", "t.user_id = ?1"},
	{"steam_months", "t.user_id = ?1"},
	// The other stores' mirror, for what the user ignored, and
	// as a file they brought isn't read again.
	{"store_games", "t.user_id = ?1"},
	{"store_wishes", "t.user_id = ?1"}, // and skipped
	// Matching imported works to providers: what the user decided (picked,
	// kept custom) and the import's hints, which leave works.metadata when
	// a work is matched. The candidates and an anime show's proposed
	// seasons are provider data: left out, like snapshots.
	{"matches", "t.user_id = ?1"},
}

// internal tables are never exported. A test fails on a table in neither
// list, so each new table gets a decision.
var internal = map[string]bool{
	"schema_migrations": true,
	"change_log":        true, // the history; a SQLite snapshot keeps it
	"jobs":              true,
	"provider_cache":    true,
	"provider_state":    true, // may hold secrets
	"app_secrets":       true,
	// Remote MCP credentials: token hashes and the grants they hang off,
	// not anything the user recorded.
	"oauth_clients": true,
	"oauth_grants":  true,
	"oauth_codes":   true,
	"oauth_tokens":  true,
	// What assistants did: a log over change_log, tied to the grants.
	"agent_actions": true,
	// What Steam says of a game's achievements, fetched again.
	"steam_achievements": true,
	// Which years' Replays were asked for, asked again.
	"steam_years": true,
	// Sign-ins at stores: secrets.
	"store_accounts": true,
	// What undoing a change of work puts back: the change log isn't here.
	"store_game_moves": true,
	// The store IDs in works.external_ids, which triggers keep.
	"work_store_ids": true,
	// The genre vocabulary, which migrations write.
	"genre_names": true,
	// Genre counts per user, which triggers keep from entries.
	"genre_counts": true,
	// The years a date can hold, which v_entry_years joins on.
	"years": true,
}

// columnExprs replace a column's value. works.metadata is a raw provider
// snapshot (large, re-fetchable, and TMDB's terms limit how long it may be
// kept); only the hints an import stored there go out: the Keep
// import's (under "keep", from the user's own lists) and the AntennaPod
// import's ("antennapod", from the user's podcast app). metadata_at dates
// the snapshot. custom_genres go out only on custom works.
var columnExprs = map[string]map[string]string{
	"works": {
		"metadata": `CASE WHEN json_type(t.metadata, '$.keep') IS NOT NULL
				THEN json_object('keep', json(t.metadata -> '$.keep'))
			WHEN json_type(t.metadata, '$.antennapod') IS NOT NULL
				THEN json_object('antennapod', json(t.metadata -> '$.antennapod')) END`,
		"custom_genres": `CASE WHEN t.is_custom THEN t.custom_genres END`,
	},
}

var omitColumns = map[string]map[string]bool{
	// titles: provider titles in other languages, and links: IDs at
	// other sites, both re-fetchable like the snapshot. created_by can name another user (who entered a work
	// before it joined the catalog). genres are read from the snapshot.
	"works":   {"metadata_at": true, "titles": true, "links": true, "links_at": true, "created_by": true, "genres": true},
	"matches": {"candidates": true, "proposal": true},
}

// jsonColumns hold JSON text; the JSON export embeds their objects and
// lists as JSON. Anything else goes as the text it is: read back, a
// string would lose its quotes, and true is refused.
var jsonColumns = map[string]bool{
	"external_ids":  true,
	"details":       true,
	"metadata":      true,
	"hints":         true,
	"custom_genres": true,
	"igdb_uids":     true,
}

type Column struct {
	Name    string `json:"name"`
	Type    string `json:"type"`     // INTEGER, TEXT or REAL
	NotNull bool   `json:"not_null"` // false: an empty CSV field is NULL
}

type Header struct {
	Format        string `json:"format"`
	Version       int    `json:"version"`
	SchemaVersion int    `json:"schema_version"`
	ExportedAt    string `json:"exported_at"`
	UserID        int64  `json:"user_id"`
}

// UserID returns the ID of the user with this Tailscale login.
func UserID(ctx context.Context, d *sql.DB, login string) (int64, error) {
	var id int64
	err := d.QueryRowContext(ctx, `SELECT id FROM users WHERE auth_subject = ?`, login).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("%w: %q", ErrUnknownLogin, login)
	}
	return id, err
}

// reader runs every query of one export in one read transaction, so the
// tables agree with each other even while the app writes.
type reader struct {
	ctx    context.Context
	tx     *sql.Tx
	header Header
}

func begin(ctx context.Context, d *sql.DB, userID int64, now time.Time) (*reader, error) {
	pending, err := db.Pending(ctx, d, db.Migrations)
	if err != nil {
		return nil, err
	}
	if len(pending) > 0 {
		return nil, fmt.Errorf("the database needs migrating first (%d pending)", len(pending))
	}
	version, err := db.SchemaVersion(ctx, d)
	if err != nil {
		return nil, err
	}
	tx, err := d.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE id = ?`, userID).Scan(&n); err != nil || n == 0 {
		tx.Rollback()
		if err == nil {
			err = fmt.Errorf("no user %d", userID)
		}
		return nil, err
	}
	return &reader{ctx: ctx, tx: tx, header: Header{
		Format: Format, Version: Version, SchemaVersion: version,
		ExportedAt: db.Time(now), UserID: userID,
	}}, nil
}

func (r *reader) close() { r.tx.Rollback() }

// columns returns a table's exported columns. table_info leaves out
// generated columns (the *_year ones), which an import couldn't write.
func (r *reader) columns(t string) ([]Column, error) {
	rows, err := r.tx.QueryContext(r.ctx, `SELECT name, type, "notnull" FROM pragma_table_info(?) ORDER BY cid`, t)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cols []Column
	for rows.Next() {
		var c Column
		if err := rows.Scan(&c.Name, &c.Type, &c.NotNull); err != nil {
			return nil, err
		}
		if !omitColumns[t][c.Name] {
			if _, ok := columnExprs[t][c.Name]; ok {
				c.NotNull = false
			}
			cols = append(cols, c)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(cols) == 0 {
		return nil, fmt.Errorf("no table %s", t)
	}
	return cols, nil
}

// each calls fn with every exported row of t, values in column order:
// int64, float64, string or nil.
func (r *reader) each(t table, cols []Column, fn func([]any) error) error {
	exprs := make([]string, len(cols))
	for i, c := range cols {
		if e, ok := columnExprs[t.name][c.Name]; ok {
			exprs[i] = e
		} else {
			exprs[i] = "t." + db.QuoteIdent(c.Name)
		}
	}
	// #nosec G202 -- table and column names come from the schema, quoted
	q := scope + `SELECT ` + strings.Join(exprs, ", ") + ` FROM ` + db.QuoteIdent(t.name) + ` t WHERE ` + t.where + ` ORDER BY t.rowid`
	rows, err := r.tx.QueryContext(r.ctx, q, r.header.UserID)
	if err != nil {
		return fmt.Errorf("%s: %w", t.name, err)
	}
	defer rows.Close()
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				vals[i] = string(b)
			}
		}
		if err := fn(vals); err != nil {
			return err
		}
	}
	return rows.Err()
}

// JSON writes the user's data as one JSON document: the header's fields,
// then "tables", an object with every exported table (in import order) as
// an array of row objects whose keys are the columns, in schema order.
// A JSON column's object or list is embedded as JSON; NULL is null.
func JSON(ctx context.Context, d *sql.DB, userID int64, now time.Time, w io.Writer) error {
	r, err := begin(ctx, d, userID, now)
	if err != nil {
		return err
	}
	defer r.close()

	bw := bufio.NewWriter(w)
	head, err := json.MarshalIndent(r.header, "", "  ")
	if err != nil {
		return err
	}
	bw.Write(head[:len(head)-2]) // without the closing "\n}"
	bw.WriteString(`,
  "tables": {`)
	for ti, t := range tables {
		cols, err := r.columns(t.name)
		if err != nil {
			return err
		}
		if ti > 0 {
			bw.WriteString(",")
		}
		fmt.Fprintf(bw, "\n    %s: [", jsonString(t.name))
		n := 0
		err = r.each(t, cols, func(vals []any) error {
			if n > 0 {
				bw.WriteString(",")
			}
			n++
			bw.WriteString("\n      {")
			for i, v := range vals {
				if i > 0 {
					bw.WriteString(", ")
				}
				bw.WriteString(jsonString(cols[i].Name) + ": ")
				if s, ok := v.(string); ok && jsonColumns[cols[i].Name] && objectOrList(s) {
					bw.WriteString(s)
					continue
				}
				b, err := json.Marshal(v)
				if err != nil {
					return err
				}
				bw.Write(b)
			}
			bw.WriteString("}")
			return nil
		})
		if err != nil {
			return err
		}
		if n > 0 {
			bw.WriteString("\n    ")
		}
		bw.WriteString("]")
	}
	bw.WriteString("\n  }\n}\n")
	return bw.Flush()
}

// objectOrList reports whether s is a JSON object or list.
func objectOrList(s string) bool {
	s = strings.TrimLeft(s, " \t\r\n")
	return (strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[")) && json.Valid([]byte(s))
}

// Manifest is manifest.json in the CSV export: the header, and each
// table's file, columns and row count.
type Manifest struct {
	Header
	Tables []ManifestTable `json:"tables"`
}

type ManifestTable struct {
	Name    string   `json:"name"`
	File    string   `json:"file"`
	Columns []Column `json:"columns"`
	Rows    int      `json:"rows"`
}

// CSV writes the user's data as a zip holding one CSV file per table
// (<table>.csv, a header row of column names, then the rows) and
// manifest.json. In the CSV files NULL is an empty field, and JSON
// columns hold JSON text.
func CSV(ctx context.Context, d *sql.DB, userID int64, now time.Time, w io.Writer) error {
	r, err := begin(ctx, d, userID, now)
	if err != nil {
		return err
	}
	defer r.close()

	zw := zip.NewWriter(w)
	create := func(name string) (io.Writer, error) {
		return zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: now})
	}
	m := Manifest{Header: r.header}
	for _, t := range tables {
		cols, err := r.columns(t.name)
		if err != nil {
			return err
		}
		mt := ManifestTable{Name: t.name, File: t.name + ".csv", Columns: cols}
		f, err := create(mt.File)
		if err != nil {
			return err
		}
		cw := csv.NewWriter(f)
		names := make([]string, len(cols))
		for i, c := range cols {
			names[i] = c.Name
		}
		cw.Write(names)
		rec := make([]string, len(cols))
		err = r.each(t, cols, func(vals []any) error {
			for i, v := range vals {
				rec[i] = csvValue(v)
			}
			mt.Rows++
			return cw.Write(rec)
		})
		if err != nil {
			return err
		}
		cw.Flush()
		if err := cw.Error(); err != nil {
			return err
		}
		m.Tables = append(m.Tables, mt)
	}
	f, err := create("manifest.json")
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		return err
	}
	return zw.Close()
}

func csvValue(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	case string:
		return v
	}
	return fmt.Sprint(v)
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
