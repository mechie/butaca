package export

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/provider/registry"
)

// Report says what Import did (or, dry, would do).
type Report struct {
	Rows              map[string]int // rows added, by table
	WorksReused       int            // the server's own catalog works the export's became
	CustomWorks       int            // of the works added, entered by hand
	CollectionsReused int            // shared collections the server had
	FiltersDropped    int            // saved views' tag and person filters that couldn't be carried over
	Settings          []string       // the user's settings filled from the export
	PendingMatches    int            // imported titles waiting to be matched to a provider
}

// Entries is how many library entries came in, the number the user
// knows as titles.
func (r Report) Entries() int { return r.Rows["library_entries"] }

// importOmit are columns an import doesn't take from the export: files
// the export doesn't carry (covers, photos; a Steam cover's URL is asked
// again with its file) and when a shared series was last read (NULL reads
// it again).
var importOmit = map[string]map[string]bool{
	"works":       {"cover_path": true},
	"people":      {"photo_path": true},
	"steam_games": {"cover_path": true, "cover_url": true},
	"collections": {"synced_at": true},
}

// userSettings are the users columns an import fills when they're unset.
var userSettings = []string{"locale", "theme", "steam_id"}

// viewFilters are the saved views' query parameters that name rows, and
// the table of each.
var viewFilters = map[string]string{"tag": "tags", "recommender": "people", "companion": "people"}

// Empty says whether the user has nothing an export would hold besides
// their user row, trashed rows included: the only library Import adds
// to.
func Empty(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, userID int64) (bool, error) {
	var parts []string
	for _, t := range tables {
		if t.name != "users" {
			parts = append(parts, `SELECT 1 FROM `+db.QuoteIdent(t.name)+` t WHERE `+t.where)
		}
	}
	var some bool
	// #nosec G202 -- table names and conditions from the tables list
	err := q.QueryRowContext(ctx, scope+`SELECT EXISTS (`+strings.Join(parts, " UNION ALL ")+`)`, userID).Scan(&some)
	return !some, err
}

type column struct {
	name    string
	typ     string // INTEGER, REAL or TEXT
	notNull bool
	ref     string // the table a foreign key names
}

type importer struct {
	ctx    context.Context
	tx     *sql.Tx
	user   int64
	ids    *pid.Codec
	data   *Data
	rep    *Report
	idMap  map[string]map[int64]int64 // old ID → new, by table
	reused map[string]map[int64]bool  // old IDs that became the server's own rows
}

// Import adds an export's rows to an empty library, the user's, in one
// transaction (rolled back if dry). Every row gets a new ID and the
// references between them follow, read from the schema's foreign keys;
// the server's own live provider works and shared collections are used
// where the export has the same ones. docs/schema.md, "Import", says
// the rest. ids decodes and encodes the IDs in saved views' queries (nil:
// their filters by tag and person are dropped).
func Import(ctx context.Context, d *sql.DB, userID int64, data *Data, ids *pid.Codec, dry bool) (Report, error) {
	rep := Report{Rows: map[string]int{}}
	version, err := db.SchemaVersion(ctx, d)
	if err != nil {
		return rep, err
	}
	if data.Header.SchemaVersion > version {
		return rep, fileError(CodeNewer, "schema %d, this server's is %d", data.Header.SchemaVersion, version)
	}
	known := map[string]bool{}
	for _, t := range tables {
		known[t.name] = true
	}
	for name := range data.Tables {
		if !known[name] {
			return rep, fileError(CodeNotExport, "unknown table %s", name)
		}
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return rep, err
	}
	defer tx.Rollback()
	empty, err := Empty(ctx, tx, userID)
	if err != nil {
		return rep, err
	}
	if !empty {
		return rep, &Error{Code: CodeNotEmpty}
	}
	im := &importer{ctx: ctx, tx: tx, user: userID, ids: ids, data: data, rep: &rep,
		idMap: map[string]map[int64]int64{}, reused: map[string]map[int64]bool{}}
	for _, t := range tables {
		if err := im.table(t.name); err != nil {
			return Report{Rows: map[string]int{}}, err
		}
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM matches WHERE user_id = ? AND status = 'pending'`,
		userID).Scan(&rep.PendingMatches); err != nil {
		return rep, err
	}
	if dry {
		return rep, nil
	}
	return rep, tx.Commit()
}

func (im *importer) columns(t string) (map[string]column, bool, error) {
	rows, err := im.tx.QueryContext(im.ctx, `SELECT c.name, c.type, c."notnull", c.pk = 1 AND c.name = 'id' AND c.type = 'INTEGER',
			coalesce((SELECT f."table" FROM pragma_foreign_key_list(?1) f WHERE f."from" = c.name), '')
		FROM pragma_table_info(?1) c`, t)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	cols := map[string]column{}
	hasID := false
	for rows.Next() {
		var c column
		var isID bool
		if err := rows.Scan(&c.name, &c.typ, &c.notNull, &isID, &c.ref); err != nil {
			return nil, false, err
		}
		hasID = hasID || isID
		cols[c.name] = c
	}
	return cols, hasID, rows.Err()
}

// row is one exported row with its values converted to the target's
// types, references still the export's.
type row struct {
	n    int // its place in the table, from 1, for errors
	vals map[string]any
}

func (r row) id() int64 {
	id, _ := r.vals["id"].(int64)
	return id
}

func (r row) ref(col string) (int64, bool) {
	v, ok := r.vals[col].(int64)
	return v, ok
}

func (im *importer) table(t string) error {
	cols, hasID, err := im.columns(t)
	if err != nil {
		return err
	}
	if len(cols) == 0 {
		return fmt.Errorf("no table %s", t)
	}
	var rows []row
	exported := map[int64]bool{}
	for i, raw := range im.data.Tables[t] {
		r := row{n: i + 1, vals: map[string]any{}}
		for name, v := range raw {
			c, ok := cols[name]
			if !ok {
				return im.invalid(t, r.n, fmt.Errorf("no column %s on this server", name))
			}
			if importOmit[t][name] {
				continue
			}
			cv, err := convert(v, c)
			if err != nil {
				return im.invalid(t, r.n, fmt.Errorf("%s: %w", name, err))
			}
			r.vals[name] = cv
		}
		if hasID {
			id := r.id()
			if id <= 0 || exported[id] {
				return im.invalid(t, r.n, errors.New("missing or repeated id"))
			}
			exported[id] = true
		}
		rows = append(rows, r)
	}
	if t == "users" {
		return im.users(rows)
	}
	if t == "works" {
		// Shows before their seasons, so a season finds its show's new ID.
		slices.SortStableFunc(rows, func(a, b row) int {
			return boolCmp(a.vals["parent_id"] != nil, b.vals["parent_id"] != nil)
		})
	}
	im.idMap[t] = map[int64]int64{}
	im.reused[t] = map[int64]bool{}
	type later struct {
		col     string
		id, ref int64 // the new row, and the old row it names
	}
	var deferred []later
	for _, r := range rows {
		if t == "collection_works" {
			if c, _ := r.ref("collection_id"); im.reused["collections"][c] {
				continue // the server's own series keeps its own works
			}
		}
		vals := map[string]any{}
		var self []later
		skip := false
		for name, v := range r.vals {
			c := cols[name]
			if hasID && name == "id" {
				continue
			}
			if c.ref == "" || v == nil {
				vals[name] = v
				continue
			}
			old, ok := v.(int64)
			if !ok {
				return im.invalid(t, r.n, fmt.Errorf("%s: not an ID", name))
			}
			switch newID, found := im.idMap[c.ref][old]; {
			case c.ref == "users":
				vals[name] = im.user
			case found:
				vals[name] = newID
			case c.ref == t && exported[old]:
				// A row later in the same table (merged into it): set
				// once that row has its ID.
				vals[name] = nil
				self = append(self, later{col: name, ref: old})
			case !c.notNull:
				vals[name] = nil
			case t == "series_follows":
				// Exports before 2026-12 left out a followed series
				// holding none of the user's works: nothing to follow.
				skip = true
			default:
				return im.invalid(t, r.n, fmt.Errorf("%s names %s %d, which isn't in the export", name, c.ref, old))
			}
		}
		if skip {
			continue
		}
		if t == "saved_views" {
			if q, ok := vals["query"].(string); ok {
				vals["query"] = im.viewQuery(q)
			}
		}
		newID, err := im.insert(t, r, vals, hasID)
		if err != nil {
			return err
		}
		if hasID {
			im.idMap[t][r.id()] = newID
		}
		for _, s := range self {
			s.id = newID
			deferred = append(deferred, s)
		}
	}
	for _, s := range deferred {
		// #nosec G202 -- table and column names from the schema, quoted
		if _, err := im.tx.ExecContext(im.ctx, `UPDATE `+db.QuoteIdent(t)+` SET `+db.QuoteIdent(s.col)+` = ? WHERE id = ?`,
			im.idMap[t][s.ref], s.id); err != nil {
			return im.invalid(t, 0, err)
		}
	}
	return nil
}

// insert adds one row, or for a work or a shared collection the server
// already has, uses that one. It returns the row's ID.
func (im *importer) insert(t string, r row, vals map[string]any, hasID bool) (int64, error) {
	switch t {
	case "works":
		id, err := im.catalogWork(r, vals)
		if err != nil || id != 0 {
			if id != 0 {
				im.reused[t][r.id()] = true
				im.rep.WorksReused++
			}
			return id, err
		}
		if custom, _ := vals["is_custom"].(int64); custom == 1 {
			vals["created_by"] = im.user
			im.rep.CustomWorks++
		}
	case "collections":
		id, err := im.sharedCollection(vals)
		if err != nil || id != 0 {
			if id != 0 {
				im.reused[t][r.id()] = true
				im.rep.CollectionsReused++
			}
			return id, err
		}
	}
	names := make([]string, 0, len(vals))
	for name := range vals {
		names = append(names, name)
	}
	slices.Sort(names)
	args := make([]any, len(names))
	quoted := make([]string, len(names))
	for i, name := range names {
		args[i] = vals[name]
		quoted[i] = db.QuoteIdent(name)
	}
	q := `INSERT INTO ` + db.QuoteIdent(t) + ` DEFAULT VALUES` // #nosec G202 -- a table from the tables list
	if len(names) > 0 {
		q = `INSERT INTO ` + db.QuoteIdent(t) + ` (` + strings.Join(quoted, ", ") + `) VALUES (?` + strings.Repeat(", ?", len(names)-1) + `)`
	}
	res, err := im.tx.ExecContext(im.ctx, q, args...)
	if err != nil {
		return 0, im.invalid(t, r.n, err)
	}
	im.rep.Rows[t]++
	if !hasID {
		return 0, nil
	}
	return res.LastInsertId()
}

// catalogWork returns the server's live work that an exported live
// provider work is (the same type and ID at its source, as adding from
// the catalog finds it), or a season of it with the same number; 0 if
// none.
func (im *importer) catalogWork(r row, vals map[string]any) (int64, error) {
	if vals["deleted_at"] != nil || vals["merged_into"] != nil {
		return 0, nil
	}
	if custom, _ := vals["is_custom"].(int64); custom != 0 {
		return 0, nil
	}
	var id int64
	if parent, ok := r.ref("parent_id"); ok {
		if !im.reused["works"][parent] {
			return 0, nil
		}
		err := im.tx.QueryRowContext(im.ctx, `SELECT id FROM works WHERE parent_id = ? AND sort_index IS ? AND deleted_at IS NULL
			ORDER BY id LIMIT 1`, vals["parent_id"], vals["sort_index"]).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return id, err
	}
	var ext map[string]any
	if s, ok := vals["external_ids"].(string); ok {
		if json.Unmarshal([]byte(s), &ext) != nil {
			return 0, nil
		}
	}
	for _, src := range registry.Sources {
		v, ok := ext[src.ID]
		if !ok || v == nil {
			continue
		}
		err := im.tx.QueryRowContext(im.ctx, `SELECT id FROM works
			WHERE type = ? AND parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0 AND CAST(external_ids ->> ? AS TEXT) = ?
			ORDER BY id LIMIT 1`, vals["type"], "$."+src.ID, fmt.Sprint(v)).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil // the work's source is its first; others don't name it
		}
		return id, err
	}
	return 0, nil
}

// sharedCollection returns the server's live shared collection an
// exported shared one is: of the same kind with an equal provider ID, or
// with none, the same name.
func (im *importer) sharedCollection(vals map[string]any) (int64, error) {
	if vals["user_id"] != nil || vals["deleted_at"] != nil {
		return 0, nil
	}
	ext, _ := vals["external_ids"].(string)
	var id int64
	err := im.tx.QueryRowContext(im.ctx, `SELECT c.id FROM collections c
		WHERE c.user_id IS NULL AND c.deleted_at IS NULL AND c.kind = ?1 AND CASE WHEN json_valid(?2) AND ?2 <> '{}'
			THEN EXISTS (SELECT 1 FROM json_each(c.external_ids) a JOIN json_each(?2) b ON a.key = b.key
				WHERE CAST(a.value AS TEXT) = CAST(b.value AS TEXT))
			ELSE c.external_ids = '{}' AND c.name = ?3 END
		ORDER BY c.id LIMIT 1`, vals["kind"], ext, vals["name"]).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// users fills the target user's unset settings from the export's user.
func (im *importer) users(rows []row) error {
	if len(rows) > 1 {
		return im.invalid("users", 2, errors.New("more than one user"))
	}
	for _, r := range rows {
		for _, col := range userSettings {
			v := r.vals[col]
			if v == nil {
				continue
			}
			// #nosec G202 -- column names from userSettings, quoted
			res, err := im.tx.ExecContext(im.ctx, `UPDATE users SET `+db.QuoteIdent(col)+` = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
				WHERE id = ? AND `+db.QuoteIdent(col)+` IS NULL`, v, im.user)
			if err != nil {
				return im.invalid("users", r.n, err)
			}
			if n, _ := res.RowsAffected(); n > 0 {
				im.rep.Settings = append(im.rep.Settings, col)
			}
		}
	}
	return nil
}

// viewQuery rewrites the IDs of tags and people in a saved view's query
// to their new rows. An ID this server's key doesn't decode to an
// exported row (an export from another server) loses its filter.
func (im *importer) viewQuery(q string) string {
	v, err := url.ParseQuery(q)
	if err != nil {
		return q
	}
	changed := false
	for param, t := range viewFilters {
		olds, ok := v[param]
		if !ok {
			continue
		}
		var keep []string
		for _, s := range olds {
			if im.ids != nil {
				if old, ok := im.ids.Decode(s); ok {
					if id, ok := im.idMap[t][old]; ok {
						keep = append(keep, im.ids.Encode(id))
						continue
					}
				}
			}
			im.rep.FiltersDropped++
		}
		changed = true
		if keep == nil {
			v.Del(param)
		} else {
			v[param] = keep
		}
	}
	if !changed {
		return q
	}
	return v.Encode()
}

func (im *importer) invalid(t string, n int, err error) error {
	if n == 0 {
		return &Error{Code: CodeInvalid, Detail: fmt.Sprintf("%s: %v", t, err)}
	}
	return &Error{Code: CodeInvalid, Detail: fmt.Sprintf("%s row %d: %v", t, n, err)}
}

// convert reads an exported value as column c's type: from JSON (a
// json.RawMessage) or from CSV (a string; nil for an empty field, which
// is "" in a NOT NULL column).
func convert(v any, c column) (any, error) {
	switch v := v.(type) {
	case nil:
		if c.notNull && c.typ == "TEXT" {
			return "", nil
		}
		return nil, nil
	case string:
		switch c.typ {
		case "INTEGER":
			return strconv.ParseInt(v, 10, 64)
		case "REAL":
			f, err := strconv.ParseFloat(v, 64)
			if err == nil && (math.IsInf(f, 0) || math.IsNaN(f)) {
				err = errors.New("not a number")
			}
			return f, err
		}
		return v, nil
	case json.RawMessage:
		raw := strings.TrimSpace(string(v))
		switch {
		case raw == "" || raw == "null":
			return nil, nil
		case raw == "true" || raw == "false":
			if c.typ != "INTEGER" {
				return nil, errors.New("a boolean")
			}
			if raw == "true" {
				return int64(1), nil
			}
			return int64(0), nil
		case strings.HasPrefix(raw, `"`):
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return nil, err
			}
			if c.typ != "TEXT" {
				return nil, errors.New("text where a number goes")
			}
			return s, nil
		case strings.HasPrefix(raw, "{") || strings.HasPrefix(raw, "["):
			if c.typ != "TEXT" {
				return nil, errors.New("JSON where a number goes")
			}
			var compact bytes.Buffer
			if err := json.Compact(&compact, v); err != nil {
				return nil, err
			}
			return compact.String(), nil
		}
		switch c.typ {
		case "INTEGER":
			return strconv.ParseInt(raw, 10, 64)
		case "REAL":
			return strconv.ParseFloat(raw, 64)
		}
		// A JSON column holding a bare number.
		if !json.Valid(v) {
			return nil, errors.New("not JSON")
		}
		return raw, nil
	}
	return nil, fmt.Errorf("unexpected %T", v)
}

func boolCmp(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}
