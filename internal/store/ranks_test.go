package store

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
)

func TestYearRanking(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	book := func(title string, finished fuzzy.Date, score int) int64 {
		id := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: title}))
		must[int64](t)(s.AddPass(ctx, u, id, PassInput{Status: "done", Started: finished, Finished: finished, Score: score}))
		return id
	}
	a, b, c := book("Amber Lines", "2024-02", 6), book("Brass Tide", "2024-05", 9), book("Cold Lantern", "2024-08", 7)
	old := book("Dust Atlas", "2023", 10)
	// A reread the same year is still one item.
	must[int64](t)(s.AddPass(ctx, u, b, PassInput{Status: "done", Started: "2024-11", Finished: "2024-12", Score: 8}))
	// A board game (no passes) counts through its plays.
	game := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Harbor Lights"}))
	must[int64](t)(s.AddPlay(ctx, u, game, PlayInput{Date: "2024-03-01", Outcome: "competitive", Played: true}))

	books := func() (ranked, others []string) {
		t.Helper()
		r, o, err := s.YearRanking(ctx, u, 2024, "book")
		check(t, err)
		return rowTitles(r), rowTitles(o)
	}
	want := func(what string, ranked, others []string) {
		t.Helper()
		r, o := books()
		if !slices.Equal(r, ranked) || !slices.Equal(o, others) {
			t.Errorf("%s: ranked %q, others %q; want %q, %q", what, r, o, ranked, others)
		}
	}
	want("nothing ranked", nil, []string{"Brass Tide", "Cold Lantern", "Amber Lines"})
	best := func(what string, n int, titles ...string) {
		t.Helper()
		if got := rowTitles(must[[]Row](t)(s.YearBest(ctx, u, 2024, n))); !slices.Equal(got, titles) {
			t.Errorf("%s: best %q, want %q", what, got, titles)
		}
	}
	// The unranked year's best scored; the unscored game isn't among them.
	best("nothing ranked", 2, "Brass Tide", "Cold Lantern")

	check(t, s.AddToRanking(ctx, u, 2024, "book", a))
	check(t, s.AddToRanking(ctx, u, 2024, "book", c))
	check(t, s.AddToRanking(ctx, u, 2024, "book", b))
	check(t, s.AddToRanking(ctx, u, 2024, "book", a)) // already in: nothing changes
	want("added", []string{"Amber Lines", "Cold Lantern", "Brass Tide"}, nil)

	check(t, s.MoveInRanking(ctx, u, 2024, "book", b, MoveTop))
	want("top", []string{"Brass Tide", "Amber Lines", "Cold Lantern"}, nil)
	check(t, s.MoveInRanking(ctx, u, 2024, "book", a, MoveDown))
	want("down", []string{"Brass Tide", "Cold Lantern", "Amber Lines"}, nil)
	check(t, s.MoveInRanking(ctx, u, 2024, "book", a, MoveUp))
	check(t, s.MoveInRanking(ctx, u, 2024, "book", b, MoveUp)) // first: no-op
	want("up", []string{"Brass Tide", "Amber Lines", "Cold Lantern"}, nil)
	if err := s.MoveInRanking(ctx, u, 2024, "book", a, "sideways"); !isInvalid(err, "move") {
		t.Errorf("bad move: %v", err)
	}

	// Drag and drop: above another entry, or to the end.
	check(t, s.PlaceInRanking(ctx, u, 2024, "book", c, b))
	want("c above b", []string{"Cold Lantern", "Brass Tide", "Amber Lines"}, nil)
	check(t, s.PlaceInRanking(ctx, u, 2024, "book", c, 0))
	want("c to the end", []string{"Brass Tide", "Amber Lines", "Cold Lantern"}, nil)
	check(t, s.PlaceInRanking(ctx, u, 2024, "book", c, c)) // onto itself: no-op
	if err := s.PlaceInRanking(ctx, u, 2024, "book", c, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("above a missing entry: %v", err)
	}

	// Places per type, for the year page.
	check(t, s.AddToRanking(ctx, u, 2024, "board_game", game))
	ranks := must[map[int64]int](t)(s.YearRanks(ctx, u, 2024))
	if wantRanks := map[int64]int{b: 1, a: 2, c: 3, game: 1}; !maps.Equal(ranks, wantRanks) {
		t.Errorf("ranks %v, want %v", ranks, wantRanks)
	}
	// A ranked type's best are its ranking's first, scored or not.
	best("ranked", 2, "Harbor Lights", "Brass Tide", "Amber Lines")

	// Only what was consumed that year, of that type, can be ranked.
	for _, e := range []struct {
		year  int
		typ   string
		entry int64
	}{{2024, "book", old}, {2023, "book", a}, {2024, "movie", a}, {2024, "book", game}} {
		if err := s.AddToRanking(ctx, u, e.year, e.typ, e.entry); !errors.Is(err, ErrNotFound) {
			t.Errorf("ranked %d in %d %s: %v", e.entry, e.year, e.typ, err)
		}
	}
	if _, _, err := s.YearRanking(ctx, u, 2024, "novel"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown type: %v", err)
	}

	// A trashed entry drops out and comes back in its place.
	check(t, s.TrashEntry(ctx, u, a))
	want("a trashed", []string{"Brass Tide", "Cold Lantern"}, nil)
	check(t, s.MoveInRanking(ctx, u, 2024, "book", c, MoveTop))
	check(t, s.Restore(ctx, u, "entry", a))
	want("a restored", []string{"Cold Lantern", "Brass Tide", "Amber Lines"}, nil)

	check(t, s.RemoveFromRanking(ctx, u, 2024, "book", b))
	want("b removed", []string{"Cold Lantern", "Amber Lines"}, []string{"Brass Tide"})
	if err := s.RemoveFromRanking(ctx, u, 2024, "book", b); !errors.Is(err, ErrNotFound) {
		t.Errorf("removed twice: %v", err)
	}
	if err := s.MoveInRanking(ctx, u, 2024, "book", b, MoveUp); !errors.Is(err, ErrNotFound) {
		t.Errorf("moved an unranked entry: %v", err)
	}
	// Added again, it goes to the bottom.
	check(t, s.AddToRanking(ctx, u, 2024, "book", b))
	want("b again", []string{"Cold Lantern", "Amber Lines", "Brass Tide"}, nil)

	// Colliding keys (a hand-edited database) are renumbered on a move.
	if _, err := s.DB.ExecContext(ctx, `UPDATE year_ranks SET rank = 'V' WHERE user_id = ? AND year = 2024`, u); err != nil {
		t.Fatal(err)
	}
	// Ties sort by entry: Amber Lines, Brass Tide, Cold Lantern.
	check(t, s.MoveInRanking(ctx, u, 2024, "book", b, MoveUp))
	want("a move among equal keys", []string{"Brass Tide", "Amber Lines", "Cold Lantern"}, nil)
	check(t, s.MoveInRanking(ctx, u, 2024, "book", c, MoveUp))
	want("then another", []string{"Brass Tide", "Cold Lantern", "Amber Lines"}, nil)

	// Removing is logged, so the change log keeps the ranking.
	var n int
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM change_log WHERE table_name = 'year_ranks' AND op = 'delete' AND user_id = ?`, u).Scan(&n); err != nil || n != 1 {
		t.Errorf("logged removals: %d, %v", n, err)
	}

	// Other users can't see or change it.
	other := user(t, s, "robin@example.com")
	if r, o, err := s.YearRanking(ctx, other, 2024, "book"); err != nil || len(r)+len(o) != 0 {
		t.Errorf("other user's ranking: %v %v %v", r, o, err)
	}
	if got := must[map[int64]int](t)(s.YearRanks(ctx, other, 2024)); len(got) != 0 {
		t.Errorf("other user's ranks %v", got)
	}
	for name, err := range map[string]error{
		"add":    s.AddToRanking(ctx, other, 2024, "book", a),
		"move":   s.MoveInRanking(ctx, other, 2024, "book", a, MoveTop),
		"place":  s.PlaceInRanking(ctx, other, 2024, "book", a, b),
		"remove": s.RemoveFromRanking(ctx, other, 2024, "book", a),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("other user's %s: %v", name, err)
		}
	}
	if r, _ := books(); len(r) != 3 {
		t.Errorf("the ranking changed: %q", r)
	}
}

// A year's lists score an entry by its passes in that year, a show by the
// mean of its seasons; elsewhere a show is the mean of its seasons' latest
// scores.
func TestYearScores(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	show := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Glass Precinct", Seasons: 3}))
	seasons := must[Entry](t)(s.Entry(ctx, u, show)).Seasons
	watch := func(season int, status string, year fuzzy.Date, score int) {
		must[int64](t)(s.AddPass(ctx, u, show, PassInput{SeasonID: seasons[season].ID, Status: status, Finished: year, Score: score}))
	}
	watch(0, "done", "2019", 8)
	watch(1, "done", "2019", 7)
	watch(0, "done", "2026", 7)
	watch(1, "done", "2026", 6)
	watch(2, "dropped", "2026", 2)
	movie := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Harbor Noir"}))
	must[int64](t)(s.AddPass(ctx, u, movie, PassInput{Status: "done", Finished: "2019", Score: 6}))
	must[int64](t)(s.AddPass(ctx, u, movie, PassInput{Status: "done", Finished: "2026", Score: 5}))

	score := func(rows []Row, id int64) float64 {
		for _, r := range rows {
			if r.EntryID == id {
				return r.Score
			}
		}
		t.Fatalf("entry %d missing", id)
		return 0
	}
	for year, want := range map[int][2]float64{2019: {7.5, 6}, 2026: {5, 5}} {
		rows := must[[]Row](t)(s.YearBest(ctx, u, year, 10))
		if got := [2]float64{score(rows, show), score(rows, movie)}; got != want {
			t.Errorf("%d: show, movie %v, want %v", year, got, want)
		}
		_, others, err := s.YearRanking(ctx, u, year, "show")
		check(t, err)
		if got := score(others, show); got != want[0] {
			t.Errorf("%d ranking: show %v, want %v", year, got, want[0])
		}
	}
	// Seasons' latest scores 7, 6 and 2.
	if got := must[Row](t)(s.Row(ctx, u, show)).Score; got != 5 {
		t.Errorf("show's score %v, want 5", got)
	}
	if got := must[Row](t)(s.Row(ctx, u, movie)).Score; got != 5 {
		t.Errorf("movie's score %v, want 5", got)
	}
	counts, _, err := s.ScoreSpread(ctx, u, 2019)
	check(t, err)
	if counts != [10]int{5: 1, 6: 1, 7: 1} {
		t.Errorf("2019 spread %v", counts)
	}
}
