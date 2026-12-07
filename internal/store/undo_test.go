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

// worksChanges returns the works rows in a user's history of an entry, as
// "op title-before→title-after".
func worksChanges(t *testing.T, s *Store, userID, entryID int64) []string {
	t.Helper()
	var out []string
	for _, c := range must[[]Change](t)(s.History(t.Context(), userID, entryID)) {
		if c.Table != "works" {
			continue
		}
		d := c.Op
		for _, f := range c.Fields {
			if f.Field == "title" {
				d += " " + f.Before + "→" + f.After
			}
		}
		out = append(out, d)
	}
	return out
}

func TestHistoryOfSharedWork(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	robin := user(t, s, "robin@example.com")

	// Alex's imported custom work, renamed, then matched in place: it is
	// now the catalog's TMDB 101.
	nb := importedMatches(t, s, alex)["Northbound"]
	must[*QueuedMatch](t)(s.UpdateEntry(ctx, alex, nb.EntryID, EntryEdit{Title: "Northbound, watched with Sam"}))
	must[AcceptResult](t)(s.AcceptMatch(ctx, alex, nb.ID, CatalogWork{
		Type: "movie", Title: "Northbound", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 101},
	}, "auto", 1))
	r := must[Added](t)(s.AddFromCatalog(ctx, robin, CatalogWork{
		Type: "movie", Title: "Northbound", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 101},
	}, false))
	if r.WorkID != nb.WorkID {
		t.Fatalf("robin's work %d, alex's %d", r.WorkID, nb.WorkID)
	}
	if got := worksChanges(t, s, robin, r.EntryID); len(got) > 0 {
		t.Errorf("robin sees alex's changes to the work: %q", got)
	}
	if got := worksChanges(t, s, alex, nb.EntryID); !slices.Contains(got, "update Northbound→Northbound, watched with Sam") {
		t.Errorf("alex's own history of the work: %q", got)
	}

	// A provider work: its changes show from when the entry got it.
	pm := must[Added](t)(s.AddFromCatalog(ctx, robin, CatalogWork{
		Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201},
	}, false))
	refresh := func(title string) {
		t.Helper()
		check(t, shared(s).RefreshWork(ctx, pm.WorkID, CatalogWork{Type: "show", Title: title, Source: "tmdb",
			ExternalIDs: map[string]any{"tmdb": 201}}))
	}
	refresh("Paper Moons (US)")
	a := must[Added](t)(s.AddFromCatalog(ctx, alex, CatalogWork{
		Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201},
	}, false))
	refresh("Paper Moons")
	if got, want := worksChanges(t, s, alex, a.EntryID), []string{"update Paper Moons (US)→Paper Moons"}; !slices.Equal(got, want) {
		t.Errorf("alex sees %q, want %q", got, want)
	}
	if got := worksChanges(t, s, robin, pm.EntryID); len(got) != 2 {
		t.Errorf("robin sees %q, want both refreshes", got)
	}
}
