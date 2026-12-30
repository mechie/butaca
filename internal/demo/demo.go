// Package demo fills a library with invented sample data, for trying the
// app locally (make demo), for the browser tests' tour of every page
// (make qa), and for design work on any page. Every title, person, place
// and provider ID is made up.
//
// It is meant to exercise every feature: most works look as if added
// from a provider (catalog.go: descriptions, links elsewhere, Catalan
// titles, seasons), some are custom, and the rest of the library comes
// from the imports and syncs (history the Keep import brought in and its
// review queue, an AntennaPod import, a Steam library). demo_test.go
// lists what must be there; a new feature adds its data here and a line
// there.
package demo

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// Seed adds the sample library to userID's. Dates are relative to now, so
// the data looks recent whenever it runs: the same now gives the same
// library. With coversDir (the app's covers folder) it also writes
// stand-in covers there for some works (covers.go); "" skips them. It
// expects an empty library; run twice, it adds everything twice. A second
// user in the same database gets a library of their own (the route sweep
// in internal/web seeds two).
func Seed(ctx context.Context, s *store.Store, userID int64, now time.Time, coversDir string) error {
	sd := &seeder{ctx: ctx, s: s, shared: &store.Shared{DB: s.DB}, u: userID, now: now, entries: map[string]int64{}}
	sd.run()
	if coversDir != "" {
		sd.covers(coversDir)
	}
	return sd.err
}

// covers gives the works in demoCovers their stand-ins, and the people
// in demoPhotos theirs.
func (sd *seeder) covers(dir string) {
	for name, tone := range demoPhotos {
		sd.do("photo for "+name, func() error {
			var id int64
			if err := sd.s.DB.QueryRowContext(sd.ctx, `SELECT id FROM people WHERE user_id = ? AND name = ? AND deleted_at IS NULL`,
				sd.u, name).Scan(&id); err != nil {
				return err
			}
			file, err := writePhoto(dir, tone)
			if err != nil {
				return err
			}
			_, err = sd.s.SetPersonPhoto(sd.ctx, sd.u, id, file)
			return err
		})
	}
	// Drawing and shrinking the pictures is the slow part: done at once.
	titles := slices.Sorted(maps.Keys(demoCovers))
	names := make([]string, len(titles))
	errs := make([]error, len(titles))
	var wg sync.WaitGroup
	for i, title := range titles {
		wg.Go(func() { names[i], errs[i] = writeCover(dir, title, demoCovers[title]) })
	}
	wg.Wait()
	for i, title := range titles {
		sd.do("cover for "+title, func() error {
			if errs[i] != nil {
				return errs[i]
			}
			work, err := sd.coverWork(title)
			if err != nil {
				return err
			}
			_, err = sd.shared.SetCover(sd.ctx, work, names[i])
			return err
		})
	}
	// Steam games' IGDB covers, as the sync downloads them.
	sd.do("Steam covers", func() error {
		todo, err := sd.s.SteamCoversToFetch(sd.ctx, sd.u)
		for _, c := range todo {
			if err != nil {
				break
			}
			var name string
			if name, err = writeCover(dir, strconv.FormatInt(c.AppID, 10), igdbCover); err == nil {
				_, err = sd.s.SetSteamCover(sd.ctx, sd.u, c.AppID, c.URL, name)
			}
		}
		return err
	})
	sd.do("store games' covers", func() error {
		todo, err := sd.s.StoreCoversToFetch(sd.ctx, sd.u)
		for _, c := range todo {
			if err != nil {
				break
			}
			var name string
			if name, err = writeCover(dir, fmt.Sprint("store ", c.ID, c.Wish), igdbCover); err == nil {
				_, err = sd.s.SetStoreCover(sd.ctx, sd.u, c, name)
			}
		}
		return err
	})
	sd.do("wishlist covers", func() error {
		todo, err := sd.s.SteamWishCoversToFetch(sd.ctx, sd.u, demoSteamID)
		for _, c := range todo {
			if err != nil {
				break
			}
			var name string
			if name, err = writeCover(dir, strconv.FormatInt(c.AppID, 10), igdbCover); err == nil {
				_, err = sd.s.SetSteamWishCover(sd.ctx, sd.u, demoSteamID, c.AppID, c.URL, name)
			}
		}
		return err
	})
	sd.do("achievement icons", func() error { return sd.achievementIcons(dir) })
}

// coverWork is the work a stand-in cover goes on: an entry's, else a
// series entry's that isn't in the library.
func (sd *seeder) coverWork(title string) (int64, error) {
	if id, ok := sd.entries[title]; ok {
		e, err := sd.s.Entry(sd.ctx, sd.u, id)
		return e.Work.ID, err
	}
	var work int64
	err := sd.s.DB.QueryRowContext(sd.ctx, `SELECT w.id FROM works w JOIN collection_works cw ON cw.work_id = w.id
		WHERE w.title = ? AND cw.number IS NOT NULL LIMIT 1`, title).Scan(&work)
	if err != nil {
		return 0, fmt.Errorf("a stand-in cover for %q, which is in neither the library nor a series: %w", title, err)
	}
	return work, nil
}

// seeder keeps the first error and skips every call after it, so run
// reads as a list of what gets added.
type seeder struct {
	ctx    context.Context
	s      *store.Store
	shared *store.Shared
	u      int64
	now    time.Time
	err    error
	// entries maps each title added to its entry, for the covers.
	entries map[string]int64
	// persons maps each person added to their ID.
	persons map[string]int64
}

// day is the date n days before now; month and year are the month or year
// of that date, for fuzzy dates.
func (sd *seeder) day(n int) fuzzy.Date   { return fuzzy.DayOf(sd.now.AddDate(0, 0, -n)) }
func (sd *seeder) month(n int) fuzzy.Date { return fuzzy.MonthOf(sd.now.AddDate(0, 0, -n)) }
func (sd *seeder) year(n int) fuzzy.Date {
	return fuzzy.Date(fmt.Sprint(sd.now.AddDate(0, 0, -n).Year()))
}

// yearsAgo is the year n years before now's, as a number.
func (sd *seeder) yearsAgo(n int) int { return sd.now.Year() - n }

// released is a release year, yearsAgo before now's year.
func (sd *seeder) released(yearsAgo int) fuzzy.Date {
	return fuzzy.Date(fmt.Sprint(sd.yearsAgo(yearsAgo)))
}

// add adds a custom work, as the Add page's "add it by hand" does.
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

// catalog adds a provider work, as picking a search result does. It
// returns the entry and, for shows, the season works by number.
func (sd *seeder) catalog(cw catalogWork, backlog bool) (int64, []int64) {
	if sd.err != nil {
		return 0, nil
	}
	a, err := sd.s.AddFromCatalog(sd.ctx, sd.u, cw.CatalogWork, backlog)
	if err != nil {
		sd.err = fmt.Errorf("adding %q from %s: %w", cw.Title, cw.Source, err)
		return 0, nil
	}
	sd.entries[cw.Title] = a.EntryID
	for i, eps := range cw.episodes {
		if i < len(a.Seasons) {
			sd.do("storing episodes", func() error {
				if err := sd.shared.SetSeasonEpisodes(sd.ctx, a.Seasons[i], eps); err != nil {
					return err
				}
				// Fetched as of the seed's now: what has aired by then.
				_, err := sd.s.DB.ExecContext(sd.ctx, `UPDATE works SET metadata_at = ? WHERE id = ?`, db.Time(sd.now), a.Seasons[i])
				return err
			})
		}
	}
	return a.EntryID, a.Seasons
}

// series stores a provider series as the background sync would.
func (sd *seeder) series(source string, id int64, read func() (*provider.Series, error)) {
	if sd.err != nil {
		return
	}
	sr, err := read()
	if err != nil {
		sd.err = err
		return
	}
	sd.do("reading a series", func() error {
		_, err := sd.shared.ApplySeries(sd.ctx, source, strconv.FormatInt(id, 10), sr)
		return err
	})
}

// fetched stores a provider work's snapshot on the work a series sync
// added, as the background fetch that follows it does.
func (sd *seeder) fetched(cw catalogWork) {
	sd.do("fetching a series member", func() error {
		var id int64
		err := sd.s.DB.QueryRowContext(sd.ctx, `SELECT id FROM works WHERE CAST(external_ids ->> ? AS TEXT) = ? AND deleted_at IS NULL`,
			"$."+cw.Source, fmt.Sprint(cw.ExternalIDs[cw.Source])).Scan(&id)
		if err != nil {
			return err
		}
		return sd.shared.RefreshWork(sd.ctx, id, cw.CatalogWork)
	})
}

// unfollow stops following a shared series' news, found by name.
func (sd *seeder) unfollow(name string) {
	sd.do("unfollowing a series", func() error {
		var id int64
		err := sd.s.DB.QueryRowContext(sd.ctx, `SELECT id FROM collections WHERE user_id IS NULL AND name = ?`, name).Scan(&id)
		if err != nil {
			return err
		}
		return sd.s.FollowSeries(sd.ctx, sd.u, id, false)
	})
}

func (sd *seeder) pass(entryID int64, in store.PassInput) int64 {
	if sd.err != nil {
		return 0
	}
	id, err := sd.s.AddPass(sd.ctx, sd.u, entryID, in)
	if err != nil {
		sd.err = fmt.Errorf("adding a pass to entry %d: %w", entryID, err)
	}
	return id
}

// done adds a finished pass started and finished on the same day.
func (sd *seeder) done(entryID int64, daysAgo, score int) int64 {
	return sd.pass(entryID, store.PassInput{Status: "done", Started: sd.day(daysAgo), Finished: sd.day(daysAgo), Score: score})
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

func (sd *seeder) tag(entryID int64, tags ...string) {
	for _, t := range tags {
		sd.do("adding a tag", func() error { return sd.s.AddTag(sd.ctx, sd.u, entryID, t) })
	}
}

func (sd *seeder) collect(name, kind string, entries ...int64) int64 {
	var col int64
	sd.do("adding a collection", func() (err error) {
		col, err = sd.s.CollectionByName(sd.ctx, sd.u, name, kind)
		return err
	})
	for _, e := range entries {
		sd.do("collecting", func() error { return sd.s.CollectEntry(sd.ctx, sd.u, e, name, kind) })
	}
	return col
}

// rank adds finished entries, best first, to the ranking of the year each
// was last finished in: for half of now's year, last year's for some.
func (sd *seeder) rank(typ string, entries ...int64) {
	for _, e := range entries {
		sd.do("ranking", func() error {
			var year int
			if err := sd.s.DB.QueryRowContext(sd.ctx, `SELECT max(finished_year) FROM v_passes WHERE entry_id = ?`, e).Scan(&year); err != nil {
				return err
			}
			return sd.s.AddToRanking(sd.ctx, sd.u, year, typ, e)
		})
	}
}

func (sd *seeder) play(entryID int64, in store.PlayInput) int64 {
	var id int64
	sd.do("adding a play", func() (err error) {
		id, err = sd.s.AddPlay(sd.ctx, sd.u, entryID, in)
		return err
	})
	return id
}

func (sd *seeder) run() {
	sd.people()
	sd.movies()
	sd.shows()
	sd.books()
	sd.comics()
	sd.games()
	sd.podcasts()
	sd.events()
	sd.boardGames()
	sd.backlog()
	sd.keepHistory()
	sd.antennaPod()
	sd.matches()
	sd.steam()
	sd.stores()
	sd.wishlist()
	sd.organize()
	sd.health()
	sd.connections()
}
