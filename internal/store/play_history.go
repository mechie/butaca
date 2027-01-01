package store

import (
	"cmp"
	"context"
	"maps"
	"math"
	"slices"
	"time"
)

// PlayStretch is how much a Steam game's total grew between two syncs.
type PlayStretch struct {
	AppID, Minutes int64
	Since, Seen    time.Time // the two syncs
	Played         time.Time // when it was last played, as of Seen; zero: Steam didn't say
	Skipped        bool      // the user left it out
}

// At is the moment that stands for the stretch.
func (p PlayStretch) At() time.Time {
	if p.Played.IsZero() {
		return p.Since
	}
	return p.Played
}

// after is how much of the stretch may have been played after a moment.
func (p PlayStretch) after(t time.Time) int64 {
	switch {
	case !p.Played.IsZero() && !p.Played.After(t):
		return 0
	case !p.Since.Before(t):
		return p.Minutes
	}
	return min(p.Minutes, max(0, int64(math.Ceil(p.Seen.Sub(t).Minutes()))))
}

// PlayRecord is what Steam says of a game's play, of all the apps the
// entry stands for: Stretches and Replay tell the same play twice.
type PlayRecord struct {
	Total     int64         // Steam's, in minutes, less what was skipped
	Stretches []PlayStretch // oldest first
	Replay    []SteamMonth  // oldest first
	// ReplayRead is when each year's Replay was last read, of those that were.
	ReplayRead map[int]time.Time
	// RecordedFrom is when the game's play was surely being recorded: the
	// account's first stretch of any game, or since old play of this one
	// last turned up. Zero: none yet.
	RecordedFrom time.Time
	Unlocks      []time.Time // the achievements', oldest first
}

// PlayRecord returns the play the user's current Steam account has in one
// of their entries.
func (s *Store) PlayRecord(ctx context.Context, userID, entryID int64) (PlayRecord, error) {
	rec := PlayRecord{ReplayRead: map[int]time.Time{}}
	q := s.q(ctx)
	type game struct {
		app, igdb  int64
		unrecorded time.Time
	}
	games, err := queryList(ctx, q, func(r scanner) (g game, err error) {
		var at string
		err = r.Scan(&g.app, &g.igdb, &at)
		g.unrecorded = parseTS(at)
		return g, err
	}, `SELECT app_id, coalesce(igdb_id, 0), coalesce(unrecorded_at, '') FROM steam_games WHERE user_id = ?`, userID)
	if err != nil || len(games) == 0 {
		return rec, err
	}
	links, err := loadSteamLinks(ctx, q, userID)
	if err != nil {
		return rec, err
	}
	apps := map[int64]bool{}
	for _, g := range games {
		if links.entry(g.app, g.igdb) == entryID {
			apps[g.app] = true
		}
	}
	if len(apps) == 0 {
		return rec, nil
	}
	totals, err := s.steamTotals(ctx, q, userID)
	if err != nil {
		return rec, err
	}
	rec.Total = totals[entryID]

	const account = ` JOIN users u ON u.id = x.user_id AND u.steam_id = x.steam_id WHERE x.user_id = ?`
	for app := range apps {
		stretches, err := queryList(ctx, q, func(r scanner) (PlayStretch, error) {
			p := PlayStretch{AppID: app}
			var since, seen, played string
			err := r.Scan(&p.Minutes, &since, &seen, &played, &p.Skipped)
			p.Since, p.Seen, p.Played = parseTS(since), parseTS(seen), parseTS(played)
			return p, err
		}, `SELECT x.minutes, x.since, x.seen_at, coalesce(x.played_at, ''), x.state = '`+playSkipped+`' FROM steam_playtime x`+account+` AND x.app_id = ?`, userID, app)
		if err != nil {
			return rec, err
		}
		rec.Stretches = append(rec.Stretches, stretches...)
		months, err := queryList(ctx, q, func(r scanner) (SteamMonth, error) {
			m := SteamMonth{AppID: app}
			return m, r.Scan(&m.Month, &m.Minutes, &m.Sessions)
		}, `SELECT x.month, x.minutes, x.sessions FROM steam_months x`+account+` AND x.app_id = ?`, userID, app)
		if err != nil {
			return rec, err
		}
		rec.Replay = append(rec.Replay, months...)
	}
	slices.SortFunc(rec.Stretches, func(a, b PlayStretch) int { return a.Seen.Compare(b.Seen) })
	slices.SortFunc(rec.Replay, func(a, b SteamMonth) int { return cmp.Compare(a.Month, b.Month) })

	type read struct {
		year int
		at   string
	}
	years, err := queryList(ctx, q, func(r scanner) (y read, err error) { return y, r.Scan(&y.year, &y.at) },
		`SELECT x.year, x.read_at FROM steam_years x`+account+` AND x.read_at IS NOT NULL`, userID)
	if err != nil {
		return rec, err
	}
	for _, y := range years {
		rec.ReplayRead[y.year] = parseTS(y.at)
	}
	var from string
	if err := q.QueryRowContext(ctx, `SELECT coalesce(min(x.since), '') FROM steam_playtime x`+account, userID).Scan(&from); err != nil {
		return rec, err
	}
	rec.RecordedFrom = parseTS(from)
	for _, g := range games {
		// With no stretch yet, it can be from before this account.
		if apps[g.app] && from != "" && g.unrecorded.After(rec.RecordedFrom) {
			rec.RecordedFrom = g.unrecorded
		}
	}

	progress, err := s.EntryProgress(ctx, userID, entryID)
	if err != nil {
		return rec, err
	}
	unlocks, err := queryList(ctx, q, scanOne[string], `SELECT unlocked_at FROM steam_unlocks
		WHERE user_id = ? AND app_id = ? AND unlocked_at IS NOT NULL ORDER BY unlocked_at`, userID, progress.AppID)
	for _, at := range unlocks {
		rec.Unlocks = append(rec.Unlocks, parseTS(at))
	}
	return rec, err
}

// PlayedMonth is a month's play. Sessions is 0 where they aren't known.
type PlayedMonth struct {
	Month    time.Time // its start
	Minutes  int64
	Sessions int
}

func monthOf(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
}

// Months is the record month by month, oldest first, no play counted
// twice (decision "Play history"); loc is where a month starts.
func (rec PlayRecord) Months(loc *time.Location) []PlayedMonth {
	type app struct {
		replay    []SteamMonth
		stretches []PlayStretch
	}
	apps := map[int64]app{}
	for _, m := range rec.Replay {
		a := apps[m.AppID]
		a.replay = append(a.replay, m)
		apps[m.AppID] = a
	}
	for _, p := range rec.Stretches {
		a := apps[p.AppID]
		a.stretches = append(a.stretches, p)
		apps[p.AppID] = a
	}
	sum := map[time.Time]PlayedMonth{}
	unsure := map[time.Time]bool{}
	for _, a := range apps {
		for _, m := range mergeMonths(a.replay, a.stretches, rec.ReplayRead, loc) {
			t := sum[m.Month]
			unsure[m.Month] = unsure[m.Month] || m.Sessions == 0
			t.Month, t.Minutes, t.Sessions = m.Month, t.Minutes+m.Minutes, t.Sessions+m.Sessions
			if unsure[m.Month] {
				t.Sessions = 0
			}
			sum[m.Month] = t
		}
	}
	return slices.SortedFunc(maps.Values(sum), func(a, b PlayedMonth) int { return a.Month.Compare(b.Month) })
}

// mergeMonths decides what one app was played each month, from what
// Replay says and what syncs saw. A month that was over when its year's
// Replay was read is Replay's, if the app is in that Replay at all. Any
// other, and a December whose year may still settle, is what syncs saw, or
// what Replay had plus what they saw since it was read, whichever is more:
// each may miss the start of the other. Play
// seen between syncs months apart is the last month's, less what Replay
// has of it in the ones before.
func mergeMonths(replay []SteamMonth, stretches []PlayStretch, read map[int]time.Time, loc *time.Location) []PlayedMonth {
	type month struct {
		replay, seen, after, skipped int64
		spare                        int64 // Replay's, not yet matched to what syncs saw
		sessions                     int
	}
	months := map[time.Time]*month{}
	at := func(t time.Time) *month {
		if months[t] == nil {
			months[t] = &month{}
		}
		return months[t]
	}
	inReplay := map[int]bool{}
	for _, m := range replay {
		start, err := time.ParseInLocation("2006-01", m.Month, loc)
		if err != nil {
			continue
		}
		inReplay[start.Year()] = true
		x := at(start)
		x.replay, x.spare, x.sessions = x.replay+m.Minutes, x.spare+m.Minutes, x.sessions+m.Sessions
	}
	settled := func(start time.Time) bool {
		r := read[start.Year()]
		return inReplay[start.Year()] && !r.Before(start.AddDate(0, 1, 0)) && (start.Month() != time.December || yearSettled(start.Year(), r, loc))
	}
	// Replay's months, the last first.
	told := slices.SortedFunc(maps.Keys(months), func(a, b time.Time) int { return b.Compare(a) })
	take := func(p PlayStretch, start time.Time, minutes int64) {
		x := at(start)
		x.spare = max(0, x.spare-minutes)
		if p.Skipped {
			x.skipped += minutes
		}
	}
	add := func(p PlayStretch, start time.Time, minutes int64) {
		take(p, start, minutes)
		x := at(start)
		x.seen += minutes
		if r, ok := read[start.Year()]; ok {
			x.after += min(minutes, p.after(r))
		}
	}
	var across []PlayStretch
	for _, p := range stretches {
		if start := monthOf(p.At().In(loc)); p.Since.Before(start) {
			across = append(across, p)
		} else {
			add(p, start, p.Minutes)
		}
	}
	slices.SortFunc(across, func(a, b PlayStretch) int { return a.Since.Compare(b.Since) })
	for _, p := range across {
		first, last, left := monthOf(p.Since.In(loc)), monthOf(p.At().In(loc)), p.Minutes
		for _, start := range told {
			r, whole := read[start.Year()]
			if start.Before(last) && !start.Before(first) && (!whole || p.Since.Before(r)) {
				part := min(left, months[start].spare)
				take(p, start, part)
				left -= part
			}
		}
		add(p, last, left)
	}
	var out []PlayedMonth
	for start, x := range months {
		m := PlayedMonth{Month: start, Minutes: x.replay}
		if !settled(start) {
			m.Minutes = max(x.seen, x.replay+x.after)
		}
		if m.Minutes == x.replay {
			m.Sessions = x.sessions
		}
		if m.Minutes -= x.skipped; m.Minutes > 0 {
			out = append(out, m)
		}
	}
	return out
}

// yearSettled says whether a year's Replay, read then, had all of it.
func yearSettled(year int, read time.Time, loc *time.Location) bool {
	return !read.Before(time.Date(year+1, time.January, 1, 0, 0, 0, 0, loc).Add(steamYearSettles))
}

// Complete says whether every month since Steam's first Replay is known
// up to now, so that what the months leave of the total was played before.
func (rec PlayRecord) Complete(now time.Time) bool {
	for y := FirstSteamYear; y <= now.Year(); y++ {
		if !rec.covers(y, now.Location()) {
			return false
		}
	}
	return true
}

// Knows says whether any play in a year would be on record as that year's:
// a stretch that takes in some of it may have been then.
func (rec PlayRecord) Knows(year int, loc *time.Location) bool {
	start, end := time.Date(year, time.January, 1, 0, 0, 0, 0, loc), time.Date(year+1, time.January, 1, 0, 0, 0, 0, loc)
	return yearSettled(year, rec.ReplayRead[year], loc) || rec.covers(year, loc) && !slices.ContainsFunc(rec.Stretches, func(p PlayStretch) bool {
		last := p.Played
		if last.IsZero() {
			last = p.Seen
		}
		return p.Since.Before(end) && !last.Before(start)
	})
}

// covers says whether any play in a year would be on record. A Replay
// comes out in mid December, without the year's last days: until it's read
// again once the year has settled, only syncs know those.
func (rec PlayRecord) covers(year int, loc *time.Location) bool {
	read, ok := rec.ReplayRead[year]
	from := time.January
	if ok {
		from = time.December
	}
	return yearSettled(year, read, loc) ||
		!rec.RecordedFrom.IsZero() && !rec.RecordedFrom.After(time.Date(year, from, 1, 0, 0, 0, 0, loc))
}
