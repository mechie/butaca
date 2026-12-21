package store

import (
	"errors"
	"slices"
	"testing"
)

func TestRateKey(t *testing.T) {
	if got := (RateKey{}).String(); got != "" {
		t.Errorf("an empty key is %q", got)
	}
	t.Parallel()
	for _, k := range []RateKey{{Date: "2024-03", Kind: "p", ID: 17}, {Kind: "e", ID: 2}, {Date: "2019-12-31", Kind: "p", ID: 9}} {
		got, ok := ParseRateKey(k.String())
		if !ok || got != k {
			t.Errorf("%q parsed as %+v, %v", k.String(), got, ok)
		}
	}
	for _, bad := range []string{"", "p17", "2024_x1", "2024_p0", "2024_p-3", "2024-13_p1", "nope_p1", "2024_p", "2024_", "_"} {
		if _, ok := ParseRateKey(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestRateQueue(t *testing.T) {
	t.Parallel()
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
	must[*QueuedMatch](t)(s.UpdateEntry(ctx, u, movie, EntryEdit{Title: "Northbound", Notes: "ask Sam about the sequel"}))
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

	keys, total := walk(RateFilter{Scores: PendingRating})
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
	keys, _ = walk(RateFilter{Scores: PendingRating, Type: "show"})
	if want := []int64{s1}; !slices.Equal(ids(keys), want) {
		t.Errorf("shows: %v, want %v", ids(keys), want)
	}
	keys, _ = walk(RateFilter{Scores: PendingRating, Type: "board_game"})
	if want := []int64{game}; !slices.Equal(ids(keys), want) {
		t.Errorf("board games: %v, want %v", ids(keys), want)
	}
	// Year membership as v_entry_years has it: the season spans 2021–2023.
	keys, _ = walk(RateFilter{Scores: PendingRating, Year: 2022})
	if want := []int64{s1}; !slices.Equal(ids(keys), want) {
		t.Errorf("2022: %v, want %v", ids(keys), want)
	}
	keys, _ = walk(RateFilter{Scores: PendingRating, Year: 2024})
	if want := []int64{game, movieP}; !slices.Equal(ids(keys), want) {
		t.Errorf("2024: %v, want %v", ids(keys), want)
	}

	// A card has what the screen shows.
	q := must[RateQueue](t)(s.RateQueue(ctx, u, RateFilter{Scores: PendingRating, Type: "movie"}))
	c := q.Card
	if c == nil || c.Title != "Northbound" || c.PassNotes != "loved the ending" || c.EntryNotes != "ask Sam about the sequel" ||
		c.Status != "done" || c.Finished != "2024-03" || len(c.Companions) != 1 || c.Companions[0].Name != "Sam" {
		t.Errorf("movie card %+v", c)
	}
	q = must[RateQueue](t)(s.RateQueue(ctx, u, RateFilter{Scores: PendingRating, Type: "show"}))
	if c := q.Card; c.SeasonTitle != "Harbor Lights S1" || c.Started != "2021" {
		t.Errorf("season card %+v", c)
	}
	q = must[RateQueue](t)(s.RateQueue(ctx, u, RateFilter{Scores: PendingRating, Type: "board_game"}))
	if c := q.Card; c.Plays != 2 || c.EntryID != game {
		t.Errorf("board game card %+v", c)
	}

	// Scoring takes a card out of the unscored queue, and is logged.
	check(t, s.RatePass(ctx, u, movieP, Rating{Score: 8}, "", ""))
	check(t, s.RateEntry(ctx, u, game, Rating{Score: 6}))
	keys, _ = walk(RateFilter{Scores: PendingRating})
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
	if err := s.RatePass(ctx, other, movieP, Rating{Score: 3}, "", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user's pass: %v", err)
	}
	if err := s.RatePass(ctx, u, trashed, Rating{Score: 3}, "", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("trashed pass: %v", err)
	}
	if err := s.RatePass(ctx, u, movieP, Rating{Score: 11}, "", ""); !isInvalid(err, "score") {
		t.Errorf("score 11: %v", err)
	}
	if _, err := s.RateCard(ctx, other, "p", movieP); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user's card: %v", err)
	}
	if q := must[RateQueue](t)(s.RateQueue(ctx, other, RateFilter{Scores: PendingRating})); q.Total != 1 || q.Card.Title != "Someone Else's" {
		t.Errorf("other user's queue %+v", q)
	}
}

// A game's card asks for its completion and a book's for its format; one
// save is one change, and a skip (score 0) keeps the score.
func TestRatePassAsks(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	pass := func(typ, title string, in PassInput) int64 {
		e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: typ, Title: title}))
		return must[int64](t)(s.AddPass(ctx, u, e, in))
	}
	game := pass("game", "Lantern Keep", PassInput{Status: "done", Finished: "2024", Platform: "PC"})
	book := pass("book", "The Long Orbit", PassInput{Status: "done", Finished: "2023", Score: 6})
	movie := pass("movie", "Northbound", PassInput{Status: "done", Finished: "2022"})
	board := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Tidebreaker"}))
	must[int64](t)(s.AddPlay(ctx, u, board, PlayInput{Date: "2024-01-05", Outcome: "coop_win", Played: true}))

	card := func(kind string, id int64) RateCard { return must[RateCard](t)(s.RateCard(ctx, u, kind, id)) }
	for _, c := range []struct {
		kind string
		id   int64
		want string
	}{{"p", game, "completion"}, {"p", book, "format"}, {"p", movie, ""}, {"e", board, ""}} {
		if got := card(c.kind, c.id).Asks(); got != c.want {
			t.Errorf("card %s%d asks %q, want %q", c.kind, c.id, got, c.want)
		}
	}
	logged := func(id int64) (n int) {
		check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM change_log WHERE table_name = 'passes' AND row_id = ? AND op = 'update'`, id).Scan(&n))
		return n
	}

	check(t, s.RatePass(ctx, u, game, Rating{Score: 9}, "100%", ""))
	if c := card("p", game); c.Score != 9 || c.Completion != "100%" || c.Platform != "PC" {
		t.Errorf("scored game %+v", c)
	}
	if n := logged(game); n != 1 {
		t.Errorf("score and completion logged as %d changes", n)
	}
	// Skipped: the format is saved, the score stays.
	check(t, s.RatePass(ctx, u, book, Rating{Score: 0}, "", " audio "))
	if c := card("p", book); c.Score != 6 || c.Format != "audio" {
		t.Errorf("skipped book %+v", c)
	}
	// Nothing new: nothing changes, nothing is logged.
	check(t, s.RatePass(ctx, u, game, Rating{Score: 0}, "", ""))
	check(t, s.RatePass(ctx, u, game, Rating{Score: 9}, "100%", ""))
	if c, n := card("p", game), logged(game); c.Score != 9 || c.Completion != "100%" || n != 1 {
		t.Errorf("after saving nothing new: %+v, %d changes", c, n)
	}
	if err := s.RatePass(ctx, u, game, Rating{Score: 8}, "most of it", ""); !isInvalid(err, "completion") {
		t.Errorf("bad completion: %v", err)
	}
	if c := card("p", game); c.Score != 9 {
		t.Errorf("a refused save changed the score: %+v", c)
	}
}

func TestRatePassScoreBounds(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	p := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done"}))
	for _, c := range []struct {
		score int
		ok    bool
	}{{-1, false}, {1, true}, {10, true}, {11, false}} {
		err := s.RatePass(ctx, u, p, Rating{Score: c.score}, "", "")
		if (err == nil) != c.ok || (err != nil && !isInvalid(err, "score")) {
			t.Errorf("score %d: %v", c.score, err)
		}
	}
	if got := must[Pass](t)(s.Pass(ctx, u, p)).Score; got != 10 {
		t.Errorf("score %d, want 10", got)
	}
}
