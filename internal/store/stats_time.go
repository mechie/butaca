package store

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strconv"
	"time"
)

// MonthCounts is what was finished in a year, month by month: done
// passes finished in the year, by item and type (Types[m-1] for month
// m), and how many finished items have only the year.
type MonthCounts struct {
	Year    int
	Types   [12][]TypeCount
	Totals  [12]int
	Undated int
}

// Busiest returns the month (1–12) with the most finished, the earliest
// of a tie; 0 when no finish has a month.
func (m MonthCounts) Busiest() int {
	best := 0
	for i, n := range m.Totals {
		if n > 0 && (best == 0 || n > m.Totals[best-1]) {
			best = i + 1
		}
	}
	return best
}

// Quietest returns the month (1–12) with the fewest finished, the
// earliest of a tie, among months up to last (12 for a past year): 0
// when no finish has a month.
func (m MonthCounts) Quietest(last int) int {
	if m.Busiest() == 0 {
		return 0
	}
	q := 1
	for i := 1; i < min(last, 12); i++ {
		if m.Totals[i] < m.Totals[q-1] {
			q = i + 1
		}
	}
	return q
}

// Dated is how many finishes have a month.
func (m MonthCounts) Dated() int {
	n := 0
	for _, t := range m.Totals {
		n += t
	}
	return n
}

// Months counts what was finished in year, month by month. An item
// finished in two months counts in both; one finished with only the
// year counts as undated unless it also has a dated finish that year.
func (s *Store) Months(ctx context.Context, userID int64, year int) (MonthCounts, error) {
	type finish struct {
		month int
		u     statUnit
	}
	rows, err := queryList(ctx, s.q(ctx), func(r scanner) (finish, error) {
		var f finish
		return f, r.Scan(&f.month, &f.u.typ, &f.u.entry, &f.u.season)
	}, `SELECT DISTINCT CASE WHEN length(p.finished) >= 7 THEN CAST(substr(p.finished, 6, 2) AS INTEGER) ELSE 0 END,
			w.type, p.entry_id, `+unitSQL+`
		FROM v_passes p JOIN works w ON w.id = p.work_id
		WHERE p.user_id = ? AND p.status = 'done' AND p.finished_year = ?`, userID, year)
	m := MonthCounts{Year: year}
	if err != nil {
		return m, err
	}
	byMonth := map[int]map[statUnit]bool{}
	for _, f := range rows {
		if byMonth[f.month] == nil {
			byMonth[f.month] = map[statUnit]bool{}
		}
		byMonth[f.month][f.u] = true
	}
	dated := map[statUnit]bool{}
	for month := 1; month <= 12; month++ {
		m.Types[month-1], m.Totals[month-1] = countUnits(byMonth[month])
		for u := range byMonth[month] {
			dated[u] = true
		}
	}
	undated := map[statUnit]bool{}
	for u := range byMonth[0] {
		if !dated[u] {
			undated[u] = true
		}
	}
	_, m.Undated = countUnits(undated)
	return m, nil
}

// Streak is the longest run of weeks in a row, Monday to Sunday, with
// something dated to the day in a year. From and To are its first and
// last days within the year: its first week's Monday and its last
// week's Sunday, cut at the year's ends. Last is its last week's
// Monday. Weeks 0: nothing dated to the day.
type Streak struct {
	Weeks          int
	From, To, Last time.Time
}

// Streak finds the longest run of weeks in year with something dated
// to the day: a pass started or finished, an activity, a board game
// play. A tie goes to the later run. Dates with only a month or a year
// can't be placed in a week and are left out.
func (s *Store) Streak(ctx context.Context, userID int64, year int) (Streak, error) {
	days, err := queryList(ctx, s.q(ctx), func(r scanner) (string, error) {
		var d string
		return d, r.Scan(&d)
	}, `SELECT d FROM (
		SELECT p.started AS d FROM v_passes p WHERE p.user_id = ?1
		UNION SELECT p.finished FROM v_passes p WHERE p.user_id = ?1
		UNION SELECT a.date FROM activity a JOIN library_entries e ON e.id = a.entry_id AND e.deleted_at IS NULL
			WHERE e.user_id = ?1 AND a.deleted_at IS NULL
		UNION SELECT pl.date FROM plays pl JOIN library_entries e ON e.id = pl.entry_id AND e.deleted_at IS NULL
			WHERE e.user_id = ?1 AND pl.deleted_at IS NULL
	) WHERE length(d) = 10 AND d LIKE ?2`, userID, strconv.Itoa(year)+"-%")
	if err != nil {
		return Streak{}, err
	}
	seen := map[time.Time]bool{}
	for _, d := range days {
		t, err := time.Parse(time.DateOnly, d)
		if err != nil {
			continue
		}
		seen[monday(t)] = true
	}
	weeks := slices.SortedFunc(func(yield func(time.Time) bool) {
		for w := range seen {
			if !yield(w) {
				return
			}
		}
	}, func(a, b time.Time) int { return a.Compare(b) })
	var best, run Streak
	for i, w := range weeks {
		if i > 0 && w.Sub(weeks[i-1]) == 7*24*time.Hour {
			run.Weeks++
			run.Last = w
		} else {
			run = Streak{Weeks: 1, From: w, Last: w}
		}
		if run.Weeks >= best.Weeks {
			best = run
		}
	}
	if best.Weeks > 0 {
		jan1 := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC)
		best.From = latest(best.From, jan1)
		best.To = best.Last.AddDate(0, 0, 6)
		if dec31 := jan1.AddDate(1, 0, -1); best.To.After(dec31) {
			best.To = dec31
		}
	}
	return best, nil
}

func latest(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// monday returns the Monday of t's week, at midnight UTC.
func monday(t time.Time) time.Time {
	t = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return t.AddDate(0, 0, -(int(t.Weekday())+6)%7)
}

// TypeAverage is a type's average score in a year beside its average
// over all time, each over N items scored, to one decimal.
type TypeAverage struct {
	Type     string
	Average  float64
	N        int
	AllTime  float64
	AllTimeN int
}

// ScoreAverages returns each type's average score in year (types scored
// in it, most generous first), with its average over all time. Items
// are as the score spread counts them: a work or a show's season, by
// the mean of its scored passes in the year (over all time, its latest
// score); board games by their entry's score.
func (s *Store) ScoreAverages(ctx context.Context, userID int64, year int) ([]TypeAverage, error) {
	type avg struct {
		typ string
		avg float64
		n   int
	}
	scan := func(r scanner) (avg, error) {
		var a avg
		return a, r.Scan(&a.typ, &a.avg, &a.n)
	}
	const games = `SELECT w.type, e.score FROM library_entries e JOIN works w ON w.id = e.work_id AND w.type = 'board_game'
		WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND e.score IS NOT NULL`
	inYear, err := queryList(ctx, s.q(ctx), scan, `SELECT type, avg(score), count(*) FROM (
		SELECT w.type, avg(p.score) AS score FROM v_passes p JOIN works w ON w.id = p.work_id
		WHERE p.user_id = ?1 AND p.score IS NOT NULL
		  AND EXISTS (SELECT 1 FROM v_entry_years y WHERE y.pass_id = p.id AND y.year = ?2)
		GROUP BY p.entry_id, p.season_work_id
		UNION ALL
		`+games+` AND e.id IN (SELECT entry_id FROM v_entry_years WHERE year = ?2)
	) GROUP BY type`, userID, year)
	if err != nil {
		return nil, err
	}
	ever, err := queryList(ctx, s.q(ctx), scan, `SELECT type, avg(score), count(*) FROM (
		SELECT w.type, i.score FROM v_item_score i JOIN library_entries e ON e.id = i.entry_id
		JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND e.score IS NULL
		UNION ALL
		`+games+`
	) GROUP BY type`, userID)
	if err != nil {
		return nil, err
	}
	out := make([]TypeAverage, 0, len(inYear))
	for _, a := range inYear {
		t := TypeAverage{Type: a.typ, Average: oneDecimal(a.avg), N: a.n}
		for _, e := range ever {
			if e.typ == a.typ {
				t.AllTime, t.AllTimeN = oneDecimal(e.avg), e.n
			}
		}
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b TypeAverage) int {
		return cmp.Or(cmp.Compare(b.Average, a.Average), cmp.Compare(slices.Index(WorkTypes, a.Type), slices.Index(WorkTypes, b.Type)))
	})
	return out, nil
}

func oneDecimal(f float64) float64 { return math.Round(10*f) / 10 }

// Pages is what was read in books finished: their page counts summed
// over done passes (a reread counts again), and how many of those
// passes had a count (Counted) of how many there were (Books).
type Pages struct {
	Pages   int
	Counted int
	Books   int
}

// Pages sums the pages of books finished in year, or ever (year 0).
// Page counts are Hardcover's, read from the work's snapshot.
func (s *Store) Pages(ctx context.Context, userID int64, year int) (Pages, error) {
	var p Pages
	err := s.q(ctx).QueryRowContext(ctx, `SELECT coalesce(sum(n), 0), count(n), count(*) FROM (
		SELECT CASE WHEN CAST(w.metadata ->> '$.books[0].pages' AS INTEGER) > 0
			THEN CAST(w.metadata ->> '$.books[0].pages' AS INTEGER) END AS n
		FROM v_passes p JOIN works w ON w.id = p.work_id
		WHERE p.user_id = ?1 AND p.status = 'done' AND w.type = 'book' AND (?2 = 0 OR p.finished_year = ?2))`,
		userID, year).Scan(&p.Pages, &p.Counted, &p.Books)
	return p, err
}
