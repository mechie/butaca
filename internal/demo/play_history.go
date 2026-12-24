package demo

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/store"
)

// demoPlayed is a game kept for its play history: one session, years of
// it, or something between.
type demoPlayed struct {
	app              int64
	title, summary   string
	released         string
	days             []demoDay
	months           []demoMonth
	before           int64        // minutes Steam's months don't have
	passes           []demoPassed // none: one in progress since its first play
	score            int          // of the one in progress
	firstUnlock, got int          // achievements: days ago, and how many, 50 days apart
}

// demoDay is an evening's play, by how many days ago; demoMonth a
// month's, by how many months ago.
type (
	demoDay   struct{ ago, minutes int }
	demoMonth struct{ back, minutes int }
)

// demoPassed is a finished playthrough from one month to another, by how
// many months ago, or in a year.
type demoPassed struct {
	from, to int
	year     fuzzy.Date
	score    int
	hours    float64
}

const (
	recordedFrom = 44 // days ago: the demo's first sync
	// The syncs missed when the demo's server was off, in days ago.
	outageFrom, outageTo = 23, 20
)

func (sd *seeder) playedGames() []demoPlayed {
	// Nearly every month since Steam's first Replay, and most days lately.
	// The same numbers every time.
	rnd := rand.New(rand.NewPCG(7, 7)) // #nosec G404 -- demo data
	dense := demoPlayed{app: 3909004, title: "Midnight Freight", released: "2021-09-14", score: 10, firstUnlock: 560, got: 12,
		summary: "Haul cargo through a country that only exists after dark."}
	first := (sd.now.Year()-store.FirstSteamYear)*12 + int(sd.now.Month()) - 1
	for back := first; back > 1; back-- {
		if back%17 != 5 {
			dense.months = append(dense.months, demoMonth{back, 360 + rnd.IntN(1500)})
		}
	}
	dense.months = append(dense.months, demoMonth{first - 19, 3720})
	for ago := recordedFrom - 1; ago > 0; ago-- {
		if (ago < outageTo-1 || ago > outageFrom) && rnd.IntN(4) > 0 {
			dense.days = append(dense.days, demoDay{ago, 25 + 5*rnd.IntN(34)})
		}
	}
	return []demoPlayed{
		{app: 3909001, title: "Paper Submarine", released: string(sd.date(0, 80)), firstUnlock: 3, got: 1,
			summary: "Fold it, launch it, and hope the bath isn't too deep.",
			days:    []demoDay{{3, 55}}},
		{app: 3909002, title: "Moth Courier", released: string(sd.date(0, 40)),
			summary: "Deliver letters by lamplight, without touching the lamps.",
			days:    []demoDay{{5, 40}, {2, 135}}},
		{app: 3909003, title: "Tin Orchard", released: "2021-03-08", firstUnlock: 600, got: 1,
			summary: "Grow machines that grow fruit.",
			months:  []demoMonth{{20, 740}}, passes: []demoPassed{{from: 20, to: 20, score: 8, hours: 12.33}}},
		dense,
		{app: 3909005, title: "Static Kingdom", released: "2023-01-18",
			summary: "Rule what's left of a realm made of old television signals.",
			months:  []demoMonth{{30, 60}, {29, 12000}, {28, 60}, {25, 65}, {21, 120}, {16, 60}, {4, 35}},
			passes:  []demoPassed{{from: 30, to: 29, score: 9, hours: 201}}},
		{app: 3909006, title: "Salt Road", released: "2016-06-15", before: 340 * 60,
			summary: "Lead a caravan across the flats, season after season.",
			months:  []demoMonth{{54, 1440}, {53, 1860}, {52, 360}, {33, 1140}, {32, 1320}, {15, 35}, {4, 720}, {3, 1620}, {2, 480}},
			passes: []demoPassed{{year: "2017", score: 8, hours: 340}, {from: 54, to: 52, score: 9, hours: 61},
				{from: 33, to: 32, score: 8, hours: 41}, {from: 4, to: 2, score: 9, hours: 47}}},
	}
}

// monthBack is the start of the month n months before now's.
func (sd *seeder) monthBack(n int) time.Time {
	return time.Date(sd.now.Year(), sd.now.Month()-time.Month(n), 1, 0, 0, 0, 0, time.UTC)
}

// replay is what Steam's Replay says of the game, in minutes by month:
// nothing of one only played since the syncs began.
func (sd *seeder) replay(g demoPlayed) map[string]int64 {
	out := map[string]int64{}
	if len(g.months) == 0 {
		return out
	}
	for _, m := range g.months {
		out[sd.monthBack(m.back).Format("2006-01")] = int64(m.minutes)
	}
	for _, d := range g.days {
		out[sd.now.AddDate(0, 0, -d.ago).UTC().Format("2006-01")] += int64(d.minutes)
	}
	return out
}

// owned is the game in the user's Steam library.
func (sd *seeder) owned(g demoPlayed) store.SteamOwned {
	o := store.SteamOwned{AppID: g.app, Name: g.title, Minutes: g.before}
	if months := sd.replay(g); len(months) > 0 {
		for _, minutes := range months {
			o.Minutes += minutes
		}
		o.LastPlayed = sd.monthBack(g.months[len(g.months)-1].back)
		return o
	}
	for _, d := range g.days {
		o.Minutes += int64(d.minutes)
	}
	return o
}

func (sd *seeder) playHistories() {
	for _, g := range sd.playedGames() {
		id, _ := sd.catalog(igdbGame{ID: g.app + 6000000, Name: g.title, Released: g.released, Steam: g.app,
			Platforms: [][2]string{{"PC (Microsoft Windows)", "PC"}}, Summary: g.summary}.work(), false)
		for _, p := range g.passes {
			in := store.PassInput{Status: "done", Started: p.year, Finished: p.year, Score: p.score, Hours: p.hours, Service: store.ServiceSteam, Platform: store.SteamPlatform}
			if p.year == "" {
				in.Started, in.Finished = fuzzy.MonthOf(sd.monthBack(p.from)), fuzzy.MonthOf(sd.monthBack(p.to))
			}
			sd.pass(id, in)
		}
		if len(g.passes) == 0 {
			in := store.PassInput{Status: "in_progress", Score: g.score, Service: store.ServiceSteam, Platform: store.SteamPlatform}
			if len(g.months) > 0 {
				in.Started = fuzzy.MonthOf(sd.monthBack(g.months[0].back))
			} else {
				in.Started = sd.day(g.days[0].ago)
			}
			sd.pass(id, in)
		}
	}
}

// steamAchievements are those of all the demo's Steam games in the
// library: demoAchievements' and some of these games'.
func (sd *seeder) steamAchievements() map[int64][]demoAchievement {
	all := maps.Clone(demoAchievements())
	for _, g := range sd.playedGames() {
		if g.got == 0 {
			continue
		}
		var list []demoAchievement
		for i := range g.got + 4 {
			a := demoAchievement{name: fmt.Sprintf("Chapter %d", i+1), desc: fmt.Sprintf("Reach chapter %d.", i+1), rarity: 90 - 5*float64(i)}
			if i < g.got {
				a.ago = max(1, g.firstUnlock-50*i)
			}
			list = append(list, a)
		}
		all[g.app] = list
	}
	return all
}
