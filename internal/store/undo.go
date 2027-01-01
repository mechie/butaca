package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/rank"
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
	"play_players":    false,
	"entry_tags":      false,
	"entry_owned":     false,
	"pass_people":     false,
	"steam_playtime":  true,
}

// undoable says whether a change of this kind can be undone. Catalog
// changes (works) are shared and come from providers; an entry is added
// and deleted through its own pages (the Trash restores it).
func undoable(table, op string) bool {
	soft, ok := undoTables[table]
	switch {
	case !ok:
		return false
	case table == "library_entries", table == "steam_playtime":
		return op == "update"
	case soft:
		return op == "insert" || op == "update" || op == "delete" || op == "restore"
	}
	return op == "insert" || op == "delete"
}

// UndoChange reverses one change in an entry's history: an update's
// fields go back to what they were, an added row is deleted (to the
// Trash), a deleted one restored. It's refused when the fields have
// changed again since (undo the later change first). A save of a play goes
// back whole, by the ID History gives it. The undo is itself a change,
// logged like any other.
func (s *Store) UndoChange(ctx context.Context, userID, entryID, changeID int64) error {
	changes, err := s.history(ctx, userID, entryID, changeID, changeID, 1)
	if err != nil {
		return err
	}
	if len(changes) == 0 || !changes[0].Undoable {
		return ErrNotFound
	}
	if changes[0].playID != 0 {
		return s.undoPlay(ctx, userID, entryID, changeID)
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		return undoLeavingEntryWhole(ctx, tx, entryID, func() error {
			if changes[0].Table == "passes" {
				return undoPassChange(ctx, tx, userID, entryID, changes[0])
			}
			return undoChange(ctx, tx, changes[0])
		})
	})
}

// undoLeavingEntryWhole runs an undo of the entry's changes, refusing
// it on an entry merged away since (a stale toast or history page: its
// rows belong to the other entry now), and one that leaves the entry on
// a work that's gone or more of its live passes off its work's live
// seasons than before (a Fix match undone after a pass was logged on the
// new work's season, or back onto a work merged away since), or that
// gives it a board game's rating, or a store a game is owned on, though
// it's another type by now, or that leaves someone the winner of a play
// nobody wins (its outcome changed apart from its players).
func undoLeavingEntryWhole(ctx context.Context, tx *sql.Tx, entryID int64, undo func() error) error {
	type state struct {
		merged, gone, misrated, misowned bool
		off, miswon                      int
	}
	check := func() (st state, err error) {
		err = tx.QueryRowContext(ctx, `SELECT e.merged_into IS NOT NULL, w.deleted_at IS NOT NULL,
			w.type <> 'board_game' AND (e.score IS NOT NULL OR e.score_declined = 1),
			w.type <> 'game' AND EXISTS (SELECT 1 FROM entry_owned o WHERE o.entry_id = e.id),
			(SELECT count(*) FROM passes p WHERE p.entry_id = e.id AND p.deleted_at IS NULL AND p.season_work_id IS NOT NULL
				AND NOT EXISTS (SELECT 1 FROM works sw WHERE sw.id = p.season_work_id AND sw.parent_id = e.work_id AND sw.deleted_at IS NULL))
			, (SELECT count(*) FROM plays pl WHERE pl.entry_id = e.id AND pl.outcome <> 'competitive'
				AND EXISTS (SELECT 1 FROM play_players pp WHERE pp.play_id = pl.id AND pp.is_winner))
			FROM library_entries e JOIN works w ON w.id = e.work_id WHERE e.id = ?`, entryID).Scan(&st.merged, &st.gone, &st.misrated, &st.misowned, &st.off, &st.miswon)
		return st, err
	}
	before, err := check()
	if err != nil {
		return err
	}
	if before.merged {
		return invalid("undo", "error.undo_changed")
	}
	if err := undo(); err != nil {
		return err
	}
	after, err := check()
	if err != nil {
		return err
	}
	if after.gone && !before.gone || after.misrated && !before.misrated || after.misowned && !before.misowned || after.off > before.off || after.miswon > before.miswon {
		return invalid("undo", "error.undo_changed")
	}
	return nil
}

func undoChange(ctx context.Context, tx *sql.Tx, c Change) error {
	var rowID int64
	var before, after sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT row_id, before, after FROM change_log WHERE id = ?`, c.ID).Scan(&rowID, &before, &after)
	if err != nil {
		return err
	}
	cols, err := queryList(ctx, tx, scanOne[string], `SELECT name FROM pragma_table_info(?)`, c.Table)
	if err != nil {
		return err
	}
	// The statements below build SQL from t and from cols: the table is one
	// of undoTables (Undoable says so) and the fields are its columns.
	t := db.QuoteIdent(c.Table)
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
			if f == "score_declined" {
				v = "coalesce(" + v + ", 0)" // absent from changes older than the column
			}
			conds = append(conds, v+" IS "+col)
			args = append(args, state)
		}
		args = append(args, rowID)
		var ok bool
		// #nosec G202 -- see t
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
		ok, err := matches(after.String, withRating(fields))
		if err != nil {
			return err
		}
		if !ok || len(fields) == 0 {
			return changed
		}
		moved := slices.Contains(fields, "work_id") // only library_entries has one
		var games string
		if moved {
			if games, err = storeGamesFollowed(ctx, tx, rowID, c.ID); err != nil {
				return err
			}
		}
		var sets []string
		var args []any
		for _, f := range fields {
			v, _ := jsonValue(f)
			sets = append(sets, db.QuoteIdent(f)+" = "+v)
			args = append(args, before.String)
		}
		args = append(args, rowID)
		_, err = tx.ExecContext(ctx, `UPDATE `+t+` SET `+strings.Join(sets, ", ")+`, updated_at = `+nowSQL+` WHERE rowid = ?`, args...) // #nosec G202 -- see t
		if err != nil && strings.Contains(err.Error(), "UNIQUE") {
			// Back onto a work the user has another entry on since.
			return invalid("undo", "error.undo_held_again")
		}
		if err == nil && moved {
			err = storeGamesGoBack(ctx, tx, rowID, c.ID, games)
		}
		return err
	case soft && (c.Op == "insert" || c.Op == "restore"):
		ok, err := matches(after.String, []string{"deleted_at"})
		if err != nil {
			return err
		}
		if !ok {
			return changed
		}
		// A restore goes back to when the row was trashed, which the
		// trash's own undo checks for; an added row is trashed now.
		at, args := nowSQL, []any{rowID}
		if c.Op == "restore" {
			at, _ = jsonValue("deleted_at")
			args = []any{before.String, rowID}
		}
		_, err = tx.ExecContext(ctx, `UPDATE `+t+` SET deleted_at = coalesce(`+at+`, `+nowSQL+`)`+c.playSQL()+`, updated_at = `+nowSQL+` WHERE rowid = ?`, args...) // #nosec G202 -- see t
		return err
	case soft && c.Op == "delete":
		ok, err := matches(after.String, []string{"deleted_at"})
		if err != nil {
			return err
		}
		if !ok {
			return changed
		}
		_, err = tx.ExecContext(ctx, `UPDATE `+t+` SET deleted_at = NULL`+c.playSQL()+`, updated_at = `+nowSQL+` WHERE rowid = ?`, rowID) // #nosec G202 -- see t
		if err != nil {
			return err
		}
		return backFromTrash(ctx, tx, c.Table, rowID, changed)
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
		held := linkKeys(before.String, linkID(c.Table, cols))
		var n int
		// #nosec G202 -- see t
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM `+t+` WHERE `+held.where, held.args...).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return changed
		}
		if c.Table == "play_players" {
			// Merged into someone since (history marks it), or the play is
			// gone, which only SQL run by hand does.
			err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM people p WHERE p.id = ?1 ->> '$.person_id' AND `+mergedAway+`)
				OR NOT EXISTS (SELECT 1 FROM plays WHERE id = ?1 ->> '$.play_id')`, before.String).Scan(&n)
			if err != nil {
				return err
			}
			if n > 0 {
				return changed
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO `+t+` (`+keys.cols+`) VALUES (`+keys.values+`)`, keys.args...) // #nosec G202 -- see t
		return err
	}
	return ErrNotFound
}

// playSQL sets a playthrough's hours as c.play says, as the row comes or
// goes: SQL for an UPDATE's SET, "" when there's nothing to.
func (c Change) playSQL() string {
	if c.play == 0 {
		return ""
	}
	return fmt.Sprintf(", hours = nullif(max(round((round(coalesce(hours, 0) * 60) + %d) / 60, 2), 0), 0)", c.play)
}

// jsonValue is an SQL expression reading field f from a JSON object
// (one argument), as the column stores it; column is the column's value
// in the same form, for comparing.
func jsonValue(f string) (value, column string) {
	path := "'$." + f + "'"
	if jsonColumns[f] {
		return "json(nullif(? -> " + path + ", 'null'))", "json(" + db.QuoteIdent(f) + ")"
	}
	return "(? ->> " + path + ")", db.QuoteIdent(f)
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

// withRating adds the other half of a rating to fields that hold one: a
// score and choosing to give none replace each other, so a change to
// either is undone only while both are as it left them.
func withRating(fields []string) []string {
	score, declined := slices.Contains(fields, "score"), slices.Contains(fields, "score_declined")
	switch {
	case score && !declined:
		return append(slices.Clone(fields), "score_declined")
	case declined && !score:
		return append(slices.Clone(fields), "score")
	}
	return fields
}

// linkID is which of a link table's columns tell its rows apart: all of
// them, but for entry_owned and play_players, whose rows say something of
// their link too.
func linkID(table string, cols []string) []string {
	switch table {
	case "entry_owned":
		return []string{"entry_id", "service"}
	case "play_players":
		return []string{"play_id", "person_id"}
	}
	return cols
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
		names = append(names, db.QuoteIdent(k))
		values = append(values, v)
		l.args = append(l.args, state)
	}
	l.where = strings.Join(conds, " AND ")
	l.cols = strings.Join(names, ", ")
	l.values = strings.Join(values, ", ")
	return l
}

// LastChange is the newest change in an entry's history, 0 when it has
// none: taken before and after a tap, it brackets what the tap changed.
func (s *Store) LastChange(ctx context.Context, userID, entryID int64) (int64, error) {
	changes, err := s.history(ctx, userID, entryID, 0, math.MaxInt64, 1)
	if err != nil || len(changes) == 0 {
		return 0, err
	}
	return changes[0].ID, nil
}

// UndoChanges reverses an entry's undoable changes from from to to, newest
// first: everything one tap did, for its toast's Undo. Either all of them
// are undone or none is.
func (s *Store) UndoChanges(ctx context.Context, userID, entryID, from, to int64) error {
	return s.undoChanges(ctx, userID, entryID, from, to, 0, true)
}

// undoChanges is UndoChanges, of one play's changes alone if there's a
// play; withRenumbered also undoes the renumbering
// the entry's backlog moves made (renumbered), which UndoAction, visiting
// every entry the action changed, undoes entry by entry.
func (s *Store) undoChanges(ctx context.Context, userID, entryID, from, to, play int64, withRenumbered bool) error {
	changes, err := s.history(ctx, userID, entryID, from, to, -1)
	if err != nil {
		return err
	}
	changes = slices.DeleteFunc(changes, func(c Change) bool { return !c.inRange || play != 0 && c.playID != play })
	if len(changes) == 0 {
		return ErrNotFound
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if withRenumbered {
			others, err := renumbered(ctx, tx, userID, entryID, from, to)
			if err != nil {
				return err
			}
			changes = append(changes, others...)
			slices.SortFunc(changes, func(a, b Change) int { return cmp.Compare(b.ID, a.ID) })
		}
		if changes, err = playAfterPasses(ctx, tx, playsFirst(changes)); err != nil {
			return err
		}
		return undoLeavingEntryWhole(ctx, tx, entryID, func() error {
			for _, c := range changes {
				if err := noPlaySince(ctx, tx, c); err != nil {
					return err
				}
				if err := undoChange(ctx, tx, c); err != nil {
					return err
				}
			}
			return nil
		})
	})
}

// noPlaySince refuses to undo adding a playthrough whose hours have changed
// since: Steam play a sync gave it would go with it.
func noPlaySince(ctx context.Context, tx *sql.Tx, c Change) error {
	if c.Table != "passes" || c.Op != "insert" {
		return nil
	}
	var same bool
	err := tx.QueryRowContext(ctx, `SELECT p.hours IS (c.after ->> '$.hours') FROM change_log c JOIN passes p ON p.id = c.row_id WHERE c.id = ?`, c.ID).Scan(&same)
	if err == nil && !same {
		return invalid("undo", "error.undo_changed")
	}
	return err
}

// playAfterPasses puts what changes to playthroughs did with Steam play
// right after them, to be undone in the order it was done, as tiedPlay
// reads it: the undo can then be undone too.
func playAfterPasses(ctx context.Context, tx *sql.Tx, changes []Change) ([]Change, error) {
	byID := map[int64]Change{}
	for _, c := range changes {
		byID[c.ID] = c
	}
	tied := map[int64][]Change{}
	placed := map[int64]bool{}
	for _, c := range changes {
		if c.Table != "passes" {
			continue
		}
		marks, err := tiedPlay(ctx, tx, c.ID)
		if err != nil {
			return nil, err
		}
		for _, m := range marks {
			if mark, ok := byID[m.id]; ok {
				tied[c.ID], placed[m.id] = append(tied[c.ID], mark), true
				c.play += m.minutes
			}
		}
		byID[c.ID] = c
	}
	out := make([]Change, 0, len(changes))
	for _, c := range changes {
		if !placed[c.ID] {
			out = append(append(out, byID[c.ID]), tied[c.ID]...)
		}
	}
	return out, nil
}

// renumbered lists the changes that renumbered the user's backlog for one
// of the entry's moves from from to to: a move that runs out of room
// between two keys gives the other entries fresh keys (placeKey,
// rank.Spread) and then the entry its own between two of them, all in one
// transaction, so their changes come just before the entry's. Undoing the
// move alone would put the entry back among keys it was never placed
// between. A toast's range starts after the entry's last change, so it
// can span other taps, whose moves stay: the log doesn't say which
// transaction wrote a change, so a renumbering is told by the backlog
// around it (renumberedBy).
func renumbered(ctx context.Context, tx *sql.Tx, userID, entryID, from, to int64) ([]Change, error) {
	cols, err := queryList(ctx, tx, scanOne[string], `SELECT name FROM pragma_table_info('library_entries')`)
	if err != nil {
		return nil, err
	}
	rows, err := queryList(ctx, tx, func(r scanner) (keyChange, error) {
		var l keyChange
		var before, after string
		err := r.Scan(&l.id, &l.row, &before, &after, &l.key)
		fields := changedFields(before, after, cols)
		l.keyOnly = slices.Equal(fields, []string{"backlog_rank"})
		l.moves = slices.Contains(fields, "backlog_rank")
		return l, err
	}, `SELECT id, row_id, before, after, coalesce(after ->> 'backlog_rank', '') FROM change_log
		WHERE id BETWEEN ? AND ? AND user_id = ? AND table_name = 'library_entries' AND op = 'update'
		ORDER BY id`, from, to, userID)
	if err != nil {
		return nil, err
	}
	var out []Change
	for i, l := range rows {
		if l.row != entryID || !l.moves {
			continue
		}
		// The keys other entries got just before, in the same transaction
		// if at all (one writer: its changes are contiguous).
		first := i
		for first > 0 && rows[first-1].keyOnly && rows[first-1].row != entryID && rows[first-1].id == rows[first].id-1 {
			first--
		}
		run, err := renumberedBy(ctx, tx, userID, l, rows[first:i])
		if err != nil {
			return nil, err
		}
		for _, r := range run {
			out = append(out, Change{ID: r.id, Table: "library_entries", Op: "update"})
		}
	}
	return out, nil
}

// keyChange is a logged update of an entry, for renumbered.
type keyChange struct {
	id, row int64
	key     string // its new backlog key
	keyOnly bool   // it changed the key alone
	moves   bool   // it changed the key
}

// renumberedBy returns the tail of run (other entries' key changes just
// before move) that renumbered the backlog for move, or none. The
// backlog just before move must hold exactly rank.Spread's keys with the
// moved entry placed among them; the run's changes must be the spread's,
// in its order; and the backlog before them must be in the same order with
// no room where the entry went, as placeKey renumbers only then. Entries
// already holding their spread key aren't in the run: nothing changed.
func renumberedBy(ctx context.Context, tx *sql.Tx, userID int64, move keyChange, run []keyChange) ([]keyChange, error) {
	if len(run) == 0 {
		return nil, nil
	}
	after, err := backlogAt(ctx, tx, userID, move.id, move.row)
	if err != nil {
		return nil, err
	}
	spread := rank.Spread(len(after))
	to, ok := placedIn(spread, move.key)
	if !ok || !slices.Equal(orderedKeys(after), spread) {
		return nil, nil
	}
	place := map[int64]int{}
	for i, x := range after {
		place[x.id] = i
	}
	// The longest tail written in the spread's order, a place each. (Each
	// change in it is then to its entry's spread key, which it holds by the
	// move: another key would need a later change, out of that order.)
	start := len(run)
	for start > 0 {
		i, ok := place[run[start-1].row]
		if !ok || start < len(run) && i >= place[run[start].row] {
			break
		}
		start--
	}
	for ; start < len(run); start++ {
		before, err := backlogAt(ctx, tx, userID, run[start].id, move.row)
		if err != nil {
			return nil, err
		}
		if !slices.EqualFunc(before, after, func(a, b ordered) bool { return a.id == b.id }) {
			continue
		}
		lo, hi := "", ""
		if to > 0 {
			lo = before[to-1].key
		}
		if to < len(before) {
			hi = before[to].key
		}
		if key, err := rank.Between(lo, hi); err != nil || len(key) > longKey {
			// Putting the old keys back is right only on the backlog the
			// move left: an entry placed among the new keys since would
			// land elsewhere among the old ones.
			now, err := backlogAt(ctx, tx, userID, math.MaxInt64, move.row)
			if err != nil {
				return nil, err
			}
			if !slices.Equal(now, after) {
				return nil, invalid("undo", "error.undo_changed")
			}
			return run[start:], nil
		}
	}
	return nil, nil
}

// backlogAt is the user's backlog as it was just before change at, in
// order, without entry skip: each entry as the first change to it since
// left it, or as it is.
func backlogAt(ctx context.Context, tx *sql.Tx, userID, at, skip int64) ([]ordered, error) {
	return queryList(ctx, tx, func(r scanner) (ordered, error) {
		var x ordered
		return x, r.Scan(&x.id, &x.key)
	}, `WITH first AS (
			SELECT row_id, min(id) AS id FROM change_log
			WHERE user_id = ?1 AND table_name = 'library_entries' AND id >= ?2 GROUP BY row_id),
		was AS (
			SELECT e.id, iif(c.id IS NULL, json_object('in_backlog', e.in_backlog, 'deleted_at', e.deleted_at, 'backlog_rank', e.backlog_rank), c.before) AS row
			FROM library_entries e LEFT JOIN first f ON f.row_id = e.id LEFT JOIN change_log c ON c.id = f.id
			WHERE e.user_id = ?1 AND e.id != ?3)
		SELECT id, row ->> 'backlog_rank' FROM was
		WHERE row ->> 'in_backlog' = 1 AND row ->> 'deleted_at' IS NULL
		ORDER BY row ->> 'backlog_rank', id`, userID, at, skip)
}

func orderedKeys(list []ordered) []string {
	keys := make([]string, len(list))
	for i, x := range list {
		keys[i] = x.key
	}
	return keys
}

// placedIn says where a move places an entry among keys, as the index it
// goes before: between two of them, or before or after them all.
func placedIn(keys []string, key string) (int, bool) {
	for i := range len(keys) + 1 {
		lo, hi := "", ""
		if i > 0 {
			lo = keys[i-1]
		}
		if i < len(keys) {
			hi = keys[i]
		}
		if k, err := rank.Between(lo, hi); err == nil && k == key {
			return i, true
		}
	}
	return 0, false
}
