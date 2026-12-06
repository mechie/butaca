package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
)

// TrashItem is something the user deleted, which can be restored.
type TrashItem struct {
	Kind      string // entry, pass, activity, recommendation, play, person, tag, view, collection
	ID        int64
	Label     string     // what it was: a title, a name
	Detail    string     // e.g. the pass's season, who recommended it
	From, To  fuzzy.Date // the days it covers: a pass's, or a play's one day in both
	EntryID   int64      // where it belonged, if anywhere
	DeletedAt string
}

// trashKinds maps a kind to its table and the query listing its deleted
// rows. Rows whose parent is itself in the Trash are left out: restoring
// the parent brings them back. {title} stands for the work's shown title
// (trashList).
var trashKinds = map[string]struct{ table, list string }{
	"entry": {"library_entries", `SELECT 'entry' AS kind, e.id AS id, {title} AS label, '' AS detail, '' AS date_from, '' AS date_to, e.id AS entry_id, e.deleted_at AS deleted_at
		FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ?1 AND e.deleted_at IS NOT NULL AND e.merged_into IS NULL`},
	"pass": {"passes", `SELECT 'pass' AS kind, p.id AS id, {title} AS label,
		coalesce(s.title, '') AS detail, coalesce(p.started, '') AS date_from, coalesce(p.finished, '') AS date_to,
		e.id AS entry_id, p.deleted_at AS deleted_at
		FROM passes p JOIN library_entries e ON e.id = p.entry_id JOIN works w ON w.id = e.work_id
		LEFT JOIN works s ON s.id = p.season_work_id
		WHERE e.user_id = ?1 AND p.deleted_at IS NOT NULL AND e.deleted_at IS NULL`},
	"activity": {"activity", `SELECT 'activity' AS kind, a.id AS id, {title} AS label, '' AS detail, a.date AS date_from, a.date AS date_to, e.id AS entry_id, a.deleted_at AS deleted_at
		FROM activity a JOIN library_entries e ON e.id = a.entry_id JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ?1 AND a.deleted_at IS NOT NULL AND e.deleted_at IS NULL`},
	"recommendation": {"recommendations", `SELECT 'recommendation' AS kind, r.id AS id, {title} AS label, coalesce(pe.name, r.free_text, '') AS detail, '' AS date_from, '' AS date_to,
		e.id AS entry_id, r.deleted_at AS deleted_at
		FROM recommendations r JOIN library_entries e ON e.id = r.entry_id JOIN works w ON w.id = e.work_id
		LEFT JOIN people pe ON pe.id = r.person_id
		WHERE e.user_id = ?1 AND r.deleted_at IS NOT NULL AND e.deleted_at IS NULL`},
	"play": {"plays", `SELECT 'play' AS kind, pl.id AS id, {title} AS label, '' AS detail, coalesce(pl.date, '') AS date_from, coalesce(pl.date, '') AS date_to,
		e.id AS entry_id, pl.deleted_at AS deleted_at
		FROM plays pl JOIN library_entries e ON e.id = pl.entry_id JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ?1 AND pl.deleted_at IS NOT NULL AND e.deleted_at IS NULL`},
	"person": {"people", `SELECT 'person' AS kind, p.id AS id, p.name AS label,
		coalesce((SELECT name FROM people m WHERE m.id = p.merged_into), '') AS detail, '' AS date_from, '' AS date_to, 0 AS entry_id, p.deleted_at AS deleted_at
		FROM people p WHERE p.user_id = ?1 AND p.deleted_at IS NOT NULL`},
	"collection": {"collections", `SELECT 'collection' AS kind, c.id AS id, c.name AS label, '' AS detail, '' AS date_from, '' AS date_to, 0 AS entry_id, c.deleted_at AS deleted_at
		FROM collections c WHERE c.user_id = ?1 AND c.deleted_at IS NOT NULL`},
	"view": {"saved_views", `SELECT 'view' AS kind, v.id AS id, v.name AS label, '' AS detail, '' AS date_from, '' AS date_to, 0 AS entry_id, v.deleted_at AS deleted_at
		FROM saved_views v WHERE v.user_id = ?1 AND v.deleted_at IS NOT NULL`},
	"tag": {"tags", `SELECT 'tag' AS kind, t.id AS id, t.name AS label, '' AS detail, '' AS date_from, '' AS date_to, 0 AS entry_id, t.deleted_at AS deleted_at FROM tags t WHERE t.user_id = ?1 AND t.deleted_at IS NOT NULL`},
}

// Trash lists the user's deleted rows, most recently deleted first.
func (s *Store) Trash(ctx context.Context, userID int64) ([]TrashItem, error) {
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(trashKinds)) {
		parts = append(parts, trashList(ctx, k))
	}
	return queryList(ctx, s.DB, func(r scanner) (TrashItem, error) {
		var t TrashItem
		return t, r.Scan(&t.Kind, &t.ID, &t.Label, &t.Detail, &t.From, &t.To, &t.EntryID, &t.DeletedAt)
	}, `SELECT * FROM (`+strings.Join(parts, "\nUNION ALL\n")+`) ORDER BY deleted_at DESC, id DESC`, userID)
}

// trashList is the listing query of a kind of trashed row.
func trashList(ctx context.Context, kind string) string {
	return strings.ReplaceAll(trashKinds[kind].list, "{title}", shownTitle(ctx, "w"))
}

func (s *Store) Restore(ctx context.Context, userID int64, kind string, id int64) error {
	k, ok := trashKinds[kind]
	if !ok {
		return ErrNotFound
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		// Reuse the listing query to check the row is the user's and in
		// the Trash.
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (`+trashList(ctx, kind)+`) WHERE id = ?2`, userID, id).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		_, err := tx.ExecContext(ctx, `UPDATE `+k.table+` SET deleted_at = NULL, updated_at = `+nowSQL+` WHERE id = ?`, id) // #nosec G202 -- k is from trashKinds
		if err != nil && kind == "entry" && strings.Contains(err.Error(), "UNIQUE") {
			return invalid("restore", "error.restore_duplicate")
		}
		if err != nil && (kind == "tag" || kind == "view") && strings.Contains(err.Error(), "UNIQUE") {
			return invalid("restore", "error.restore_duplicate")
		}
		return err
	})
}

// Change is one change_log row, with the fields that changed.
type Change struct {
	ID     int64
	At     string
	Table  string
	Op     string
	Label  string // for link rows: who or what was linked
	Fields []FieldChange
	// Undoable: a change of a kind UndoChange can reverse (it may still
	// refuse, if the row has changed again since).
	Undoable bool
	// inRange: undoable with the rest of its operation (a rematch's or a
	// merge's toast), though not on its own.
	inRange bool
}

// FieldChange is one field's value before and after a change, as JSON
// text ("" when absent). A reference column's values are the names of
// the rows it pointed to (moves).
type FieldChange struct {
	Field, Before, After string
	ref                  [2]string // a reference's row IDs, before and after
}

// historyChildren are the tables whose rows hang off an entry by their
// entry_id; HistoryTables is every table an entry's history shows.
var (
	historyChildren = []string{"passes", "activity", "recommendations", "entry_tags", "plays"}
	HistoryTables   = append([]string{"library_entries", "works", "pass_people"}, historyChildren...)
)

// History returns the change log of an entry: the entry itself, its work
// and seasons, and every pass, activity row, recommendation, tag and
// companion hanging off it. Newest first.
//
// Works are shared, so not every change to one is the user's to see: a
// custom work's changes belong to whoever entered it (they hold what that
// user typed, and stay theirs after a match brings the work into the
// catalog), and provider changes show from when the entry got this work,
// so they don't say when someone else added it.
func (s *Store) History(ctx context.Context, userID, entryID int64) ([]Change, error) {
	var workID int64
	err := s.DB.QueryRowContext(ctx, `SELECT work_id FROM library_entries WHERE id = ? AND user_id = ?`, entryID, userID).Scan(&workID)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	type logged struct {
		Change
		before, after string
	}
	rows, err := queryList(ctx, s.DB, func(r scanner) (logged, error) {
		var l logged
		var before, after sql.NullString
		if err := r.Scan(&l.ID, &l.At, &l.Table, &l.Op, &before, &after, &l.Label); err != nil {
			return l, err
		}
		l.before, l.after = before.String, after.String
		l.Fields = diff(l.before, l.after)
		l.Undoable = undoable(l.Table, l.Op)
		return l, nil
	}, `WITH my_passes AS (SELECT id FROM passes WHERE entry_id = ?2)
		SELECT c.id, c.at, c.table_name, c.op, c.before, c.after,
			coalesce(CASE c.table_name
				WHEN 'pass_people' THEN (SELECT name FROM people WHERE id = coalesce(c.after ->> 'person_id', c.before ->> 'person_id'))
				WHEN 'entry_tags' THEN (SELECT name FROM tags WHERE id = coalesce(c.after ->> 'tag_id', c.before ->> 'tag_id'))
				WHEN 'recommendations' THEN (SELECT name FROM people WHERE id = coalesce(c.after ->> 'person_id', c.before ->> 'person_id'))
			END, '')
		FROM change_log c
		WHERE (c.user_id = ?1 AND (
				(c.table_name = 'library_entries' AND c.row_id = ?2)
				OR (c.table_name IN ('`+strings.Join(historyChildren, "', '")+`')
					AND coalesce(c.after ->> 'entry_id', c.before ->> 'entry_id') = ?2)
				OR (c.table_name = 'pass_people'
					AND coalesce(c.after ->> 'pass_id', c.before ->> 'pass_id') IN (SELECT id FROM my_passes))))
			OR (c.table_name = 'works' AND (c.row_id = ?3 OR c.row_id IN (SELECT id FROM works WHERE parent_id = ?3))
				AND (c.user_id = ?1 OR (c.user_id IS NULL AND c.id > (
					SELECT coalesce(max(e.id), 0) FROM change_log e
					WHERE e.table_name = 'library_entries' AND e.row_id = ?2
						AND (e.op = 'insert' OR e.before ->> 'work_id' IS NOT e.after ->> 'work_id')))))
		ORDER BY c.id DESC`, userID, entryID, workID)
	if err != nil {
		return nil, err
	}
	out := make([]Change, len(rows))
	for i, l := range rows {
		c := l.Change
		c.inRange = c.Undoable
		if c.Op == "update" {
			moves, err := s.moves(ctx, userID, l.before, l.after)
			if err != nil {
				return nil, err
			}
			for _, m := range moves {
				own, err := s.seasonOf(ctx, workID, m)
				if err != nil {
					return nil, err
				}
				c.Undoable = c.Undoable && own
			}
			c.Fields = append(c.Fields, moves...)
		}
		out[i] = c
	}
	return out, nil
}

// moves lists the rows an update moved another between (a rematch's work,
// a merge's entry or person, a pass's season), named rather than by ID.
func (s *Store) moves(ctx context.Context, userID int64, before, after string) ([]FieldChange, error) {
	var b, a map[string]json.RawMessage
	json.Unmarshal([]byte(before), &b)
	json.Unmarshal([]byte(after), &a)
	var out []FieldChange
	for _, k := range slices.Sorted(maps.Keys(a)) {
		if k == "id" || !isRowRef(k) || string(b[k]) == string(a[k]) {
			continue
		}
		f := FieldChange{Field: k}
		var err error
		if f.Before, err = s.refName(ctx, userID, k, show(b[k])); err != nil {
			return nil, err
		}
		if f.After, err = s.refName(ctx, userID, k, show(a[k])); err != nil {
			return nil, err
		}
		f.ref = [2]string{show(b[k]), show(a[k])}
		out = append(out, f)
	}
	return out, nil
}

// refName names the row a reference column points to, or "".
func (s *Store) refName(ctx context.Context, userID int64, col, id string) (string, error) {
	var q string
	args := []any{id}
	switch col {
	case "work_id", "season_work_id":
		q = `SELECT title FROM works WHERE id = ?`
	case "entry_id":
		q = `SELECT w.title FROM library_entries e JOIN works w ON w.id = e.work_id WHERE e.id = ? AND e.user_id = ?`
		args = append(args, userID)
	case "person_id":
		q = `SELECT name FROM people WHERE id = ? AND user_id = ?`
		args = append(args, userID)
	}
	if q == "" || id == "" {
		return "", nil
	}
	var name sql.NullString
	err := s.DB.QueryRowContext(ctx, q, args...).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name.String, err
}

// seasonOf says whether undoing move m keeps the row within work: a pass
// going back to another season of the show (or to the whole show). A
// rematch or a merge moves more than one row, so undoing one of its moves
// alone would leave the rest behind; it's undone the way it was done.
func (s *Store) seasonOf(ctx context.Context, workID int64, m FieldChange) (bool, error) {
	if m.Field != "season_work_id" {
		return false, nil
	}
	var ok bool
	err := s.DB.QueryRowContext(ctx, `SELECT nullif(?1, '') IS NULL OR EXISTS (SELECT 1 FROM works WHERE id = ?1 AND parent_id = ?2)`,
		m.ref[0], workID).Scan(&ok)
	return ok, err
}

// diff lists the fields that differ between two JSON objects (an insert
// has only after, a delete only before), skipping ids: a row ID shown
// would be a raw integer (internal/pid), the change's Label already
// names who or what a link row links, and moves names what an update
// moved.
func diff(before, after string) []FieldChange {
	var b, a map[string]json.RawMessage
	json.Unmarshal([]byte(before), &b)
	json.Unmarshal([]byte(after), &a)
	keys := map[string]bool{}
	for k := range b {
		keys[k] = true
	}
	for k := range a {
		keys[k] = true
	}
	var out []FieldChange
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		if isRowRef(k) || k == "created_at" || k == "added_at" {
			continue
		}
		bv, av := show(b[k]), show(a[k])
		if bv == av {
			continue
		}
		// An insert's NULL fields say nothing.
		if b == nil && av == "" {
			continue
		}
		out = append(out, FieldChange{Field: k, Before: bv, After: av})
	}
	return out
}

// isRowRef says whether a logged column holds a row ID: id, the foreign
// keys named *_id, and those that aren't (merged_into, created_by).
func isRowRef(col string) bool {
	return col == "id" || strings.HasSuffix(col, "_id") || col == "merged_into" || col == "created_by"
}

// show renders a JSON value for display: strings unquoted, null empty.
func show(v json.RawMessage) string {
	if v == nil || string(v) == "null" {
		return ""
	}
	var str string
	if json.Unmarshal(v, &str) == nil {
		return str
	}
	return fmt.Sprint(string(v))
}
