package store

import "testing"

func TestNewEntryLimits(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	for _, c := range []struct {
		typ     string
		seasons int
		ok      bool
	}{
		{"show", 0, true}, {"show", 1, true}, {"show", 100, true}, {"show", 101, false}, {"show", -1, false},
		{"movie", 0, true}, {"movie", 1, false}, {"book", 2, false},
	} {
		_, err := s.AddEntry(ctx, u, NewEntry{Type: c.typ, Title: "Limits", Seasons: c.seasons})
		if (err == nil) != c.ok || (err != nil && !isInvalid(err, "seasons")) {
			t.Errorf("%d seasons of a %s: %v", c.seasons, c.typ, err)
		}
	}
}

func TestEntryScores(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	game := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Tidebreaker"}))
	film := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Paper Moons"}))
	scoreOf := func(id int64) int {
		t.Helper()
		var n int
		check(t, s.DB.QueryRowContext(ctx, `SELECT coalesce(score, 0) FROM library_entries WHERE id = ?`, id).Scan(&n))
		return n
	}

	for _, c := range []struct {
		score int
		ok    bool
	}{{-1, false}, {0, true}, {1, true}, {10, true}, {11, false}} {
		_, err := s.UpdateEntry(ctx, u, game, EntryEdit{Title: "Tidebreaker", Rating: Rating{Score: c.score}})
		if (err == nil) != c.ok || (err != nil && !isInvalid(err, "score")) {
			t.Errorf("UpdateEntry score %d: %v", c.score, err)
		}
		if err := s.RateEntry(ctx, u, game, Rating{Score: c.score}); (err == nil) != c.ok || (err != nil && !isInvalid(err, "score")) {
			t.Errorf("RateEntry score %d: %v", c.score, err)
		}
		if c.ok && scoreOf(game) != c.score {
			t.Errorf("score %d saved as %d", c.score, scoreOf(game))
		}
	}
	if _, err := s.UpdateEntry(ctx, u, film, EntryEdit{Title: "Paper Moons", Rating: Rating{Score: 5}}); !isInvalid(err, "score") {
		t.Errorf("a movie's score: %v", err)
	}
	if _, err := s.UpdateEntry(ctx, u, film, EntryEdit{Title: "Paper Moons"}); err != nil {
		t.Errorf("a movie without one: %v", err)
	}
	if err := s.RateEntry(ctx, u, film, Rating{Score: 5}); err == nil {
		t.Error("scored a movie as a board game")
	}
}

func TestChangeTypeKeepsEventDetails(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	gig := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "live_event", Title: "Harbour Night"}))
	must[int64](t)(s.AddPass(ctx, u, gig, PassInput{Status: "done", Venue: "The Hall"}))
	if _, err := s.UpdateEntry(ctx, u, gig, EntryEdit{Title: "Harbour Night", Type: "movie"}); !isInvalid(err, "type") {
		t.Errorf("a gig with a venue to a movie: %v", err)
	}
	plain := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Paper Moons"}))
	must[int64](t)(s.AddPass(ctx, u, plain, PassInput{Status: "done"}))
	if _, err := s.UpdateEntry(ctx, u, plain, EntryEdit{Title: "Paper Moons", Type: "live_event"}); err != nil {
		t.Errorf("a movie to a live event: %v", err)
	}
}

func TestEntryValidation(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	if _, err := s.AddEntry(ctx, u, NewEntry{Type: "podcasts", Title: "Night Signals"}); !isInvalid(err, "type") {
		t.Errorf("unknown type: %v", err)
	}
	if _, err := s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: " "}); !isInvalid(err, "title") {
		t.Errorf("no title: %v", err)
	}
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	if _, err := s.UpdateEntry(ctx, u, e, EntryEdit{Title: "  "}); !isInvalid(err, "title") {
		t.Errorf("update without a title: %v", err)
	}
	if _, err := s.UpdateEntry(ctx, u, e, EntryEdit{Title: "Northbound", Type: "podcasts"}); !isInvalid(err, "type") {
		t.Errorf("update to an unknown type: %v", err)
	}
	if err := s.AddSeason(ctx, u, e); !isInvalid(err, "seasons") {
		t.Errorf("a season of a movie: %v", err)
	}
}
