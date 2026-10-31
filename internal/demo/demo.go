// Package demo fills a library with invented sample data, for trying the
// app locally (make demo) and for the browser tests' tour of every page
// (make qa). Every title, person and place is made up.
package demo

import (
	"context"
	"fmt"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/store"
)

// Seed adds the sample library to userID's. Dates are relative to now, so
// the data looks recent whenever it runs: the same now gives the same
// library. With coversDir (the app's covers folder) it also writes
// stand-in covers there for some works (covers.go); "" skips them. It
// expects an empty library; run twice, it adds everything twice.
func Seed(ctx context.Context, s *store.Store, userID int64, now time.Time, coversDir string) error {
	sd := &seeder{ctx: ctx, s: s, u: userID, now: now, entries: map[string]int64{}}
	sd.run()
	if coversDir != "" {
		sd.covers(coversDir)
	}
	return sd.err
}

// covers gives the works in demoCovers their stand-ins.
func (sd *seeder) covers(dir string) {
	for title, shape := range demoCovers {
		id, ok := sd.entries[title]
		if !ok {
			sd.err = fmt.Errorf("a stand-in cover for %q, which isn't in the library", title)
		}
		sd.do("cover for "+title, func() error {
			e, err := sd.s.Entry(sd.ctx, sd.u, id)
			if err != nil {
				return err
			}
			name, err := writeCover(dir, title, shape)
			if err != nil {
				return err
			}
			_, err = sd.s.SetCover(sd.ctx, e.Work.ID, name)
			return err
		})
	}
}

// seeder keeps the first error and skips every call after it, so run
// reads as a list of what gets added.
type seeder struct {
	ctx context.Context
	s   *store.Store
	u   int64
	now time.Time
	err error
	// entries maps each title added to its entry, for the covers.
	entries map[string]int64
}

// day is the date n days before now; month and year are the month or year
// of that date, for fuzzy dates.
func (sd *seeder) day(n int) fuzzy.Date   { return fuzzy.DayOf(sd.now.AddDate(0, 0, -n)) }
func (sd *seeder) month(n int) fuzzy.Date { return fuzzy.MonthOf(sd.now.AddDate(0, 0, -n)) }
func (sd *seeder) year(n int) fuzzy.Date {
	return fuzzy.Date(fmt.Sprint(sd.now.AddDate(0, 0, -n).Year()))
}

// released is a release year, yearsAgo before now's year.
func (sd *seeder) released(yearsAgo int) fuzzy.Date {
	return fuzzy.Date(fmt.Sprint(sd.now.Year() - yearsAgo))
}

func (sd *seeder) add(typ, title string, rel fuzzy.Date, seasons int, backlog bool) int64 {
	if sd.err != nil {
		return 0
	}
	var id int64
	id, sd.err = sd.s.AddEntry(sd.ctx, sd.u, store.NewEntry{Type: typ, Title: title, ReleaseDate: rel, Seasons: seasons, Backlog: backlog})
	if sd.err != nil {
		sd.err = fmt.Errorf("adding %q: %w", title, sd.err)
	}
	sd.entries[title] = id
	return id
}

func (sd *seeder) pass(entryID int64, in store.PassInput) {
	if sd.err != nil {
		return
	}
	if _, err := sd.s.AddPass(sd.ctx, sd.u, entryID, in); err != nil {
		sd.err = fmt.Errorf("adding a pass to entry %d: %w", entryID, err)
	}
}

// done adds a finished pass started and finished on the same day.
func (sd *seeder) done(entryID int64, daysAgo, score int) {
	sd.pass(entryID, store.PassInput{Status: "done", Started: sd.day(daysAgo), Finished: sd.day(daysAgo), Score: score})
}

func (sd *seeder) seasons(entryID int64) []store.Work {
	if sd.err != nil {
		return nil
	}
	e, err := sd.s.Entry(sd.ctx, sd.u, entryID)
	sd.err = err
	return e.Seasons
}

// do runs one more store call under the same error rule.
func (sd *seeder) do(what string, f func() error) {
	if sd.err != nil {
		return
	}
	if err := f(); err != nil {
		sd.err = fmt.Errorf("%s: %w", what, err)
	}
}

func (sd *seeder) run() {
	ctx, s, u := sd.ctx, sd.s, sd.u

	// Movies over the last two years; a few without a score, for /rate.
	movies := []struct {
		title    string
		released int // years before now
		daysAgo  int
		score    int
	}{
		{"The Lighthouse Keeper", 7, 650, 8},
		{"Paper Moons", 2, 610, 6},
		{"Salt and Static", 3, 560, 9},
		{"A Quiet Orbit", 4, 500, 7},
		{"Borrowed Summers", 1, 440, 0},
		{"The Glass Orchard", 5, 360, 10},
		{"Midnight Tram", 2, 300, 7},
		{"Harbour Lights", 1, 255, 0},
		{"Atlas of Rain", 0, 130, 9},
		{"The Last Projectionist", 6, 50, 8},
		{"Second Breakfast Club", 0, 6, 4},
	}
	for _, m := range movies {
		id := sd.add("movie", m.title, sd.released(m.released), 0, false)
		sd.done(id, m.daysAgo, m.score)
	}
	// A rewatch whose first watch is recorded: the second pass isn't
	// flagged, the earlier pass already makes it a repeat.
	velvet := sd.add("movie", "Velvet Tide", sd.released(11), 0, false)
	sd.done(velvet, 570, 8)
	sd.done(velvet, 100, 9)
	// A rewatch of something first seen before Butaca: flagged.
	small := sd.add("movie", "Small Hours", sd.released(8), 0, false)
	sd.pass(small, store.PassInput{Status: "done", Started: sd.day(200), Finished: sd.day(200), Score: 6, IsRepeat: true})

	// Shows: one with a season still airing, one paused, one given up.
	ferry := sd.add("show", "Night Ferry", sd.released(6), 3, false)
	if ss := sd.seasons(ferry); len(ss) == 3 {
		sd.pass(ferry, store.PassInput{SeasonID: ss[0].ID, Status: "done", Started: sd.day(420), Finished: sd.day(400), Score: 8})
		sd.pass(ferry, store.PassInput{SeasonID: ss[1].ID, Status: "done", Started: sd.day(399), Finished: sd.day(375), Score: 9})
		sd.pass(ferry, store.PassInput{SeasonID: ss[2].ID, Status: "in_progress", Ongoing: true, Started: sd.day(30), Progress: "E4"})
	}
	kitchen := sd.add("show", "The Borrowed Kitchen", sd.released(3), 2, false)
	if ss := sd.seasons(kitchen); len(ss) == 2 {
		sd.pass(kitchen, store.PassInput{SeasonID: ss[0].ID, Status: "done", Started: sd.day(270), Finished: sd.day(240), Score: 7})
		sd.pass(kitchen, store.PassInput{SeasonID: ss[1].ID, Status: "paused", Started: sd.day(180), Progress: "E2"})
	}
	dunes := sd.add("show", "Dunes of Ash", sd.released(2), 1, false)
	sd.pass(dunes, store.PassInput{Status: "dropped", Started: sd.day(230), Notes: "Too slow for me."})

	// Books: a few finished, one being read.
	fog := sd.add("book", "A Field Guide to Fog", sd.released(5), 0, false)
	sd.pass(fog, store.PassInput{Status: "done", Started: sd.day(660), Finished: sd.day(620), Score: 8, Format: "print"})
	for i, title := range []string{"The Cartographer's Daughter", "Ninety Lanterns", "Under the Copper Sky", "How to Build a Boat", "The Weight of Feathers"} {
		id := sd.add("book", title, sd.released(10-i), 0, false)
		end := 290 - i*55
		sd.pass(id, store.PassInput{Status: "done", Started: sd.day(end + 20), Finished: sd.day(end), Score: 5 + i})
	}
	letters := sd.add("book", "Letters from the Lowlands", sd.month(240), 0, false)
	sd.pass(letters, store.PassInput{Status: "in_progress", Started: sd.day(19), Progress: "p. 140"})

	comic := sd.add("comic", "Starfall Saga, Vol. 1", sd.released(4), 0, false)
	sd.done(comic, 150, 7)
	comic2 := sd.add("comic", "Starfall Saga, Vol. 2", sd.released(3), 0, true)

	// Games: hours, completion, platforms.
	orbit := sd.add("game", "Orbit Gardener", sd.released(3), 0, false)
	sd.pass(orbit, store.PassInput{Status: "done", Started: sd.day(510), Finished: sd.day(470), Score: 9, Completion: "100%", Hours: 42, Platform: "PC"})
	tide := sd.add("game", "Tidebound", sd.released(2), 0, false)
	sd.pass(tide, store.PassInput{Status: "done", Started: sd.day(290), Finished: sd.day(245), Score: 8, Completion: "beaten", Hours: 25.5, Platform: "Switch"})
	lantern := sd.add("game", "Lantern Market", sd.released(1), 0, false)
	sd.pass(lantern, store.PassInput{Status: "in_progress", Started: sd.day(45), Hours: 12, Platform: "PC"})

	// A podcast followed since last year, also counted in that year.
	pod := sd.add("podcast", "Field Notes Radio", sd.released(7), 0, false)
	sd.pass(pod, store.PassInput{Status: "in_progress", Ongoing: true, Started: sd.month(400)})
	sd.do("adding an activity", func() error { return s.AddActivity(ctx, u, pod, sd.year(365), "", false) })

	// A concert, with company.
	gig := sd.add("live_event", "Paper Kites in Spring", sd.day(165), 0, false)
	sd.pass(gig, store.PassInput{Status: "done", Started: sd.day(165), Finished: sd.day(165), Score: 9,
		Venue: "Riverside Hall", City: "Springfield", Performers: "The Paper Kites", Companions: []string{"Alex", "Sam"}})

	// Board games: plays, competitive and co-op, and an entry score.
	harbour := sd.add("board_game", "Harbour Masters", sd.released(5), 0, false)
	sd.do("adding a play", func() error {
		_, err := s.AddPlay(ctx, u, harbour, store.PlayInput{Date: sd.day(90), Outcome: "competitive", Played: true, IWon: true, MyScore: 54, Others: []string{"Alex", "Sam"}})
		return err
	})
	sd.do("adding a play", func() error {
		_, err := s.AddPlay(ctx, u, harbour, store.PlayInput{Date: sd.day(47), Outcome: "competitive", Played: true, Others: []string{"Alex", "Jordan"}, Winners: []string{"Jordan"}})
		return err
	})
	sd.do("scoring a board game", func() error { return s.SetEntryScore(ctx, u, harbour, 8) })
	rescue := sd.add("board_game", "Lighthouse Rescue", sd.released(3), 0, false)
	sd.do("adding a play", func() error {
		_, err := s.AddPlay(ctx, u, rescue, store.PlayInput{Date: sd.day(28), Outcome: "coop_win", Played: true, Others: []string{"Sam"}})
		return err
	})

	other := sd.add("other", "Museum of Small Things (exhibition)", sd.released(0), 0, false)
	sd.done(other, 75, 7)

	// The backlog, in order.
	for _, b := range []struct {
		typ, title string
		released   int
	}{
		{"movie", "The Unfinished Map", 0},
		{"book", "Orchards of the North", 2},
		{"game", "Clockwork Lighthouse", 0},
		{"show", "Kites over Lisbon", 1},
		{"book", "A Year of Small Rooms", 3},
		{"movie", "Ferryman's Song", 4},
	} {
		sd.add(b.typ, b.title, sd.released(b.released), 0, true)
	}

	// Tags, a recommendation, a collection, a saved view.
	for _, t := range []struct {
		entry int64
		tag   string
	}{{ferry, "cosy"}, {orbit, "cosy"}, {lantern, "cosy"}, {fog, "nonfiction"}} {
		sd.do("adding a tag", func() error { return s.AddTag(ctx, u, t.entry, t.tag) })
	}
	sd.do("adding a recommendation", func() error {
		return s.AddRecommendation(ctx, u, ferry, "Alex", "", "Said season 2 is the best.", sd.month(450))
	})
	sd.do("adding a recommendation", func() error {
		return s.AddRecommendation(ctx, u, tide, "Jordan", "", "", sd.month(320))
	})
	var col int64
	sd.do("adding a collection", func() (err error) {
		col, err = s.CollectionByName(ctx, u, "Starfall Saga", "series")
		return err
	})
	sd.do("collecting", func() error { return s.AddToCollection(ctx, u, col, comic, 0) })
	sd.do("collecting", func() error { return s.AddToCollection(ctx, u, col, comic2, 0) })
	sd.do("saving a view", func() error {
		_, err := s.SaveView(ctx, u, "Finished games", "status=done&type=game") // as the library encodes it
		return err
	})

	// Something in the trash.
	dup := sd.add("movie", "Paper Moons (duplicate)", sd.released(2), 0, false)
	sd.do("trashing an entry", func() error { return s.TrashEntry(ctx, u, dup) })
}
