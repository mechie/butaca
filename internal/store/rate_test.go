package store

import (
	"errors"
	"slices"
	"testing"
)

func TestRateKey(t *testing.T) {
	for _, k := range []RateKey{{Date: "2024-03", Kind: "p", ID: 17}, {Kind: "e", ID: 2}, {Date: "2019-12-31", Kind: "p", ID: 9}} {
		got, ok := ParseRateKey(k.String())
		if !ok || got != k {
			t.Errorf("%q parsed as %+v, %v", k.String(), got, ok)
		}
	}
	for _, bad := range []string{"", "p17", "2024_x1", "2024_p0", "2024_p-3", "2024-13_p1", "nope_p1", "2024_p"} {
		if _, ok := ParseRateKey(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestRateQueue(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	other := user(t, s, "robin@example.com")
	entry := func(user int64, typ, title string) int64 {
		return must[int64](t)(s.AddEntry(ctx, user, NewEntry{Type: typ, Title: title}))
	}
	pass := func(user, e int64, in PassInput) int64 {
		return must[int64](t)(s.AddPass(ctx, user, e, in))
	}

	movie := entry(u, "movie", "Northbound")
	movieP := pass(u, movie, PassInput{Status: "done", Finished: "2024-03", Notes: "loved the ending", Companions: []string{"Sam"}})
	check(t, s.UpdateEntry(ctx, u, movie, EntryEdit{Title: "Northbound", Notes: "ask Sam about the sequel"}))
	show := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Harbor Lights", Seasons: 2}))
	seasons := must[Entry](t)(s.Entry(ctx, u, show)).Seasons
	s1 := pass(u, show, PassInput{SeasonID: seasons[0].ID, Status: "done", Started: "2021", Finished: "2023"})
	pass(u, show, PassInput{SeasonID: seasons[1].ID, Status: "in_progress", Started: "2024"})
	quit := pass(u, entry(u, "book", "The Long Orbit"), PassInput{Status: "dropped", Started: "2025-01"})
	scored := pass(u, entry(u, "book", "Orbit's End"), PassInput{Status: "done", Finished: "2022", Score: 7})
	trashed := pass(u, entry(u, "book", "Paper Lantern"), PassInput{Status: "done", Finished: "2026"})
	check(t, s.TrashPass(ctx, u, trashed))
	game := entry(u, "board_game", "Tidebreaker")
	must[int64](t)(s.AddPlay(ctx, u, game, PlayInput{Date: "2024-01-05", Outcome: "coop_win", Played: true}))
	must[int64](t)(s.AddPlay(ctx, u, game, PlayInput{Date: "2024-06", Outcome: "coop_loss", Played: true}))
	entry(u, "board_game", "Never Played")
	pass(other, entry(other, "movie", "Someone Else's"), PassInput{Status: "done", Finished: "2026"})

	// Walk the queue as the screen does, skipping each card.
	walk := func(f RateFilter) (keys []RateKey, total int) {
		t.Helper()
		f.After = RateKey{}
		for {
			q := must[RateQueue](t)(s.RateQueue(ctx, u, f))
			if q.Card == nil {
				if q.Left != 0 {
					t.Errorf("no card but %d left", q.Left)
				}
				return keys, q.Total
			}
			if want := q.Total - len(keys); q.Left != want {
				t.Errorf("%d left at card %d, want %d", q.Left, len(keys), want)
			}
			keys = append(keys, q.Card.Key)
			f.After = q.Card.Key
			if len(keys) > 20 {
				t.Fatal("the queue doesn't end")
			}
		}
	}
	ids := func(keys []RateKey) []int64 {
		var out []int64
		for _, k := range keys {
			out = append(out, k.ID)
		}
		return out
	}

	keys, total := walk(RateFilter{Unscored: true})
	if want := []int64{quit, game, movieP, s1}; !slices.Equal(ids(keys), want) || total != 4 {
		t.Errorf("unscored: %v (%d), want %v", keys, total, want)
	}
	if keys[1].Kind != "e" || keys[1].Date != "2024-06" {
		t.Errorf("board game card key %+v", keys[1])
	}
	keys, _ = walk(RateFilter{})
	if want := []int64{quit, game, movieP, s1, scored}; !slices.Equal(ids(keys), want) {
		t.Errorf("all: %v, want %v", ids(keys), want)
	}
	keys, _ = walk(RateFilter{Unscored: true, Type: "show"})
	if want := []int64{s1}; !slices.Equal(ids(keys), want) {
		t.Errorf("shows: %v, want %v", ids(keys), want)
	}
	keys, _ = walk(RateFilter{Unscored: true, Type: "board_game"})
	if want := []int64{game}; !slices.Equal(ids(keys), want) {
		t.Errorf("board games: %v, want %v", ids(keys), want)
	}
	// Year membership as v_entry_years has it: the season spans 2021–2023.
	keys, _ = walk(RateFilter{Unscored: true, Year: 2022})
	if want := []int64{s1}; !slices.Equal(ids(keys), want) {
		t.Errorf("2022: %v, want %v", ids(keys), want)
	}
	keys, _ = walk(RateFilter{Unscored: true, Year: 2024})
	if want := []int64{game, movieP}; !slices.Equal(ids(keys), want) {
		t.Errorf("2024: %v, want %v", ids(keys), want)
	}

	// A card has what the screen shows.
	q := must[RateQueue](t)(s.RateQueue(ctx, u, RateFilter{Unscored: true, Type: "movie"}))
	c := q.Card
	if c == nil || c.Title != "Northbound" || c.PassNotes != "loved the ending" || c.EntryNotes != "ask Sam about the sequel" ||
		c.Status != "done" || c.Finished != "2024-03" || len(c.Companions) != 1 || c.Companions[0].Name != "Sam" {
		t.Errorf("movie card %+v", c)
	}
	q = must[RateQueue](t)(s.RateQueue(ctx, u, RateFilter{Unscored: true, Type: "show"}))
	if c := q.Card; c.SeasonTitle != "Harbor Lights S1" || c.Started != "2021" {
		t.Errorf("season card %+v", c)
	}
	q = must[RateQueue](t)(s.RateQueue(ctx, u, RateFilter{Unscored: true, Type: "board_game"}))
	if c := q.Card; c.Plays != 2 || c.EntryID != game {
		t.Errorf("board game card %+v", c)
	}

	// Scoring takes a card out of the unscored queue, and is logged.
	check(t, s.SetPassScore(ctx, u, movieP, 8))
	check(t, s.SetEntryScore(ctx, u, game, 6))
	keys, _ = walk(RateFilter{Unscored: true})
	if want := []int64{quit, s1}; !slices.Equal(ids(keys), want) {
		t.Errorf("after scoring: %v, want %v", ids(keys), want)
	}
	var logged int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM change_log WHERE table_name = 'passes' AND row_id = ? AND op = 'update'
		AND after ->> 'score' = 8`, movieP).Scan(&logged))
	if logged != 1 {
		t.Errorf("score change logged %d times", logged)
	}
	if c := must[RateCard](t)(s.RateCard(ctx, u, "p", movieP)); c.Score != 8 || c.Title != "Northbound" {
		t.Errorf("scored card %+v", c)
	}

	// Another user's pass, a trashed one and bad scores are refused.
	if err := s.SetPassScore(ctx, other, movieP, 3); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user's pass: %v", err)
	}
	if err := s.SetPassScore(ctx, u, trashed, 3); !errors.Is(err, ErrNotFound) {
		t.Errorf("trashed pass: %v", err)
	}
	if err := s.SetPassScore(ctx, u, movieP, 11); !isInvalid(err, "score") {
		t.Errorf("score 11: %v", err)
	}
	if _, err := s.RateCard(ctx, other, "p", movieP); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user's card: %v", err)
	}
	if q := must[RateQueue](t)(s.RateQueue(ctx, other, RateFilter{Unscored: true})); q.Total != 1 || q.Card.Title != "Someone Else's" {
		t.Errorf("other user's queue %+v", q)
	}
}
