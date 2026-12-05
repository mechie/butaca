package store

import (
	"fmt"
	"os"
	"slices"
	"testing"
)

// statsStore is the schema docs' sample data plus a few rows for the
// stats: a rewatch, a stalled game, more companions and players.
func statsStore(t *testing.T) *Store {
	t.Helper()
	s := newStore(t)
	seed, err := os.ReadFile("../db/testdata/seed.sql")
	check(t, err)
	_, err = s.DB.ExecContext(t.Context(), string(seed))
	check(t, err)
	_, err = s.DB.ExecContext(t.Context(), `
INSERT INTO works (id, type, title, is_custom) VALUES (30, 'game', 'Ember Road', 1), (31, 'board_game', 'Tin Harbor', 1);
INSERT INTO library_entries (id, user_id, work_id) VALUES (30, 1, 30), (31, 1, 31);
-- Northbound again in 2025, marked as a repeat though its first time is
-- recorded (older data: saving now clears such marks).
INSERT INTO passes (id, entry_id, status, started, finished, is_repeat) VALUES (30, 9, 'done', '2025', '2025', 1);
-- A game left in progress since 2021.
INSERT INTO passes (id, entry_id, status, started) VALUES (31, 30, 'in_progress', '2021');
INSERT INTO pass_people (pass_id, person_id) VALUES (30, 2), (30, 1);
INSERT INTO plays (id, entry_id, date, outcome) VALUES
  (30, 31, '2025-04-01', 'coop_loss'), (31, 31, '2025-04-02', 'unfinished'), (32, 31, NULL, 'coop_win');
INSERT INTO play_players (play_id, person_id, is_self, is_winner) VALUES
  (30, NULL, 1, 0), (30, 3, 0, 0), (31, NULL, 1, 0), (31, 3, 0, 0), (32, 3, 0, 0);
`)
	check(t, err)
	return s
}

// The seed's in-progress passes span up to the current year, so these
// tests check 2025 and earlier, and lifetime totals.

func TestVolume(t *testing.T) {
	s := statsStore(t)
	v := must[Volume](t)(s.Volume(t.Context(), 1))
	y := v.Year(2024)
	// Paper Moons counts as its two seasons; Iron Garden through activity;
	// Hollow Lanterns and Ember Road through spans.
	want := map[string]int{"movie": 1, "show": 2, "book": 2, "comic": 1, "game": 2, "live_event": 1}
	for typ, n := range want {
		if y.Count(typ) != n {
			t.Errorf("2024 %s: %d, want %d", typ, y.Count(typ), n)
		}
	}
	if y.Total != 9 || len(y.Types) != len(want) {
		t.Errorf("2024: %+v", y)
	}
	if y := v.Year(2025); y.Total != 11 || y.Count("game") != 3 || y.Count("board_game") != 2 {
		t.Errorf("2025: %+v", y)
	}
	if y := v.Year(1999); y.Total != 0 {
		t.Errorf("empty year: %+v", y)
	}
	// Lifetime adds Tin Harbor's undated play; backlog-only games don't count.
	if v.Total != 17 || v.Finished != 11 || v.Plays != 7 {
		t.Errorf("lifetime %d items, %d finished, %d plays", v.Total, v.Finished, v.Plays)
	}
	if v.Lifetime[1] != (TypeCount{Type: "show", Count: 2, Shows: 1}) {
		t.Errorf("lifetime shows %+v", v.Lifetime[1])
	}
	if r := must[Volume](t)(s.Volume(t.Context(), 2)); r.Total != 1 || r.Finished != 1 || r.Plays != 0 {
		t.Errorf("other user: %+v", r)
	}
}

func names(cs []Companion) []string {
	var out []string
	for _, c := range cs {
		out = append(out, fmt.Sprintf("%s %d", c.Name, c.Times))
	}
	return out
}

func TestCompanions(t *testing.T) {
	s := statsStore(t)
	ctx := t.Context()
	c := must[Companions](t)(s.Companions(ctx, 1, "", 0, 10))
	// Sam: four passes and two plays. Riley's play without the user
	// doesn't count.
	if got := names(c.People); !slices.Equal(got, []string{"Sam 6", "Jordan 2", "Riley 2"}) {
		t.Errorf("all: %q", got)
	}
	if got := c.People[0].ByType; !slices.Equal(got, []TypeCount{{Type: "movie", Count: 2}, {Type: "show", Count: 2}, {Type: "board_game", Count: 2}}) {
		t.Errorf("Sam by type: %v", got)
	}
	// Per type, people: the strip's counts.
	if want := []TypeCount{{Type: "movie", Count: 2}, {Type: "show", Count: 1}, {Type: "board_game", Count: 3}}; !slices.Equal(c.Types, want) || c.All != 3 {
		t.Errorf("types %v, all %d", c.Types, c.All)
	}
	if got := names(must[Companions](t)(s.Companions(ctx, 1, "board_game", 0, 10)).People); !slices.Equal(got, []string{"Riley 2", "Sam 2", "Jordan 1"}) {
		t.Errorf("board games: %q", got)
	}
	if got := names(must[Companions](t)(s.Companions(ctx, 1, "movie", 0, 1)).People); !slices.Equal(got, []string{"Sam 2"}) {
		t.Errorf("movies, top 1: %q", got)
	}
	if got := names(must[Companions](t)(s.Companions(ctx, 1, "", 2025, 10)).People); !slices.Equal(got, []string{"Riley 2", "Sam 2", "Jordan 1"}) {
		t.Errorf("2025: %q", got)
	}
	if got := names(must[Companions](t)(s.Companions(ctx, 1, "", 2023, 10)).People); got != nil {
		t.Errorf("2023: %q", got)
	}
	if got := names(must[Companions](t)(s.Companions(ctx, 2, "", 0, 10)).People); !slices.Equal(got, []string{"Sam 1"}) {
		t.Errorf("other user: %q", got)
	}
}

func TestRecommenders(t *testing.T) {
	s := statsStore(t)
	got := must[[]Recommender](t)(s.Recommenders(t.Context(), 1))
	want := []Recommender{
		{PersonID: 1, Name: "Sam", Recommended: 2, Consumed: 2, Scored: 2, ScoreSum: 14},
		{PersonID: 2, Name: "Jordan", Recommended: 1, Consumed: 1, Scored: 1, ScoreSum: 9},
		{PersonID: 0, Recommended: 1, Consumed: 1, Scored: 1, ScoreSum: 8}, // "a podcast episode"
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v", got)
	}
	if got[0].Average() != 7 {
		t.Errorf("average %v", got[0].Average())
	}
	// A recommendation still waiting: recommended, not consumed.
	_, err := s.DB.ExecContext(t.Context(), `INSERT INTO recommendations (entry_id, person_id) VALUES (15, 2), (15, 2)`)
	check(t, err)
	if r := must[[]Recommender](t)(s.Recommenders(t.Context(), 1))[0]; r.Name != "Jordan" || r.Recommended != 2 || r.Consumed != 1 {
		t.Errorf("after a backlog recommendation: %+v", r)
	}
	if r := must[[]Recommender](t)(s.Recommenders(t.Context(), 2)); len(r) != 1 || r[0].PersonID != 4 {
		t.Errorf("other user: %+v", r)
	}
}

func TestRepeats(t *testing.T) {
	s := statsStore(t)
	ctx := t.Context()
	years, all, err := s.RepeatShares(ctx, 1)
	check(t, err)
	// Salt and Static's second read and Northbound's marked rewatch.
	if all != (RepeatShare{Passes: 17, Repeats: 2}) {
		t.Errorf("all: %+v", all)
	}
	for _, y := range years {
		if y.Year == 2025 && y != (RepeatShare{Year: 2025, Passes: 9, Repeats: 1}) || y.Year == 2024 && y.Repeats != 0 {
			t.Errorf("year %+v", y)
		}
	}
	most := must[[]Repeated](t)(s.MostRepeated(ctx, 1, 0, 10))
	// Northbound's mark adds no time: its earlier pass is the one it means.
	if len(most) != 2 || most[0].Title != "Northbound" || most[0].Times != 2 || most[1].Title != "Salt and Static" || most[1].Times != 2 {
		t.Errorf("most repeated %+v", most)
	}
	if y := must[[]Repeated](t)(s.MostRepeated(ctx, 1, 2025, 10)); len(y) != 1 || y[0].Title != "Northbound" {
		t.Errorf("2025: %+v", y)
	}
	if y := must[[]Repeated](t)(s.MostRepeated(ctx, 2, 0, 10)); len(y) != 0 {
		t.Errorf("other user: %+v", y)
	}
}

func TestBoardGameStats(t *testing.T) {
	s := statsStore(t)
	b := must[BoardGames](t)(s.BoardGames(t.Context(), 1, 0))
	if b.Plays != 7 || b.Unfinished != 1 {
		t.Errorf("plays %d, unfinished %d", b.Plays, b.Unfinished)
	}
	if b.Competitive != (WinRate{Plays: 3, Decided: 3, Wins: 2}) || b.Coop != (WinRate{Plays: 3, Decided: 3, Wins: 2}) {
		t.Errorf("competitive %+v, co-op %+v", b.Competitive, b.Coop)
	}
	if !slices.Equal(b.Years, []PlayYear{{2026, 3}, {2025, 3}}) {
		t.Errorf("years %+v", b.Years)
	}
	if len(b.Games) != 2 || b.Games[0].Title != "Harbor Lights" || b.Games[1].WinRate != (WinRate{Plays: 3, Decided: 2, Wins: 1}) {
		t.Errorf("games %+v", b.Games)
	}
	y := must[BoardGames](t)(s.BoardGames(t.Context(), 1, 2025))
	if y.Plays != 3 || y.Coop != (WinRate{1, 1, 0}) || y.Games[0].Title != "Tin Harbor" {
		t.Errorf("2025: %+v", y)
	}
	if o := must[BoardGames](t)(s.BoardGames(t.Context(), 2, 0)); o.Plays != 0 {
		t.Errorf("other user: %+v", o)
	}
}

func TestScoreStats(t *testing.T) {
	s := statsStore(t)
	ctx := t.Context()
	cov := must[[]Coverage](t)(s.ScoreCoverage(ctx, 1, 0))
	want := []Coverage{{"movie", 2, 1}, {"show", 1, 1}, {"book", 5, 5}, {"game", 1, 1}, {"podcast", 1, 0}, {"live_event", 2, 2}, {"board_game", 2, 1}}
	if !slices.Equal(cov, want) {
		t.Errorf("coverage %+v", cov)
	}
	// Hollow Lanterns' pass spans 2022–2025, so it counts in 2023.
	if cov := must[[]Coverage](t)(s.ScoreCoverage(ctx, 1, 2023)); !slices.Equal(cov, []Coverage{{"book", 1, 1}, {"game", 1, 1}}) {
		t.Errorf("2023: %+v", cov)
	}
	counts, n, err := s.ScoreSpread(ctx, 1, 0)
	check(t, err)
	// Salt and Static counts once, by its latest score (8).
	if n != 10 || counts != [10]int{0, 0, 0, 0, 1, 1, 2, 3, 2, 1} {
		t.Errorf("spread %v (%d)", counts, n)
	}
	if _, n, err := s.ScoreSpread(ctx, 1, 2023); err != nil || n != 2 {
		t.Errorf("2023: %d scores, %v", n, err)
	}
	if _, n, _ := s.ScoreSpread(ctx, 2, 0); n != 1 {
		t.Errorf("other user: %d scores", n)
	}
}

func TestBacklogAndStalled(t *testing.T) {
	s := statsStore(t)
	ctx := t.Context()
	if b := must[[]TypeCount](t)(s.BacklogCounts(ctx, 1)); !slices.Equal(b, []TypeCount{{Type: "game", Count: 2}}) {
		t.Errorf("backlog %+v", b)
	}
	st := must[[]StalledPass](t)(s.Stalled(ctx, 1, 2024))
	// Not Deep Field (paused in 2025), Iron Garden (ongoing) or
	// Tidebreaker (started 2025).
	if len(st) != 2 || st[0].Title != "Ember Road" || st[0].LastYear != 2021 || st[1].Season != "Paper Moons S2" {
		t.Errorf("stalled %+v", st)
	}
	// Finishing the season later takes it off the list.
	_, err := s.DB.ExecContext(ctx, `INSERT INTO passes (entry_id, season_work_id, status, started, finished) VALUES (6, 8, 'done', '2025', '2025')`)
	check(t, err)
	if st := must[[]StalledPass](t)(s.Stalled(ctx, 1, 2024)); len(st) != 1 {
		t.Errorf("after finishing: %+v", st)
	}
	// An activity row on the entry counts as touching it.
	_, err = s.DB.ExecContext(ctx, `INSERT INTO activity (entry_id, date) VALUES (30, '2025')`)
	check(t, err)
	if st := must[[]StalledPass](t)(s.Stalled(ctx, 1, 2024)); len(st) != 0 {
		t.Errorf("after activity: %+v", st)
	}
	if st := must[[]StalledPass](t)(s.Stalled(ctx, 2, 3000)); len(st) != 0 {
		t.Errorf("other user: %+v", st)
	}
}

func TestNewPeople(t *testing.T) {
	s := statsStore(t)
	for year, want := range map[int][]string{2023: nil, 2024: {"Sam"}, 2025: {"Jordan", "Riley"}} {
		var got []string
		for _, p := range must[[]PersonRef](t)(s.NewPeople(t.Context(), 1, year)) {
			got = append(got, p.Name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%d: %q", year, got)
		}
	}
}
