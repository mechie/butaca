package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

// grant makes a token grant for the user, as oauth.NewToken does.
func grant(t *testing.T, s *Store, userID int64, name string) int64 {
	t.Helper()
	res, err := s.DB.ExecContext(t.Context(), `INSERT INTO oauth_grants (user_id, name, token_tail, scope, resource, created_at, expires_at)
		VALUES (?, ?, 'abcd', 'library:read library:write', 'https://mcp.example.ts.net/mcp', '2026-01-01T00:00:00Z', '9999-12-31T23:59:59Z')`, userID, name)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func TestRecordAndUndoAction(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	g := grant(t, s, u, "Pocket Assistant")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Seaweed", Seasons: 2, Backlog: true}))

	// One call, two changes: a pass and the backlog it leaves.
	var pass int64
	id := must[int64](t)(s.Record(ctx, u, g, "finish_pass", func(ctx context.Context) (string, error) {
		var err error
		pass, err = s.AddPass(ctx, u, e, PassInput{Status: "done", Finished: "2026-12-14", Score: 6})
		return "Seaweed", err
	}))
	if id == 0 {
		t.Fatal("no action recorded")
	}
	a := must[Action](t)(s.Action(ctx, u, id))
	if a.Tool != "finish_pass" || a.Subject != "Seaweed" || a.Count != 1 || a.First > a.Last {
		t.Errorf("action %+v", a)
	}
	if got := must[[]ActionBy](t)(s.ActionsBetween(ctx, u, 0, a.Last)); len(got) != 1 || got[0].Name != "Pocket Assistant" {
		t.Errorf("actions between: %+v", got)
	}

	// A call that changes nothing records nothing; one that fails leaves nothing.
	if id := must[int64](t)(s.Record(ctx, u, g, "edit_pass", func(ctx context.Context) (string, error) { return "", nil })); id != 0 {
		t.Errorf("empty call recorded as %d", id)
	}
	boom := errors.New("boom")
	_, err := s.Record(ctx, u, g, "start_pass", func(ctx context.Context) (string, error) {
		if _, err := s.AddPass(ctx, u, e, PassInput{Status: "in_progress"}); err != nil {
			return "", err
		}
		return "", boom
	})
	if !errors.Is(err, boom) || len(must[[]Pass](t)(s.Passes(ctx, u, e))) != 1 {
		t.Errorf("failed call: %v, passes left behind", err)
	}

	// Undo takes the pass away and puts the entry back on the backlog.
	check(t, s.UndoAction(ctx, u, id, UndoneByUser))
	if _, err := s.Pass(ctx, u, pass); !errors.Is(err, ErrNotFound) {
		t.Errorf("pass still there: %v", err)
	}
	if got := must[Entry](t)(s.Entry(ctx, u, e)); !got.InBacklog {
		t.Errorf("entry after undo: %+v", got)
	}
	if a := must[Action](t)(s.Action(ctx, u, id)); a.UndoneBy != UndoneByUser {
		t.Errorf("not marked undone: %+v", a)
	}
	if err := s.UndoAction(ctx, u, id, UndoneByUser); !errors.Is(err, ErrNotFound) {
		t.Errorf("second undo: %v", err)
	}

	// An added entry goes to the Trash; a trashed one comes back.
	var added int64
	addID := must[int64](t)(s.Record(ctx, u, g, "add_work", func(ctx context.Context) (string, error) {
		var err error
		added, err = s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Low Tide", Backlog: true})
		return "Low Tide", err
	}))
	dropID := must[int64](t)(s.Record(ctx, u, g, "delete_entry", func(ctx context.Context) (string, error) {
		if err := s.SetBacklog(ctx, u, e, false); err != nil {
			return "", err
		}
		return "Seaweed", s.TrashEntry(ctx, u, e)
	}))
	entries := must[[]ActionEntry](t)(s.ActionEntries(ctx, u, must[Action](t)(s.Action(ctx, u, dropID))))
	if len(entries) != 1 || !entries[0].Trashed || entries[0].Live {
		t.Errorf("drop's entries: %+v", entries)
	}
	check(t, s.UndoAction(ctx, u, dropID, UndoneByAssistant))
	if got := must[Entry](t)(s.Entry(ctx, u, e)); !got.InBacklog {
		t.Errorf("dropped entry after undo: %+v", got)
	}
	check(t, s.UndoAction(ctx, u, addID, UndoneByUser))
	if _, err := s.Entry(ctx, u, added); !errors.Is(err, ErrNotFound) {
		t.Errorf("added entry still live: %v", err)
	}
	var trashed bool
	if err := s.DB.QueryRowContext(ctx, `SELECT deleted_at IS NOT NULL FROM library_entries WHERE id = ?`, added).Scan(&trashed); err != nil || !trashed {
		t.Errorf("added entry not in the Trash: %v", err)
	}

	// Refused when the user changed the fields since.
	mine := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Score: 5}))
	editID := must[int64](t)(s.Record(ctx, u, g, "edit_pass", func(ctx context.Context) (string, error) {
		return "Seaweed", s.UpdatePass(ctx, u, mine, PassInput{Status: "done", Score: 7})
	}))
	check(t, s.UpdatePass(ctx, u, mine, PassInput{Status: "done", Score: 8}))
	var verr *ValidationError
	if err := s.UndoAction(ctx, u, editID, UndoneByUser); !errors.As(err, &verr) || verr.Msg != "error.undo_changed" {
		t.Errorf("undo over a later edit: %v", err)
	}

	// An added entry with a pass logged since isn't trashed by undo.
	var film int64
	filmID := must[int64](t)(s.Record(ctx, u, g, "add_work", func(ctx context.Context) (string, error) {
		var err error
		film, err = s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Paper Harbour"})
		return "Paper Harbour", err
	}))
	must[int64](t)(s.AddPass(ctx, u, film, PassInput{Status: "done", Score: 7}))
	if err := s.UndoAction(ctx, u, filmID, UndoneByUser); !errors.As(err, &verr) || verr.Msg != "error.undo_changed" {
		t.Errorf("undoing an add with a pass since: %v", err)
	}

	// Nor one the user trashed and restored since: their call stands.
	var restored int64
	restoredID := must[int64](t)(s.Record(ctx, u, g, "add_work", func(ctx context.Context) (string, error) {
		var err error
		restored, err = s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Salt Ledger", Backlog: true})
		return "Salt Ledger", err
	}))
	check(t, s.TrashEntry(ctx, u, restored))
	check(t, s.Restore(ctx, u, "entry", restored))
	if err := s.UndoAction(ctx, u, restoredID, UndoneByUser); !errors.As(err, &verr) || verr.Msg != "error.undo_changed" {
		t.Errorf("undoing an add restored since: %v", err)
	}

	// One matched into an entry the user had can't be taken back.
	var merged int64
	mergedID := must[int64](t)(s.Record(ctx, u, g, "import_works", func(ctx context.Context) (string, error) {
		var err error
		merged, err = s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Harbour Merge"})
		return "", err
	}))
	if _, err := s.DB.ExecContext(ctx, `UPDATE library_entries SET merged_into = ?, deleted_at = '2026-12-14T00:00:00Z' WHERE id = ?`, film, merged); err != nil {
		t.Fatal(err)
	}
	if err := s.UndoAction(ctx, u, mergedID, UndoneByUser); !errors.As(err, &verr) {
		t.Errorf("undoing an import merged since: %v", err)
	}

	// Nor one an entry the user had was merged into since: undoing it
	// would leave neither.
	var survivor int64
	survivorID := must[int64](t)(s.Record(ctx, u, g, "add_work", func(ctx context.Context) (string, error) {
		var err error
		survivor, err = s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Harbour Lights"})
		return "Harbour Lights", err
	}))
	older := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Harbour Lights (old)"}))
	check(t, s.tx(ctx, func(tx *sql.Tx) error { return mergeEntry(ctx, tx, survivor, older) }))
	if err := s.UndoAction(ctx, u, survivorID, UndoneByUser); !errors.As(err, &verr) || verr.Msg != "error.undo_changed" {
		t.Errorf("undoing an add another entry merged into since: %v", err)
	}

	// One put on the backlog by the user since stays.
	var kept int64
	keptID := must[int64](t)(s.Record(ctx, u, g, "add_work", func(ctx context.Context) (string, error) {
		var err error
		kept, err = s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Kept Harbour"})
		return "Kept Harbour", err
	}))
	check(t, s.SetBacklog(ctx, u, kept, true))
	if err := s.UndoAction(ctx, u, keptID, UndoneByUser); !errors.As(err, &verr) {
		t.Errorf("undoing an add the user put on the backlog since: %v", err)
	}

	// A pass it added and the user edited since stays.
	var logged int64
	logID := must[int64](t)(s.Record(ctx, u, g, "start_pass", func(ctx context.Context) (string, error) {
		var err error
		logged, err = s.AddPass(ctx, u, e, PassInput{Status: "in_progress"})
		return "Seaweed", err
	}))
	check(t, s.UpdatePass(ctx, u, logged, PassInput{Status: "in_progress", Notes: "with snacks"}))
	if err := s.UndoAction(ctx, u, logID, UndoneByUser); !errors.As(err, &verr) {
		t.Errorf("undoing a start the user edited since: %v", err)
	}

	// An import's matching stops with it; its row stays, kept custom.
	importID := must[int64](t)(s.Record(ctx, u, g, "import_works", func(ctx context.Context) (string, error) {
		_, err := s.AddToMatch(ctx, u, NewEntry{Type: "movie", Title: "Tidewater"}, ImportHints{KeepApart: true})
		return "", err
	}))
	check(t, s.UndoAction(ctx, u, importID, UndoneByUser))
	var status string
	if err := s.DB.QueryRowContext(ctx, `SELECT m.status FROM matches m JOIN works w ON w.id = m.work_id WHERE w.title = 'Tidewater'`).Scan(&status); err != nil || status != "kept_custom" {
		t.Errorf("import's match after undo: %q, %v", status, err)
	}

	// Not a replacement's: the user trashed the import and holds its work anew.
	var first int64
	firstID := must[int64](t)(s.Record(ctx, u, g, "import_works", func(ctx context.Context) (string, error) {
		var err error
		first, err = s.AddToMatch(ctx, u, NewEntry{Type: "movie", Title: "Saltmarsh"}, ImportHints{KeepApart: true})
		return "", err
	}))
	check(t, s.TrashEntry(ctx, u, first))
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO library_entries (user_id, work_id) SELECT user_id, work_id FROM library_entries WHERE id = ?`, first); err != nil {
		t.Fatal(err)
	}
	check(t, s.UndoAction(ctx, u, firstID, UndoneByUser))
	if err := s.DB.QueryRowContext(ctx, `SELECT m.status FROM matches m JOIN works w ON w.id = m.work_id WHERE w.title = 'Saltmarsh'`).Scan(&status); err != nil || status != "pending" {
		t.Errorf("replacement's match after undo: %q, %v", status, err)
	}

	// What the assistant's undo writes is credited to it too.
	againID := must[int64](t)(s.Record(ctx, u, g, "start_pass", func(ctx context.Context) (string, error) {
		_, err := s.AddPass(ctx, u, e, PassInput{Status: "in_progress", Started: "2026-12"})
		return "Seaweed", err
	}))
	check(t, s.UndoAction(ctx, u, againID, UndoneByAssistant))
	var undoLast int64
	if err := s.DB.QueryRowContext(ctx, `SELECT coalesce(undo_last, 0) FROM agent_actions WHERE id = ?`, againID).Scan(&undoLast); err != nil || undoLast == 0 {
		t.Fatalf("assistant's undo not recorded: %v", err)
	}
	if got := must[[]ActionBy](t)(s.ActionsBetween(ctx, u, undoLast, undoLast)); len(got) != 1 || got[0].Name != "Pocket Assistant" {
		t.Errorf("assistant's undo credited to %+v", got)
	}

	// A revoked connection writes nothing more, its undo included.
	lastID := must[int64](t)(s.Record(ctx, u, g, "start_pass", func(ctx context.Context) (string, error) {
		_, err := s.AddPass(ctx, u, e, PassInput{Status: "in_progress", Started: "2026-11"})
		return "Seaweed", err
	}))
	if _, err := s.DB.ExecContext(ctx, `UPDATE oauth_grants SET revoked_at = '2026-12-14T00:00:00Z', revoked_by = 'user' WHERE id = ?`, g); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Record(ctx, u, g, "start_pass", func(ctx context.Context) (string, error) { return "", nil }); !errors.Is(err, ErrGrantEnded) {
		t.Errorf("revoked connection's write: %v", err)
	}
	if err := s.UndoAction(ctx, u, lastID, UndoneByAssistant); !errors.Is(err, ErrGrantEnded) {
		t.Errorf("revoked connection's undo: %v", err)
	}
	check(t, s.UndoAction(ctx, u, lastID, UndoneByUser))

	// Another user's actions are not found.
	other := user(t, s, "sam@example.com")
	if _, err := s.Action(ctx, other, editID); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user's action: %v", err)
	}
	if err := s.UndoAction(ctx, other, editID, UndoneByUser); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user's undo: %v", err)
	}
}

func TestEditKeepsCompanions(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Low Tide"}))
	p := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Companions: []string{"Sam"}}))
	check(t, s.UpdatePass(ctx, u, p, PassInput{Status: "done", Notes: "again", KeepCompanions: true}))
	if got := must[Pass](t)(s.Pass(ctx, u, p)); len(got.Companions) != 1 || got.Companions[0].Name != "Sam" || got.Notes != "again" {
		t.Errorf("pass after a notes edit: %+v", got)
	}
}

// An automatic accept kept apart is refused for any merge of the user's
// entries, the import's into another or another into the import.
func TestKeptApartEitherWay(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	mine := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Kites"}))
	imported := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Kites (import)"}))
	theirs := must[int64](t)(s.AddEntry(ctx, other, NewEntry{Type: "show", Title: "Kites"}))
	theirs2 := must[int64](t)(s.AddEntry(ctx, other, NewEntry{Type: "show", Title: "Kites again"}))
	errKept := errors.New("kept")
	try := func(from, into int64) error {
		return s.tx(ctx, func(tx *sql.Tx) error {
			since := must[int64](t)(lastChange(ctx, tx))
			if err := mergeEntry(ctx, tx, into, from); err != nil {
				return err
			}
			err := keptApart(ctx, tx, "auto", true, u, since)
			if err == nil {
				err = errKept
			}
			return err // rolled back either way
		})
	}
	if err := try(mine, imported); !errors.Is(err, ErrWouldMerge) {
		t.Errorf("the user's entry merged into the import: %v", err)
	}
	if err := try(imported, mine); !errors.Is(err, ErrWouldMerge) {
		t.Errorf("the import merged into the user's entry: %v", err)
	}
	if err := try(theirs2, theirs); !errors.Is(err, errKept) {
		t.Errorf("another user's change refused: %v", err)
	}
}

// Undo stops at what the user did after the action, even where the
// values ended up as the action left them.
func TestUndoRefusedOverLaterChanges(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	g := grant(t, s, u, "Pocket Assistant")
	var verr *ValidationError

	// Taken off the backlog, then put back and taken off again by the user.
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Tide Pool", Backlog: true}))
	must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Finished: "2026-11"}))
	check(t, s.SetBacklog(ctx, u, e, true)) // to watch again
	dropped := must[int64](t)(s.Record(ctx, u, g, "take_off_backlog", func(ctx context.Context) (string, error) {
		return "Tide Pool", s.SetBacklog(ctx, u, e, false)
	}))
	check(t, s.SetBacklog(ctx, u, e, true))
	check(t, s.SetBacklog(ctx, u, e, false))
	if err := s.UndoAction(ctx, u, dropped, UndoneByUser); !errors.As(err, &verr) || verr.Msg != "error.undo_changed" {
		t.Errorf("undoing over the user's backlog change: %v", err)
	}

	// A pass it added, with a companion the user added since.
	film := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Salt Marsh"}))
	must[int64](t)(s.AddPerson(ctx, u, "Robin"))
	var pass int64
	logged := must[int64](t)(s.Record(ctx, u, g, "finish_pass", func(ctx context.Context) (string, error) {
		var err error
		pass, err = s.AddPass(ctx, u, film, PassInput{Status: "done", Finished: "2026-12"})
		return "Salt Marsh", err
	}))
	in := must[Pass](t)(s.Pass(ctx, u, pass)).Input()
	in.Companions = []string{"Robin"}
	check(t, s.UpdatePass(ctx, u, pass, in))
	if err := s.UndoAction(ctx, u, logged, UndoneByUser); !errors.As(err, &verr) || verr.Msg != "error.undo_changed" {
		t.Errorf("undoing a pass the user added a companion to: %v", err)
	}

	// Companions it removed, which the user added back and removed again.
	removed := must[int64](t)(s.Record(ctx, u, g, "edit_pass", func(ctx context.Context) (string, error) {
		in.Companions = nil
		return "Salt Marsh", s.UpdatePass(ctx, u, pass, in)
	}))
	in.Companions = []string{"Robin"}
	check(t, s.UpdatePass(ctx, u, pass, in))
	in.Companions = nil
	check(t, s.UpdatePass(ctx, u, pass, in))
	if err := s.UndoAction(ctx, u, removed, UndoneByUser); !errors.As(err, &verr) || verr.Msg != "error.undo_changed" {
		t.Errorf("undoing a companion's removal the user redid: %v", err)
	}

	// An entry it changed, merged into another since: the page offers no
	// Undo, as UndoAction refuses it.
	moved := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Reef Lights", Backlog: true}))
	kept := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Reef Lights (old)"}))
	unlisted := must[int64](t)(s.Record(ctx, u, g, "take_off_backlog", func(ctx context.Context) (string, error) {
		return "Reef Lights", s.SetBacklog(ctx, u, moved, false)
	}))
	check(t, s.tx(ctx, func(tx *sql.Tx) error { return mergeEntry(ctx, tx, kept, moved) }))
	a := must[Action](t)(s.Action(ctx, u, unlisted))
	if refused := must[bool](t)(s.UndoRefused(ctx, u, a, must[[]ActionEntry](t)(s.ActionEntries(ctx, u, a)))); !refused {
		t.Error("Undo offered for an entry merged into another since")
	}
	if err := s.UndoAction(ctx, u, unlisted, UndoneByUser); !errors.As(err, &verr) || verr.Msg != "error.undo_changed" {
		t.Errorf("undoing a change to an entry merged since: %v", err)
	}
}

func TestUndoActionAcrossEntries(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	g := grant(t, s, u, "Pocket Assistant")
	var verr *ValidationError
	record := func(f func(ctx context.Context) error) int64 {
		return must[int64](t)(s.Record(ctx, u, g, "add_work", func(ctx context.Context) (string, error) { return "Batch", f(ctx) }))
	}
	live := func(entry int64) bool {
		var gone bool
		check(t, s.DB.QueryRowContext(ctx, `SELECT deleted_at IS NOT NULL FROM library_entries WHERE id = ?`, entry).Scan(&gone))
		return !gone
	}

	// Every entry an action added is trashed, and the action is marked undone.
	var one, two int64
	both := record(func(ctx context.Context) (err error) {
		if one, err = s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Salt Flats"}); err != nil {
			return err
		}
		two, err = s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Salt Lakes"})
		return err
	})
	check(t, s.UndoAction(ctx, u, both, UndoneByUser))
	if live(one) || live(two) {
		t.Errorf("after undoing an action that added two: first live %v, second live %v", live(one), live(two))
	}
	if a := must[Action](t)(s.Action(ctx, u, both)); !a.Undone() {
		t.Errorf("not marked undone: %+v", a)
	}

	// Refused when any of its entries is: the second has a pass since.
	var first, second int64
	refused := record(func(ctx context.Context) (err error) {
		if first, err = s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Tide Pools"}); err != nil {
			return err
		}
		second, err = s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Tide Charts"})
		return err
	})
	must[int64](t)(s.AddPass(ctx, u, second, PassInput{Status: "done", Score: 7}))
	if err := s.UndoAction(ctx, u, refused, UndoneByUser); !errors.As(err, &verr) || verr.Msg != "error.undo_changed" {
		t.Errorf("undoing an action whose second entry changed since: %v", err)
	}
	if !live(first) || !live(second) {
		t.Error("a refused undo trashed entries")
	}

	// An entry the action added, which the user trashed since, has nothing left to undo.
	var gone int64
	trashedLater := record(func(ctx context.Context) (err error) {
		gone, err = s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Dry Docks"})
		return err
	})
	check(t, s.TrashEntry(ctx, u, gone))
	check(t, s.UndoAction(ctx, u, trashedLater, UndoneByUser))
	if live(gone) {
		t.Error("undoing restored an entry the user trashed")
	}

	// Likewise one it edited.
	kept := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Long Wharf", Backlog: true}))
	edited := record(func(ctx context.Context) error { return s.SetBacklog(ctx, u, kept, false) })
	check(t, s.TrashEntry(ctx, u, kept))
	check(t, s.UndoAction(ctx, u, edited, UndoneByUser))
	if live(kept) {
		t.Error("undoing restored an entry the user trashed since")
	}
	var backlog bool
	check(t, s.DB.QueryRowContext(ctx, `SELECT in_backlog FROM library_entries WHERE id = ?`, kept).Scan(&backlog))
	if !backlog {
		t.Error("the edit wasn't undone")
	}
}
