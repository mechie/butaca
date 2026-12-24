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

// appMonth is a Steam game in a month.
type appMonth struct {
	app   int64
	month monthNo
}

// monthPlay is play Replay or a sync saw of a game in a month. skipped:
// the user left it out.
type monthPlay struct {
	appMonth
	minutes int64
	skipped bool
}

// playByMonth is the minutes played of each Steam game by month. Replay's
// months and the growth syncs saw are the same play seen twice, so they're
// never added: Replay's stands for a month that was over when its year was
// last read (read), and for any other the larger, each having seen only a
// part. What was skipped is in both, and is left out.
func playByMonth(replay, seen []monthPlay, read map[int]time.Time) map[appMonth]int64 {
	out, grew, skipped := map[appMonth]int64{}, map[appMonth]int64{}, map[appMonth]int64{}
	for _, p := range replay {
		out[p.appMonth] += p.minutes
	}
	for _, p := range seen {
		grew[p.appMonth] += p.minutes
		if p.skipped {
			skipped[p.appMonth] += p.minutes
		}
	}
	for k, n := range grew {
		if read[k.month.year()].Before(k.month.over()) {
			out[k] = max(out[k], n)
		}
		out[k] -= skipped[k]
	}
	for k, n := range out {
		if n <= 0 {
			delete(out, k)
		}
	}
	return out
}

// steamHistory is what's known of a user's play on Steam, by the entry
// that tracks the game.
type steamHistory struct {
	months map[int64]map[monthNo]int64 // minutes
	totals map[int64]int64             // lifetime minutes, less what was skipped
	owned  map[int64]bool              // entries of games in their Steam library
	days   map[fuzzy.Date]bool         // days with play, as syncs saw it
	read   map[int]time.Time           // when a year's Replay was last read
}

// steamHistory reads the play of the user's Steam account; loc is where a
// day starts.
func (s *Store) steamHistory(ctx context.Context, userID int64, loc *time.Location) (steamHistory, error) {
	h := steamHistory{months: map[int64]map[monthNo]int64{}, owned: map[int64]bool{}, days: map[fuzzy.Date]bool{}, read: map[int]time.Time{}}
	q := s.q(ctx)
	links, err := loadSteamLinks(ctx, q, userID)
	if err != nil {
		return h, err
	}
	type app struct{ id, igdb int64 }
	apps, err := queryList(ctx, q, func(r scanner) (app, error) {
		var a app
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
	replay, err := queryList(ctx, q, func(r scanner) (monthPlay, error) {
		var p monthPlay
		var month string
		err := r.Scan(&p.app, &month, &p.minutes)
		d := fuzzy.Date(month)
		p.month = monthIn(d.Year(), d.Month())
		return p, err
	}, `SELECT m.app_id, m.month, m.minutes FROM steam_months m JOIN users u ON u.id = m.user_id AND u.steam_id = m.steam_id
		WHERE m.user_id = ?`, userID)
	if err != nil {
		return h, err
	}
	seen, err := queryList(ctx, q, func(r scanner) (monthPlay, error) {
		var p monthPlay
		var since, played string
		err := r.Scan(&p.app, &p.minutes, &p.skipped, &since, &played)
		at := parseTS(played)
		if entries[p.app] != 0 && !p.skipped && !at.IsZero() {
			h.days[fuzzy.DayOf(at.In(loc))] = true
		}
		if at.IsZero() {
			at = parseTS(since)
		}
		p.month = monthAt(at.In(loc))
		return p, err
	}, `SELECT p.app_id, p.minutes, p.state = '`+playSkipped+`', p.since, coalesce(p.played_at, '')
		FROM steam_playtime p JOIN users u ON u.id = p.user_id AND u.steam_id = p.steam_id WHERE p.user_id = ?`, userID)
	if err != nil {
		return h, err
	}
	for k, n := range playByMonth(replay, seen, h.read) {
		e := entries[k.app]
		if e == 0 {
			continue
		}
		if h.months[e] == nil {
			h.months[e] = map[monthNo]int64{}
		}
		h.months[e][k.month] += n
	}
	return h, nil
}
