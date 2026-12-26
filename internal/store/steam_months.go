package store

import (
	"context"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// monthNo is a month as a number, January of year 0 being 0.
type monthNo int

func monthIn(year, month int) monthNo { return monthNo(year*12 + month - 1) }

func monthAt(t time.Time) monthNo { return monthIn(t.Year(), int(t.Month())) }

func (m monthNo) year() int  { return int(m) / 12 }
func (m monthNo) month() int { return int(m)%12 + 1 }

// over is when the month has ended.
func (m monthNo) over() time.Time {
	return time.Date(m.year(), time.Month(m.month()+1), 1, 0, 0, 0, 0, time.UTC)
}

// steamHistory is what's known of a user's play on Steam, by the entry
// that tracks the game.
type steamHistory struct {
	months map[int64]map[monthNo]int // minutes
	totals map[int64]int64           // lifetime minutes, less what was skipped
	owned  map[int64]bool            // entries of games in their Steam library
	days   map[fuzzy.Date]bool       // days with play, as syncs saw it
	read   map[int]time.Time         // when a year's Replay was last read
}

// steamHistory reads the play of the user's Steam account; loc is where a
// day starts.
func (s *Store) steamHistory(ctx context.Context, userID int64, loc *time.Location) (steamHistory, error) {
	h := steamHistory{months: map[int64]map[monthNo]int{}, owned: map[int64]bool{}, days: map[fuzzy.Date]bool{}, read: map[int]time.Time{}}
	q := s.q(ctx)
	links, err := loadSteamLinks(ctx, q, userID)
	if err != nil {
		return h, err
	}
	type game struct{ id, igdb int64 }
	apps, err := queryList(ctx, q, func(r scanner) (game, error) {
		var a game
		return a, r.Scan(&a.id, &a.igdb)
	}, `SELECT app_id, coalesce(igdb_id, 0) FROM steam_games WHERE user_id = ?`, userID)
	if err != nil {
		return h, err
	}
	entries := map[int64]int64{}
	for _, a := range apps {
		if e := links.entry(a.id, a.igdb); e != 0 {
			entries[a.id], h.owned[e] = e, true
		}
	}
	if h.totals, err = s.steamTotals(ctx, q, userID); err != nil {
		return h, err
	}
	type year struct {
		n    int
		read string
	}
	years, err := queryList(ctx, q, func(r scanner) (year, error) {
		var y year
		return y, r.Scan(&y.n, &y.read)
	}, `SELECT y.year, y.read_at FROM steam_years y JOIN users u ON u.id = y.user_id AND u.steam_id = y.steam_id
		WHERE y.user_id = ? AND y.read_at IS NOT NULL`, userID)
	if err != nil {
		return h, err
	}
	for _, y := range years {
		h.read[y.n] = parseTS(y.read)
	}
	type app struct {
		replay []SteamMonth
		seen   []PlayStretch
	}
	played := map[int64]app{}
	if _, err := queryList(ctx, q, func(r scanner) (m SteamMonth, err error) {
		err = r.Scan(&m.AppID, &m.Month, &m.Minutes)
		a := played[m.AppID]
		a.replay = append(a.replay, m)
		played[m.AppID] = a
		return m, err
	}, `SELECT m.app_id, m.month, m.minutes FROM steam_months m JOIN users u ON u.id = m.user_id AND u.steam_id = m.steam_id
		WHERE m.user_id = ?`, userID); err != nil {
		return h, err
	}
	if _, err := queryList(ctx, q, func(r scanner) (p PlayStretch, err error) {
		var since, seen, at string
		err = r.Scan(&p.AppID, &p.Minutes, &p.Skipped, &since, &seen, &at)
		p.Since, p.Seen, p.Played = parseTS(since), parseTS(seen), parseTS(at)
		if entries[p.AppID] != 0 && !p.Skipped && !p.Played.IsZero() {
			h.days[fuzzy.DayOf(p.Played.In(loc))] = true
		}
		a := played[p.AppID]
		a.seen = append(a.seen, p)
		played[p.AppID] = a
		return p, err
	}, `SELECT p.app_id, p.minutes, p.state = '`+playSkipped+`', p.since, p.seen_at, coalesce(p.played_at, '')
		FROM steam_playtime p JOIN users u ON u.id = p.user_id AND u.steam_id = p.steam_id WHERE p.user_id = ?`, userID); err != nil {
		return h, err
	}
	for id, a := range played {
		e := entries[id]
		if e == 0 {
			continue
		}
		if h.months[e] == nil {
			h.months[e] = map[monthNo]int{}
		}
		for _, m := range mergeMonths(a.replay, a.seen, h.read, loc) {
			h.months[e][monthAt(m.Month)] += int(m.Minutes)
		}
	}
	return h, nil
}
