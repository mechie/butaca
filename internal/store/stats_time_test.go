package store

import (
	"slices"
	"testing"
	"time"
)

// timeStore holds a year of finishes, scores and page counts for user 1,
// and one finish of user 2's that no stat of user 1's may count.
func timeStore(t *testing.T) *Store {
	t.Helper()
	s := newStore(t)
	_, err := s.DB.ExecContext(t.Context(), `
INSERT INTO users (id, display_name, auth_subject) VALUES (1, 'Alex', 'alex@example.com'), (2, 'Robin', 'robin@example.com');
INSERT INTO works (id, type, title, parent_id, sort_index, is_custom, metadata) VALUES
  (1, 'movie', 'Northbound', NULL, NULL, 1, NULL),
  (2, 'show', 'Paper Moons', NULL, NULL, 1, NULL),
  (3, 'show', 'Season 1', 2, 1, 1, NULL),
  (4, 'show', 'Season 2', 2, 2, 1, NULL),
  (5, 'book', 'Salt and Static', NULL, NULL, 0, '{"books":[{"id":1,"pages":320}]}'),
  (6, 'book', 'The Long Orbit', NULL, NULL, 0, '{"books":[{"id":2,"pages":null}]}'),
  (7, 'book', 'A Quiet Engine', NULL, NULL, 1, NULL),
  (8, 'board_game', 'Harbor Lights', NULL, NULL, 1, NULL),
  (9, 'game', 'Tidebreaker', NULL, NULL, 1, NULL);
INSERT INTO library_entries (id, user_id, work_id, score) VALUES
  (1, 1, 1, NULL), (2, 1, 2, NULL), (5, 1, 5, NULL), (6, 1, 6, NULL), (7, 1, 7, NULL), (8, 1, 8, 9), (9, 1, 9, NULL),
  (11, 2, 1, NULL);
INSERT INTO passes (id, entry_id, season_work_id, status, started, finished, score) VALUES
  -- Northbound twice in March (one item), and once more in 2025.
  (1, 1, NULL, 'done', '2026-03-02', '2026-03-02', 6),
  (2, 1, NULL, 'done', '2026-03-20', '2026-03-20', 8),
  (3, 1, NULL, 'done', '2025', '2025', 4),
  -- Two seasons, one in March, one with only the year.
  (4, 2, 3, 'done', '2026-02', '2026-03-09', 7),
  (5, 2, 4, 'done', '2026', '2026', 9),
  -- Salt and Static read twice (320 pages each), once without a month.
  (6, 5, NULL, 'done', '2026-04-01', '2026-05-30', 9),
  (7, 5, NULL, 'done', '2026', '2026', NULL),
  -- No page count; one that's still being read.
  (8, 6, NULL, 'done', '2026-06', '2026-06', 5),
  (9, 7, NULL, 'in_progress', '2026-06-15', NULL, NULL),
  (10, 9, NULL, 'dropped', '2026-01-05', '2026-01-10', 3),
  (11, 11, NULL, 'done', '2026-07-01', '2026-07-01', 2);
INSERT INTO activity (entry_id, date) VALUES (1, '2026-03-17'), (2, '2026-12'), (11, '2026-07-08');
INSERT INTO plays (entry_id, date, outcome) VALUES (8, '2026-03-25', 'competitive'), (8, '2025-12-30', 'competitive');
`)
	check(t, err)
	return s
}

func TestMonths(t *testing.T) {
	t.Parallel()
	s := timeStore(t)
	m := must[MonthCounts](t)(s.Months(t.Context(), 1, 2026))
	// March: Northbound (once, though finished twice) and season 1.
	if m.Totals != [12]int{0, 0, 2, 0, 1, 1, 0, 0, 0, 0, 0, 0} {
		t.Errorf("totals %v", m.Totals)
	}
	if got := m.Types[2]; len(got) != 2 || got[0] != (TypeCount{Type: "movie", Count: 1}) || got[1] != (TypeCount{Type: "show", Count: 1, Shows: 1}) {
		t.Errorf("March %+v", got)
	}
	// Season 2 has only the year; Salt and Static's undated reread is
	// left out, its other finish having a month.
	if m.Undated != 1 || m.Dated() != 4 || m.Busiest() != 3 {
		t.Errorf("undated %d, dated %d, busiest %d", m.Undated, m.Dated(), m.Busiest())
	}
	// A whole-show pass with only the year adds nothing to the undated:
	// the show counts by its seasons, as By type counts it.
	_, err := s.DB.ExecContext(t.Context(), `INSERT INTO passes (id, entry_id, season_work_id, status, started, finished)
		VALUES (12, 2, NULL, 'done', '2026', '2026'), (13, 2, NULL, 'done', '2026-08-01', '2026-08-01')`)
	check(t, err)
	if m := must[MonthCounts](t)(s.Months(t.Context(), 1, 2026)); m.Undated != 1 || m.Totals[7] != 0 {
		t.Errorf("with whole-show passes: undated %d, August %d", m.Undated, m.Totals[7])
	}
	empty := must[MonthCounts](t)(s.Months(t.Context(), 1, 1999))
	if empty.Busiest() != 0 || empty.Undated != 0 {
		t.Errorf("empty year %+v", empty)
	}
	if o := must[MonthCounts](t)(s.Months(t.Context(), 2, 2026)); o.Dated() != 1 || o.Totals[6] != 1 {
		t.Errorf("other user %+v", o.Totals)
	}
}

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestStreak(t *testing.T) {
	t.Parallel()
	s := timeStore(t)
	// Weeks with a day: Jan 5 (Tidebreaker), Mar 2, Mar 9, Mar 16 (an
	// activity row), Mar 23 (Northbound, a play), Mar 30 (Salt and
	// Static started Apr 1), May 25, Jun 15. Months and years don't count.
	full := must[Streak](t)(s.Streak(t.Context(), 1, 2026))
	got := run(full)
	want := span{Weeks: 5, From: day("2026-03-02"), To: day("2026-04-05"), Last: day("2026-03-30")}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	// 2026 runs from the week of Monday Dec 29 2025 to the week of
	// Monday Dec 28 2026: 53 weeks, the second (Jan 5) logged.
	var logged []int
	for i, l := range full.Logged {
		if l {
			logged = append(logged, i)
		}
	}
	if len(full.Logged) != 53 || !slices.Equal(logged, []int{1, 9, 10, 11, 12, 13, 21, 24}) {
		t.Errorf("logged %d weeks: %v", len(full.Logged), logged)
	}
	// 2025's only day is a Tuesday whose week runs into 2026: cut at the
	// year's end.
	got = run(must[Streak](t)(s.Streak(t.Context(), 1, 2025)))
	if want := (span{Weeks: 1, From: day("2025-12-29"), To: day("2025-12-31"), Last: day("2025-12-29")}); got != want {
		t.Errorf("2025: got %+v, want %+v", got, want)
	}
	// 1999 starts on a Friday and ends on a Friday: 53 Mondays.
	if got := must[Streak](t)(s.Streak(t.Context(), 1, 1999)); run(got) != (span{}) || len(got.Logged) != 53 || slices.Contains(got.Logged, true) {
		t.Errorf("empty year %+v", got)
	}
	// 2023 ends on a Sunday, the week before 2024's first Monday.
	if got := must[Streak](t)(s.Streak(t.Context(), 1, 2023)); len(got.Logged) != 53 {
		t.Errorf("2023 has %d weeks", len(got.Logged))
	}
	// User 2's two Wednesdays a week apart.
	if got := must[Streak](t)(s.Streak(t.Context(), 2, 2026)); got.Weeks != 2 || !got.From.Equal(day("2026-06-29")) {
		t.Errorf("other user %+v", got)
	}
}

func TestStreakCutsAtNewYear(t *testing.T) {
	t.Parallel()
	s := timeStore(t)
	_, err := s.DB.ExecContext(t.Context(), `INSERT INTO activity (entry_id, date) VALUES (9, '2027-01-01'), (9, '2027-01-04')`)
	check(t, err)
	// Thursday Jan 1 2027 is in the week of Monday Dec 28 2026.
	got := run(must[Streak](t)(s.Streak(t.Context(), 1, 2027)))
	if want := (span{Weeks: 2, From: day("2027-01-01"), To: day("2027-01-10"), Last: day("2027-01-04")}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestScores(t *testing.T) {
	t.Parallel()
	s := timeStore(t)
	sc := must[Scores](t)(s.Scores(t.Context(), 1, 2026))
	if want := [10]int{2: 1, 4: 1, 6: 2, 8: 3}; sc.Spread != want || sc.Scored != 7 || sc.Average != 7 {
		t.Errorf("spread %v, %d scored, average %v", sc.Spread, sc.Scored, sc.Average)
	}
	got := sc.Types
	// Board games 9 (the entry's), shows (7+9)/2, movies (6+8)/2 for the
	// year and Northbound's latest (8) ever, books 9 and 5, games 3.
	want := []TypeAverage{
		{Type: "board_game", Average: 9, N: 1, AllTime: 9, AllTimeN: 1},
		{Type: "show", Average: 8, N: 2, AllTime: 8, AllTimeN: 2},
		{Type: "movie", Average: 7, N: 1, AllTime: 8, AllTimeN: 1},
		{Type: "book", Average: 7, N: 2, AllTime: 7, AllTimeN: 2},
		{Type: "game", Average: 3, N: 1, AllTime: 3, AllTimeN: 1},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: got %+v, want %+v", i, got[i], want[i])
		}
	}
	// 2025: Harbor Lights through its December play, Northbound's 2025 pass.
	if got := must[Scores](t)(s.Scores(t.Context(), 1, 2025)).Types; len(got) != 2 || got[1].Average != 4 || got[1].AllTime != 8 {
		t.Errorf("2025 %+v", got)
	}
	if got := must[Scores](t)(s.Scores(t.Context(), 2, 2026)); len(got.Types) != 1 || got.Types[0].Average != 2 || got.Scored != 1 {
		t.Errorf("other user %+v", got)
	}
	if got := must[Scores](t)(s.Scores(t.Context(), 1, 0)); got.Types != nil || got.Scored != 7 {
		t.Errorf("ever %+v", got)
	}
	// A board game is scored on its entry, never by a pass's score.
	_, err := s.DB.ExecContext(t.Context(), `INSERT INTO passes (id, entry_id, status, started, finished, score) VALUES (14, 8, 'done', '2026-05', '2026-05', 2)`)
	check(t, err)
	if got := must[Scores](t)(s.Scores(t.Context(), 1, 2026)); got.Scored != 7 || got.Types[0] != want[0] {
		t.Errorf("with a board game's pass scored %+v", got)
	}
	// Nor when its entry has no score: then it isn't scored at all.
	_, err = s.DB.ExecContext(t.Context(), `UPDATE library_entries SET score = NULL WHERE id = 8`)
	check(t, err)
	for _, year := range []int{2026, 0} {
		if got := must[Scores](t)(s.Scores(t.Context(), 1, year)); got.Scored != 6 || len(got.Types) > 0 && got.Types[0].Type == "board_game" {
			t.Errorf("%d, an unscored board game's pass scored: %+v", year, got)
		}
	}
}

// Scores out of 1 to 10 once rounded aren't counted; none, no average.
func TestSpread(t *testing.T) {
	t.Parallel()
	sc := spread([]itemScore{{score: 0.4}, {score: 1}, {score: 10.4}, {score: 10.5}})
	if sc.Spread != [10]int{0: 1, 9: 1} || sc.Scored != 2 || sc.Average != 5.7 {
		t.Errorf("got %+v", sc)
	}
	if sc := spread(nil); sc.Scored != 0 || sc.Average != 0 {
		t.Errorf("none: %+v", sc)
	}
}

func TestPages(t *testing.T) {
	t.Parallel()
	s := timeStore(t)
	// Salt and Static twice; The Long Orbit has no count.
	if got := must[Pages](t)(s.Pages(t.Context(), 1, 2026)); got != (Pages{Pages: 640, Counted: 2, Books: 3}) {
		t.Errorf("2026 %+v", got)
	}
	if got := must[Pages](t)(s.Pages(t.Context(), 1, 0)); got != (Pages{Pages: 640, Counted: 2, Books: 3}) {
		t.Errorf("ever %+v", got)
	}
	// Listened to, Salt and Static isn't read again: its hours count as
	// time listened, and The Long Orbit's audiobook (as the assistant
	// names the format) has none logged.
	_, err := s.DB.ExecContext(t.Context(), `INSERT INTO passes (id, entry_id, status, started, finished, format, hours)
		VALUES (12, 5, 'done', '2026-09-01', '2026-09-02', 'audio', 9.5), (13, 6, 'done', '2026-10', '2026-10', 'audiobook', NULL)`)
	check(t, err)
	if got := must[Pages](t)(s.Pages(t.Context(), 1, 2026)); got != (Pages{Pages: 640, Counted: 2, Books: 3, Listened: 570, Timed: 1, Audiobooks: 2}) {
		t.Errorf("with audiobooks: %+v", got)
	}
	if got := must[Pages](t)(s.Pages(t.Context(), 1, 2025)); got != (Pages{}) {
		t.Errorf("2025 %+v", got)
	}
	if got := must[Pages](t)(s.Pages(t.Context(), 2, 0)); got != (Pages{}) {
		t.Errorf("other user %+v", got)
	}
}

// span is a streak without its weeks, to compare.
type span struct {
	Weeks          int
	From, To, Last time.Time
}

func run(s Streak) span {
	return span{s.Weeks, s.From, s.To, s.Last}
}

// Two runs as long as each other: the later one is the year's.
func TestStreakTie(t *testing.T) {
	t.Parallel()
	s := timeStore(t)
	_, err := s.DB.ExecContext(t.Context(), `INSERT INTO activity (entry_id, date) VALUES
		(9, '2028-02-01'), (9, '2028-02-08'), (9, '2028-05-02'), (9, '2028-05-09')`)
	check(t, err)
	got := run(must[Streak](t)(s.Streak(t.Context(), 1, 2028)))
	if want := (span{Weeks: 2, From: day("2028-05-01"), To: day("2028-05-14"), Last: day("2028-05-08")}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// December is a month like the others.
func TestMonthsDecember(t *testing.T) {
	t.Parallel()
	s := timeStore(t)
	_, err := s.DB.ExecContext(t.Context(), `INSERT INTO passes (id, entry_id, status, started, finished) VALUES (12, 9, 'done', '2027-12-05', '2027-12-05')`)
	check(t, err)
	m := must[MonthCounts](t)(s.Months(t.Context(), 1, 2027))
	if m.Totals != [12]int{11: 1} || m.Busiest() != 12 || len(m.Types[11]) != 1 || m.Types[11][0].Type != "game" {
		t.Errorf("got %+v", m)
	}
}

func TestBusiest(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		totals [12]int
		want   int
	}{
		{[12]int{}, 0},
		{[12]int{1, 3, 2}, 2},
		// A tie goes to the earlier month.
		{[12]int{0, 2, 0, 0, 0, 2, 1}, 2},
		{[12]int{11: 4}, 12},
	} {
		if got := (MonthCounts{Totals: c.totals}).Busiest(); got != c.want {
			t.Errorf("%v: got %d, want %d", c.totals, got, c.want)
		}
	}
}

// A year's average is over every type together, as Wrapped says it.
func TestScoresAverage(t *testing.T) {
	t.Parallel()
	s := timeStore(t)
	for _, c := range []struct {
		user    int64
		year, n int
		average float64
	}{
		{1, 2026, 7, 7},
		{1, 2025, 2, 6.5},
		{1, 1999, 0, 0},
		{2, 2026, 1, 2},
	} {
		if got := must[Scores](t)(s.Scores(t.Context(), c.user, c.year)); got.Scored != c.n || got.Average != c.average {
			t.Errorf("user %d, %d: got %d scored, average %v", c.user, c.year, got.Scored, got.Average)
		}
	}
}

func TestBookends(t *testing.T) {
	t.Parallel()
	s := timeStore(t)
	// Dated to the day and done: Northbound (2 and 20 March), season 1
	// (9 March), Salt and Static (30 May); June's has only a month, and
	// Tidebreaker was dropped.
	b := must[Bookends](t)(s.Bookends(t.Context(), 1, 2026))
	if b.First.ID != 1 || b.First.Title != "Northbound" || b.First.Finished != "2026-03-02" || b.First.Type != "movie" || b.First.Score != 6 {
		t.Errorf("first %+v", b.First)
	}
	if b.Last.ID != 6 || b.Last.Title != "Salt and Static" || b.Last.Finished != "2026-05-30" || b.Last.Status != "done" {
		t.Errorf("last %+v", b.Last)
	}
	// Season 1's pass names its season.
	if _, err := s.DB.ExecContext(t.Context(), `UPDATE passes SET finished = '2026-03-01' WHERE id = 4`); err != nil {
		t.Fatal(err)
	}
	if b := must[Bookends](t)(s.Bookends(t.Context(), 1, 2026)); b.First.ID != 4 || b.First.SeasonTitle != "Season 1" || b.First.Title != "Paper Moons" {
		t.Errorf("first after the change %+v", b.First)
	}
	if b := must[Bookends](t)(s.Bookends(t.Context(), 1, 2025)); b.First.EntryID != 0 || b.Last.EntryID != 0 {
		t.Errorf("2025 has only a year: %+v", b)
	}
	if b := must[Bookends](t)(s.Bookends(t.Context(), 2, 2026)); b.First.ID != 11 || b.Last.ID != 11 {
		t.Errorf("other user %+v", b)
	}
}
