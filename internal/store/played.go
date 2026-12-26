package store

import (
	"cmp"
	"context"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// PlayShare is some of a game's time by where it was played, as its
// playthroughs say; "" for what they don't.
type PlayShare struct {
	Platform, Service string
	Minutes           int
}

// PlayedGame is the time a game was played, in a year or ever.
type PlayedGame struct {
	EntryID          int64
	Title, CoverPath string
	Minutes          int
	Months           [12]int // of a year's Minutes, those whose month is known
	Begun            int     // of a year's Minutes, those of playthroughs begun in an earlier one
	Before           bool    // played in an earlier year too
	Shares           []PlayShare
}

// Comeback is a game gone back to after months without it: Months of
// them, from the one after Last to the one before Back.
type Comeback struct {
	EntryID          int64
	Title, CoverPath string
	Last, Back       time.Time // the first of each month
	Months           int
	Minutes          int // played since, that year
}

// DayRun is a run of days in a row.
type DayRun struct {
	Days     int
	From, To fuzzy.Date
}

// Played is the time spent on video games in a year, or ever.
type Played struct {
	Games         []PlayedGame // with time known, most played first
	OnSteam       map[int]int  // minutes, by Steam, of each year it knows of
	Of            int          // games played, their time known or not
	Passes, Timed int          // playthroughs, and those with hours
	Fillable      bool         // Library health can fill in one of the others
	Run           DayRun       // the longest run of days with play, as syncs saw it
	Comeback      Comeback     // Months 0: none
}

// Minutes is the time spent on all of them.
func (p Played) Minutes() int {
	n := 0
	for _, g := range p.Games {
		n += g.Minutes
	}
	return n
}

const (
	// minComeback is how many months without a game make going back to it
	// a comeback.
	minComeback = 12
	// minComebackPlay is how many minutes of play, as Steam knows it, are
	// more than a look.
	minComebackPlay = 30
)

// playPass is a playthrough of a game, as counting its time needs it.
type playPass struct {
	id, entry         int64
	minutes           int
	open              bool // in progress
	repeat            bool
	steam             bool // its time is Steam's to tell
	started, finished fuzzy.Date
	platform, service string
}

// years is the first and the last year of a playthrough, as v_entry_years
// has them; 0 with no dates.
func (p playPass) years(today int) (first, last int) {
	first, last = p.started.Year(), p.finished.Year()
	switch {
	case first == 0:
		return last, last
	case last == 0 && p.open:
		last = today
	}
	return first, max(first, last)
}

// counts is the year hours logged by hand count in: the one the
// playthrough ended in, as a book's pages do. One still open has no end
// yet, and counts only while the year it began in lasts; 0: none.
func (p playPass) counts(today int) int {
	first, last := p.years(today)
	if p.open && p.finished == "" && first != last {
		return 0
	}
	return last
}

// month is the month a playthrough was all in, 1 to 12; 0: not known, or
// several.
func (p playPass) month() int {
	if m := p.started.Month(); m != 0 && len(p.finished) >= 7 && p.started[:7] == p.finished[:7] {
		return m
	}
	return 0
}

// monthSpan is some months in a row, from one to another.
type monthSpan struct{ from, to monthNo }

// spanOf is the months a date may be in.
func spanOf(d fuzzy.Date) monthSpan {
	if m := d.Month(); m != 0 {
		return monthSpan{monthIn(d.Year(), m), monthIn(d.Year(), m)}
	}
	return monthSpan{monthIn(d.Year(), 1), monthIn(d.Year(), 12)}
}

// spans are the months a playthrough may have been played in: from its
// start, however early if it has none, to its end, or today; or on Steam,
// which tells what was played between, only those of its dates.
func (p playPass) spans(today monthNo) []monthSpan {
	var out []monthSpan
	for _, d := range []fuzzy.Date{p.started, p.finished} {
		if d != "" {
			out = append(out, spanOf(d))
		}
	}
	if len(out) == 2 {
		out[0].to = min(out[0].to, out[1].to)
	}
	if p.steam || len(out) == 0 {
		return out
	}
	to := out[len(out)-1].to
	if p.finished == "" {
		to = max(to, today)
	}
	from := out[0].from
	if p.started == "" {
		from = 0
	}
	return []monthSpan{{from, to}}
}

func (g *PlayedGame) add(p playPass, minutes int) {
	if minutes <= 0 {
		return
	}
	g.Minutes += minutes
	for i, s := range g.Shares {
		if s.Service == p.service && strings.EqualFold(s.Platform, p.platform) {
			g.Shares[i].Minutes += minutes
			return
		}
	}
	g.Shares = append(g.Shares, PlayShare{p.platform, p.service, minutes})
}

// steamHome is the playthrough Steam's time is shown under: the first of
// Steam's that keep says, else its first, else one of nothing known.
func steamHome(passes []playPass, keep func(playPass) bool) playPass {
	home := playPass{}
	for _, p := range passes {
		if p.steam && (keep(p) || home.id == 0) {
			home = p
			if keep(p) {
				break
			}
		}
	}
	home.service = ServiceSteam
	return home
}

// playedIn is the time a game was played in a year. On Steam it's what
// Steam says, by month; elsewhere, the hours of the playthroughs that
// count in the year. A Steam playthrough's own hours only stand in where
// Steam has nothing to say of it: its year's Replay was never read, or has
// nothing in all its years; and only for what of total, all that was
// played on Steam, isn't told of other years: they are often that total
// themselves. passes come latest first.
func playedIn(year, today int, months map[monthNo]int, passes []playPass, total int, read bool) PlayedGame {
	var g PlayedGame
	var steam, logged, begun, hours int
	var typed []playPass // on Steam, with the minutes of each that stand in
	for _, p := range passes {
		if p.steam {
			hours += p.minutes
		}
	}
	left := max(total, hours)
	for m, n := range months {
		if m.year() != year {
			left -= n
		}
		switch {
		case m.year() == year:
			g.Months[m.month()-1] = n
			steam += n
		case m.year() < year:
			g.Before = true
		}
	}
	// Steam's minutes of earlier years, each taken off one playthrough.
	untaken := maps.Clone(months)
	earlier := slices.Sorted(maps.Keys(months))
	earlier = slices.DeleteFunc(earlier, func(m monthNo) bool { return m.year() >= year || months[m] == 0 })
	again, first := 0, 0 // this year's playthroughs that are repeats, and not
	for _, p := range passes {
		from, to := p.years(today)
		if from != 0 && from < year {
			g.Before = true
		}
		if from <= year && year <= to {
			if p.repeat {
				again++
			} else {
				first++
			}
		}
		if p.counts(today) != year {
			continue
		}
		n := p.minutes
		if !p.steam {
			g.add(p, n)
			if m := p.month(); m != 0 {
				g.Months[m-1] += n
			}
			if p.started != "" && from < year {
				g.Begun += n
			}
			continue
		}
		its := slices.DeleteFunc(slices.Clone(earlier), func(m monthNo) bool { return m.year() < from })
		if !read || steam == 0 && len(its) == 0 {
			for _, m := range its {
				k := min(n, untaken[m])
				n -= k
				untaken[m] -= k
			}
			n = min(n, max(0, left))
			left -= n
			p.minutes, p.service = n, ServiceSteam
			typed = append(typed, p)
			logged += n
			if from < year {
				begun += n
			}
			if m := p.month(); m != 0 && steam == 0 {
				g.Months[m-1] += n
			}
		}
	}
	g.Before = g.Before || again > 0 && first == 0
	if logged > steam {
		g.Begun += min(begun, logged-steam)
		for _, p := range typed {
			g.add(p, p.minutes)
		}
		return g
	}
	g.add(steamHome(passes, func(p playPass) bool {
		from, to := p.years(today)
		return from <= year && year <= to
	}), steam)
	return g
}

// playedEver is the time a game was played over all time: its
// playthroughs' hours, and what Steam's total has beyond those on Steam.
func playedEver(total int, passes []playPass) PlayedGame {
	var g PlayedGame
	for _, p := range passes {
		if p.steam {
			p.service = ServiceSteam
			total -= p.minutes
		}
		g.add(p, p.minutes)
	}
	g.add(steamHome(passes, func(playPass) bool { return true }), total)
	return g
}

// comeback finds the longest a game was left alone before the user went
// back to it in year, at least minComeback months. Playthroughs count for
// all the months they may have been played in, so a break is never said to
// be longer than they allow, and so do seen, the other dates it was played
// on, a year alone only where nothing else says when that year; and a game on Steam needs every Replay of its
// break to have been read. Before the first Replay, playthroughs are all
// there is to go by.
func comeback(year int, today monthNo, months map[monthNo]int, passes []playPass, seen []fuzzy.Date, owned bool, read map[int]time.Time) (Comeback, bool) {
	var spans []monthSpan
	backs := map[monthNo]bool{} // to whether only Steam says so
	for m := range months {
		spans = append(spans, monthSpan{m, m})
		if m.year() == year {
			backs[m] = true
		}
	}
	for _, p := range passes {
		at := p.spans(today)
		if len(at) == 0 {
			return Comeback{}, false // played at some time, perhaps in the break
		}
		spans = append(spans, at...)
		if !p.steam && p.started.Year() == year && p.started.Month() != 0 {
			backs[at[0].from] = false
		}
	}
	told := spans
	for _, d := range seen {
		if d.Month() != 0 || !slices.ContainsFunc(told, func(s monthSpan) bool { return s.from.year() <= d.Year() && d.Year() <= s.to.year() }) {
			spans = append(spans, spanOf(d))
		}
	}
	var best Comeback
	for back, only := range backs {
		last := monthNo(-1)
		for _, s := range spans {
			if s.from < back {
				last = max(last, min(s.to, back-1))
			}
		}
		gap := int(back - last - 1)
		if last < 0 || gap < minComeback {
			continue
		}
		var since int
		for m, n := range months {
			if m >= back && m.year() == year {
				since += n
			}
		}
		if only && since < minComebackPlay {
			continue
		}
		for _, p := range passes {
			if !p.steam && p.spans(today)[0].from >= back && p.counts(today.year()) == year {
				since += p.minutes
			}
		}
		known := true
		for y := max(FirstSteamYear, last.year()); owned && y <= back.year(); y++ {
			known = known && !read[y].IsZero()
		}
		if known && gap > best.Months {
			best = Comeback{Last: last.first(), Back: back.first(), Months: gap, Minutes: since}
		}
	}
	return best, best.Months > 0
}

func (m monthNo) first() time.Time {
	return time.Date(m.year(), time.Month(m.month()), 1, 0, 0, 0, 0, time.UTC)
}

// longestRun is the longest run of days in a row in year, the later of a
// tie.
func longestRun(days map[fuzzy.Date]bool, year int) DayRun {
	var best, run DayRun
	for d := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC); d.Year() == year; d = d.AddDate(0, 0, 1) {
		day := fuzzy.DayOf(d)
		if !days[day] {
			run = DayRun{}
			continue
		}
		if run.Days == 0 {
			run.From = day
		}
		run.Days++
		run.To = day
		if run.Days >= best.Days {
			best = run
		}
	}
	return best
}

// Played reads the time spent on the video games in the user's library in
// a year, or ever (year 0), by today's date.
func (s *Store) Played(ctx context.Context, userID int64, year int, today time.Time) (Played, error) {
	out := Played{OnSteam: map[int]int{}}
	steam, err := s.steamHistory(ctx, userID, today.Location())
	if err != nil {
		return out, err
	}
	passes, err := s.playPasses(ctx, userID, steam.owned)
	if err != nil {
		return out, err
	}
	seen, err := s.gamesSeen(ctx, userID)
	if err != nil {
		return out, err
	}
	type game struct {
		id           int64
		title, cover string
	}
	games, err := queryList(ctx, s.q(ctx), func(r scanner) (game, error) {
		var g game
		return g, r.Scan(&g.id, &g.title, &g.cover)
	}, `SELECT e.id, `+shownTitle(ctx, "w")+`, coalesce(w.cover_path, '') FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND w.type = 'game' ORDER BY 2 COLLATE NOCASE, e.id`, userID)
	if err != nil {
		return out, err
	}
	untimed := map[int64]bool{}
	for _, e := range games {
		mine := passes[e.id]
		for m, n := range steam.months[e.id] {
			out.OnSteam[m.year()] += n
		}
		var g PlayedGame
		touched := false
		if year == 0 {
			g = playedEver(int(steam.totals[e.id]), mine)
			touched = len(mine)+len(seen[e.id]) > 0
		} else {
			g = playedIn(year, today.Year(), steam.months[e.id], mine, int(steam.totals[e.id]), !steam.read[year].IsZero())
			for _, d := range seen[e.id] {
				touched, g.Before = touched || d.Year() == year, g.Before || d.Year() < year
			}
		}
		for _, p := range mine {
			from, to := p.years(today.Year())
			if year != 0 && (from > year || to < year) {
				continue
			}
			touched = true
			out.Passes++
			if p.minutes > 0 {
				out.Timed++
			} else {
				untimed[e.id] = true
			}
		}
		if g.Minutes > 0 {
			g.EntryID, g.Title, g.CoverPath = e.id, e.title, e.cover
			out.Games = append(out.Games, g)
		}
		if g.Minutes > 0 || touched {
			out.Of++
		}
		if year == 0 {
			continue
		}
		c, ok := comeback(year, monthAt(today), steam.months[e.id], mine, seen[e.id], steam.owned[e.id], steam.read)
		if ok && (c.Months > out.Comeback.Months || c.Months == out.Comeback.Months && c.Minutes > out.Comeback.Minutes) {
			c.EntryID, c.Title, c.CoverPath = e.id, e.title, e.cover
			out.Comeback = c
		}
	}
	slices.SortStableFunc(out.Games, func(a, b PlayedGame) int { return cmp.Compare(b.Minutes, a.Minutes) })
	if year != 0 {
		out.Run = longestRun(steam.days, year)
	}
	if len(untimed) > 0 {
		onSteam, err := s.playedOnSteam(ctx, userID)
		if err != nil {
			return out, err
		}
		fill, err := s.toFill(ctx, userID, onSteam)
		if err != nil {
			return out, err
		}
		out.Fillable = slices.ContainsFunc(fill, func(g steamGame) bool { return untimed[g.id] })
	}
	return out, nil
}

// gamesSeen reads the dates the user's games were also played on, beside
// their playthroughs, by entry.
func (s *Store) gamesSeen(ctx context.Context, userID int64) (map[int64][]fuzzy.Date, error) {
	out := map[int64][]fuzzy.Date{}
	_, err := queryList(ctx, s.q(ctx), func(r scanner) (id int64, err error) {
		var d string
		err = r.Scan(&id, &d)
		out[id] = append(out[id], fuzzy.Date(d))
		return id, err
	}, `SELECT x.entry_id, x.date FROM (SELECT entry_id, date, deleted_at FROM activity UNION ALL SELECT entry_id, date, deleted_at FROM plays) x
		JOIN library_entries e ON e.id = x.entry_id AND e.deleted_at IS NULL JOIN works w ON w.id = e.work_id AND w.type = 'game'
		WHERE e.user_id = ? AND x.deleted_at IS NULL AND x.date IS NOT NULL`, userID)
	return out, err
}

// playPasses reads the user's playthroughs of games, by entry, latest
// first. One that names no service is Steam's when the game is in the
// user's Steam library and the platform isn't another one.
func (s *Store) playPasses(ctx context.Context, userID int64, owned map[int64]bool) (map[int64][]playPass, error) {
	list, err := queryList(ctx, s.q(ctx), func(r scanner) (playPass, error) {
		var p playPass
		var hours float64
		var started, finished string
		err := r.Scan(&p.id, &p.entry, &hours, &p.open, &p.repeat, &started, &finished, &p.platform, &p.service)
		p.minutes = int(math.Round(hours * 60))
		p.started, p.finished = fuzzy.Date(started), fuzzy.Date(finished)
		p.steam = owned[p.entry] && mayBeSteams(p.service, p.platform)
		return p, err
	}, `SELECT p.id, p.entry_id, coalesce(p.hours, 0), p.status = 'in_progress', p.is_repeat, coalesce(p.started, ''), coalesce(p.finished, ''),
			trim(coalesce(p.platform, '')), coalesce(p.service, '')
		FROM v_passes p JOIN works w ON w.id = p.work_id AND w.type = 'game' WHERE p.user_id = ?`+passOrder, userID)
	out := map[int64][]playPass{}
	for _, p := range list {
		out[p.entry] = append(out[p.entry], p)
	}
	return out, err
}
