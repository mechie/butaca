package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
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
	if n := must[Waiting](t)(s.Waiting(ctx, u, "2026-12-01", time.UTC)).ToRate; n != len(left) {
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

// A score and choosing to give none replace each other: undoing a change
// to one is refused once the other was picked, and history doesn't offer it.
func TestUndoRatingReplaced(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	g := grant(t, s, u, "Pocket Assistant")
	film := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	pass := must[int64](t)(s.AddPass(ctx, u, film, PassInput{Status: "done"}))
	game := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Lighthouse Rescue"}))
	refused := func(err error) bool {
		var verr *ValidationError
		return errors.As(err, &verr) && verr.Msg == "error.undo_changed"
	}
	change := func(entry, id int64) Change {
		t.Helper()
		for _, c := range must[[]Change](t)(s.History(ctx, u, entry)) {
			if c.ID == id {
				return c
			}
		}
		t.Fatalf("no change %d", id)
		return Change{}
	}
	for _, tt := range []struct {
		name  string
		entry int64
		rate  func(context.Context, Rating) error
	}{
		{"pass", film, func(ctx context.Context, r Rating) error {
			return s.UpdatePass(ctx, u, pass, PassInput{Status: "done", Score: r.Score, ScoreDeclined: r.Declined})
		}},
		{"board game", game, func(ctx context.Context, r Rating) error { return s.RateEntry(ctx, u, game, r) }},
	} {
		for _, from := range []struct{ was, then Rating }{
			{Rating{Score: 8}, Rating{Declined: true}},
			{Rating{Declined: true}, Rating{Score: 8}},
		} {
			for _, old := range []bool{false, true} {
				if old && from.was.Declined {
					continue // nothing was declined before the column
				}
				check(t, tt.rate(ctx, from.was))
				action := must[int64](t)(s.Record(ctx, u, g, "edit_pass", func(ctx context.Context) (string, error) {
					return tt.name, tt.rate(ctx, Rating{})
				}))
				cleared := must[int64](t)(s.LastChange(ctx, u, tt.entry))
				if old {
					_, err := s.DB.ExecContext(ctx, `UPDATE change_log SET before = json_remove(before, '$.score_declined'),
						after = json_remove(after, '$.score_declined') WHERE id = ?`, cleared)
					check(t, err)
				}
				a := must[Action](t)(s.Action(ctx, u, action))
				entries := must[[]ActionEntry](t)(s.ActionEntries(ctx, u, a))
				if change(tt.entry, cleared).Superseded || must[bool](t)(s.UndoRefused(ctx, u, a, entries)) {
					t.Errorf("%s, %+v cleared (old log %v): undo not offered", tt.name, from.was, old)
				}

				check(t, tt.rate(ctx, from.then))
				replaced := must[int64](t)(s.LastChange(ctx, u, tt.entry))
				if err := s.UndoChange(ctx, u, tt.entry, cleared); !change(tt.entry, cleared).Superseded || !refused(err) {
					t.Errorf("%s, %+v cleared, then %+v (old log %v): undo %v", tt.name, from.was, from.then, old, err)
				}
				if err := s.UndoAction(ctx, u, action, UndoneByUser); !must[bool](t)(s.UndoRefused(ctx, u, a, entries)) || !refused(err) {
					t.Errorf("%s, %+v cleared by an assistant, then %+v (old log %v): undo %v", tt.name, from.was, from.then, old, err)
				}

				// The later change undone first, the earlier one can be.
				check(t, s.UndoChange(ctx, u, tt.entry, replaced))
				if change(tt.entry, cleared).Superseded {
					t.Errorf("%s: undo not offered once the later one is undone (old log %v)", tt.name, old)
				}
				check(t, s.UndoChange(ctx, u, tt.entry, cleared))
			}
		}
	}
}

// Choosing to give no score takes nothing from the undo of other fields.
func TestUndoNotesAfterDeclining(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	film := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	pass := must[int64](t)(s.AddPass(ctx, u, film, PassInput{Status: "done"}))
	check(t, s.UpdatePass(ctx, u, pass, PassInput{Status: "done", Notes: "slow start"}))
	noted := must[int64](t)(s.LastChange(ctx, u, film))
	check(t, s.UpdatePass(ctx, u, pass, PassInput{Status: "done", Notes: "slow start", ScoreDeclined: true}))
	for _, c := range must[[]Change](t)(s.History(ctx, u, film)) {
		if c.ID == noted && c.Superseded {
			t.Error("undoing the notes isn't offered")
		}
	}
	check(t, s.UndoChange(ctx, u, film, noted))
	if p := must[[]Pass](t)(s.Passes(ctx, u, film))[0]; p.Notes != "" || !p.ScoreDeclined {
		t.Errorf("after undoing the notes: %q, declined %v", p.Notes, p.ScoreDeclined)
	}
}

// A board game's rating isn't put back on an entry that's another type by
// now: only its passes are rated.
func TestUndoRatingAfterTypeChange(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	for _, r := range []Rating{{Score: 8}, {Declined: true}} {
		e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Tidebreaker"}))
		check(t, s.RateEntry(ctx, u, e, r))
		check(t, s.RateEntry(ctx, u, e, Rating{}))
		cleared := must[int64](t)(s.LastChange(ctx, u, e))
		retype := func(typ, notes string) {
			must[*QueuedMatch](t)(s.UpdateEntry(ctx, u, e, EntryEdit{Title: "Tidebreaker", Type: typ, Notes: notes}))
		}
		retype("movie", "slow start")
		noted := must[int64](t)(s.LastChange(ctx, u, e))
		var verr *ValidationError
		if err := s.UndoChange(ctx, u, e, cleared); !errors.As(err, &verr) || verr.Msg != "error.undo_changed" {
			t.Errorf("%+v back on a film: %v", r, err)
		}
		if got := must[Entry](t)(s.Entry(ctx, u, e)); got.Score != 0 || got.ScoreDeclined {
			t.Errorf("%+v: the film is rated %d, declined %v", r, got.Score, got.ScoreDeclined)
		}
		check(t, s.UndoChange(ctx, u, e, noted))
		retype("board_game", "")
		check(t, s.UndoChange(ctx, u, e, cleared))
		if got := must[Entry](t)(s.Entry(ctx, u, e)); got.Score != r.Score || got.ScoreDeclined != r.Declined {
			t.Errorf("%+v undone on a board game: %d, declined %v", r, got.Score, got.ScoreDeclined)
		}
	}
}
