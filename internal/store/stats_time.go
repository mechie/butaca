package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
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
// A show counts by its seasons, as By type counts it.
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
	// A whole-show pass is left out where the show has a season's in the
	// year, as By type counts it (countUnits).
	withSeason := map[int64]bool{}
	for _, f := range rows {
		if f.u.season != 0 {
			withSeason[f.u.entry] = true
		}
	}
	byMonth := map[int]map[statUnit]bool{}
	for _, f := range rows {
		if f.u.season == 0 && withSeason[f.u.entry] {
			continue
		}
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
// Monday. Weeks 0: nothing dated to the day. Logged is every week of
// the year, Monday to Sunday from the week of January 1 to the week of
// December 31, true for those with something dated to the day.
type Streak struct {
	Weeks          int
	From, To, Last time.Time
	Logged         []bool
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
	jan1 := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC)
	first := monday(jan1)
	logged := make([]bool, int(monday(jan1.AddDate(1, 0, -1)).Sub(first).Hours())/(7*24)+1)
	for _, w := range weeks {
		logged[int(w.Sub(first).Hours())/(7*24)] = true
	}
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
	best.Logged = logged
	if best.Weeks > 0 {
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
// over all time, each over N items scored, to one decimal (Scores).
type TypeAverage struct {
	Type     string
	Average  float64
	N        int
	AllTime  float64
	AllTimeN int
}

// Scores is how a year's (or all time's) items were scored: the spread
// (Spread[n-1] items scored n, each item's score rounded), how many were
// scored, their average to one decimal, and each type's average beside
// its average over all time (types scored, most generous first).
type Scores struct {
	Spread  [10]int
	Scored  int
	Average float64
	Types   []TypeAverage
}

// itemScore is a scored item's type and score.
type itemScore struct {
	typ   string
	score float64
}

// itemScores returns every scored item: a work or a show's season,
// scored by its latest scored pass; board games by their entry's score.
// In a year (0 = ever), an item is scored by the mean of its scored
// passes in that year, as the year's lists score entries (v_year_score).
func (s *Store) itemScores(ctx context.Context, userID int64, year int) ([]itemScore, error) {
	items := `SELECT w.type, i.score FROM v_item_score i JOIN library_entries e ON e.id = i.entry_id
		JOIN works w ON w.id = e.work_id AND w.type != 'board_game'
		WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND e.score IS NULL`
	games, args := ``, []any{userID}
	if year != 0 {
		args = append(args, year)
		items = `SELECT w.type, avg(p.score) FROM v_passes p JOIN works w ON w.id = p.work_id AND w.type != 'board_game'
		JOIN library_entries e ON e.id = p.entry_id AND e.score IS NULL
		WHERE p.user_id = ?1 AND p.score IS NOT NULL AND EXISTS (SELECT 1 FROM v_entry_years y WHERE y.user_id = ?1 AND y.pass_id = p.id AND y.year = ?2)
		GROUP BY p.entry_id, p.season_work_id`
		games = ` AND e.id IN (SELECT entry_id FROM v_entry_years WHERE user_id = ?1 AND year = ?2)`
	}
	return queryList(ctx, s.q(ctx), func(r scanner) (itemScore, error) {
		var i itemScore
		return i, r.Scan(&i.typ, &i.score)
	}, items+`
		UNION ALL
		SELECT w.type, e.score FROM library_entries e JOIN works w ON w.id = e.work_id AND w.type = 'board_game'
		WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND e.score IS NOT NULL`+games, args...)
}

// spread counts items by their rounded score, and averages them.
func spread(items []itemScore) Scores {
	var out Scores
	total := 0.0
	for _, i := range items {
		if r := int(math.Round(i.score)); r >= 1 && r <= 10 {
			out.Spread[r-1]++
			out.Scored++
			total += i.score
		}
	}
	if out.Scored > 0 {
		out.Average = oneDecimal(total / float64(out.Scored))
	}
	return out
}

// typeMeans averages scores per type: sums and counts by type.
func typeMeans(items []itemScore) (sum map[string]float64, n map[string]int) {
	sum, n = map[string]float64{}, map[string]int{}
	for _, i := range items {
		sum[i.typ] += i.score
		n[i.typ]++
	}
	return sum, n
}

// Scores reads how the user's items were scored in year (0 = ever); in
// a year, each type's average over all time goes beside its year's.
func (s *Store) Scores(ctx context.Context, userID int64, year int) (Scores, error) {
	items, err := s.itemScores(ctx, userID, year)
	if err != nil {
		return Scores{}, err
	}
	out := spread(items)
	if year == 0 {
		return out, nil
	}
	ever, err := s.itemScores(ctx, userID, 0)
	if err != nil {
		return out, err
	}
	sum, n := typeMeans(items)
	everSum, everN := typeMeans(ever)
	for typ, k := range n {
		t := TypeAverage{Type: typ, Average: oneDecimal(sum[typ] / float64(k)), N: k}
		if m := everN[typ]; m > 0 { //nomutant:conditionals-boundary every item scored in a year is scored ever
			t.AllTime, t.AllTimeN = oneDecimal(everSum[typ]/float64(m)), m
		}
		out.Types = append(out.Types, t)
	}
	slices.SortFunc(out.Types, func(a, b TypeAverage) int {
		return cmp.Or(cmp.Compare(b.Average, a.Average), cmp.Compare(slices.Index(WorkTypes, a.Type), slices.Index(WorkTypes, b.Type)))
	})
	return out, nil
}

func oneDecimal(f float64) float64 { return math.Round(10*f) / 10 }

// Bookends are the first and the latest things finished in a year, of
// done passes dated to the day; EntryID 0 when there are none. With
// one such finish, both are it.
type Bookends struct {
	First, Last RecentPass
}

// Bookends finds year's first and latest finishes dated to the day, the
// earlier logged of a same-day tie first.
func (s *Store) Bookends(ctx context.Context, userID int64, year int) (Bookends, error) {
	one := func(order string) (RecentPass, error) {
		var rp RecentPass
		var started, finished string
		err := s.q(ctx).QueryRowContext(ctx, `SELECT p.id, p.entry_id, coalesce(s.title, ''), coalesce(p.started, ''), p.finished,
				coalesce(p.score, 0), `+shownTitle(ctx, "w")+`, w.type, coalesce(s.cover_path, w.cover_path, '')
			FROM v_passes p JOIN works w ON w.id = p.work_id LEFT JOIN works s ON s.id = p.season_work_id
			WHERE p.user_id = ? AND p.status = 'done' AND p.finished_year = ? AND length(p.finished) = 10
			ORDER BY p.finished `+order+`, p.created_at `+order+`, p.id `+order+` LIMIT 1`, userID, year).
			Scan(&rp.ID, &rp.EntryID, &rp.SeasonTitle, &started, &finished, &rp.Score, &rp.Title, &rp.Type, &rp.CoverPath)
		if errors.Is(err, sql.ErrNoRows) {
			return rp, nil
		}
		rp.Status, rp.Started, rp.Finished = "done", fuzzy.Date(started), fuzzy.Date(finished)
		return rp, err
	}
	first, err := one("ASC")
	if err != nil {
		return Bookends{}, err
	}
	last, err := one("DESC")
	return Bookends{First: first, Last: last}, err
}

// Pages is what was read in books finished: their page counts summed
// over done passes (a reread counts again), and how many of those
// passes had a count (Counted) of how many there were (Books). A book
// listened to (format audio) isn't read: its passes count instead in
// Listened, the minutes of the hours logged on them, Timed of
// Audiobooks having hours.
type Pages struct {
	Pages      int
	Counted    int
	Books      int
	Listened   int
	Timed      int
	Audiobooks int
}

// Pages sums the pages of books finished in year, or ever (year 0), and
// the time spent listening to audiobooks finished. Page counts are
// Hardcover's, read from the work's snapshot; listening time is what
// the user logged on each pass. Formats are stored as typed: "audio" is
// the log sheet's, "audiobook" the assistant's example and a likely one
// to type.
func (s *Store) Pages(ctx context.Context, userID int64, year int) (Pages, error) {
	var p Pages
	var listened float64
	err := s.q(ctx).QueryRowContext(ctx, `SELECT coalesce(sum(n), 0), count(n), count(*) - count(audio),
			coalesce(sum(h), 0), count(h), count(audio) FROM (
		SELECT CASE WHEN coalesce(p.format, '') NOT IN ('audio', 'audiobook') AND CAST(w.metadata ->> '$.books[0].pages' AS INTEGER) > 0
				THEN CAST(w.metadata ->> '$.books[0].pages' AS INTEGER) END AS n,
			CASE WHEN p.format IN ('audio', 'audiobook') THEN 1 END AS audio,
			CASE WHEN p.format IN ('audio', 'audiobook') AND p.hours > 0 THEN p.hours END AS h
		FROM v_passes p JOIN works w ON w.id = p.work_id
		WHERE p.user_id = ?1 AND p.status = 'done' AND w.type = 'book' AND (?2 = 0 OR p.finished_year = ?2))`,
		userID, year).Scan(&p.Pages, &p.Counted, &p.Books, &listened, &p.Timed, &p.Audiobooks)
	p.Listened = int(math.Round(listened * 60))
	return p, err
}
