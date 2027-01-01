package store

import (
	"errors"
	"slices"
	"testing"
)

func TestCollections(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	add := func(title string) int64 {
		return must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: title}))
	}
	one, two, three := add("The Long Orbit"), add("The Short Orbit"), add("Orbit's End")
	must[int64](t)(s.AddPass(ctx, u, one, PassInput{Status: "done", Finished: "2024"}))

	c := must[int64](t)(s.CollectionByName(ctx, u, " Orbit  trilogy ", "series"))
	if again := must[int64](t)(s.CollectionByName(ctx, u, "orbit trilogy", "custom")); again != c {
		t.Errorf("found by name %d, want %d", again, c)
	}
	check(t, s.CollectEntry(ctx, u, one, "Orbit trilogy", "series"))
	check(t, s.CollectEntry(ctx, u, three, "Orbit trilogy", "series"))
	check(t, s.CollectEntry(ctx, u, two, "Orbit trilogy", "series"))
	check(t, s.CollectEntry(ctx, u, one, "Orbit trilogy", "series")) // already in: nothing changes
	// A series' numbers can tie: the order falls back to release, then title.
	_, err := s.DB.ExecContext(ctx, `UPDATE collection_works SET position = 2 WHERE collection_id = ? AND position = 3`, c)
	check(t, err)
	order := func() []string {
		_, items, err := s.Collection(ctx, u, c)
		check(t, err)
		var out []string
		for _, it := range items {
			out = append(out, it.Title)
		}
		return out
	}
	if got := order(); !slices.Equal(got, []string{"The Long Orbit", "Orbit's End", "The Short Orbit"}) {
		t.Errorf("order %v", got)
	}
	coll, _, _ := s.Collection(ctx, u, c)
	if coll.Name != "Orbit trilogy" || coll.Total != 3 || coll.Done != 1 {
		t.Errorf("collection %+v", coll)
	}
	must[int64](t)(s.AddPass(ctx, u, one, PassInput{Status: "in_progress", Started: "2026"}))
	if coll, _, _ := s.Collection(ctx, u, c); coll.Done != 1 {
		t.Errorf("rereading a finished book: %d done, want 1", coll.Done)
	}
	work := func(entry int64) int64 { return must[Entry](t)(s.Entry(ctx, u, entry)).Work.ID }
	must[string](t)(shared(s).SetCover(ctx, work(three), "end.jpg"))
	if in := must[[]Collection](t)(s.WorkCollections(ctx, u, work(two))); !slices.Equal(in[0].Covers, []CollectionCover{
		{"end.jpg", "book", "Orbit's End"}, {"", "book", "The Long Orbit"}, {"", "book", "The Short Orbit"}}) {
		t.Errorf("covers %q, want the one there is, then a blank for each of the other two", in[0].Covers)
	}
	check(t, s.MoveInCollection(ctx, u, c, work(two), MoveUp))
	if got := order(); !slices.Equal(got, []string{"The Long Orbit", "The Short Orbit", "Orbit's End"}) {
		t.Errorf("after move %v", got)
	}
	if in := must[[]Collection](t)(s.WorkCollections(ctx, u, work(two))); len(in) != 1 || in[0].ID != c {
		t.Errorf("work collections %+v", in)
	}
	check(t, s.RemoveFromCollection(ctx, u, c, work(three)))
	if got := order(); len(got) != 2 {
		t.Errorf("after remove %v", got)
	}

	// Other users can't see or change it.
	other := user(t, s, "robin@example.com")
	if _, _, err := s.Collection(ctx, other, c); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user saw it: %v", err)
	}
	check(t, s.UpdateCollection(ctx, u, c, "Orbit books", "custom", "a note"))
	check(t, s.TrashCollection(ctx, u, c))
	if cs := must[[]Collection](t)(s.Collections(ctx, u)); len(cs) != 0 {
		t.Errorf("trashed collection listed %+v", cs)
	}
	check(t, s.Restore(ctx, u, "collection", c))
	if cs := must[[]Collection](t)(s.Collections(ctx, u)); len(cs) != 1 || cs[0].Name != "Orbit books" || cs[0].Total != 2 {
		t.Errorf("restored %+v", cs)
	}
}

func TestCollectEntry(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: "The Long Orbit"}))

	// Another user's entry is a missing one, and leaves no collection behind.
	if err := s.CollectEntry(ctx, other, e, "Orbit", "series"); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user's entry: %v, want ErrNotFound", err)
	}
	if cs := must[[]Collection](t)(s.Collections(ctx, other)); len(cs) != 0 {
		t.Errorf("a failed collect created %+v", cs)
	}

	check(t, s.CollectEntry(ctx, u, e, " orbit ", "series"))
	check(t, s.CollectEntry(ctx, u, e, "ORBIT", "custom")) // same collection, already in
	cs := must[[]Collection](t)(s.Collections(ctx, u))
	if len(cs) != 1 || cs[0].Name != "orbit" || cs[0].Kind != "series" || cs[0].Total != 1 {
		t.Errorf("collections %+v", cs)
	}
}

// A tag named in another case is the same tag.
func TestAddTagIgnoresCase(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	a := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: "The Long Orbit"}))
	b := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: "Northbound"}))
	check(t, s.AddTag(ctx, u, a, "Cosy"))
	check(t, s.AddTag(ctx, u, b, " cosy "))
	if tags := must[[]Tag](t)(s.Tags(ctx, u)); len(tags) != 1 || tags[0].Name != "Cosy" {
		t.Errorf("tags %+v, want Cosy once", tags)
	}
}

func TestMoveInCollection(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	var works []int64
	for _, title := range []string{"Alpha", "Bravo", "Charlie"} {
		e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: title}))
		works = append(works, must[Entry](t)(s.Entry(ctx, u, e)).Work.ID)
		check(t, s.CollectEntry(ctx, u, e, "Trio", "custom"))
	}
	c := must[int64](t)(s.CollectionByName(ctx, u, "Trio", "custom"))
	// Ties and gaps: the move renumbers from 1 first.
	_, err := s.DB.ExecContext(ctx, `UPDATE collection_works SET position = 5 WHERE collection_id = ?`, c)
	check(t, err)
	state := func() map[string]int {
		rows, err := s.DB.QueryContext(ctx, `SELECT w.title, cw.position FROM collection_works cw JOIN works w ON w.id = cw.work_id WHERE cw.collection_id = ?`, c)
		check(t, err)
		defer rows.Close()
		out := map[string]int{}
		for rows.Next() {
			var title string
			var pos int
			check(t, rows.Scan(&title, &pos))
			out[title] = pos
		}
		check(t, rows.Err())
		return out
	}
	want := func(a, b, c3 int) {
		t.Helper()
		got := state()
		if got["Alpha"] != a || got["Bravo"] != b || got["Charlie"] != c3 {
			t.Errorf("positions %v, want Alpha %d Bravo %d Charlie %d", got, a, b, c3)
		}
	}
	move := func(i int, how string) {
		t.Helper()
		check(t, s.MoveInCollection(ctx, u, c, works[i], how))
	}
	place := func(i int, before int64) {
		t.Helper()
		check(t, s.PlaceInCollection(ctx, u, c, works[i], before))
	}

	move(0, MoveUp) // the first can't go up: only renumbered
	want(1, 2, 3)
	move(2, MoveDown) // nor the last down
	want(1, 2, 3)
	move(0, MoveDown)
	want(2, 1, 3)
	move(2, MoveUp)
	want(3, 1, 2)
	move(1, MoveDown)
	want(3, 2, 1)
	move(1, MoveUp)
	want(3, 1, 2)

	move(0, MoveTop)
	want(1, 2, 3)
	move(0, MoveBottom)
	want(3, 1, 2)

	// Dropped above another, or at the bottom.
	place(0, works[1])
	want(1, 2, 3)
	place(0, works[2])
	want(2, 1, 3)
	place(1, 0)
	want(1, 3, 2)
	place(2, works[2]) // onto itself
	want(1, 3, 2)

	// A deleted work doesn't show, so a move doesn't stop at it.
	_, err = s.DB.ExecContext(ctx, `UPDATE works SET deleted_at = '2026-01-01T00:00:00Z' WHERE id = ?`, works[2])
	check(t, err)
	move(1, MoveUp)
	want(2, 1, 3)
	// Nor does the bottom come after it.
	move(1, MoveBottom)
	want(1, 2, 3)
	place(0, 0)
	want(2, 1, 3)
	for name, err := range map[string]error{
		"moving a deleted work": s.MoveInCollection(ctx, u, c, works[2], MoveTop),
		"placing one above it":  s.PlaceInCollection(ctx, u, c, works[0], works[2]),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v, want ErrNotFound", name, err)
		}
	}

	stranger := must[Entry](t)(s.Entry(ctx, u, must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: "Delta"})))).Work.ID
	other := user(t, s, "robin@example.com")
	for name, err := range map[string]error{
		"moving a work that isn't in it":       s.MoveInCollection(ctx, u, c, stranger, MoveUp),
		"placing a work that isn't in it":      s.PlaceInCollection(ctx, u, c, stranger, 0),
		"placing one above one that isn't":     s.PlaceInCollection(ctx, u, c, works[0], stranger),
		"moving in someone else's collection":  s.MoveInCollection(ctx, other, c, works[0], MoveUp),
		"placing in someone else's collection": s.PlaceInCollection(ctx, other, c, works[0], 0),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v, want ErrNotFound", name, err)
		}
	}
	var refused *ValidationError
	if err := s.MoveInCollection(ctx, u, c, works[0], "sideways"); !errors.As(err, &refused) {
		t.Errorf("moving sideways: %v, want it refused", err)
	}
	want(2, 1, 3)
}

// Several entries go in at once, in the order given and after what's
// there; those already in don't count, and one that's missing, someone
// else's collection or a shared one adds nothing.
func TestCollectEntries(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	add := func(u int64, title string) int64 {
		return must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: title}))
	}
	one, two, three, theirs := add(u, "Paper Moons"), add(u, "Glass Harbor"), add(u, "Night Ferry"), add(other, "Salt Roads")
	c := must[int64](t)(s.CollectionByName(ctx, u, "Rainy day", "custom"))
	check(t, s.CollectEntry(ctx, u, two, "Rainy day", "custom"))
	has := func(want ...string) {
		t.Helper()
		_, items, err := s.Collection(ctx, u, c)
		check(t, err)
		var got []string
		for i, it := range items {
			got = append(got, it.Title)
			if it.Position != i+1 {
				t.Errorf("%s at position %d, want %d", it.Title, it.Position, i+1)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("collection holds %v, want %v", got, want)
		}
	}
	for _, bad := range []struct {
		user, collection int64
		entries          []int64
	}{{u, c, []int64{three, theirs}}, {u, c, []int64{three, 999}}, {other, c, []int64{theirs}}, {u, c + 1, []int64{three}}} {
		if n, err := s.CollectEntries(ctx, bad.user, bad.collection, bad.entries); !errors.Is(err, ErrNotFound) || n != 0 {
			t.Errorf("%+v: %d added, %v", bad, n, err)
		}
	}
	has("Glass Harbor")
	if n := must[int](t)(s.CollectEntries(ctx, u, c, []int64{three, two, one, three})); n != 2 {
		t.Errorf("%d added, want 2", n)
	}
	has("Glass Harbor", "Night Ferry", "Paper Moons")
	if n := must[int](t)(s.CollectEntries(ctx, u, c, []int64{one})); n != 0 {
		t.Errorf("%d added again", n)
	}
}
