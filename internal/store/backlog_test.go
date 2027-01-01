package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestBacklog(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	add := func(typ, title string) int64 {
		return must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: typ, Title: title, Backlog: true}))
	}
	g1, b1, g2, g3 := add("game", "G1"), add("book", "B1"), add("game", "G2"), add("game", "G3")
	games := func() []string {
		return backlogTitles(must[[]BacklogRow](t)(s.Backlog(ctx, u, BacklogFilter{Type: "game"}, Window{})))
	}
	if got := games(); !slices.Equal(got, []string{"G1", "G2", "G3"}) {
		t.Fatalf("initial %v", got)
	}
	check(t, s.MoveBacklog(ctx, u, g3, BacklogFilter{Type: "game"}, MoveUp))
	if got := games(); !slices.Equal(got, []string{"G1", "G3", "G2"}) {
		t.Errorf("up: %v", got)
	}
	check(t, s.MoveBacklog(ctx, u, g3, BacklogFilter{Type: "game"}, MoveUp))
	check(t, s.MoveBacklog(ctx, u, g3, BacklogFilter{Type: "game"}, MoveUp)) // already first: no-op
	if got := games(); !slices.Equal(got, []string{"G3", "G1", "G2"}) {
		t.Errorf("up twice: %v", got)
	}
	check(t, s.MoveBacklog(ctx, u, g3, BacklogFilter{Type: "game"}, MoveBottom))
	check(t, s.MoveBacklog(ctx, u, g1, BacklogFilter{Type: "game"}, MoveDown))
	if got := games(); !slices.Equal(got, []string{"G2", "G1", "G3"}) {
		t.Errorf("bottom then down: %v", got)
	}
	check(t, s.MoveBacklog(ctx, u, g3, BacklogFilter{Type: "game"}, MoveTop))
	if got := games(); !slices.Equal(got, []string{"G3", "G2", "G1"}) {
		t.Errorf("top: %v", got)
	}
	// Drag and drop: above another entry, or to the end.
	check(t, s.PlaceBacklog(ctx, u, g1, g3))
	if got := games(); !slices.Equal(got, []string{"G1", "G3", "G2"}) {
		t.Errorf("G1 above G3: %v", got)
	}
	check(t, s.PlaceBacklog(ctx, u, g1, g2))
	if got := games(); !slices.Equal(got, []string{"G3", "G1", "G2"}) {
		t.Errorf("G1 above G2: %v", got)
	}
	check(t, s.PlaceBacklog(ctx, u, g1, g2)) // already there: no-op
	check(t, s.PlaceBacklog(ctx, u, g3, 0))
	if got := games(); !slices.Equal(got, []string{"G1", "G2", "G3"}) {
		t.Errorf("G3 to the end: %v", got)
	}
	if err := s.PlaceBacklog(ctx, u, g1, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("above a missing entry: %v", err)
	}
	// Below another entry: a drop under the last row a page has loaded.
	check(t, s.PlaceBacklogAfter(ctx, u, g3, g1))
	if got := games(); !slices.Equal(got, []string{"G1", "G3", "G2"}) {
		t.Errorf("G3 below G1: %v", got)
	}
	check(t, s.PlaceBacklogAfter(ctx, u, g1, g2))
	if got := games(); !slices.Equal(got, []string{"G3", "G2", "G1"}) {
		t.Errorf("G1 below G2: %v", got)
	}
	check(t, s.PlaceBacklogAfter(ctx, u, g1, g1)) // below itself: no-op
	if got := games(); !slices.Equal(got, []string{"G3", "G2", "G1"}) {
		t.Errorf("G1 below itself: %v", got)
	}
	if err := s.PlaceBacklogAfter(ctx, u, g1, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("below a missing entry: %v", err)
	}
	if got := backlogTitles(must[[]BacklogRow](t)(s.Backlog(ctx, u, BacklogFilter{Type: "game"}, Window{Offset: 1, Limit: 1}))); !slices.Equal(got, []string{"G2"}) {
		t.Errorf("second row alone: %v", got)
	}
	check(t, s.MoveBacklog(ctx, u, g3, BacklogFilter{Type: "game"}, MoveTop))
	check(t, s.MoveBacklog(ctx, u, g1, BacklogFilter{Type: "game"}, MoveBottom))
	check(t, s.MoveBacklog(ctx, u, g2, BacklogFilter{Type: "game"}, MoveBottom))
	if got := games(); !slices.Equal(got, []string{"G3", "G1", "G2"}) {
		t.Errorf("reset: %v", got)
	}
	// The book stays where it was relative to everything.
	all := backlogTitles(must[[]BacklogRow](t)(s.Backlog(ctx, u, BacklogFilter{}, Window{})))
	if len(all) != 4 || !slices.Contains(all, "B1") {
		t.Errorf("all %v", all)
	}
	// Across types, up and down step over every entry, and a drop can go
	// above an entry of another type.
	everything := func() []string {
		return backlogTitles(must[[]BacklogRow](t)(s.Backlog(ctx, u, BacklogFilter{}, Window{})))
	}
	check(t, s.MoveBacklog(ctx, u, b1, BacklogFilter{}, MoveTop))
	check(t, s.MoveBacklog(ctx, u, b1, BacklogFilter{}, MoveDown))
	if got := everything(); !slices.Equal(got, []string{"G3", "B1", "G1", "G2"}) {
		t.Errorf("book top then down: %v", got)
	}
	check(t, s.MoveBacklog(ctx, u, b1, BacklogFilter{}, MoveBottom))
	check(t, s.MoveBacklog(ctx, u, b1, BacklogFilter{}, MoveUp))
	if got := everything(); !slices.Equal(got, []string{"G3", "G1", "B1", "G2"}) {
		t.Errorf("book bottom then up: %v", got)
	}
	check(t, s.MoveBacklog(ctx, u, g2, BacklogFilter{Type: "game"}, MoveUp))
	if got := everything(); !slices.Equal(got, []string{"G3", "G2", "G1", "B1"}) {
		t.Errorf("game up over the book: %v", got)
	}
	check(t, s.PlaceBacklog(ctx, u, b1, g3))
	check(t, s.MoveBacklog(ctx, u, g2, BacklogFilter{Type: "game"}, MoveDown))
	if got := everything(); !slices.Equal(got, []string{"B1", "G3", "G1", "G2"}) {
		t.Errorf("book above G3, then G2 down: %v", got)
	}
	check(t, s.MoveBacklog(ctx, u, g1, BacklogFilter{Type: "game"}, MoveBottom))
	// Logging a pass takes it off the backlog.
	must[int64](t)(s.AddPass(ctx, u, g2, PassInput{Status: "in_progress", Started: "2026"}))
	if got := games(); !slices.Equal(got, []string{"G3", "G1"}) {
		t.Errorf("after logging G2: %v", got)
	}
	check(t, s.SetBacklog(ctx, u, g2, true))
	if got := games(); !slices.Equal(got, []string{"G3", "G1", "G2"}) {
		t.Errorf("back on the backlog: %v", got)
	}
	check(t, s.SetBacklog(ctx, u, g2, true)) // keeps its place
	check(t, s.SetBacklog(ctx, u, g3, false))
	if got := games(); !slices.Equal(got, []string{"G1", "G2"}) {
		t.Errorf("after removing G3: %v", got)
	}
	// Below the very first entry.
	check(t, s.PlaceBacklogAfter(ctx, u, g2, b1))
	if got := everything(); !slices.Equal(got, []string{"B1", "G2", "G1"}) {
		t.Errorf("G2 below the first, B1: %v", got)
	}
}

// Imported backlogs can share keys: a move between two of them renumbers
// the backlog rather than failing.
func TestBacklogDuplicateKeys(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	add := func(title string) int64 {
		return must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: title, Backlog: true}))
	}
	add("A")
	add("B")
	c := add("C")
	if _, err := s.DB.ExecContext(ctx, `UPDATE library_entries SET backlog_rank = 'n' WHERE user_id = ?`, u); err != nil {
		t.Fatal(err)
	}
	books := func() []string {
		return backlogTitles(must[[]BacklogRow](t)(s.Backlog(ctx, u, BacklogFilter{Type: "book"}, Window{})))
	}
	check(t, s.MoveBacklog(ctx, u, c, BacklogFilter{}, MoveUp))
	if got := books(); !slices.Equal(got, []string{"A", "C", "B"}) {
		t.Errorf("up among equal keys: %v", got)
	}
	var keys int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(DISTINCT backlog_rank) FROM library_entries WHERE user_id = ?`, u).Scan(&keys))
	if keys != 3 {
		t.Errorf("%d distinct keys, want 3", keys)
	}
}

// Moving to the same end again and again, or adding at the bottom, keeps
// keys short: the backlog is renumbered once they grow long.
func TestBacklogKeysStayShort(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	add := func(title string) int64 {
		return must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: title, Backlog: true}))
	}
	a, b := add("A"), add("B")
	for i := range 300 {
		check(t, s.MoveBacklog(ctx, u, []int64{a, b}[i%2], BacklogFilter{}, MoveBottom))
	}
	for i := range 300 {
		add(fmt.Sprintf("Book %d", i))
	}
	got := backlogTitles(must[[]BacklogRow](t)(s.Backlog(ctx, u, BacklogFilter{Type: "book"}, Window{})))
	if len(got) != 302 || got[0] != "A" || got[1] != "B" || got[301] != "Book 299" {
		t.Errorf("order %v…", got[:3])
	}
	var longest int
	check(t, s.DB.QueryRowContext(ctx, `SELECT max(length(backlog_rank)) FROM library_entries WHERE user_id = ?`, u).Scan(&longest))
	if longest > 16 {
		t.Errorf("keys grew to %d characters", longest)
	}
}

func TestBacklogEdgesMoveNothing(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	a := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "A", Backlog: true}))
	b := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "B", Backlog: true}))
	for _, typ := range []string{"", "game"} {
		check(t, s.MoveBacklog(ctx, u, b, BacklogFilter{Type: typ}, MoveDown))
		check(t, s.MoveBacklog(ctx, u, a, BacklogFilter{Type: typ}, MoveUp))
	}
	if got := backlogTitles(must[[]BacklogRow](t)(s.Backlog(ctx, u, BacklogFilter{}, Window{}))); !slices.Equal(got, []string{"A", "B"}) {
		t.Errorf("after moving past the ends: %v", got)
	}
}

func TestPlaceKey(t *testing.T) {
	t.Parallel()
	var set []int64
	record := func(id int64, _ string) error { set = append(set, id); return nil }

	list := []ordered{{id: 1, key: "a"}, {id: 2, key: "b"}}
	if key, err := placeKey(list, 1, record); err != nil || key <= "a" || key >= "b" || len(set) != 0 {
		t.Errorf("between short keys: %q, %v, renumbered %v", key, err, set)
	}

	// A key of exactly the longest length is kept; one longer renumbers.
	list = []ordered{{id: 1, key: strings.Repeat("z", longKey-1)}}
	if key, err := placeKey(list, 1, record); err != nil || len(key) != longKey || len(set) != 0 {
		t.Errorf("a key of %d characters: %q, %v, renumbered %v", longKey, key, err, set)
	}
	list = []ordered{{id: 1, key: strings.Repeat("z", longKey)}}
	if _, err := placeKey(list, 1, record); err != nil || !slices.Equal(set, []int64{1}) {
		t.Errorf("a key past %d characters: %v, renumbered %v", longKey, err, set)
	}
}

func TestBacklogMoveValidation(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	a := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "A", Backlog: true}))
	if err := s.MoveBacklog(ctx, u, a, BacklogFilter{}, "sideways"); !isInvalid(err, "move") {
		t.Errorf("unknown move: %v", err)
	}
	check(t, s.PlaceBacklog(ctx, u, a, a))
}

// backlogTitles are the titles of the backlog's rows, in order.
func backlogTitles(rows []BacklogRow) []string {
	var out []Row
	for _, r := range rows {
		out = append(out, r.Row)
	}
	return rowTitles(out)
}
