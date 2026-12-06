package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
)

// undoTables are the tables whose changes can be undone from an entry's
// history, and whether each soft-deletes (false: a link table, whose rows
// are deleted and inserted).
var undoTables = map[string]bool{
	"library_entries": true,
	"passes":          true,
	"activity":        true,
	"recommendations": true,
	"plays":           true,
	"entry_tags":      false,
	"pass_people":     false,
}

// undoable says whether a change of this kind can be undone. Catalog
// changes (works) are shared and come from providers; an entry is added
// and deleted through its own pages (the Trash restores it).
func undoable(table, op string) bool {
	soft, ok := undoTables[table]
	switch {
	case !ok:
		return false
	case table == "library_entries":
		return op == "update"
	case soft:
		return op == "insert" || op == "update" || op == "delete" || op == "restore"
	}
	return op == "insert" || op == "delete"
}

// UndoChange reverses one change in an entry's history: an update's
// fields go back to what they were, an added row is deleted (to the
// Trash), a deleted one restored. It's refused when the fields have
// changed again since (undo the later change first). The undo is itself
// a change, logged like any other.
func (s *Store) UndoChange(ctx context.Context, userID, entryID, changeID int64) error {
	changes, err := s.History(ctx, userID, entryID)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(changes, func(c Change) bool { return c.ID == changeID })
	if i < 0 || !changes[i].Undoable {
		return ErrNotFound
	}
	return s.tx(ctx, func(tx *sql.Tx) error { return undoChange(ctx, tx, changes[i]) })
}

func undoChange(ctx context.Context, tx *sql.Tx, c Change) error {
	var rowID int64
	var before, after sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT row_id, before, after FROM change_log WHERE id = ?`, c.ID).Scan(&rowID, &before, &after)
	if err != nil {
		return err
	}
	cols, err := queryList(ctx, tx, func(r scanner) (string, error) {
		var n string
		return n, r.Scan(&n)
	}, `SELECT name FROM pragma_table_info(?)`, c.Table)
	if err != nil {
		return err
	}
	// The statements below build SQL from t and from cols: the table is one
	// of undoTables (Undoable says so) and the fields are its columns.
	t := quoteIdent(c.Table)
	// matches checks that the row's columns still hold the values in
	// the JSON object state (as the change left them).
	matches := func(state string, fields []string) (bool, error) {
		if len(fields) == 0 {
			return true, nil
		}
		var conds []string
		var args []any
		for _, f := range fields {
			v, col := jsonValue(f)
			conds = append(conds, v+" IS "+col)
			args = append(args, state)
		}
		args = append(args, rowID)
		var ok bool
		err := tx.QueryRowContext(ctx, `SELECT `+strings.Join(conds, " AND ")+` FROM `+t+` WHERE rowid = ?`, args...).Scan(&ok)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return ok, err
	}
	changed := invalid("undo", "error.undo_changed")
	soft := undoTables[c.Table]
	switch {
	case c.Op == "update":
		fields := changedFields(before.String, after.String, cols)
		ok, err := matches(after.String, fields)
		if err != nil {
			return err
		}
		if !ok || len(fields) == 0 {
			return changed
		}
		var sets []string
		var args []any
		for _, f := range fields {
			v, _ := jsonValue(f)
			sets = append(sets, quoteIdent(f)+" = "+v)
			args = append(args, before.String)
		}
		args = append(args, rowID)
		_, err = tx.ExecContext(ctx, `UPDATE `+t+` SET `+strings.Join(sets, ", ")+`, updated_at = `+nowSQL+` WHERE rowid = ?`, args...) // #nosec G202 -- see t
		return err
	case soft && (c.Op == "insert" || c.Op == "restore"):
		ok, err := matches(after.String, []string{"deleted_at"})
		if err != nil {
			return err
		}
		if !ok {
			return changed
		}
		_, err = tx.ExecContext(ctx, `UPDATE `+t+` SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+` WHERE rowid = ?`, rowID) // #nosec G202 -- see t
		return err
	case soft && c.Op == "delete":
		ok, err := matches(after.String, []string{"deleted_at"})
		if err != nil {
			return err
		}
		if !ok {
			return changed
		}
		_, err = tx.ExecContext(ctx, `UPDATE `+t+` SET deleted_at = NULL, updated_at = `+nowSQL+` WHERE rowid = ?`, rowID) // #nosec G202 -- see t
		return err
	case c.Op == "insert":
		// A link added: remove it, if it's still there.
		keys := linkKeys(after.String, cols)
		res, err := tx.ExecContext(ctx, `DELETE FROM `+t+` WHERE `+keys.where, keys.args...) // #nosec G202 -- see t
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return changed
		}
		return nil
	case c.Op == "delete":
		// A link removed: put it back, unless it's been added again.
		keys := linkKeys(before.String, cols)
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM `+t+` WHERE `+keys.where, keys.args...).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return changed
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO `+t+` (`+keys.cols+`) VALUES (`+keys.values+`)`, keys.args...) // #nosec G202 -- see t
		return err
	}
	return ErrNotFound
}

// jsonValue is an SQL expression reading field f from a JSON object
// (one argument), as the column stores it; column is the column's value
// in the same form, for comparing.
func jsonValue(f string) (value, column string) {
	path := "'$." + f + "'"
	if jsonColumns[f] {
		return "json(nullif(? -> " + path + ", 'null'))", "json(" + quoteIdent(f) + ")"
	}
	return "(? ->> " + path + ")", quoteIdent(f)
}

// jsonColumns hold JSON (see internal/db/audit.go).
var jsonColumns = map[string]bool{"details": true, "external_ids": true}

// changedFields lists the columns an update changed, leaving out ids and
// timestamps, and anything that isn't a column of the table.
func changedFields(before, after string, cols []string) []string {
	var b, a map[string]json.RawMessage
	json.Unmarshal([]byte(before), &b)
	json.Unmarshal([]byte(after), &a)
	var out []string
	for _, k := range slices.Sorted(maps.Keys(a)) {
		switch k {
		case "id", "user_id", "entry_id", "created_at", "added_at", "updated_at", "deleted_at":
			continue
		}
		if slices.Contains(cols, k) && string(b[k]) != string(a[k]) {
			out = append(out, k)
		}
	}
	return out
}

type linkRow struct {
	where, cols, values string
	args                []any // the row's JSON, once per column
}

// linkKeys turns a link row's JSON into the SQL to find or insert it.
func linkKeys(state string, cols []string) linkRow {
	var m map[string]json.RawMessage
	json.Unmarshal([]byte(state), &m)
	var l linkRow
	var conds, names, values []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if !slices.Contains(cols, k) {
			continue
		}
		v, col := jsonValue(k)
		conds = append(conds, col+" IS "+v)
		names = append(names, quoteIdent(k))
		values = append(values, v)
		l.args = append(l.args, state)
	}
	l.where = strings.Join(conds, " AND ")
	l.cols = strings.Join(names, ", ")
	l.values = strings.Join(values, ", ")
	return l
}

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// LastChange is the newest change in an entry's history, 0 when it has
// none: taken before and after a tap, it brackets what the tap changed.
func (s *Store) LastChange(ctx context.Context, userID, entryID int64) (int64, error) {
	changes, err := s.History(ctx, userID, entryID)
	if err != nil || len(changes) == 0 {
		return 0, err
	}
	return changes[0].ID, nil
}

// UndoChanges reverses an entry's undoable changes from from to to, newest
// first: everything one tap did, for its toast's Undo. Either all of them
// are undone or none is.
func (s *Store) UndoChanges(ctx context.Context, userID, entryID, from, to int64) error {
	changes, err := s.History(ctx, userID, entryID)
	if err != nil {
		return err
	}
	changes = slices.DeleteFunc(changes, func(c Change) bool { return c.ID < from || c.ID > to || !c.Undoable })
	if len(changes) == 0 {
		return ErrNotFound
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, c := range changes {
			if err := undoChange(ctx, tx, c); err != nil {
				return err
			}
		}
		return nil
	})
}
