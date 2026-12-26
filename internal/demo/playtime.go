package demo

import (
	"time"

	"github.com/mechie/butaca/internal/store"
)

// steamPlay syncs the Steam games as the last days left them: a sync
// before them, then one after each evening's play.
func (sd *seeder) steamPlay(games []store.SteamOwned) {
	ctx, s, u := sd.ctx, sd.s, sd.u
	type evening struct {
		app     int64
		days    int
		minutes int64
	}
	evenings := []evening{
		{3910003, 40, 35}, {3910003, 39, 75}, {3910003, 36, 20}, {3910003, 31, 60}, {3910003, 30, 15}, {3910003, 22, 110}, {3910003, 21, 90},
		{3910003, 9, 45}, {3910003, 8, 130}, {3910003, 5, 70}, {3910010, 15, 95}, {3910003, 2, 160},
		{3910001, 3, 160}, {3910004, 6, 130}, {3910007, 7, 40}, {3910016, 4, 185},
	}
	for _, g := range sd.playedGames() {
		for _, d := range g.days {
			evenings = append(evenings, evening{g.app, d.ago, int64(d.minutes)})
		}
	}
	totals := make([]store.SteamOwned, len(games))
	copy(totals, games)
	at := func(days int) time.Time { return sd.now.AddDate(0, 0, -days).Truncate(time.Minute) }
	for i := range totals {
		for _, e := range evenings {
			if totals[i].AppID == e.app {
				totals[i].Minutes -= e.minutes
				if totals[i].LastPlayed = at(recordedFrom + 1); totals[i].Minutes == 0 {
					totals[i].LastPlayed = time.Time{}
				}
			}
		}
	}
	sync := func(now time.Time) {
		sd.do("syncing Steam", func() error { return s.SaveSteamGames(ctx, u, totals, now) })
	}
	sync(at(recordedFrom))
	for days := recordedFrom - 1; days > 0; days-- {
		for i := range totals {
			for _, e := range evenings {
				if totals[i].AppID == e.app && days == e.days {
					totals[i].Minutes += e.minutes
					totals[i].LastPlayed = at(days)
				}
			}
		}
		if days > outageFrom || days < outageTo {
			sync(at(days).Add(2 * time.Hour))
		}
	}
	sync(sd.now)

	// Every year's is read, with play in it or not, so a game left alone for
	// some is known to have been.
	years := map[int][]store.SteamMonth{}
	for y := store.FirstSteamYear; y <= sd.now.Year(); y++ {
		years[y] = nil
	}
	for _, p := range []struct {
		app     int64
		back    int
		minutes int64
	}{
		{3910004, 1, 540}, {3910004, 2, 900}, {3910004, 9, 1310}, {3910004, 14, 2200}, {3910004, 15, 1650}, {3910004, 26, 420},
		{3910001, 15, 1340}, {3910001, 16, 1020}, {3910001, 31, 160},
		{3910007, 38, 120}, {3910007, 37, 60}, {3910007, 17, 80}, {3910016, 0, 185}, {3910016, 1, 1020},
		{3910017, 32, 640}, {3910017, 31, 410}, {3910017, 20, 520}, {3910017, 19, 380}, {3910018, 12, 300}, {3910018, 11, 460}, {3910019, 5, 330}, {3910019, 4, 210},
	} {
		m := sd.monthBack(p.back)
		n := int(p.minutes/75) + 1
		years[m.Year()] = append(years[m.Year()], store.SteamMonth{AppID: p.app, Month: m.Format("2006-01"), Minutes: p.minutes, Sessions: n, Windows: n})
	}
	for _, g := range sd.playedGames() {
		for m, minutes := range sd.replay(g) {
			at, _ := time.Parse("2006-01", m)
			n := int(minutes/75) + 1
			years[at.Year()] = append(years[at.Year()], store.SteamMonth{AppID: g.app, Month: m, Minutes: minutes, Sessions: n, Windows: n})
		}
	}
	for y, months := range years {
		sd.do("reading Steam's Replay", func() error { return s.SaveSteamYear(ctx, u, demoSteamID, y, months, sd.now) })
	}
}
