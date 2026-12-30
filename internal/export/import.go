package export

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/provider/registry"
	"github.com/ncruces/go-sqlite3"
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
	NewUser           bool           // the user was added with the import (ImportLogin)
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
	// Asked again with its details.
	"steam_wishlist": {"cover_path": true, "cover_url": true, "asked_at": true},
	"store_games":    {"cover_path": true, "cover_from": true, "igdb_cover": true, "matched_at": true},
	"store_wishes":   {"cover_path": true, "cover_from": true, "igdb_cover": true, "asked_at": true},
	"collections":    {"synced_at": true},
}

// userSettings are the users columns an import fills when they're unset.
var userSettings = []string{"locale", "theme", "steam_id", "steam_wishlist"}

// steamAccount are the columns of steam_games about the account they were
// read for, which SetSteamID clears for another.
var steamAccount = []string{"minutes", "last_played", "counted", "counted_at", "unrecorded_at", "achievements", "unlocked", "unlocks_for", "undated_at"}

// playtimeSchema is the first schema whose exports say how much of a Steam
// game's play is recorded.
const playtimeSchema = 40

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
	// The server's live catalog works and shared collections by what
	// finds them, read before any row goes in.
	works       map[catalogKey]int64
	collections map[catalogKey]int64
	genres      []string // Butaca's genre IDs (nil until the first custom work's)
	otherSteam  bool     // the user has a Steam account that isn't the export's
}

// catalogKey finds a catalog work (kind its type) or a shared collection
// (kind its kind) by a provider ID, or a collection without one by name
// (source "").
type catalogKey struct{ kind, source, value string }

// Import adds an export's rows to an empty library, the user's, in one
// transaction, ctx's if it carries one (rolled back if dry, which is
// an error in ctx's). Every row gets a new ID and the
// references between them follow, read from the schema's foreign keys;
// the server's own live provider works and shared collections are used
// where the export has the same ones. docs/schema.md, "Import", says
// the rest. ids decodes and encodes the IDs in saved views' queries (nil:
// their filters by tag and person are dropped).
func Import(ctx context.Context, d *sql.DB, userID int64, data *Data, ids *pid.Codec, dry bool) (Report, error) {
	return importInto(ctx, d, userID, "", data, ids, dry)
}

// ImportLogin is Import into the library of the user signed in as login,
// added with the import when there's none yet. Nothing is written on a
// dry run, a new user included.
func ImportLogin(ctx context.Context, d *sql.DB, login string, data *Data, ids *pid.Codec, dry bool) (Report, error) {
	userID, err := UserID(ctx, d, login)
	if errors.Is(err, ErrUnknownLogin) {
		userID, err = 0, nil
	}
	if err != nil {
		return Report{Rows: map[string]int{}}, err
	}
	return importInto(ctx, d, userID, login, data, ids, dry)
}

// addUser adds the user signed in as login, named as a new login is
// (store.Shared.EnsureUser).
func addUser(ctx context.Context, tx *sql.Tx, login string) (int64, error) {
	name, _, _ := strings.Cut(login, "@")
	res, err := tx.ExecContext(ctx, `INSERT INTO users (display_name, auth_subject) VALUES (?, ?)`, name, login)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// errDry rolls a dry run back.
var errDry = errors.New("a dry run needs a transaction of its own")

// importInto imports data into userID's library, or with userID 0, a new
// user's signed in as login.
func importInto(ctx context.Context, d *sql.DB, userID int64, login string, data *Data, ids *pid.Codec, dry bool) (Report, error) {
	var rep Report
	err := db.InTx(ctx, d, func(ctx context.Context, tx *sql.Tx) error {
		var err error
		if rep, err = importRows(ctx, tx, userID, login, data, ids); err == nil && dry {
			err = errDry
		}
		return err
	})
	if errors.Is(err, errDry) && !db.Carried(ctx) {
		err = nil
	}
	return rep, err
}

func importRows(ctx context.Context, tx *sql.Tx, userID int64, login string, data *Data, ids *pid.Codec) (Report, error) {
	rep := Report{Rows: map[string]int{}}
	version, err := db.SchemaVersion(ctx, tx)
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
	for _, name := range data.tableNames() {
		if !known[name] {
			return rep, fileError(CodeNotExport, "unknown table %s", name)
		}
	}
	if userID == 0 {
		if userID, err = addUser(ctx, tx, login); err != nil {
			return rep, err
		}
		rep.NewUser = true
	}
	empty, err := Empty(ctx, tx, userID)
	if err != nil {
		return rep, err
	}
	if !empty {
		return rep, &Error{Code: CodeNotEmpty}
	}
	im := &importer{ctx: ctx, tx: tx, user: userID, ids: ids, data: data, rep: &rep,
		idMap: map[string]map[int64]int64{}, reused: map[string]map[int64]bool{}}
	if err := im.loadWorks(); err != nil {
		return rep, err
	}
	if err := im.loadCollections(); err != nil {
		return rep, err
	}
	for _, t := range tables {
		if err := im.table(t.name); err != nil {
			return Report{Rows: map[string]int{}}, err
		}
	}
	// The accounts store games came from aren't in an export: without one
	// they'd count as owned with no way to see or remove them.
	if _, err := tx.ExecContext(ctx, `INSERT INTO store_accounts (user_id, service, synced_at)
		SELECT DISTINCT user_id, service, ? FROM store_games WHERE user_id = ? AND gone_at IS NULL ON CONFLICT DO NOTHING`,
		db.Time(time.Now()), userID); err != nil {
		return rep, err
	}
	err = tx.QueryRowContext(ctx, `SELECT count(*) FROM matches WHERE user_id = ? AND status = 'pending'`, userID).Scan(&rep.PendingMatches)
	return rep, err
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
	read := func(n int, raw map[string]any) (row, error) {
		r := row{n: n, vals: map[string]any{}}
		for name, v := range raw {
			c, ok := cols[name]
			if !ok {
				return r, im.invalid(t, r.n, fmt.Errorf("no column %s on this server", name))
			}
			if importOmit[t][name] {
				continue
			}
			cv, err := convert(v, c)
			if err != nil {
				return r, im.invalid(t, r.n, fmt.Errorf("%s: %w", name, err))
			}
			r.vals[name] = cv
		}
		return r, nil
	}
	// A first pass checks every row and notes its ID, keeping none but the
	// user's: an export's rows as maps take many times the file's size.
	exported := map[int64]bool{}
	seasons := map[int]bool{} // works naming a parent, by row number
	var users []row
	err = im.data.each(t, func(n int, raw map[string]any) error {
		r, err := read(n, raw)
		if err != nil {
			return err
		}
		if hasID {
			id := r.id()
			if id <= 0 || exported[id] {
				return im.invalid(t, r.n, errors.New("missing or repeated id"))
			}
			exported[id] = true
		}
		switch {
		case t == "users":
			users = append(users, r)
		case t == "works" && r.vals["parent_id"] != nil:
			seasons[n] = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	if t == "users" {
		return im.users(users)
	}
	im.idMap[t] = map[int64]int64{}
	im.reused[t] = map[int64]bool{}
	type later struct {
		col     string
		id, ref int64 // the new row, and the old row it names
	}
	var deferred []later
	add := func(r row) error {
		if im.otherSteam && t == "steam_unlocks" {
			return nil
		}
		if t == "collection_works" {
			if c, _ := r.ref("collection_id"); im.reused["collections"][c] {
				return nil // the server's own series keeps its own works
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
			case t == "matches":
				// They also left out the imported work an accepted match
				// merged away: its match goes too, as Undo has nothing
				// to bring back.
				skip = true
			default:
				return im.invalid(t, r.n, fmt.Errorf("%s names %s %d, which isn't in the export", name, c.ref, old))
			}
		}
		if skip {
			return nil
		}
		if t == "steam_games" && im.data.Header.SchemaVersion < playtimeSchema {
			// As the migration has it for the games already there.
			if n, _ := vals["minutes"].(int64); n > 0 || vals["last_played"] == nil {
				vals["counted"], vals["counted_at"] = n, vals["synced_at"]
			}
		}
		if im.otherSteam && t == "steam_games" {
			for _, c := range steamAccount {
				delete(vals, c)
			}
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
		if im.reused[t][r.id()] {
			return nil // the server's own row stays as it is
		}
		for _, s := range self {
			s.id = newID
			deferred = append(deferred, s)
		}

		return nil
	}
	// Shows before their seasons, so a season finds its show's new ID.
	for _, season := range []bool{false, true} {
		err := im.data.each(t, func(n int, raw map[string]any) error {
			if seasons[n] != season {
				return nil
			}
			r, err := read(n, raw)
			if err != nil {
				return err
			}
			return add(r)
		})
		if err != nil {
			return err
		}
		if len(seasons) == 0 {
			break
		}
	}
	for _, s := range deferred {
		// #nosec G202 -- table and column names from the schema, quoted
		if _, err := im.tx.ExecContext(im.ctx, `UPDATE `+db.QuoteIdent(t)+` SET `+db.QuoteIdent(s.col)+` = ? WHERE id = ?`,
			im.idMap[t][s.ref], s.id); err != nil {
			return im.refused(t, 0, err)
		}
	}
	return nil
}

// insert adds one row, or for a work or a shared collection the server
// already has, uses that one. It returns the row's ID.
func (im *importer) insert(t string, r row, vals map[string]any, hasID bool) (int64, error) {
	var work catalogKey // a provider work added: later rows of it are this one
	switch t {
	case "works":
		var id int64
		var err error
		id, work, err = im.catalogWork(r, vals)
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
			if vals["custom_genres"], err = im.customGenres(vals["custom_genres"]); err != nil {
				return 0, err
			}
		} else {
			vals["custom_genres"] = nil
		}
	case "recommendations":
		if vals["free_text"] == "" {
			vals["free_text"] = nil // a recommender is a person or some text, never empty text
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
		return 0, im.refused(t, r.n, err)
	}
	im.rep.Rows[t]++
	if !hasID {
		return 0, nil
	}
	id, err := res.LastInsertId()
	if work != (catalogKey{}) {
		im.works[work] = id
	}
	return id, err
}

// customGenres is an exported custom_genres as the edit form would save
// it (store's customGenres): the genre IDs genre_names knows of a JSON list
// of strings, sorted and once each; anything else is none.
func (im *importer) customGenres(v any) (any, error) {
	s, _ := v.(string)
	var ids []string
	if json.Unmarshal([]byte(s), &ids) != nil {
		return nil, nil
	}
	if im.genres == nil {
		rows, err := im.tx.QueryContext(im.ctx, `SELECT DISTINCT genre FROM genre_names`)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		im.genres = []string{}
		for rows.Next() {
			var g string
			if err := rows.Scan(&g); err != nil {
				return nil, err
			}
			im.genres = append(im.genres, g)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	ids = slices.DeleteFunc(ids, func(id string) bool { return !slices.Contains(im.genres, id) })
	if len(ids) == 0 {
		return nil, nil
	}
	slices.Sort(ids)
	b, err := json.Marshal(slices.Compact(ids))
	return string(b), err
}

// catalogWork returns the server's live work that an exported live
// provider work is (the same type and ID at its source, as adding from
// the catalog finds it), or a season of it with the same number; 0 if
// none. A provider work the server lacks comes with its key, under which
// the work added for it is found.
func (im *importer) catalogWork(r row, vals map[string]any) (int64, catalogKey, error) {
	// The export's own values: a merged_into naming a later row is
	// still unset in vals.
	if r.vals["deleted_at"] != nil || r.vals["merged_into"] != nil {
		return 0, catalogKey{}, nil
	}
	if custom, _ := vals["is_custom"].(int64); custom != 0 {
		return 0, catalogKey{}, nil
	}
	var id int64
	if parent, ok := r.ref("parent_id"); ok {
		if !im.reused["works"][parent] {
			return 0, catalogKey{}, nil
		}
		err := im.tx.QueryRowContext(im.ctx, `SELECT id FROM works WHERE parent_id = ? AND sort_index IS ? AND deleted_at IS NULL
			ORDER BY id LIMIT 1`, vals["parent_id"], vals["sort_index"]).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, catalogKey{}, nil
		}
		return id, catalogKey{}, err
	}
	ext, _ := vals["external_ids"].(string)
	ids := providerIDs(ext)
	typ, _ := vals["type"].(string)
	for _, src := range registry.Sources {
		v, ok := ids[src.ID]
		if !ok {
			continue
		}
		// The work's source is its first; others don't name it.
		k := catalogKey{typ, src.ID, v}
		return im.works[k], k, nil
	}
	return 0, catalogKey{}, nil
}

// loadWorks reads the server's live provider works (not seasons) by type
// and provider ID, the first of each.
func (im *importer) loadWorks() error {
	im.works = map[catalogKey]int64{}
	rows, err := im.tx.QueryContext(im.ctx, `SELECT id, type, external_ids FROM works
		WHERE parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0 AND external_ids <> '{}' ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var typ, ext string
		if err := rows.Scan(&id, &typ, &ext); err != nil {
			return err
		}
		im.addWork(id, typ, ext)
	}
	return rows.Err()
}

// addWork makes a provider work findable by its IDs, unless another
// already is.
func (im *importer) addWork(id int64, typ, ext string) {
	for src, v := range providerIDs(ext) {
		if k := (catalogKey{typ, src, v}); im.works[k] == 0 {
			im.works[k] = id
		}
	}
}

// providerIDs reads an external_ids object: each ID as text, as SQLite
// gives it (a number as written), nulls left out.
func providerIDs(ext string) map[string]string {
	dec := json.NewDecoder(strings.NewReader(ext))
	dec.UseNumber()
	var raw map[string]any
	if dec.Decode(&raw) != nil {
		return nil
	}
	ids := make(map[string]string, len(raw))
	for k, v := range raw {
		switch v := v.(type) {
		case json.Number:
			ids[k] = v.String()
		case string:
			ids[k] = v
		}
	}
	return ids
}

// sharedCollection returns the server's live shared collection an
// exported shared one is: of the same kind with an equal provider ID, or
// with none, the same name.
func (im *importer) sharedCollection(vals map[string]any) (int64, error) {
	if vals["user_id"] != nil || vals["deleted_at"] != nil {
		return 0, nil
	}
	kind, _ := vals["kind"].(string)
	ext, _ := vals["external_ids"].(string)
	ids := providerIDs(ext)
	if len(ids) == 0 {
		name, _ := vals["name"].(string)
		return im.collections[catalogKey{kind, "", name}], nil
	}
	// Several IDs may each find one: the first by key wins.
	for _, src := range slices.Sorted(maps.Keys(ids)) {
		if id := im.collections[catalogKey{kind, src, ids[src]}]; id != 0 {
			return id, nil
		}
	}
	return 0, nil
}

// loadCollections reads the server's live shared collections by kind and
// each provider ID, or with none, by name; the first of each.
func (im *importer) loadCollections() error {
	im.collections = map[catalogKey]int64{}
	rows, err := im.tx.QueryContext(im.ctx, `SELECT id, kind, name, external_ids FROM collections
		WHERE user_id IS NULL AND deleted_at IS NULL ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var kind, name, ext string
		if err := rows.Scan(&id, &kind, &name, &ext); err != nil {
			return err
		}
		keys := []catalogKey{{kind, "", name}}
		if ids := providerIDs(ext); len(ids) > 0 {
			keys = keys[:0]
			for src, v := range ids {
				keys = append(keys, catalogKey{kind, src, v})
			}
		}
		for _, k := range keys {
			if im.collections[k] == 0 {
				im.collections[k] = id
			}
		}
	}
	return rows.Err()
}

// users fills the target user's unset settings from the export's user.
func (im *importer) users(rows []row) error {
	if len(rows) > 1 {
		return im.invalid("users", 2, errors.New("more than one user"))
	}
	var steamID any // unknown without a row
	for _, r := range rows {
		steamID = r.vals["steam_id"]
	}
	if err := im.tx.QueryRowContext(im.ctx, `SELECT steam_id IS NOT NULL AND steam_id IS NOT ? FROM users WHERE id = ?`,
		steamID, im.user).Scan(&im.otherSteam); err != nil {
		return err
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
				return im.refused("users", r.n, err)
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

// refused is invalid for a write the schema's constraints refused. Another
// error, such as a full disk, isn't the row's fault.
func (im *importer) refused(t string, n int, err error) error {
	if errors.Is(err, sqlite3.CONSTRAINT) {
		return im.invalid(t, n, err)
	}
	return fmt.Errorf("%s row %d: %w", t, n, err)
}

func (im *importer) invalid(t string, n int, err error) error {
	e := &Error{Code: CodeInvalid, Detail: fmt.Sprintf("%s row %d: %v", t, n, err), Table: t, Row: n}
	if n == 0 {
		e.Detail = fmt.Sprintf("%s: %v", t, err)
	}
	return e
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
