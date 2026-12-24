package demo

import (
	"time"

	"github.com/mechie/butaca/internal/store"
)

// steamPlay syncs the Steam games as the last days left them: a sync
// before them, then one after each evening's play.
func (sd *seeder) steamPlay(games []store.SteamOwned) {
	ctx, s, u := sd.ctx, sd.s, sd.u
	evenings := []struct {
		app     int64
		days    int
		minutes int64
	}{
		{3910003, 9, 45}, {3910003, 8, 130}, {3910003, 5, 70}, {3910010, 15, 95}, {3910003, 2, 160},
		{3910001, 3, 160}, {3910004, 6, 130}, {3910007, 7, 40}, {3910016, 4, 185},
	}
	totals := make([]store.SteamOwned, len(games))
	copy(totals, games)
	at := func(days int) time.Time { return sd.now.AddDate(0, 0, -days).Truncate(time.Minute) }
	const before = 20 // days ago
	for i := range totals {
		for _, e := range evenings {
			if totals[i].AppID == e.app {
				totals[i].Minutes -= e.minutes
				totals[i].LastPlayed = at(before + 1)
			}
		}
	}
	sync := func(now time.Time) {
		sd.do("syncing Steam", func() error { return s.SaveSteamGames(ctx, u, totals, now) })
	}
	sync(at(before))
	for days := before - 1; days > 0; days-- {
		for i := range totals {
			for _, e := range evenings {
				if totals[i].AppID == e.app && days == e.days {
					totals[i].Minutes += e.minutes
					totals[i].LastPlayed = at(days)
				}
			}
		}
		sync(at(days).Add(2 * time.Hour))
	}
	sync(sd.now)

	month := func(back int) time.Time {
		return time.Date(sd.now.Year(), sd.now.Month()-time.Month(back), 1, 0, 0, 0, 0, time.UTC)
	}
	years := map[int][]store.SteamMonth{}
	for _, p := range []struct {
		app     int64
		back    int
		minutes int64
	}{
		{3910004, 1, 540}, {3910004, 2, 900}, {3910004, 9, 1310}, {3910004, 14, 2200}, {3910004, 15, 1650}, {3910004, 26, 420},
		{3910001, 15, 1340}, {3910001, 16, 1180}, {3910003, 0, 405}, {3910003, 1, 405},
		{3910017, 32, 640}, {3910017, 31, 410}, {3910017, 20, 520}, {3910017, 19, 380}, {3910018, 12, 300}, {3910018, 11, 460},
	} {
		m := month(p.back)
		n := int(p.minutes/75) + 1
		years[m.Year()] = append(years[m.Year()], store.SteamMonth{AppID: p.app, Month: m.Format("2006-01"), Minutes: p.minutes, Sessions: n, Windows: n})
	}
	for y, months := range years {
		sd.do("reading Steam's Replay", func() error { return s.SaveSteamYear(ctx, u, demoSteamID, y, months, sd.now) })
	}
}
