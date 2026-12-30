package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/rank"
)

func TestUndoChange(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "live_event", Title: "Harbor Lights Live"}))
	p := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Started: "2025-03", Score: 7, City: "Lisbon", Companions: []string{"Sam"}}))
	check(t, s.UpdatePass(ctx, u, p, PassInput{Status: "done", Started: "2025-03", Score: 9, Notes: "great", City: "Porto", Companions: []string{"Sam", "Jordan"}}))
	check(t, s.AddTag(ctx, u, e, "festival"))

	// latest finds the newest change of a table and op.
	latest := func(table, op string) Change {
		t.Helper()
		for _, c := range must[[]Change](t)(s.History(ctx, u, e)) {
			if c.Table == table && c.Op == op {
				return c
			}
		}
		t.Fatalf("no %s %s in the history", op, table)
		return Change{}
	}
	pass := func() Pass { return must[Pass](t)(s.Pass(ctx, u, p)) }

	// An update goes back, JSON details included.
	upd := latest("passes", "update")
	if !upd.Undoable {
		t.Fatal("pass update not undoable")
	}
	check(t, s.UndoChange(ctx, u, e, upd.ID))
	if got := pass(); got.Score != 7 || got.Notes != "" || got.City != "Lisbon" {
		t.Errorf("after undo: %+v", got)
	}
	// Twice: the fields no longer hold what that change wrote.
	var verr *ValidationError
	if err := s.UndoChange(ctx, u, e, upd.ID); !errors.As(err, &verr) || verr.Msg != "error.undo_changed" {
		t.Errorf("second undo: %v", err)
	}
	// The undo was logged as an update, and undoing it redoes the edit.
	check(t, s.UndoChange(ctx, u, e, latest("passes", "update").ID))
	if got := pass(); got.Score != 9 || got.City != "Porto" {
		t.Errorf("after redo: %+v", got)
	}

	// A companion added: undo removes the link; undoing that puts it back.
	add := latest("pass_people", "insert")
	check(t, s.UndoChange(ctx, u, e, add.ID))
	if got := pass(); len(got.Companions) != 1 {
		t.Errorf("companions %+v", got.Companions)
	}
	if err := s.UndoChange(ctx, u, e, add.ID); !errors.As(err, &verr) {
		t.Errorf("removing a link twice: %v", err)
	}
	check(t, s.UndoChange(ctx, u, e, latest("pass_people", "delete").ID))
	if got := pass(); len(got.Companions) != 2 {
		t.Errorf("companions back %+v", got.Companions)
	}

	// A tag added, then a pass deleted and restored through undo.
	check(t, s.UndoChange(ctx, u, e, latest("entry_tags", "insert").ID))
	if tags := must[[]Tag](t)(s.EntryTags(ctx, u, e)); len(tags) != 0 {
		t.Errorf("tags %v", tags)
	}
	check(t, s.TrashPass(ctx, u, p))
	check(t, s.UndoChange(ctx, u, e, latest("passes", "delete").ID))
	if got := pass(); got.DeletedAt != "" {
		t.Errorf("pass still deleted: %+v", got)
	}
	check(t, s.UndoChange(ctx, u, e, latest("passes", "insert").ID))
	if _, err := s.Pass(ctx, u, p); !errors.Is(err, ErrNotFound) {
		t.Errorf("undoing the pass's insert should trash it: %v", err)
	}

	// Not undoable: the catalog, adding the entry; other users; unknown ids.
	for _, c := range must[[]Change](t)(s.History(ctx, u, e)) {
		if (c.Table == "works" || c.Table == "library_entries" && c.Op == "insert") && c.Undoable {
			t.Errorf("%s %s undoable", c.Op, c.Table)
		}
	}
	if err := s.UndoChange(ctx, u, e, latest("works", "insert").ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("works insert: %v", err)
	}
	other := user(t, s, "robin@example.com")
	if err := s.UndoChange(ctx, other, e, upd.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user: %v", err)
	}
	if err := s.UndoChange(ctx, u, e, 99999); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown change: %v", err)
	}
}

func TestUndoChangesIsAllOrNothing(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "live_event", Title: "Harbor Lights Live"}))
	p := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Started: "2025-03", Score: 7, Companions: []string{"Sam"}}))
	pass := func() Pass { return must[Pass](t)(s.Pass(ctx, u, p)) }

	// The tap: a score and a companion, two changes.
	from := must[int64](t)(s.LastChange(ctx, u, e)) + 1
	check(t, s.UpdatePass(ctx, u, p, PassInput{Status: "done", Started: "2025-03", Score: 9, Companions: []string{"Sam", "Jordan"}}))
	to := must[int64](t)(s.LastChange(ctx, u, e))

	// The score changed again since: the companion stays too.
	check(t, s.UpdatePass(ctx, u, p, PassInput{Status: "done", Started: "2025-03", Score: 8, Companions: []string{"Sam", "Jordan"}}))
	var verr *ValidationError
	if err := s.UndoChanges(ctx, u, e, from, to); !errors.As(err, &verr) || verr.Msg != "error.undo_changed" {
		t.Fatalf("undo over a later change: %v", err)
	}
	if got := pass(); got.Score != 8 || len(got.Companions) != 2 {
		t.Errorf("half undone: %+v", got)
	}

	check(t, s.UndoChange(ctx, u, e, must[int64](t)(s.LastChange(ctx, u, e))))
	check(t, s.UndoChanges(ctx, u, e, from, to))
	if got := pass(); got.Score != 7 || len(got.Companions) != 1 {
		t.Errorf("after undo: %+v", got)
	}
}

func TestUndoable(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		table, op string
		want      bool
	}{
		{"passes", "insert", true}, {"passes", "update", true}, {"passes", "delete", true}, {"passes", "restore", true}, {"passes", "merge", false},
		{"library_entries", "update", true}, {"library_entries", "insert", false}, {"library_entries", "delete", false}, {"library_entries", "restore", false},
		{"entry_tags", "insert", true}, {"entry_tags", "delete", true}, {"entry_tags", "update", false}, {"entry_tags", "restore", false},
		{"works", "update", false}, {"nothing", "insert", false},
	} {
		if got := undoable(c.table, c.op); got != c.want {
			t.Errorf("undoable(%s, %s) = %v", c.table, c.op, got)
		}
	}
}

func TestChangedFields(t *testing.T) {
	t.Parallel()
	got := changedFields(
		`{"id":1,"score":5,"notes":"a","status":"done","updated_at":"x","other":1}`,
		`{"id":2,"score":6,"notes":"a","status":"paused","updated_at":"y","other":2}`,
		[]string{"id", "score", "notes", "status", "updated_at"})
	if want := []string{"score", "status"}; !slices.Equal(got, want) {
		t.Errorf("changed %v, want %v", got, want)
	}
}

func TestLastChangeOfAnEntry(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	if id := must[int64](t)(s.LastChange(ctx, u, e)); id == 0 {
		t.Error("an entry just added has no change")
	}
	if _, err := s.LastChange(ctx, user(t, s, "robin@example.com"), e); !errors.Is(err, ErrNotFound) {
		t.Errorf("another user's entry: %v", err)
	}
	check(t, exec(s, `DELETE FROM change_log`))
	if id := must[int64](t)(s.LastChange(ctx, u, e)); id != 0 {
		t.Errorf("an entry with an empty history: change %d", id)
	}
}

// Undoing a restore puts back when the row was trashed, so the trash
// itself can then be undone, however long ago it was.
func TestUndoRestoreKeepsWhenTrashed(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	p := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Started: "2025-03"}))
	check(t, s.TrashPass(ctx, u, p))
	trashed := must[int64](t)(s.LastChange(ctx, u, e))
	// Trashed a while ago: older than any timestamp the undos below write.
	check(t, exec(s, `UPDATE change_log SET after = json_set(after, '$.deleted_at', '2020-01-01T00:00:00Z') WHERE table_name = 'passes' AND op = 'delete'`))
	check(t, exec(s, `UPDATE passes SET deleted_at = '2020-01-01T00:00:00Z' WHERE deleted_at IS NOT NULL`))
	check(t, exec(s, `DELETE FROM change_log WHERE id > `+strconv.FormatInt(trashed, 10)))

	check(t, s.Restore(ctx, u, "pass", p))
	check(t, s.UndoChange(ctx, u, e, must[int64](t)(s.LastChange(ctx, u, e))))
	var at string
	check(t, s.DB.QueryRowContext(ctx, `SELECT deleted_at FROM passes WHERE id = ?`, p).Scan(&at))
	if at != "2020-01-01T00:00:00Z" {
		t.Errorf("undoing the restore trashed the pass at %s", at)
	}
	check(t, s.UndoChange(ctx, u, e, trashed))
	if got := must[Pass](t)(s.Pass(ctx, u, p)); got.DeletedAt != "" {
		t.Errorf("pass still trashed: %+v", got)
	}
}

// notUndone are the tables whose rows belong to an entry (their changes
// log the entry) but that undo leaves alone, each with why. Every other
// such table must be in undoTables, so a new one gets a decision.
var notUndone = map[string]string{
	"play_players": "written only with a new play, whose undo trashes the play; a people merge, which moves them, isn't undone",
	"year_ranks":   "the year ranking's own order, changed on its page; not part of an entry's history",
}

func TestUndoCoversEntryTables(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	// The tables whose audit triggers log an entry, from the live schema.
	tables := must[[]string](t)(queryList(t.Context(), s.DB, scanOne[string],
		`SELECT DISTINCT tbl_name FROM sqlite_schema WHERE type = 'trigger' AND name GLOB 'audit_*'
			AND sql LIKE '%INSERT INTO change_log (user_id, entry_id,%' ORDER BY tbl_name`))
	if len(tables) == 0 {
		t.Fatal("no audit trigger logs an entry")
	}
	for _, table := range tables {
		_, undone := undoTables[table]
		why, left := notUndone[table]
		switch {
		case undone && left:
			t.Errorf("%s is both undone and left (%s)", table, why)
		case !undone && !left:
			t.Errorf("%s logs an entry's changes: add it to undoTables, or to notUndone with why", table)
		case undone && !slices.Contains(entryTables, table) && table != "steam_playtime": // it shows as hours
			t.Errorf("%s is undone but an entry's history doesn't show it (entryTables)", table)
		}
	}
	for table := range undoTables {
		if !slices.Contains(tables, table) {
			t.Errorf("%s is in undoTables but its changes don't log an entry", table)
		}
	}
	for table := range notUndone {
		if !slices.Contains(tables, table) {
			t.Errorf("%s is in notUndone but its changes don't log an entry", table)
		}
	}
}

// A move that runs out of room renumbers the whole backlog; its Undo puts
// the other entries' places back too, or the moved one would land among
// keys it was never placed between. Another entry's move in the toast's
// range (it starts after the entry's last change) stays.
func TestUndoBacklogMoveThatRenumbered(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	var ids []int64
	for _, title := range []string{"Northbound", "Paper Boats", "Harbor Days", "Starfall"} {
		ids = append(ids, must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: title, Backlog: true})))
	}
	order := func() []string {
		return backlogTitles(must[[]BacklogRow](t)(s.Backlog(ctx, u, BacklogFilter{}, Window{Limit: 10})))
	}
	keys := func() []string {
		return must[[]string](t)(queryList(ctx, s.DB, scanOne[string], `SELECT backlog_rank FROM library_entries ORDER BY id`))
	}
	// Keys that collide (imported data): no key fits between them.
	check(t, exec(s, `UPDATE library_entries SET backlog_rank = 'm'`))

	// The toast brackets from the entry's last change, as undoToast does.
	moved := ids[3]
	from := must[int64](t)(s.LastChange(ctx, u, moved)) + 1
	// Another entry's move (its own toast), then the one that renumbers.
	check(t, s.MoveBacklog(ctx, u, ids[1], BacklogFilter{}, MoveBottom))
	want, wantKeys := order(), keys()
	check(t, s.MoveBacklog(ctx, u, moved, BacklogFilter{}, MoveUp))
	to := must[int64](t)(s.LastChange(ctx, u, moved))
	if got := keys(); slices.Equal(got, wantKeys) || got[0] == "m" {
		t.Fatalf("the move didn't renumber: %v", got)
	}

	check(t, s.UndoChanges(ctx, u, moved, from, to))
	if got := order(); !slices.Equal(got, want) {
		t.Errorf("after undo %v, want %v", got, want)
	}
	if got := keys(); !slices.Equal(got, wantKeys) {
		t.Errorf("keys %v, want %v as they were", got, wantKeys)
	}
}

// A move that didn't renumber undoes alone, though another entry's move
// came just before it (the backlog page's flow).
func TestUndoBacklogMoveAfterAnother(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	var ids []int64
	for _, title := range []string{"Moss Garden", "Tin Harbor", "Quiet Orbit"} {
		ids = append(ids, must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: title, Backlog: true})))
	}
	order := func() []string {
		return backlogTitles(must[[]BacklogRow](t)(s.Backlog(ctx, u, BacklogFilter{Type: "game"}, Window{Limit: 10})))
	}
	b, c := ids[1], ids[2]
	check(t, s.MoveBacklog(ctx, u, c, BacklogFilter{Type: "game"}, MoveTop))
	from := must[int64](t)(s.LastChange(ctx, u, c)) + 1
	check(t, s.MoveBacklog(ctx, u, b, BacklogFilter{Type: "game"}, MoveUp))
	want := order()
	check(t, s.MoveBacklog(ctx, u, c, BacklogFilter{Type: "game"}, MoveDown))
	to := must[int64](t)(s.LastChange(ctx, u, c))

	check(t, s.UndoChanges(ctx, u, c, from, to))
	if got := order(); !slices.Equal(got, want) {
		t.Errorf("after undo %v, want %v", got, want)
	}
}

// The steps of a reported bug: B to the bottom, then D up with a
// renumbering. Undoing D's move leaves B last.
func TestUndoBacklogRenumberingAfterAnotherMove(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	var ids []int64
	for _, title := range []string{"Moss Garden", "Tin Harbor", "Quiet Orbit", "Lantern Road"} {
		ids = append(ids, must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: title, Backlog: true})))
	}
	check(t, exec(s, `UPDATE library_entries SET backlog_rank = 'U'`))
	order := func() []string {
		return backlogTitles(must[[]BacklogRow](t)(s.Backlog(ctx, u, BacklogFilter{}, Window{Limit: 10})))
	}
	keys := func() []string {
		return must[[]string](t)(queryList(ctx, s.DB, scanOne[string], `SELECT backlog_rank FROM library_entries ORDER BY id`))
	}
	b, d := ids[1], ids[3]
	from := must[int64](t)(s.LastChange(ctx, u, d)) + 1
	check(t, s.MoveBacklog(ctx, u, b, BacklogFilter{}, MoveBottom))
	want, wantKeys := order(), keys()
	check(t, s.MoveBacklog(ctx, u, d, BacklogFilter{}, MoveUp))
	if got := keys(); got[0] == wantKeys[0] && got[2] == wantKeys[2] {
		t.Fatalf("the move didn't renumber: %v", got)
	}
	to := must[int64](t)(s.LastChange(ctx, u, d))

	check(t, s.UndoChanges(ctx, u, d, from, to))
	if got := order(); !slices.Equal(got, want) {
		t.Errorf("after undo %v, want %v", got, want)
	}
	if got := keys(); !slices.Equal(got, wantKeys) {
		t.Errorf("keys %v, want %v", got, wantKeys)
	}
}

// A stale Undo of a move that renumbered is refused once another entry
// was placed among the new keys: the old keys would put the others on one
// side of it.
func TestUndoBacklogRenumberingAfterLaterPlace(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	var ids []int64
	for _, title := range []string{"Moss Garden", "Tin Harbor", "Quiet Orbit", "Lantern Road"} {
		ids = append(ids, must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: title, Backlog: true})))
	}
	later := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Paper Comet"}))
	b, m := ids[1], ids[3]
	check(t, exec(s, `UPDATE library_entries SET backlog_rank = 'U'`))
	check(t, exec(s, `UPDATE library_entries SET backlog_rank = '0' WHERE id = `+strconv.FormatInt(m, 10)))
	order := func() []string {
		return backlogTitles(must[[]BacklogRow](t)(s.Backlog(ctx, u, BacklogFilter{}, Window{Limit: 10})))
	}
	from := must[int64](t)(s.LastChange(ctx, u, m)) + 1
	check(t, s.PlaceBacklog(ctx, u, m, b))
	to := must[int64](t)(s.LastChange(ctx, u, m))
	check(t, s.SetBacklog(ctx, u, later, true))
	check(t, s.PlaceBacklog(ctx, u, later, b))
	want := order()
	if i, j := slices.Index(want, "Paper Comet"), slices.Index(want, "Tin Harbor"); i != j-1 || want[0] == "Paper Comet" {
		t.Fatalf("backlog %v: Paper Comet isn't just before Tin Harbor", want)
	}

	var verr *ValidationError
	if err := s.UndoChanges(ctx, u, m, from, to); !errors.As(err, &verr) || verr.Msg != "error.undo_changed" {
		t.Fatalf("undo: %v, want it refused as changed since", err)
	}
	if got := order(); !slices.Equal(got, want) {
		t.Errorf("after a refused undo %v, want %v", got, want)
	}
}

// A renumbering is undone with its move to either end, and keys that
// look like a spread but aren't one (the backlog around them isn't) stay.
func TestUndoBacklogRenumberings(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("0", longKey+2) + "1"
	for _, tc := range []struct {
		name  string
		keys  [4]string // three others, then the moved entry
		move  func(s *Store, u, e int64) error
		moved bool // whether it renumbered
	}{
		{"to the top", [4]string{long, "m", "n", "p"}, func(s *Store, u, e int64) error {
			return s.MoveBacklog(t.Context(), u, e, BacklogFilter{}, MoveTop)
		}, true},
		{"to the bottom", [4]string{"m", "n", strings.Repeat("z", longKey+1), "b"}, func(s *Store, u, e int64) error {
			return s.MoveBacklog(t.Context(), u, e, BacklogFilter{}, MoveBottom)
		}, true},
		{"not a spread", [4]string{"m", "m", "z", "p"}, func(s *Store, u, e int64) error {
			// Two entries given what a spread of three would give them,
			// the third left as it was, then the entry placed between.
			return spreadThen(s, 2)
		}, false},
		{"room for a key just long enough", [4]string{strings.Repeat("V", longKey-1), strings.Repeat("V", longKey-2) + "W", "z", "p"}, func(s *Store, u, e int64) error {
			// All three given a spread's keys, but there was room
			// between the first two, so it wasn't one.
			return spreadThen(s, 3)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			ctx := t.Context()
			u := user(t, s, "alex@example.com")
			var ids []int64
			for _, title := range []string{"Moss Garden", "Tin Harbor", "Quiet Orbit", "Lantern Road"} {
				ids = append(ids, must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: title, Backlog: true})))
			}
			if ids[3]%4 != 0 {
				t.Fatalf("ids %v: the cases pick entries by id %% 4", ids)
			}
			for i, key := range tc.keys {
				check(t, exec(s, `UPDATE library_entries SET backlog_rank = '`+key+`' WHERE id = `+strconv.FormatInt(ids[i], 10)))
			}
			keys := func() []string {
				return must[[]string](t)(queryList(ctx, s.DB, scanOne[string], `SELECT backlog_rank FROM library_entries ORDER BY id`))
			}
			e := ids[3]
			// The entry's own edit first: nothing before the move is
			// another entry's key.
			check(t, exec(s, `UPDATE library_entries SET notes = 'soon' WHERE id = `+strconv.FormatInt(e, 10)))
			from := must[int64](t)(s.LastChange(ctx, u, e)) + 1
			want := keys()
			check(t, tc.move(s, u, e))
			to := must[int64](t)(s.LastChange(ctx, u, e))
			after := keys()
			if tc.moved && (after[0] == want[0] || after[2] == want[2]) {
				t.Fatalf("keys %v from %v: the move didn't renumber", after, want)
			}

			check(t, s.UndoChanges(ctx, u, e, from, to))
			if !tc.moved {
				want = slices.Concat(after[:3], want[3:])
			}
			if got := keys(); !slices.Equal(got, want) {
				t.Errorf("keys %v, want %v", got, want)
			}
		})
	}
}

// spreadThen gives the first n of the entries with IDs 1 to 3 (mod 4)
// what rank.Spread(3) would, one change each, then places the one at 0
// (mod 4) between the first two.
func spreadThen(s *Store, n int) error {
	spread := rank.Spread(3)
	for i := range n {
		if err := exec(s, `UPDATE library_entries SET backlog_rank = '`+spread[i]+`' WHERE id % 4 = `+strconv.Itoa(i+1)); err != nil {
			return err
		}
	}
	key, err := rank.Between(spread[0], spread[1])
	if err != nil {
		return err
	}
	return exec(s, `UPDATE library_entries SET backlog_rank = '`+key+`' WHERE id % 4 = 0`)
}

// A move that didn't renumber undoes alone, though another entry's move
// just before it wrote what a renumbering could have (rank.Spread(1)).
func TestUndoBacklogMoveAfterSpreadLikeMove(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	a := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Moss Garden", Backlog: true}))
	b := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Tin Harbor", Backlog: true}))
	order := func() []string {
		return backlogTitles(must[[]BacklogRow](t)(s.Backlog(ctx, u, BacklogFilter{}, Window{Limit: 10})))
	}
	setKey := func(id int64, key string) {
		t.Helper()
		check(t, exec(s, `UPDATE library_entries SET backlog_rank = '`+key+`' WHERE id = `+strconv.FormatInt(id, 10)))
	}
	setKey(b, "z")
	setKey(a, "zV")
	from := must[int64](t)(s.LastChange(ctx, u, b)) + 1
	// Moss Garden to the top, landing on the one key a spread of one gives.
	setKey(a, rank.Spread(1)[0])
	want := order()
	check(t, s.MoveBacklog(ctx, u, b, BacklogFilter{}, MoveTop))
	to := must[int64](t)(s.LastChange(ctx, u, b))

	check(t, s.UndoChanges(ctx, u, b, from, to))
	if got := order(); !slices.Equal(got, want) {
		t.Errorf("after undo %v, want %v", got, want)
	}
}

// Another entry's earlier move that left the others as a spread, from a
// place no key fits after, isn't taken for a renumbering: the backlog
// before it was in another order.
func TestUndoBacklogMoveAfterMoveIntoSpread(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	var ids []int64
	for _, title := range []string{"Moss Garden", "Tin Harbor", "Quiet Orbit", "Lantern Road"} {
		ids = append(ids, must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: title, Backlog: true})))
	}
	x, y, z, m := ids[0], ids[1], ids[2], ids[3]
	order := func() []string {
		return backlogTitles(must[[]BacklogRow](t)(s.Backlog(ctx, u, BacklogFilter{}, Window{Limit: 10})))
	}
	spread := rank.Spread(3)
	last := strings.Repeat("z", longKey+1)
	for id, key := range map[int64]string{m: "0", x: spread[0], z: spread[2], y: last} {
		check(t, exec(s, `UPDATE library_entries SET backlog_rank = '`+key+`' WHERE id = `+strconv.FormatInt(id, 10)))
	}
	from := must[int64](t)(s.LastChange(ctx, u, m)) + 1
	// Tin Harbor from the bottom to between the other two, landing on the
	// middle key of a spread of three.
	check(t, s.PlaceBacklog(ctx, u, y, z))
	if got := must[[]string](t)(queryList(ctx, s.DB, scanOne[string], `SELECT backlog_rank FROM library_entries WHERE id = ?`, y)); !slices.Equal(got, spread[1:2]) {
		t.Fatalf("Tin Harbor's key %v, want %v", got, spread[1:2])
	}
	want := order()
	check(t, s.MoveBacklog(ctx, u, m, BacklogFilter{}, MoveBottom))
	to := must[int64](t)(s.LastChange(ctx, u, m))

	check(t, s.UndoChanges(ctx, u, m, from, to))
	if got := order(); !slices.Equal(got, want) {
		t.Errorf("after undo %v, want %v", got, want)
	}
}

// A renumbering that left some keys as they were (already where the
// spread put them, so not logged) is still undone with its move.
func TestUndoBacklogMoveThatRenumberedPartly(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	var ids []int64
	for _, title := range []string{"Moss Garden", "Tin Harbor", "Quiet Orbit", "Lantern Road"} {
		ids = append(ids, must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: title, Backlog: true})))
	}
	order := func() []string {
		return backlogTitles(must[[]BacklogRow](t)(s.Backlog(ctx, u, BacklogFilter{}, Window{Limit: 10})))
	}
	keys := func() []string {
		return must[[]string](t)(queryList(ctx, s.DB, scanOne[string], `SELECT backlog_rank FROM library_entries ORDER BY id`))
	}
	spread := rank.Spread(3)
	// The first two collide (imported data); the first already holds the
	// key a renumbering of the other three gives it.
	for i, key := range []string{spread[0], spread[0], spread[0] + "V", spread[0] + "k"} {
		check(t, exec(s, `UPDATE library_entries SET backlog_rank = '`+key+`' WHERE id = `+strconv.FormatInt(ids[i], 10)))
	}
	moved := ids[2]
	from := must[int64](t)(s.LastChange(ctx, u, moved)) + 1
	want, wantKeys := order(), keys()
	check(t, s.PlaceBacklog(ctx, u, moved, ids[1]))
	to := must[int64](t)(s.LastChange(ctx, u, moved))
	if got := keys(); got[0] != wantKeys[0] || got[1] == wantKeys[1] {
		t.Fatalf("the move didn't renumber as planned: %v", got)
	}

	check(t, s.UndoChanges(ctx, u, moved, from, to))
	if got := order(); !slices.Equal(got, want) {
		t.Errorf("after undo %v, want %v", got, want)
	}
	if got := keys(); !slices.Equal(got, wantKeys) {
		t.Errorf("keys %v, want %v as they were", got, wantKeys)
	}
}

// An assistant's action that renumbered the backlog undoes cleanly: it
// visits each renumbered entry itself.
func TestUndoActionThatRenumbered(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	g := grant(t, s, u, "Pocket Assistant")
	var ids []int64
	for _, title := range []string{"Northbound", "Paper Boats", "Harbor Days"} {
		ids = append(ids, must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: title, Backlog: true})))
	}
	check(t, s.SetBacklog(ctx, u, ids[2], false))
	// A key too long to add after: putting one at the end renumbers.
	check(t, exec(s, `UPDATE library_entries SET backlog_rank = 'zzzzzzzzzzzzzzzzz' WHERE id = `+strconv.FormatInt(ids[1], 10)))
	keys := func() []sql.NullString {
		return must[[]sql.NullString](t)(queryList(ctx, s.DB, scanOne[sql.NullString], `SELECT backlog_rank FROM library_entries ORDER BY id`))
	}
	want := keys()
	id := must[int64](t)(s.Record(ctx, u, g, "add_to_backlog", func(ctx context.Context) (string, error) {
		return "Harbor Days", s.SetBacklog(ctx, u, ids[2], true)
	}))
	if got := keys(); got[1] == want[1] {
		t.Fatalf("adding didn't renumber: %v", got)
	}
	check(t, s.UndoAction(ctx, u, id, UndoneByUser))
	if got := keys(); !slices.Equal(got, want) {
		t.Errorf("keys %v, want %v", got, want)
	}
}

// Setting an entry already on the backlog keeps every place as it was.
func TestSetBacklogAgainKeepsPlaces(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	a := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound", Backlog: true}))
	must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Paper Boats", Backlog: true}))
	check(t, exec(s, `UPDATE library_entries SET backlog_rank = 'zzzzzzzzzzzzzzzzz'`))
	var before int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT max(id) FROM change_log`).Scan(&before))
	check(t, s.SetBacklog(ctx, u, a, true))
	var n int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM change_log WHERE id > ?`, before).Scan(&n))
	if n != 0 {
		t.Errorf("%d changes, want none", n)
	}
}
