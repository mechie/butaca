package store

import (
	"slices"
	"testing"
)

// What the user won't score isn't left to rate, whether quick rating, the
// menu or the library counts it, nor missing from the year's scores; it
// still has no score.
func TestDeclinedScores(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	add := func(userID int64, typ, title string, seasons int) int64 {
		return must[int64](t)(s.AddEntry(ctx, userID, NewEntry{Type: typ, Title: title, Seasons: seasons}))
	}
	pass := func(userID, e int64, in PassInput) int64 { return must[int64](t)(s.AddPass(ctx, userID, e, in)) }

	pass(u, add(u, "movie", "Declined", 0), PassInput{Status: "done", Finished: "2024", ScoreDeclined: true})
	pending := pass(u, add(u, "movie", "Pending", 0), PassInput{Status: "done", Finished: "2024"})
	pass(u, add(u, "book", "Scored", 0), PassInput{Status: "done", Finished: "2024", Score: 7})
	pass(u, add(u, "book", "Under way", 0), PassInput{Status: "in_progress", Started: "2024"})
	half := add(u, "show", "Half declined", 2)
	hs := must[Entry](t)(s.Entry(ctx, u, half)).Seasons
	pass(u, half, PassInput{SeasonID: hs[0].ID, Status: "done", Finished: "2024", ScoreDeclined: true})
	pass(u, half, PassInput{SeasonID: hs[1].ID, Status: "done", Finished: "2024"})
	show := add(u, "show", "Half rated", 2)
	seasons := must[Entry](t)(s.Entry(ctx, u, show)).Seasons
	pass(u, show, PassInput{SeasonID: seasons[0].ID, Status: "done", Finished: "2024", Score: 9})
	pass(u, show, PassInput{SeasonID: seasons[1].ID, Status: "dropped", Started: "2024"})
	for _, g := range []struct {
		title string
		r     Rating
	}{{"Game declined", Rating{Declined: true}}, {"Game pending", Rating{}}, {"Game scored", Rating{Score: 5}}} {
		e := add(u, "board_game", g.title, 0)
		must[int64](t)(s.AddPlay(ctx, u, e, PlayInput{Date: "2024", Outcome: "coop_win", Played: true}))
		check(t, s.RateEntry(ctx, u, e, g.r))
	}
	add(u, "board_game", "Never played", 0)
	pass(other, add(other, "movie", "Someone else's", 0), PassInput{Status: "done", Finished: "2024"})

	queue := func(f ScoreFilter) (titles []string) {
		rf := RateFilter{Scores: f}
		for {
			q := must[RateQueue](t)(s.RateQueue(ctx, u, rf))
			if q.Card == nil {
				slices.Sort(titles)
				return titles
			}
			titles = append(titles, q.Card.Title)
			rf.After = q.Card.Key
		}
	}
	library := func(f ScoreFilter) (titles []string) {
		rows, err := s.Library(ctx, u, Filter{Scores: f, Sort: "title"})
		check(t, err)
		for _, r := range rows {
			titles = append(titles, r.Title)
		}
		return titles
	}
	left := []string{"Game pending", "Half declined", "Half rated", "Pending"}
	if got := queue(PendingRating); !slices.Equal(got, left) {
		t.Errorf("to rate: %q, want %q", got, left)
	}
	if got := library(PendingRating); !slices.Equal(got, left) {
		t.Errorf("library, pending: %q, want %q", got, left)
	}
	if got, want := queue(Unscored), []string{"Declined", "Game declined", "Game pending", "Half declined", "Half declined", "Half rated", "Pending"}; !slices.Equal(got, want) {
		t.Errorf("unscored cards: %q, want %q", got, want)
	}
	if got := library(Unscored); !slices.Contains(got, "Declined") || !slices.Contains(got, "Pending") || slices.Contains(got, "Half rated") {
		t.Errorf("library, unscored: %q", got)
	}
	rows, err := s.Library(ctx, u, Filter{Sort: "title"})
	check(t, err)
	var byChoice []string
	for _, r := range rows {
		if r.NoScore {
			byChoice = append(byChoice, r.Title)
		}
	}
	if want := []string{"Declined", "Game declined"}; !slices.Equal(byChoice, want) {
		t.Errorf("rows unscored by choice: %q, want %q", byChoice, want)
	}
	if n := must[Waiting](t)(s.Waiting(ctx, u, "2026-12-01")).ToRate; n != len(left) {
		t.Errorf("%d waiting to be rated, want %d", n, len(left))
	}
	for _, year := range []int{0, 2024} {
		cov := must[[]Coverage](t)(s.ScoreCoverage(ctx, u, year))
		if want := []Coverage{{"movie", 1, 0}, {"show", 3, 1}, {"book", 1, 1}, {"board_game", 2, 1}}; !slices.Equal(cov, want) {
			t.Errorf("coverage in %d: %+v, want %+v", year, cov, want)
		}
	}

	// Rating a pass: no score replaces a score and the other way round, and
	// a skip leaves either.
	for _, c := range []struct{ rate, want Rating }{
		{Rating{Score: 8}, Rating{Score: 8}},
		{Rating{}, Rating{Score: 8}},
		{Rating{Declined: true}, Rating{Declined: true}},
		{Rating{}, Rating{Declined: true}},
		{Rating{Score: 3}, Rating{Score: 3}},
	} {
		check(t, s.RatePass(ctx, u, pending, c.rate, "", ""))
		if got := must[Pass](t)(s.Pass(ctx, u, pending)).Rating(); got != c.want {
			t.Errorf("after %+v: %+v, want %+v", c.rate, got, c.want)
		}
	}
	both := Rating{Score: 3, Declined: true}
	if err := s.RatePass(ctx, u, pending, both, "", ""); !isInvalid(err, "score") {
		t.Errorf("a pass scored and declined: %v", err)
	}
	if err := s.RateEntry(ctx, u, show, both); !isInvalid(err, "score") {
		t.Errorf("an entry scored and declined: %v", err)
	}
}

// A rewatch the user won't score leaves the score an earlier watch gave.
func TestDeclinedRewatchKeepsScore(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Velvet Tide"}))
	must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Finished: "2023", Score: 8}))
	must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Finished: "2025", ScoreDeclined: true}))
	rows, err := s.Library(ctx, u, Filter{Sort: "title"})
	check(t, err)
	if len(rows) != 1 || rows[0].Score != 8 {
		t.Errorf("library %+v, want the film with its 8", rows)
	}
}

// Splitting a whole-show pass the user won't score keeps that on each
// season's.
func TestSplitDeclined(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Night Ferry", Seasons: 2}))
	p := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Finished: "2021", ScoreDeclined: true}))
	seasons := must[Entry](t)(s.Entry(ctx, u, e)).Seasons
	must[int64](t)(s.SplitPass(ctx, u, p, []int64{seasons[0].ID, seasons[1].ID}))
	passes := must[[]Pass](t)(s.Passes(ctx, u, e))
	if len(passes) != 2 || !passes[0].ScoreDeclined || !passes[1].ScoreDeclined {
		t.Errorf("seasons' passes %+v", passes)
	}
}

// A custom board game made another type drops its "no score", which only
// board games' entries hold.
func TestDeclinedTypeChange(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Tidebreaker"}))
	declined := Rating{Declined: true}
	must[*QueuedMatch](t)(s.UpdateEntry(ctx, u, e, EntryEdit{Title: "Tidebreaker", Rating: declined}))
	if !must[Entry](t)(s.Entry(ctx, u, e)).ScoreDeclined {
		t.Fatal("no score not saved from the entry's form")
	}
	must[*QueuedMatch](t)(s.UpdateEntry(ctx, u, e, EntryEdit{Title: "Tidebreaker", Type: "book", Rating: declined}))
	if must[Entry](t)(s.Entry(ctx, u, e)).ScoreDeclined {
		t.Error("a book's entry kept the board game's no score")
	}
}

func TestWaitingAny(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		w    Waiting
		want bool
	}{{Waiting{}, false}, {Waiting{Review: 1}, true}, {Waiting{Inbox: 1}, true}, {Waiting{ToRate: 1}, true}, {Waiting{Review: 1, ToRate: 1}, true}, {Waiting{Review: 1, Inbox: 1}, true}} {
		if got := c.w.Any(); got != c.want {
			t.Errorf("%+v: %v", c.w, got)
		}
	}
}
