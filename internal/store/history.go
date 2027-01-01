package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
)

// Change is one change_log row, with the fields that changed. A save of a
// board game play is one Change in History, though it's several rows: its ID
// is the newest one's (for a play just logged, the play's own), and
// PlayFields tell what became of the players.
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
	// Superseded: a newer change in the same history rewrote what this
	// one wrote, so UndoChange would refuse it. Told from the history
	// alone: a pass that a merge moved to another entry has its later
	// changes in that entry's history, and isn't marked.
	Superseded bool
	// inRange: undoable with the rest of its operation (a rematch's or a
	// merge's toast), though not on its own.
	inRange bool
	// playID is the board game play a change to it or to its players is
	// of, was and is the player's row before and after (nil: not there).
	playID  int64
	was, is *seat
	// imported: logged a play by importing an export.
	imported bool
	// from is the first of the changes it tells, a play's edit (tellPlays).
	from int64
	// play is what undoing it adds to a playthrough's hours beyond its
	// own fields: minutes of Steam play that come or go with it.
	play int64
}

// Shown says whether a change is one to tell the user about. What becomes
// of Steam play shows as the hours it changes, and is undone with them.
func (c Change) Shown() bool { return c.Table != "steam_playtime" }

// FieldChange is one field's value before and after a change, as JSON
// text ("" when absent). A reference column's values are the names of
// the rows it pointed to (moves).
type FieldChange struct {
	Field, Before, After string
	ref                  [2]string // a reference's row IDs, before and after
}

// entryTables are the tables of an entry's own changes (change_log.entry_id)
// that its history shows; HistoryTables adds its work's. Changes to a
// play's players are told as the play's (tellPlays).
var (
	entryTables   = []string{"library_entries", "pass_people", "passes", "activity", "recommendations", "entry_tags", "entry_owned", "plays"}
	HistoryTables = append([]string{"works"}, entryTables...)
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
	changes, err := s.history(ctx, userID, entryID, 0, math.MaxInt64, -1)
	if err != nil {
		return nil, err
	}
	return s.tellPlays(ctx, slices.DeleteFunc(changes, func(c Change) bool { return !c.Shown() }))
}

// history is History's changes with IDs from from to to, at most limit
// of them (-1 for all).
func (s *Store) history(ctx context.Context, userID, entryID, from, to int64, limit int) ([]Change, error) {
	var workID int64
	err := s.q(ctx).QueryRowContext(ctx, `SELECT work_id FROM library_entries WHERE id = ? AND user_id = ?`, entryID, userID).Scan(&workID)
	if err != nil {
		return nil, notFound(err)
	}
	type logged struct {
		Change
		row           int64
		before, after string
	}
	// The + keeps the ID range off the rowid: walking the range reads
	// every user's changes, the indexes on entry and row read the
	// entry's.
	rows, err := queryList(ctx, s.q(ctx), func(r scanner) (logged, error) {
		var l logged
		var before, after sql.NullString
		if err := r.Scan(&l.ID, &l.At, &l.Table, &l.Op, &l.row, &before, &after, &l.Label); err != nil {
			return l, err
		}
		l.before, l.after = before.String, after.String
		l.Fields = diff(l.before, l.after)
		l.Undoable = undoable(l.Table, l.Op)
		return l, nil
	}, `SELECT c.id, c.at, c.table_name, c.op, c.row_id, c.before, c.after,
			coalesce(CASE c.table_name
				WHEN 'pass_people' THEN (SELECT name FROM people WHERE id = coalesce(c.after ->> 'person_id', c.before ->> 'person_id'))
				WHEN 'play_players' THEN (SELECT name FROM people WHERE id = coalesce(c.after ->> 'person_id', c.before ->> 'person_id'))
				WHEN 'entry_tags' THEN (SELECT name FROM tags WHERE id = coalesce(c.after ->> 'tag_id', c.before ->> 'tag_id'))
				WHEN 'entry_owned' THEN coalesce(c.after ->> 'service', c.before ->> 'service')
				WHEN 'recommendations' THEN (SELECT name FROM people WHERE id = coalesce(c.after ->> 'person_id', c.before ->> 'person_id'))
			END, '')
		FROM change_log c
		WHERE +c.id BETWEEN ?4 AND ?5 AND ((c.user_id = ?1 AND c.entry_id = ?2 AND c.table_name IN ('steam_playtime', 'play_players', '`+strings.Join(entryTables, "', '")+`'))
			OR (c.table_name = 'works' AND c.row_id IN (SELECT ?3 UNION ALL SELECT id FROM works WHERE parent_id = ?3)
				AND (c.user_id = ?1 OR (c.user_id IS NULL AND c.id > (
					SELECT coalesce(max(e.id), 0) FROM change_log e
					WHERE e.table_name = 'library_entries' AND e.row_id = ?2
						AND (e.op = 'insert' OR e.before ->> 'work_id' IS NOT e.after ->> 'work_id'))))))
		ORDER BY c.id DESC LIMIT ?6`, userID, entryID, workID, from, to, limit)
	if err != nil {
		return nil, err
	}
	// Recommenders in the Trash named again since: undoing their
	// removal is refused.
	again, err := queryList(ctx, s.q(ctx), scanOne[int64],
		`SELECT r.id FROM recommendations r WHERE r.entry_id = ? AND r.deleted_at IS NOT NULL AND `+namedAgain, entryID)
	if err != nil {
		return nil, err
	}
	// People merged away: whoever came off a play can't be put back on it.
	merged, err := queryList(ctx, s.q(ctx), scanOne[int64], `SELECT p.id FROM people p WHERE p.user_id = ? AND `+mergedAway, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Change, len(rows))
	now := map[string]map[string]json.RawMessage{} // each row as its newest change left it
	for i, l := range rows {
		c := l.Change
		c.inRange = c.Undoable
		c.Superseded = superseded(now, l.Table, l.Op, l.row, l.before, l.after) ||
			l.Table == "recommendations" && l.Op == "delete" && slices.Contains(again, l.row)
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
		c.Undoable = c.Undoable && c.Shown()
		if err := c.ofPlay(l.row, l.before, l.after); err != nil {
			return nil, err
		}
		c.Superseded = c.Superseded || c.Op == "delete" && c.was != nil && slices.Contains(merged, c.was.person)
		out[i] = c
	}
	return out, nil
}

// superseded says whether a change (op on table's row, with its row
// before and after) is undone in vain, as UndoChange checks it, by the
// newest change to the same row in now. Changes come newest first, and
// the first one seen of a row sets now's.
func superseded(now map[string]map[string]json.RawMessage, table, op string, row int64, before, after string) bool {
	soft, ok := undoTables[table]
	if !ok {
		return false
	}
	var b, a map[string]json.RawMessage
	json.Unmarshal([]byte(before), &b)
	json.Unmarshal([]byte(after), &a)
	key := fmt.Sprint(table, " ", row)
	if !soft {
		// A link is the columns that tell it apart, and comes and goes.
		state := a
		if state == nil {
			state = b
		}
		id := map[string]json.RawMessage{}
		for _, k := range linkID(table, slices.Collect(maps.Keys(state))) {
			id[k] = state[k]
		}
		link, _ := json.Marshal(id)
		key = table + " " + string(link)
		if moved := b["person_id"]; op == "update" && string(moved) != string(a["person_id"]) {
			// A merge of people: the link under the one merged away is gone.
			id["person_id"] = moved
			link, _ := json.Marshal(id)
			if gone := table + " " + string(link); now[gone] == nil {
				now[gone] = nil
			}
		}
	}
	cur, seen := now[key]
	if !seen {
		now[key] = a
		return false
	}
	switch {
	case !soft:
		// Added and since removed or replaced, or removed and since added
		// again.
		if op == "delete" {
			return cur != nil
		}
		return !maps.EqualFunc(cur, a, func(x, y json.RawMessage) bool { return string(x) == string(y) })
	case op == "update":
		fields := changedFields(before, after, slices.Collect(maps.Keys(a)))
		if len(fields) == 0 {
			return true
		}
		value := func(row map[string]json.RawMessage, f string) string {
			if v, ok := row[f]; ok || f != "score_declined" {
				return string(v)
			}
			return "0" // absent from changes older than the column
		}
		for _, f := range withRating(fields) {
			if value(cur, f) != value(a, f) {
				return true
			}
		}
		return false
	}
	return string(cur["deleted_at"]) != string(a["deleted_at"])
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
	err := s.q(ctx).QueryRowContext(ctx, q, args...).Scan(&name)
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
	err := s.q(ctx).QueryRowContext(ctx, `SELECT nullif(?1, '') IS NULL OR EXISTS (SELECT 1 FROM works WHERE id = ?1 AND parent_id = ?2)`,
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
