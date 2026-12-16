package store

import (
	"errors"
	"slices"
	"testing"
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
