package store

import (
	"errors"
	"testing"
)

func TestRestoreDuplicateName(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	refused := func(kind string, id int64) {
		t.Helper()
		err := s.Restore(ctx, u, kind, id)
		var v *ValidationError
		if !errors.As(err, &v) || v.Field != "restore" || v.Msg != "error.restore_duplicate" {
			t.Errorf("restoring a %s next to a live one: %v", kind, err)
		}
	}

	book := CatalogWork{Type: "book", Title: "The Long Orbit", Source: "hardcover", ExternalIDs: map[string]any{"hardcover": "77"}}
	first := must[Added](t)(s.AddFromCatalog(ctx, u, book, false))
	check(t, s.TrashEntry(ctx, u, first.EntryID))
	second := must[Added](t)(s.AddFromCatalog(ctx, u, book, false))
	refused("entry", first.EntryID)
	check(t, s.TrashEntry(ctx, u, second.EntryID))
	check(t, s.Restore(ctx, u, "entry", first.EntryID))

	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	check(t, s.AddTag(ctx, u, e, "space"))
	tag := must[[]Tag](t)(s.Tags(ctx, u))[0].ID
	_, err := s.DB.ExecContext(ctx, `UPDATE tags SET deleted_at = datetime('now') WHERE id = ?`, tag)
	check(t, err)
	check(t, s.AddTag(ctx, u, e, "space"))
	refused("tag", tag)

	view := must[int64](t)(s.SaveView(ctx, u, "Unfinished", "status=in_progress"))
	check(t, s.DeleteView(ctx, u, view))
	must[int64](t)(s.SaveView(ctx, u, "Unfinished", "status=done"))
	refused("view", view)

	// Without a clash they come back.
	other := must[int64](t)(s.SaveView(ctx, u, "Finished", "status=done"))
	check(t, s.DeleteView(ctx, u, other))
	check(t, s.Restore(ctx, u, "view", other))
}
