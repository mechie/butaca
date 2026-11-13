package store

import (
	"cmp"
	"context"
	"slices"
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

// Count is the year's number of items of type typ.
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
	rows, err := queryList(ctx, s.DB, func(r scanner) (yearUnit, error) {
		var y yearUnit
		return y, r.Scan(&y.year, &y.u.typ, &y.u.entry, &y.u.season)
	}, `SELECT DISTINCT y.year, w.type, y.entry_id, `+unitSQL+`
		FROM v_entry_years y
		JOIN library_entries e ON e.id = y.entry_id
		JOIN works w ON w.id = e.work_id
		LEFT JOIN passes p ON p.id = y.pass_id AND p.deleted_at IS NULL
		WHERE e.user_id = ? AND y.year IS NOT NULL`, userID)
	if err != nil {
		return Volume{}, err
	}
	// Undated passes and plays still count over a lifetime.
	undated, err := queryList(ctx, s.DB, func(r scanner) (statUnit, error) {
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
	err = s.DB.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM v_passes WHERE user_id = ? AND status = 'done'),
		(SELECT count(*) FROM plays pl JOIN library_entries e ON e.id = pl.entry_id AND e.deleted_at IS NULL
		 WHERE e.user_id = ? AND pl.deleted_at IS NULL)`, userID, userID).Scan(&v.Finished, &v.Plays)
	return v, err
}

// Companion is a person the user consumed things with: Times counts
// passes (a show's season is one) and board game plays with them.
type Companion struct {
	PersonID int64
	Name     string
	Times    int
	ByType   []TypeCount // Times per type, most first
}

// Companions are the people the user consumed things with, most often
// first.
type Companions struct {
	Types  []TypeCount // types with any companion, in WorkTypes order; Count is people
	All    int         // people across every type
	People []Companion
}

// Companions returns who the user consumed things with: of type typ
// ("" = any), touched in year (0 = ever), at most limit people. Board
// game co-players count, for plays the user was at.
func (s *Store) Companions(ctx context.Context, userID int64, typ string, year, limit int) (Companions, error) {
	passYear, playYear := "", ""
	args := []any{userID}
	if year != 0 {
		passYear = ` AND p.id IN (SELECT pass_id FROM v_entry_years WHERE year = ?)`
		args = append(args, year)
	}
	args = append(args, userID)
	if year != 0 {
		playYear = ` AND pl.year = ?`
		args = append(args, year)
	}
	args = append(args, userID)
	type row struct {
		Companion
		typ string
	}
	rows, err := queryList(ctx, s.DB, func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.PersonID, &x.Name, &x.typ, &x.Times)
	}, `WITH t AS (
		SELECT pp.person_id, w.type
		FROM v_passes p JOIN works w ON w.id = p.work_id JOIN pass_people pp ON pp.pass_id = p.id
		WHERE p.user_id = ?`+passYear+`
		UNION ALL
		SELECT ppl.person_id, w.type
		FROM plays pl
		JOIN library_entries e ON e.id = pl.entry_id AND e.deleted_at IS NULL
		JOIN works w ON w.id = e.work_id
		JOIN play_players ppl ON ppl.play_id = pl.id AND ppl.is_self = 0
		WHERE e.user_id = ? AND pl.deleted_at IS NULL
		  AND EXISTS (SELECT 1 FROM play_players me WHERE me.play_id = pl.id AND me.is_self = 1)`+playYear+`
	)
	SELECT pe.id, pe.name, t.type, count(*)
	FROM t JOIN people pe ON pe.id = t.person_id
	WHERE pe.user_id = ? AND pe.deleted_at IS NULL
	GROUP BY pe.id, t.type`, args...)
	if err != nil {
		return Companions{}, err
	}
	var out Companions
	perType := map[string]int{}
	everyone := map[int64]bool{}
	times := map[int64]*Companion{}
	var people []*Companion
	for _, r := range rows {
		perType[r.typ]++ // a row per person and type
		everyone[r.PersonID] = true
		if typ != "" && r.typ != typ {
			continue
		}
		c := times[r.PersonID]
		if c == nil {
			c = &Companion{PersonID: r.PersonID, Name: r.Name}
			times[r.PersonID] = c
			people = append(people, c)
		}
		c.Times += r.Times
		c.ByType = append(c.ByType, TypeCount{Type: r.typ, Count: r.Times})
	}
	for _, t := range WorkTypes {
		if n := perType[t]; n > 0 {
			out.Types = append(out.Types, TypeCount{Type: t, Count: n})
		}
	}
	out.All = len(everyone)
	slices.SortFunc(people, func(a, b *Companion) int {
		return cmp.Or(cmp.Compare(b.Times, a.Times), cmp.Compare(a.Name, b.Name), cmp.Compare(a.PersonID, b.PersonID))
	})
	for i, c := range people {
		slices.SortFunc(c.ByType, func(a, b TypeCount) int {
			return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(slices.Index(WorkTypes, a.Type), slices.Index(WorkTypes, b.Type)))
		})
		if limit > 0 && i == limit {
			break
		}
		out.People = append(out.People, *c)
	}
	return out, nil
}

// Recommender is one person's record as a recommender. PersonID 0
// gathers recommendations that name no person ("a podcast episode").
// Recommendations are per entry, so a show counts once.
type Recommender struct {
	PersonID    int64
	Name        string
	Recommended int // entries
	Consumed    int // of those, with a pass or a play
	Scored      int // of those, with a score
	ScoreSum    int
}

// Average is the mean score of the scored entries they recommended.
func (r Recommender) Average() float64 {
	if r.Scored == 0 {
		return 0
	}
	return float64(r.ScoreSum) / float64(r.Scored)
}

// Recommenders returns everyone who recommended something, most
// recommendations first; other sources last.
func (s *Store) Recommenders(ctx context.Context, userID int64) ([]Recommender, error) {
	return queryList(ctx, s.DB, func(r scanner) (Recommender, error) {
		var x Recommender
		return x, r.Scan(&x.PersonID, &x.Name, &x.Recommended, &x.Consumed, &x.Scored, &x.ScoreSum)
	}, `WITH rec AS (
		SELECT DISTINCT r.person_id, r.entry_id
		FROM recommendations r
		JOIN library_entries e ON e.id = r.entry_id AND e.deleted_at IS NULL
		LEFT JOIN people pe ON pe.id = r.person_id
		WHERE e.user_id = ? AND r.deleted_at IS NULL AND (r.person_id IS NULL OR pe.deleted_at IS NULL)
	)
	SELECT coalesce(rec.person_id, 0), coalesce((SELECT name FROM people WHERE id = rec.person_id), '') AS name,
		count(*),
		sum(EXISTS (SELECT 1 FROM v_passes p WHERE p.entry_id = rec.entry_id)
		    OR EXISTS (SELECT 1 FROM plays pl WHERE pl.entry_id = rec.entry_id AND pl.deleted_at IS NULL)),
		count(cs.score), coalesce(sum(cs.score), 0)
	FROM rec LEFT JOIN v_current_score cs ON cs.entry_id = rec.entry_id
	GROUP BY rec.person_id
	ORDER BY rec.person_id IS NULL, count(*) DESC, name COLLATE NOCASE`, userID)
}

// repeatPasses is a CTE named rp: the user's passes, each with rep set
// when it is a repeat (marked so, or with an earlier pass of the same
// work or season) and unlogged set when it stands for an earlier time
// that isn't recorded: marked, and the first recorded pass. A marked
// pass after a recorded one adds no time (saving clears such marks;
// older data may still have them).
const repeatPasses = `rp0 AS (
	SELECT p.id, p.entry_id, p.season_work_id, p.is_repeat,
		EXISTS (SELECT 1 FROM v_passes q
			WHERE q.entry_id = p.entry_id AND q.season_work_id IS p.season_work_id
			  AND (coalesce(q.started, q.finished, ''), q.id) < (coalesce(p.started, p.finished, ''), p.id)) AS later
	FROM v_passes p WHERE p.user_id = ?),
rp AS (SELECT id, entry_id, season_work_id, is_repeat, is_repeat = 1 OR later AS rep,
	is_repeat = 1 AND NOT later AS unlogged FROM rp0)`

// RepeatShare is how many passes touched a year (Year 0: all passes)
// and how many of them were repeats.
type RepeatShare struct {
	Year    int
	Passes  int
	Repeats int
}

// RepeatShares returns the share of repeat passes per year, newest
// first, and over all passes. Board games have plays, not passes, and
// are left out.
func (s *Store) RepeatShares(ctx context.Context, userID int64) (years []RepeatShare, all RepeatShare, err error) {
	years, err = queryList(ctx, s.DB, func(r scanner) (RepeatShare, error) {
		var x RepeatShare
		return x, r.Scan(&x.Year, &x.Passes, &x.Repeats)
	}, `WITH `+repeatPasses+`
	SELECT y.year, count(DISTINCT rp.id), count(DISTINCT CASE WHEN rp.rep THEN rp.id END)
	FROM rp JOIN v_entry_years y ON y.pass_id = rp.id
	WHERE y.year IS NOT NULL
	GROUP BY y.year ORDER BY y.year DESC`, userID)
	if err != nil {
		return nil, all, err
	}
	err = s.DB.QueryRowContext(ctx, `WITH `+repeatPasses+` SELECT count(*), coalesce(sum(rep), 0) FROM rp`, userID).
		Scan(&all.Passes, &all.Repeats)
	return years, all, err
}

// Repeated is a work or a show's season consumed more than once. Times
// is a lower bound: its passes, plus one when the first of them is
// marked as a repeat (an earlier time that isn't recorded).
type Repeated struct {
	EntryID int64
	Type    string
	Title   string
	Season  string
	Times   int
}

// MostRepeated returns what the user consumed most often, at most limit
// items. With a year, only what had a repeat pass touching that year.
func (s *Store) MostRepeated(ctx context.Context, userID int64, year, limit int) ([]Repeated, error) {
	args := []any{userID}
	having := ""
	if year != 0 {
		having = ` AND sum(rp.rep AND rp.id IN (SELECT pass_id FROM v_entry_years WHERE year = ?)) > 0`
		args = append(args, year)
	}
	args = append(args, limit)
	return queryList(ctx, s.DB, func(r scanner) (Repeated, error) {
		var x Repeated
		return x, r.Scan(&x.EntryID, &x.Type, &x.Title, &x.Season, &x.Times)
	}, `WITH `+repeatPasses+`
	SELECT rp.entry_id, w.type, `+shownTitle(ctx, "w")+`, coalesce(s.title, ''),
		count(*) + sum(rp.unlogged) AS times
	FROM rp
	JOIN library_entries e ON e.id = rp.entry_id
	JOIN works w ON w.id = e.work_id
	LEFT JOIN works s ON s.id = rp.season_work_id
	GROUP BY rp.entry_id, rp.season_work_id
	HAVING times >= 2`+having+`
	ORDER BY times DESC, `+byTitle(ctx, "w")+`, s.sort_index
	LIMIT ?`, args...)
}

// WinRate is the user's record in one kind of board game play.
type WinRate struct {
	Plays   int
	Decided int // won or lost: not unfinished
	Wins    int
}

// GamePlays is one board game's plays.
type GamePlays struct {
	EntryID int64
	Title   string
	WinRate
}

// PlayYear is the number of plays in a year.
type PlayYear struct {
	Year  int
	Plays int
}

// BoardGames sums up board game plays. Co-op and competitive plays are
// kept apart: winning together and beating the table aren't the same
// record. Unfinished plays count as plays, never as wins or losses.
type BoardGames struct {
	Plays       int
	Years       []PlayYear // newest first; undated plays are in Plays only
	Competitive WinRate
	Coop        WinRate
	Unfinished  int
	Games       []GamePlays // most played first
}

// BoardGames returns the user's plays, in year (0 = all).
func (s *Store) BoardGames(ctx context.Context, userID int64, year int) (BoardGames, error) {
	type play struct {
		entry   int64
		title   string
		year    int
		outcome string
		won     bool
	}
	q := `SELECT pl.entry_id, ` + shownTitle(ctx, "w") + `, coalesce(pl.year, 0), coalesce(pl.outcome, 'competitive'),
		coalesce((SELECT is_winner FROM play_players pp WHERE pp.play_id = pl.id AND pp.is_self), 0)
		FROM plays pl
		JOIN library_entries e ON e.id = pl.entry_id AND e.deleted_at IS NULL
		JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND pl.deleted_at IS NULL`
	args := []any{userID}
	if year != 0 {
		q += ` AND pl.year = ?`
		args = append(args, year)
	}
	plays, err := queryList(ctx, s.DB, func(r scanner) (play, error) {
		var p play
		return p, r.Scan(&p.entry, &p.title, &p.year, &p.outcome, &p.won)
	}, q, args...)
	if err != nil {
		return BoardGames{}, err
	}
	var b BoardGames
	games := map[int64]*GamePlays{}
	var order []*GamePlays
	perYear := map[int]int{}
	for _, p := range plays {
		b.Plays++
		if p.year != 0 {
			perYear[p.year]++
		}
		g := games[p.entry]
		if g == nil {
			g = &GamePlays{EntryID: p.entry, Title: p.title}
			games[p.entry] = g
			order = append(order, g)
		}
		g.Plays++
		var mode *WinRate
		won := p.won
		switch p.outcome {
		case "unfinished":
			b.Unfinished++
			continue
		case "coop_win", "coop_loss":
			mode, won = &b.Coop, p.outcome == "coop_win"
		default:
			mode = &b.Competitive
		}
		mode.Plays++
		mode.Decided++
		g.Decided++
		if won {
			mode.Wins++
			g.Wins++
		}
	}
	for y, n := range perYear {
		b.Years = append(b.Years, PlayYear{Year: y, Plays: n})
	}
	slices.SortFunc(b.Years, func(a, c PlayYear) int { return cmp.Compare(c.Year, a.Year) })
	slices.SortFunc(order, func(a, c *GamePlays) int {
		return cmp.Or(cmp.Compare(c.Plays, a.Plays), cmp.Compare(a.Title, c.Title), cmp.Compare(a.EntryID, c.EntryID))
	})
	for _, g := range order {
		b.Games = append(b.Games, *g)
	}
	return b, nil
}

// Coverage is how many of the finished items of a type have a score:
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
		passYear = ` AND p.id IN (SELECT pass_id FROM v_entry_years WHERE year = ?)`
		args = append(args, year)
	}
	args = append(args, userID)
	if year != 0 {
		gameYear = ` AND e.id IN (SELECT entry_id FROM v_entry_years WHERE year = ?)`
		args = append(args, year)
	}
	rows, err := queryList(ctx, s.DB, func(r scanner) (Coverage, error) {
		var c Coverage
		return c, r.Scan(&c.Type, &c.Finished, &c.Scored)
	}, `SELECT w.type, count(*), count(p.score)
		FROM v_passes p JOIN works w ON w.id = p.work_id
		WHERE p.user_id = ? AND p.status IN ('done', 'dropped')`+passYear+`
		GROUP BY w.type
		UNION ALL
		SELECT 'board_game', count(*), count(e.score)
		FROM library_entries e JOIN works w ON w.id = e.work_id AND w.type = 'board_game'
		WHERE e.user_id = ? AND e.deleted_at IS NULL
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

// ScoreSpread counts the user's current scores: Counts[n-1] items scored
// n. An item is a work or a show's season, scored by its latest scored
// pass; board games by their entry's score. A year (0 = ever) keeps the
// items touched in it.
func (s *Store) ScoreSpread(ctx context.Context, userID int64, year int) (counts [10]int, total int, err error) {
	passYear, gameYear := "", ""
	args := []any{userID}
	if year != 0 {
		passYear = ` AND p.id IN (SELECT pass_id FROM v_entry_years WHERE year = ?)`
		args = append(args, year)
	}
	args = append(args, userID)
	if year != 0 {
		gameYear = ` AND e.id IN (SELECT entry_id FROM v_entry_years WHERE year = ?)`
		args = append(args, year)
	}
	type bin struct{ score, n int }
	bins, err := queryList(ctx, s.DB, func(r scanner) (bin, error) {
		var b bin
		return b, r.Scan(&b.score, &b.n)
	}, `SELECT score, count(*) FROM (
		SELECT (SELECT q.score FROM passes q
			WHERE q.entry_id = p.entry_id AND q.season_work_id IS p.season_work_id
			  AND q.deleted_at IS NULL AND q.score IS NOT NULL
			ORDER BY q.finished DESC NULLS LAST, q.started DESC NULLS LAST, q.created_at DESC, q.id DESC
			LIMIT 1) AS score
		FROM v_passes p JOIN works w ON w.id = p.work_id
		WHERE p.user_id = ? AND w.type <> 'board_game'`+passYear+`
		GROUP BY p.entry_id, p.season_work_id
		UNION ALL
		SELECT e.score FROM library_entries e JOIN works w ON w.id = e.work_id AND w.type = 'board_game'
		WHERE e.user_id = ? AND e.deleted_at IS NULL`+gameYear+`
	) WHERE score BETWEEN 1 AND 10
	GROUP BY score`, args...)
	for _, b := range bins {
		counts[b.score-1] = b.n
		total += b.n
	}
	return counts, total, err
}

// BacklogCounts returns the backlog's size per type. The backlog holds
// entries, so a show counts once, not per season.
func (s *Store) BacklogCounts(ctx context.Context, userID int64) ([]TypeCount, error) {
	rows, err := queryList(ctx, s.DB, func(r scanner) (TypeCount, error) {
		var t TypeCount
		return t, r.Scan(&t.Type, &t.Count)
	}, `SELECT w.type, count(*) FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND e.in_backlog = 1
		GROUP BY w.type`, userID)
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
}

// Stalled returns passes, latest of their work or season, that are
// paused, or in progress without being ongoing, last touched in
// lastYear or before, oldest first. "Touched" is the pass's start or an
// activity row, not v_entry_years: an in-progress pass spans every year
// up to now, so it would never look stalled.
func (s *Store) Stalled(ctx context.Context, userID int64, lastYear int) ([]StalledPass, error) {
	return queryList(ctx, s.DB, func(r scanner) (StalledPass, error) {
		var x StalledPass
		return x, r.Scan(&x.PassID, &x.EntryID, &x.Type, &x.Title, &x.Season, &x.Status, &x.LastYear)
	}, `SELECT * FROM (
		SELECT p.id, p.entry_id, w.type, `+shownTitle(ctx, "w")+` AS title, coalesce(s.title, '') AS season, p.status,
			max(coalesce(p.started_year, 0), coalesce((SELECT max(a.year) FROM activity a
				WHERE a.entry_id = p.entry_id AND a.deleted_at IS NULL AND (a.pass_id IS NULL OR a.pass_id = p.id)), 0)) AS last
		FROM v_passes p JOIN works w ON w.id = p.work_id LEFT JOIN works s ON s.id = p.season_work_id
		WHERE p.user_id = ? AND (p.status = 'paused' OR (p.status = 'in_progress' AND p.ongoing = 0))
		  AND NOT EXISTS (SELECT 1 FROM v_passes q
			WHERE q.entry_id = p.entry_id AND q.season_work_id IS p.season_work_id
			  AND (coalesce(q.started, q.finished, ''), q.id) > (coalesce(p.started, p.finished, ''), p.id))
	) WHERE last BETWEEN 1 AND ?
	ORDER BY last, title COLLATE NOCASE, season`, userID, lastYear)
}

// PersonRef names a person.
type PersonRef struct {
	ID   int64
	Name string
}

// NewPeople returns the people who first appear in year: as a companion
// on a pass touching it, a player in a play, or a dated recommendation.
func (s *Store) NewPeople(ctx context.Context, userID int64, year int) ([]PersonRef, error) {
	return queryList(ctx, s.DB, func(r scanner) (PersonRef, error) {
		var p PersonRef
		return p, r.Scan(&p.ID, &p.Name)
	}, `WITH f AS (
		SELECT pp.person_id, y.year FROM pass_people pp JOIN v_entry_years y ON y.pass_id = pp.pass_id
		UNION ALL
		SELECT ppl.person_id, pl.year FROM play_players ppl
		JOIN plays pl ON pl.id = ppl.play_id AND pl.deleted_at IS NULL
		JOIN library_entries e ON e.id = pl.entry_id AND e.deleted_at IS NULL
		WHERE ppl.person_id IS NOT NULL
		UNION ALL
		SELECT r.person_id, CAST(substr(r.date, 1, 4) AS INTEGER) FROM recommendations r
		JOIN library_entries e ON e.id = r.entry_id AND e.deleted_at IS NULL
		WHERE r.deleted_at IS NULL AND r.person_id IS NOT NULL AND r.date IS NOT NULL
	)
	SELECT pe.id, pe.name FROM people pe JOIN f ON f.person_id = pe.id
	WHERE pe.user_id = ? AND pe.deleted_at IS NULL AND f.year IS NOT NULL
	GROUP BY pe.id HAVING min(f.year) = ?
	ORDER BY pe.name COLLATE NOCASE`, userID, year)
}
