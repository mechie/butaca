package store

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// The stats pages read only. Units and years, unless a stat says
// otherwise:
//   - An item is an entry, except that a show counts by season: each
//     season with a pass is one item (a show's row with no season, e.g. an
//     activity row, counts only when no season of it does).
//   - A year counts everything touched in it, as v_entry_years says; a
//     pass counts in the years it touched.

// TypeCount is a number of items of one work type. Shows is, for shows,
// how many shows those seasons belong to.
type TypeCount struct {
	Type  string
	Count int
	Shows int
}

// YearVolume is what was touched in one year, by type.
type YearVolume struct {
	Year  int
	Types []TypeCount // in WorkTypes order, none empty
	Total int
}

func (y YearVolume) Count(typ string) int {
	for _, t := range y.Types {
		if t.Type == typ {
			return t.Count
		}
	}
	return 0
}

// Volume is how much the user consumed: per year (newest first) and over
// a lifetime, which also counts passes and plays with no date.
type Volume struct {
	Years    []YearVolume
	Lifetime []TypeCount
	Total    int
	Finished int // done passes
	Plays    int // board game plays
}

// Year returns one year's volume (empty if nothing was touched).
func (v Volume) Year(y int) YearVolume {
	for _, yv := range v.Years {
		if yv.Year == y {
			return yv
		}
	}
	return YearVolume{Year: y}
}

type statUnit struct {
	typ    string
	entry  int64
	season int64 // shows only; 0 = the show as a whole
}

// countUnits counts units by type, leaving out a show's whole-show unit
// when one of its seasons is there.
func countUnits(units map[statUnit]bool) ([]TypeCount, int) {
	withSeason := map[int64]bool{}
	for u := range units {
		if u.season != 0 {
			withSeason[u.entry] = true
		}
	}
	counts := map[string]int{}
	shows := map[int64]bool{}
	total := 0
	for u := range units {
		if u.season == 0 && withSeason[u.entry] {
			continue
		}
		counts[u.typ]++
		total++
		if u.typ == "show" {
			shows[u.entry] = true
		}
	}
	var out []TypeCount
	for _, t := range WorkTypes {
		if counts[t] > 0 {
			tc := TypeCount{Type: t, Count: counts[t]}
			if t == "show" {
				tc.Shows = len(shows)
			}
			out = append(out, tc)
		}
	}
	return out, total
}

// unitSQL is a pass's unit column for a work w and pass p: the season for
// shows, else 0.
const unitSQL = `coalesce(CASE WHEN w.type = 'show' THEN p.season_work_id END, 0)`

// Volume counts what the user consumed, per year and over a lifetime.
func (s *Store) Volume(ctx context.Context, userID int64) (Volume, error) {
	type yearUnit struct {
		year int
		u    statUnit
	}
	rows, err := queryList(ctx, s.q(ctx), func(r scanner) (yearUnit, error) {
		var y yearUnit
		return y, r.Scan(&y.year, &y.u.typ, &y.u.entry, &y.u.season)
	}, `SELECT DISTINCT y.year, w.type, y.entry_id, `+unitSQL+`
		FROM v_entry_years y
		JOIN library_entries e ON e.id = y.entry_id
		JOIN works w ON w.id = e.work_id
		LEFT JOIN passes p ON p.id = y.pass_id AND p.deleted_at IS NULL
		WHERE y.user_id = ? AND y.year IS NOT NULL`, userID)
	if err != nil {
		return Volume{}, err
	}
	// Undated passes and plays still count over a lifetime.
	undated, err := queryList(ctx, s.q(ctx), func(r scanner) (statUnit, error) {
		var u statUnit
		return u, r.Scan(&u.typ, &u.entry, &u.season)
	}, `SELECT w.type, p.entry_id, `+unitSQL+`
		FROM v_passes p JOIN works w ON w.id = p.work_id WHERE p.user_id = ?
		UNION
		SELECT w.type, pl.entry_id, 0 FROM plays pl
		JOIN library_entries e ON e.id = pl.entry_id AND e.deleted_at IS NULL
		JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND pl.deleted_at IS NULL`, userID, userID)
	if err != nil {
		return Volume{}, err
	}
	byYear := map[int]map[statUnit]bool{}
	all := map[statUnit]bool{}
	for _, r := range rows {
		if byYear[r.year] == nil {
			byYear[r.year] = map[statUnit]bool{}
		}
		byYear[r.year][r.u] = true
		all[r.u] = true
	}
	for _, u := range undated {
		all[u] = true
	}
	var v Volume
	for y, units := range byYear {
		yv := YearVolume{Year: y}
		yv.Types, yv.Total = countUnits(units)
		v.Years = append(v.Years, yv)
	}
	slices.SortFunc(v.Years, func(a, b YearVolume) int { return cmp.Compare(b.Year, a.Year) })
	v.Lifetime, v.Total = countUnits(all)
	err = s.q(ctx).QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM v_passes WHERE user_id = ? AND status = 'done'),
		(SELECT count(*) FROM plays pl JOIN library_entries e ON e.id = pl.entry_id AND e.deleted_at IS NULL
		 WHERE e.user_id = ? AND pl.deleted_at IS NULL)`, userID, userID).Scan(&v.Finished, &v.Plays)
	return v, err
}

// repeatPasses is a CTE named rp: the user's passes, each with rep set
// when it is a repeat (marked so, or with an earlier pass of the same
// work or season).
const repeatPasses = `rp0 AS (
	SELECT p.id, p.entry_id, p.season_work_id, p.is_repeat,
		EXISTS (SELECT 1 FROM v_passes q
			WHERE q.entry_id = p.entry_id AND q.season_work_id IS p.season_work_id
			  AND (coalesce(q.started, q.finished, ''), q.id) < (coalesce(p.started, p.finished, ''), p.id)) AS later
	FROM v_passes p WHERE p.user_id = ?),
rp AS (SELECT id, entry_id, season_work_id, is_repeat, is_repeat = 1 OR later AS rep FROM rp0)`

// RepeatShare is how many passes touched a year (Year 0: all passes)
// and how many of them were repeats.
type RepeatShare struct {
	Year    int
	Passes  int
	Repeats int
}

// RepeatShare returns how many passes touched year (0: all passes) and
// how many of them were repeats. Board games have plays, not passes, and
// are left out.
func (s *Store) RepeatShare(ctx context.Context, userID int64, year int) (RepeatShare, error) {
	x := RepeatShare{Year: year}
	err := s.q(ctx).QueryRowContext(ctx, `WITH `+repeatPasses+`
		SELECT count(*), coalesce(sum(rep), 0) FROM rp
		WHERE ?2 = 0 OR rp.id IN (SELECT pass_id FROM v_entry_years WHERE user_id = ?1 AND year = ?2)`, userID, year).Scan(&x.Passes, &x.Repeats)
	return x, err
}

// Coverage is how many of the finished items of a type have a score,
// those the user won't score aside:
// passes done or given up (a show's by season), and board games with a
// play (scored on the entry), as quick-rating mode counts them.
type Coverage struct {
	Type     string
	Finished int
	Scored   int
}

// ScoreCoverage returns scoring coverage per type, for passes and board
// games touched in year (0 = all).
func (s *Store) ScoreCoverage(ctx context.Context, userID int64, year int) ([]Coverage, error) {
	passYear, gameYear := "", ""
	args := []any{userID}
	if year != 0 {
		passYear = ` AND EXISTS (SELECT 1 FROM v_entry_years y WHERE y.user_id = ? AND y.pass_id = p.id AND y.year = ?)`
		args = append(args, userID, year)
	}
	args = append(args, userID)
	if year != 0 {
		gameYear = ` AND e.id IN (SELECT entry_id FROM v_entry_years WHERE user_id = ? AND year = ?)`
		args = append(args, userID, year)
	}
	rows, err := queryList(ctx, s.q(ctx), func(r scanner) (Coverage, error) {
		var c Coverage
		return c, r.Scan(&c.Type, &c.Finished, &c.Scored)
	}, `SELECT w.type, count(*), count(p.score)
		FROM v_passes p JOIN works w ON w.id = p.work_id
		WHERE p.user_id = ? AND p.status IN ('done', 'dropped') AND p.score_declined = 0`+passYear+`
		GROUP BY w.type
		UNION ALL
		SELECT 'board_game', count(*), count(e.score)
		FROM library_entries e JOIN works w ON w.id = e.work_id AND w.type = 'board_game'
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND e.score_declined = 0
		  AND EXISTS (SELECT 1 FROM plays pl WHERE pl.entry_id = e.id AND pl.deleted_at IS NULL)`+gameYear+`
		HAVING count(*) > 0`, args...)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(rows, func(a, b Coverage) int {
		return cmp.Compare(slices.Index(WorkTypes, a.Type), slices.Index(WorkTypes, b.Type))
	})
	return rows, nil
}

// ScoreSpread counts the user's scores: counts[n-1] items scored n, as
// Scores spreads them.
func (s *Store) ScoreSpread(ctx context.Context, userID int64, year int) (counts [10]int, total int, err error) {
	items, err := s.itemScores(ctx, userID, year)
	sc := spread(items)
	return sc.Spread, sc.Scored, err
}

// BacklogCounts returns how many backlog entries match f, per type. The
// backlog holds entries, so a show counts once, not per season.
func (s *Store) BacklogCounts(ctx context.Context, userID int64, f BacklogFilter) ([]TypeCount, error) {
	cond, args := f.where()
	rows, err := queryList(ctx, s.q(ctx), func(r scanner) (TypeCount, error) {
		var t TypeCount
		return t, r.Scan(&t.Type, &t.Count)
	}, `SELECT w.type, count(*) FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND e.in_backlog = 1 AND `+cond+`
		GROUP BY w.type`, append([]any{userID}, args...)...)
	slices.SortFunc(rows, func(a, b TypeCount) int {
		return cmp.Compare(slices.Index(WorkTypes, a.Type), slices.Index(WorkTypes, b.Type))
	})
	return rows, err
}

// StalledYears is how long a paused or unfinished pass must have gone
// untouched to count as stalled: last touched this many years ago or
// earlier.
const StalledYears = 2

// StalledPass is a paused or in-progress pass nobody has touched for a
// while.
type StalledPass struct {
	PassID   int64
	EntryID  int64
	Type     string
	Title    string
	Season   string
	Status   string
	LastYear int // its start, or its entry's latest activity
	// LastPlayed is when Steam last saw it played, if that's what says
	// it's stalled.
	LastPlayed time.Time
	Medal      bool
	unplayed   bool // for stalledMonths, and the user hasn't said since that it's still going
}

// LastDay is the day of LastPlayed.
func (p StalledPass) LastDay() fuzzy.Date { return fuzzy.DayOf(p.LastPlayed) }

// stalledMonths is how long a game in progress goes unplayed on Steam to
// count as stalled.
const stalledMonths = 2

// Stalled returns passes, latest of their work or season, that are
// paused, or in progress without being ongoing, and that nobody touched
// for StalledYears, or for stalledMonths a game in progress on Steam;
// oldest first. "Touched" is the pass's start or an activity row, or
// Steam's last-played time, not v_entry_years: an in-progress pass spans
// every year up to now, so it would never look stalled.
func (s *Store) Stalled(ctx context.Context, userID int64, now time.Time) ([]StalledPass, error) {
	played, err := s.steamLastPlayed(ctx, userID)
	if err != nil {
		return nil, err
	}
	type row struct {
		StalledPass
		steam          bool
		started, still fuzzy.Date
	}
	rows, err := queryList(ctx, s.q(ctx), func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.PassID, &x.EntryID, &x.Type, &x.Title, &x.Season, &x.Status, &x.LastYear,
			&x.steam, &x.started, &x.still, &x.Medal)
	}, `SELECT *, `+medalSQL("x.entry_id", "x.type")+` FROM (
		SELECT p.id, p.entry_id, w.type, `+shownTitle(ctx, "w")+` AS title, coalesce(s.title, '') AS season, p.status,
			max(coalesce(p.started_year, 0), coalesce((SELECT max(a.year) FROM activity a
				WHERE a.entry_id = p.entry_id AND a.deleted_at IS NULL AND (a.pass_id IS NULL OR a.pass_id = p.id)), 0)) AS last,
			`+mayBeSteamsSQL+`, coalesce(p.started, ''), coalesce(p.still_on, '')
		FROM v_passes p JOIN works w ON w.id = p.work_id LEFT JOIN works s ON s.id = p.season_work_id
		WHERE p.user_id = ? AND (p.status = 'paused' OR (p.status = 'in_progress' AND p.ongoing = 0))
		  AND NOT EXISTS (SELECT 1 FROM v_passes q
			WHERE q.entry_id = p.entry_id AND q.season_work_id IS p.season_work_id
			  AND (coalesce(q.started, q.finished, ''), q.id) > (coalesce(p.started, p.finished, ''), p.id))
	) x ORDER BY last, title COLLATE NOCASE, season, id`, userID)
	if err != nil {
		return nil, err
	}
	since := now.AddDate(0, -stalledMonths, 0)
	if since.Day() != now.Day() { // that month is shorter: its last day
		since = since.AddDate(0, 0, -since.Day())
	}
	var out []StalledPass
	for _, x := range rows {
		at := played[x.EntryID].In(now.Location())
		if !x.steam || at.Unix() <= 0 || fuzzy.DayOf(at).Before(x.started) { // it says nothing of this playthrough
			at = time.Time{}
		}
		untouched := x.LastYear > 0 && max(x.LastYear, at.Year(), x.still.Year()) <= now.Year()-StalledYears
		x.unplayed = x.Status == "in_progress" && !at.IsZero() && at.Before(since) && fuzzy.DayOf(at) > x.still
		if !untouched && !x.unplayed {
			continue
		}
		if x.unplayed || at.Year() >= x.LastYear {
			x.LastYear, x.LastPlayed = max(x.LastYear, at.Year()), at
		}
		out = append(out, x.StalledPass)
	}
	slices.SortStableFunc(out, func(a, b StalledPass) int {
		return cmp.Or(cmp.Compare(a.LastYear, b.LastYear), a.LastPlayed.Compare(b.LastPlayed))
	})
	return out, nil
}

// StillPlaying returns the entry's playthrough in progress that Steam
// hasn't seen played for months, if any, unless the user said since that
// it's still going.
func (s *Store) StillPlaying(ctx context.Context, userID, entryID int64, now time.Time) (StalledPass, bool, error) {
	all, err := s.Stalled(ctx, userID, now)
	if err != nil {
		return StalledPass{}, false, err
	}
	for _, x := range all {
		if x.EntryID == entryID && x.unplayed {
			return x, true, nil
		}
	}
	return StalledPass{}, false, nil
}
