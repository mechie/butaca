package demo

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/store"
)

// people are known before anything mentions them: aliases (some naming
// a group), notes, and a duplicate (merged away once it has played).
func (sd *seeder) people() {
	ctx, s, u := sd.ctx, sd.s, sd.u
	ids := map[string]int64{}
	sd.persons = ids
	for _, name := range []string{"Alex", "Sam", "Jordan", "Riley", "Morgan", "Sammy", "Zoë"} {
		sd.do("adding a person", func() (err error) {
			ids[name], err = s.AddPerson(ctx, u, name)
			return err
		})
	}
	sd.do("editing a person", func() error {
		return s.UpdatePerson(ctx, u, ids["Alex"], "Alex", "Film club on Thursdays: [this season](https://example.com/film-club).", []string{"Al", "A"})
	})
	// One alias for two people: "S&J" names Sam and Jordan, "the twins"
	// Riley and Morgan.
	sd.do("editing a person", func() error { return s.UpdatePerson(ctx, u, ids["Sam"], "Sam", "", []string{"S", "S&J"}) })
	sd.do("editing a person", func() error { return s.UpdatePerson(ctx, u, ids["Jordan"], "Jordan", "", []string{"S&J"}) })
	sd.do("editing a person", func() error { return s.UpdatePerson(ctx, u, ids["Riley"], "Riley", "", []string{"the twins"}) })
	sd.do("editing a person", func() error { return s.UpdatePerson(ctx, u, ids["Morgan"], "Morgan", "", []string{"the twins"}) })
	sd.do("editing a person", func() error { return s.UpdatePerson(ctx, u, ids["Sammy"], "Sammy", "Brings the snacks.", nil) })
}

func (sd *seeder) movies() {
	// Watched over the last two years; a few without a score, for /rate.
	keeper, _ := sd.catalog(tmdbWork{ID: 910001, Title: "The Lighthouse Keeper", Released: sd.date(7, 40), IMDb: "tt9100001",
		Catalan: "El guardià del far",
		Overview: "When the last keeper of a remote northern lighthouse is told the light will be automated in spring, " +
			"she has one winter left to decide what to do with forty years of logbooks, a stubborn goat and the radio " +
			"messages that keep arriving from a ship that sank before she was born.\n\n" +
			"A quiet, windswept drama about work, memory and leaving.\n\nShot on the coast over a single winter.",
		Runtime: 128,
	}.movie(), false)
	sd.pass(keeper, store.PassInput{Status: "done", Started: sd.day(650), Finished: sd.day(650), Score: 8, Format: "cinema",
		Companions: []string{"Alex"}})

	papers, _ := sd.catalog(tmdbWork{ID: 910002, Title: "Paper Moons", Original: "Lunas de papel", Lang: "es",
		Released: sd.date(2, 100), IMDb: "tt9100002", Catalan: "Llunes de paper",
		Overview: "Two sisters inherit a failing puppet theatre in Seville and one summer to make it pay.", Runtime: 97,
	}.movie(), false)
	sd.done(papers, 610, 6)

	sd.catalog(tmdbWork{ID: 910003, Title: "A Quiet Orbit", Released: sd.date(4, 12)[:4] + "-01-01", IMDb: "tt9100003",
		Overview: "An astronaut on a long solo mission starts receiving letters she never wrote.",
	}.movie(), false)
	sd.done(sd.entries["A Quiet Orbit"], 500, 7)

	summers, _ := sd.catalog(tmdbWork{ID: 910004, Title: "Borrowed Summers", Released: sd.date(1, 200), IMDb: "tt9100004",
		Overview: "Three friends house-sit the same seaside cottage every August for twenty years.",
	}.movie(), false)
	sd.done(summers, 440, 0)
	// Matched to a same-named film by mistake, then back: rematches in its history.
	for _, w := range []tmdbWork{
		{ID: 910014, Title: "Borrowed Summers", Released: sd.date(30, 15), Overview: "A television film about a summer camp."},
		{ID: 910004, Title: "Borrowed Summers", Released: sd.date(1, 200), IMDb: "tt9100004"},
	} {
		sd.do("rematching", func() error {
			_, err := sd.s.RematchEntry(sd.ctx, sd.u, summers, w.movie().CatalogWork)
			return err
		})
	}

	orchard, _ := sd.catalog(tmdbWork{ID: 910005, Title: "The Glass Orchard", Released: sd.date(5, 60), IMDb: "tt9100005",
		Catalan: "L'hort de vidre", Collection: 920001, CollectionOf: "The Glass Orchard Collection",
		Overview: "A glassblower's apprentice discovers the orchard behind the workshop grows whatever is broken.",
	}.movie(), false)
	sd.done(orchard, 360, 10)

	tram, _ := sd.catalog(tmdbWork{ID: 910006, Title: "Midnight Tram", Original: "Le Tram de minuit", Lang: "fr", Runtime: 187,
		Released: sd.date(2, 30), IMDb: "tt9100006", Catalan: "El tramvia de mitjanit",
		Overview: "On the last tram of the night, a driver and her only passenger have until the depot to settle an old debt.",
	}.movie(), false)
	sd.pass(tram, store.PassInput{Status: "done", Started: sd.day(300), Finished: sd.day(300), Score: 7, Format: "streaming",
		Companions: []string{"the twins"}})

	// A custom film, unscored.
	harbour := sd.add("movie", "Harbour Lights", sd.released(1), 0, false)
	sd.done(harbour, 255, 0)

	// A description with a bare link, which must break on a phone.
	rain, _ := sd.catalog(tmdbWork{ID: 910007, Title: "Atlas of Rain", Released: sd.date(0, 220), IMDb: "tt9100007",
		Overview: "A meteorologist maps every rainfall in one valley for a year.\n\n" +
			"More at https://example.com/films/atlas-of-rain/production-notes-and-the-complete-rainfall-dataset-for-the-valley",
	}.movie(), false)
	sd.pass(rain, store.PassInput{Status: "done", Started: sd.day(130), Finished: sd.day(130), Score: 9, Format: "cinema",
		Companions: []string{"Sam", "Jordan"}})

	projectionist, _ := sd.catalog(tmdbWork{ID: 910008, Title: "The Last Projectionist", Released: sd.date(6, 5), IMDb: "tt9100008",
		Overview: "The final week of a small-town cinema, seen from the booth.",
	}.movie(), false)
	// Notes with every bit of Markdown they render.
	sd.pass(projectionist, store.PassInput{Status: "done", Started: sd.day(50), Finished: sd.day(50), Score: 8,
		Notes: "**Quietly devastating**, and *funnier* than I expected. ~~Too long~~ Earned its length.\n" +
			"The twist: ||the booth was empty all along||.\n\n" +
			"Best scenes:\n- the reel change in the storm\n- the last *full* house\n\n" +
			"Watch next:\n1. [The director's first film](https://example.com/films/first-light)\n2. <https://example.com/films/reel-two>\n\n" +
			"> Every film ends; the room stays.\n\n" +
			"Review: https://example.com/reviews/last-reel."})

	// No overview, IMDb ID or runtime: a page with nothing but the TMDB link.
	breakfast, _ := sd.catalog(tmdbWork{ID: 910009, Title: "Second Breakfast Club", Released: sd.date(0, 40), Runtime: -1}.movie(), false)
	sd.pass(breakfast, store.PassInput{Status: "done", Started: sd.day(6), Finished: sd.day(6), Score: 4,
		Notes: "Fell asleep halfway, then rewound. Still not great."})

	// A rewatch whose first watch is recorded: the second pass isn't
	// flagged, the earlier pass already makes it a repeat.
	velvet, _ := sd.catalog(tmdbWork{ID: 910010, Title: "Velvet Tide", Released: sd.date(11, 90), IMDb: "tt9100010",
		Overview: "A jazz singer returns to the seaside town where her band broke up.", Runtime: 83,
	}.movie(), false)
	// Seen long before that, too vaguely remembered to score.
	sd.pass(velvet, store.PassInput{Status: "done", Finished: sd.year(365 * 6), ScoreDeclined: true})
	sd.done(velvet, 570, 8)
	sd.done(velvet, 100, 9)
	// A rewatch of something first seen before Butaca: flagged.
	small := sd.add("movie", "Small Hours", sd.released(8), 0, false)
	sd.pass(small, store.PassInput{Status: "done", Started: sd.day(200), Finished: sd.day(200), Score: 6, IsRepeat: true})
	// Given up on.
	sd.catalog(tmdbWork{ID: 910011, Title: "Concrete Gardens", Released: sd.date(1, 15), IMDb: "tt9100011",
		Overview: "An architect's last building, told by the people who live in it."}.movie(), false)
	sd.pass(sd.entries["Concrete Gardens"], store.PassInput{Status: "dropped", Started: sd.day(35), Progress: "45 min",
		Notes: "Not in the mood."})
	// Finished lately and not scored yet: home's Recently finished shows
	// Rate on its cover, beside a score and the one given up.
	kettle, _ := sd.catalog(tmdbWork{ID: 910023, Title: "Kettle Weather", Released: sd.date(0, 120), IMDb: "tt9100023",
		Overview: "Two neighbours who have never spoken share a radiator through one long winter."}.movie(), false)
	sd.done(kettle, 20, 0)

	// An anime film picked from TMDB: the daily job offers to move it to
	// AniList (imports.go, matches).
	festival, _ := sd.catalog(tmdbWork{ID: 910012, Title: "Lantern Festival", Original: "Chōchin Matsuri", Lang: "ja",
		Released: sd.date(3, 160), IMDb: "tt9100012", Anime: true,
		Overview: "A shy boy is asked to carry the biggest lantern in the summer festival."}.movie(), false)
	sd.done(festival, 520, 7)

	sd.rank("movie", rain, projectionist, breakfast)
}

func (sd *seeder) shows() {
	// Shows: one with a season still airing, one paused, one given up.
	ferry, fs := sd.catalog(tmdbWork{ID: 930001, Title: "Night Ferry", Released: sd.date(6, 120), IMDb: "tt9300001", TVDB: 830001,
		Catalan: "El ferri de nit", Status: "Returning Series",
		Overview: "The crew of an overnight ferry between two islands, and the passengers who never seem to get off.",
		Seasons: []tmdbSeason{
			{930011, "Season 1", sd.date(6, 120), 8}, {930012, "Season 2", sd.date(4, 100), 8}, {930013, "Season 3", sd.date(0, 45), 10},
			{930014, "Season 4", sd.date(-1, 0), 8},
		},
	}.show(sd.now), false)
	if len(fs) == 4 {
		sd.pass(ferry, store.PassInput{SeasonID: fs[0], Status: "done", Started: sd.day(420), Finished: sd.day(400), Score: 8})
		sd.pass(ferry, store.PassInput{SeasonID: fs[1], Status: "done", Started: sd.day(399), Finished: sd.day(375), Score: 9,
			Companions: []string{"Alex"}})
		sd.pass(ferry, store.PassInput{SeasonID: fs[0], Status: "done", Started: sd.day(200), Finished: sd.day(190), Score: 9})
		sd.pass(ferry, store.PassInput{SeasonID: fs[2], Status: "in_progress", Ongoing: true, Started: sd.day(30), Progress: "E4"})
	}
	kitchen, ks := sd.catalog(tmdbWork{ID: 930002, Title: "The Borrowed Kitchen", Released: sd.date(3, 20), IMDb: "tt9300002",
		Status: "Ended", Overview: "Home cooks swap kitchens, and families, for a week.",
		Seasons: []tmdbSeason{{930021, "Season 1", sd.date(3, 20), 6}, {930022, "The Holiday Season", sd.date(2, 30), 6}},
	}.show(sd.now), false)
	if len(ks) == 2 {
		sd.pass(kitchen, store.PassInput{SeasonID: ks[0], Status: "done", Started: sd.day(270), Finished: sd.day(240), Score: 7})
		sd.pass(kitchen, store.PassInput{SeasonID: ks[1], Status: "paused", Started: sd.day(180), Progress: "E2"})
	}
	dunes, _ := sd.catalog(tmdbWork{ID: 930003, Title: "Dunes of Ash", Released: sd.date(2, 50), IMDb: "tt9300003", Status: "Canceled",
		Overview: "Salt miners on a dying world.",
		Seasons:  []tmdbSeason{{930031, "Season 1", sd.date(2, 50), 10}},
	}.show(sd.now), false)
	sd.pass(dunes, store.PassInput{Status: "dropped", Started: sd.day(230), Notes: "Too slow for me."})
	// Watched whole a few times, as old records have it, never by season:
	// each pass can be split into the seasons it covered.
	inn, _ := sd.catalog(tmdbWork{ID: 930005, Title: "The Tidewater Inn", Released: sd.date(9, 40), IMDb: "tt9300005", Status: "Ended",
		Overview: "Three generations run a seaside inn that never quite turns a profit.",
		Seasons: []tmdbSeason{
			{930051, "Season 1", sd.date(9, 40), 10}, {930052, "Season 2", sd.date(8, 40), 10}, {930053, "Season 3", sd.date(7, 40), 8},
		},
	}.show(sd.now), false)
	sd.pass(inn, store.PassInput{Status: "done", Finished: sd.year(365 * 6), Score: 7})
	sd.pass(inn, store.PassInput{Status: "done", Started: sd.month(365*4 + 60), Finished: sd.month(365 * 4), Score: 8,
		Companions: []string{"Alex"}, Notes: "Over the winter holidays."})
	sd.pass(inn, store.PassInput{Status: "done", Finished: sd.year(365), Score: 9})

	// Finished, then new seasons came (the inbox): one out since and one
	// announced for next year, and a show with only an announced season,
	// no date yet.
	radio, rs := sd.catalog(tmdbWork{ID: 930006, Title: "Saltmarsh Radio", Released: sd.date(4, 10), IMDb: "tt9300006",
		Status: "Returning Series", Catalan: "Ràdio Maresma",
		Overview: "A pirate radio station broadcasts from a houseboat, one storm at a time.",
		Seasons: []tmdbSeason{
			{930061, "Season 1", sd.date(4, 10), 8}, {930062, "Season 2", sd.date(3, 0), 8}, {930063, "Season 3", sd.date(0, 20), 8},
			{930064, "Season 4", sd.date(-1, 0), 8},
		},
	}.show(sd.now), false)
	if len(rs) == 4 {
		sd.pass(radio, store.PassInput{SeasonID: rs[0], Status: "done", Started: sd.day(560), Finished: sd.day(540), Score: 8})
		sd.pass(radio, store.PassInput{SeasonID: rs[1], Status: "done", Started: sd.day(530), Finished: sd.day(500), Score: 7})
	}
	lamps, ls := sd.catalog(tmdbWork{ID: 930007, Title: "The Lamplighters", Released: sd.date(1, 60), IMDb: "tt9300007",
		Status: "Returning Series", Overview: "The last gas-lamp lighters of an old city, one street at a time.",
		Seasons: []tmdbSeason{{930071, "Season 1", sd.date(1, 60), 6}, {930072, "Season 2", "", 0}},
	}.show(sd.now), false)
	if len(ls) == 2 {
		sd.pass(lamps, store.PassInput{SeasonID: ls[0], Status: "done", Started: sd.day(300), Finished: sd.day(280), Score: 7})
	}
	sd.stale(lamps, 120)
	// Every season watched, and now rewatched: in progress, not done.
	orchard, os := sd.catalog(tmdbWork{ID: 930008, Title: "The Night Orchard", Released: sd.date(5, 200), IMDb: "tt9300008",
		Status: "Ended", Overview: "A small town wakes to find its orchard has grown a door.",
		Seasons: []tmdbSeason{{930081, "Season 1", sd.date(5, 200), 12}},
	}.show(sd.now), false)
	if len(os) == 1 {
		sd.pass(orchard, store.PassInput{SeasonID: os[0], Status: "done", Started: sd.month(1500), Finished: sd.month(1470), Score: 8})
		sd.pass(orchard, store.PassInput{SeasonID: os[0], Status: "in_progress", Started: sd.day(2), Progress: "E2"})
	}

	// An anime show, from AniList: added as one entry, then walked into
	// its chain (four seasons, the last announced, and a film, in a shared collection), and
	// linked to TMDB and IMDb through Wikidata.
	sd.anime()
	// Another, just added: its walk still to run, and its cover's
	// download given up.
	sd.walking()
	// One matched on TMDB, picked on AniList in Fix match.
	sd.rematching()

	// A custom show, with seasons added by hand later: one under way, and
	// one not started (which can be taken back).
	quiz := sd.add("show", "Village Quiz Night", sd.released(4), 1, false)
	for range 2 {
		sd.do("adding a season", func() error { return sd.s.AddSeason(sd.ctx, sd.u, quiz) })
	}
	if ss := sd.seasons(quiz); len(ss) == 3 {
		sd.pass(quiz, store.PassInput{SeasonID: ss[0].ID, Status: "done", Started: sd.month(700), Finished: sd.month(640)})
		sd.pass(quiz, store.PassInput{SeasonID: ss[1].ID, Status: "in_progress", Started: sd.day(60), Progress: "E3"})
	}
	// From before it had seasons: a whole-show pass on a custom show.
	sd.pass(quiz, store.PassInput{Status: "dropped", Started: sd.year(900), Notes: "Caught a few episodes at a friend's."})
}

// courier is the demo's anime chain: four TV seasons (the last announced,
// with no date yet) and a film.
func (sd *seeder) courier() []aniListMedia {
	y := sd.yearsAgo
	courier := []aniListMedia{
		{ID: 960001, Mal: 860001, Format: "TV", Status: "FINISHED", English: "Starlight Courier", Romaji: "Hoshiakari no Haitatsunin",
			Native: "星明かりの配達人", Episodes: 12, Duration: 24, Studio: "Studio Example",
			Description: "Mika delivers parcels between the floating towns of the upper sky.<br><br><i>(Source: the demo)</i>",
			Plain:       "Mika delivers parcels between the floating towns of the upper sky.\n\n(Source: the demo)"},
		{ID: 960002, Mal: 860002, Format: "TV", Status: "FINISHED", English: "Starlight Courier Season 2",
			Romaji: "Hoshiakari no Haitatsunin 2nd Season", Native: "星明かりの配達人 第2期", Episodes: 12, Duration: 24, Studio: "Studio Example"},
		{ID: 960003, Mal: 860003, Format: "TV", Status: "RELEASING", Romaji: "Hoshiakari no Haitatsunin: Saishuushou",
			Native: "星明かりの配達人 最終章", Duration: 23, Aired: 5, Studio: "Studio Example"},
		{ID: 960004, Mal: 860004, Format: "MOVIE", Status: "FINISHED", English: "Salt and Static", Romaji: "Shio to Zatsuon",
			Native: "塩と雑音", Episodes: 1, Duration: 98, Studio: "Studio Example",
			Description: "Between seasons one and two, a storm grounds Mika in a fishing town.",
			Plain:       "Between seasons one and two, a storm grounds Mika in a fishing town."},
		{ID: 960005, Format: "TV", Status: "NOT_YET_RELEASED", Romaji: "Hoshiakari no Haitatsunin: Saishuushou Part 2",
			Native: "星明かりの配達人 最終章 第2クール", Studio: "Studio Example"},
	}
	for i, start := range [][3]int{{y(3), 4, 6}, {y(2), 1, 9}, {y(0), 7, 3}, {y(2), 8, 18}} {
		courier[i].Start = start
	}
	return courier
}

func (sd *seeder) anime() {
	courier := sd.courier()
	// The film first, watched on its own: the walk finds it in the chain.
	film, _ := sd.catalog(courier[3].film(), false)
	sd.pass(film, store.PassInput{Status: "done", Started: sd.day(420), Finished: sd.day(420), Score: 8, Format: "cinema",
		Companions: []string{"Jordan", "Sam"}})
	// Seen again this year, when exactly not noted: the year's undated finish.
	sd.pass(film, store.PassInput{Status: "done", Finished: sd.year(0)})
	show, _ := sd.catalog(courier[0].anime(), false)
	if sd.err != nil {
		return
	}
	e, err := sd.s.Entry(sd.ctx, sd.u, show)
	if err != nil {
		sd.err = err
		return
	}
	sd.walk(e.Work.ID, courier)
	ss := sd.seasons(show)
	if len(ss) != 4 {
		if sd.err == nil {
			sd.err = fmt.Errorf("anime chain: %d seasons, want 4", len(ss))
		}
		return
	}
	sd.pass(show, store.PassInput{SeasonID: ss[0].ID, Status: "done", Started: sd.day(600), Finished: sd.day(560), Score: 9})
	sd.pass(show, store.PassInput{SeasonID: ss[1].ID, Status: "done", Started: sd.day(330), Finished: sd.day(300), Score: 8,
		Companions: []string{"Jordan"}})
	sd.pass(show, store.PassInput{SeasonID: ss[2].ID, Status: "in_progress", Ongoing: true, Started: sd.day(20), Progress: "E3"})
	sd.tag(show, "anime")
	sd.do("linking", func() error {
		return sd.shared.SetLinks(sd.ctx, e.Work.ID, store.Links{"wikidata": {"Q990001"}, "tmdb": {float64(940001)}, "imdb": {"tt9400001"}})
	})
}

// stale dates an entry's provider data days back, as if no refresh had
// reached it since: its menu offers a refresh of data that old.
func (sd *seeder) stale(entryID int64, days int) {
	sd.do("ageing a snapshot", func() error {
		_, err := sd.s.DB.ExecContext(sd.ctx, `UPDATE works SET metadata_at = ? WHERE id = (SELECT work_id FROM library_entries WHERE id = ?)`,
			db.Time(sd.now.AddDate(0, 0, -days)), entryID)
		return err
	})
}

// walking adds an anime show as picking it in Add does, whose walk is
// queued (for later than anything runs here, as a walk waiting out a
// retry) and whose cover failed to download.
func (sd *seeder) walking() {
	relay := aniListMedia{ID: 964001, Mal: 864001, Format: "TV", Status: "RELEASING", English: "Moonlit Relay",
		Romaji: "Tsukiyo no Rirē", Native: "月夜のリレー", Start: [3]int{sd.yearsAgo(0), 1, 8}, Studio: "Studio Example",
		Description: "Night-shift couriers race the tide across a city of bridges.",
		Plain:       "Night-shift couriers race the tide across a city of bridges."}
	cw := relay.anime()
	show, _ := sd.catalog(cw, false)
	if sd.err != nil {
		return
	}
	e, err := sd.s.Entry(sd.ctx, sd.u, show)
	if err != nil {
		sd.err = err
		return
	}
	sd.pass(show, store.PassInput{SeasonID: e.Seasons[0].ID, Status: "in_progress", Ongoing: true, Started: sd.day(3), Progress: "E1"})
	q := &jobs.Queue{DB: sd.s.DB}
	sd.do("queueing a walk", func() error {
		return q.Enqueue(sd.ctx, refresh.KindWalk, fmt.Sprint("work:", e.Work.ID), map[string]any{"work_id": e.Work.ID}, sd.now.AddDate(0, 0, 1))
	})
	sd.failCover(e.Work.ID, relay.cover("ANIME"))
}

// rematching adds an anime show from TMDB, which has AniList's first two
// seasons as one, with both of its own watched, and picks AniList's in Fix
// match: in the catalog, it waits for which season is which.
func (sd *seeder) rematching() {
	y := sd.yearsAgo
	on := func(yearsAgo, month, day int) string { return fmt.Sprintf("%d-%02d-%02d", y(yearsAgo), month, day) }
	show, ss := sd.catalog(tmdbWork{ID: 930010, Title: "Lighthouse Club", Released: on(3, 4, 8), IMDb: "tt9300010", Status: "Ended",
		Overview: "Four students keep a disused lighthouse running for the fishing boats.",
		Seasons:  []tmdbSeason{{930101, "Season 1", on(3, 4, 8), 24}, {930102, "Season 2", on(1, 1, 7), 12}},
	}.show(sd.now), false)
	if len(ss) != 2 {
		return
	}
	sd.pass(show, store.PassInput{SeasonID: ss[0], Status: "done", Started: sd.day(480), Finished: sd.day(455), Score: 8})
	sd.pass(show, store.PassInput{SeasonID: ss[1], Status: "done", Started: sd.day(260), Finished: sd.day(250), Score: 7})
	club := []aniListMedia{
		{ID: 965001, Mal: 865001, English: "Lighthouse Club", Romaji: "Tōdai Kurabu", Native: "灯台クラブ", Start: [3]int{y(3), 4, 9}},
		{ID: 965002, Mal: 865002, English: "Lighthouse Club Part 2", Romaji: "Tōdai Kurabu Part 2", Native: "灯台クラブ 第2クール", Start: [3]int{y(3), 10, 8}},
		{ID: 965003, Mal: 865003, English: "Lighthouse Club: Winter Lamps", Romaji: "Tōdai Kurabu: Fuyu no Hi", Native: "灯台クラブ 冬の灯", Start: [3]int{y(1), 1, 8}},
	}
	for i := range club {
		club[i].Format, club[i].Status, club[i].Episodes, club[i].Duration, club[i].Studio = "TV", "FINISHED", 12, 24, "Studio Example"
		club[i].Description = "Four students keep a disused lighthouse running for the fishing boats."
		club[i].Plain = club[i].Description
	}
	sd.do("picking a match", func() error {
		m, err := sd.s.MatchEntry(sd.ctx, sd.u, show, club[0].anime().CatalogWork)
		if err != nil {
			return err
		}
		ac, err := store.AnimeChainFrom(chain(club))
		if err != nil {
			return err
		}
		_, err = sd.shared.ApplyAnimeChain(sd.ctx, m.WorkID, ac)
		return err
	})
}

// failCover records a cover download for a work that gave up, as the
// cover job does when the picture isn't one.
func (sd *seeder) failCover(workID int64, url string) {
	then := sd.now.AddDate(0, 0, -1)
	q := &jobs.Queue{DB: sd.s.DB, Now: func() time.Time { return then }}
	sd.do("queueing a cover", func() error {
		return q.Enqueue(sd.ctx, refresh.KindCover, fmt.Sprint("work:", workID),
			map[string]any{"work_id": workID, "url": url, "source": "anilist"}, then)
	})
	run := &jobs.Runner{Queue: q, Log: slog.New(slog.DiscardHandler), Handlers: map[string]jobs.Handler{
		refresh.KindCover: func(context.Context, json.RawMessage) error { return jobs.Permanent(covers.ErrImage) },
	}}
	sd.do("failing a cover", func() error { _, err := run.RunOne(sd.ctx); return err })
}

// walk stores the chain as the AniList walk would, and links its film
// as Wikidata would.
func (sd *seeder) walk(showID int64, courier []aniListMedia) {
	ac, err := store.AnimeChainFrom(chain(courier))
	if err != nil {
		sd.err = err
		return
	}
	sd.do("walking the anime chain", func() error {
		_, err := sd.shared.ApplyAnimeChain(sd.ctx, showID, ac)
		return err
	})
	if film, ok := sd.entries[courier[3].English]; ok && sd.err == nil {
		e, err := sd.s.Entry(sd.ctx, sd.u, film)
		if err != nil {
			sd.err = err
			return
		}
		sd.do("linking", func() error {
			return sd.shared.SetLinks(sd.ctx, e.Work.ID, store.Links{"wikidata": {"Q990002"}, "tmdb": {float64(940002)}, "imdb": {"tt9400002"}})
		})
	}
}

func (sd *seeder) books() {
	y := sd.yearsAgo
	fog, _ := sd.catalog(hardcoverBook{ID: 970001, Title: "A Field Guide to Fog", Slug: "a-field-guide-to-fog",
		Released: fmt.Sprintf("%d-03-14", y(5)), Pages: 196, Authors: []string{"Imogen Vale"}, Series: "Field Guides", SeriesID: 975002, Position: 1,
		Description: "Where fog comes from, why it lingers in some valleys and not others, and how to walk through it " +
			"without getting lost: a naturalist's year of mornings, with maps, recipes for a flask of soup, and " +
			"a chapter on the foghorns of the north coast and the people who kept them sounding.",
	}.work(), false)
	sd.pass(fog, store.PassInput{Status: "done", Started: sd.day(660), Finished: sd.day(620), Score: 8, Format: "print"})
	sd.tag(fog, "nonfiction")
	// A series with a new entry out, which the user stopped following.
	sd.series("hardcover", 975002, hardcoverSeries{ID: 975002, Name: "Field Guides", Slug: "field-guides", Books: []seriesBook{
		{ID: 970001, Title: "A Field Guide to Fog", Position: 1, Released: fmt.Sprintf("%d-03-14", y(5)), Readers: 310},
		{ID: 970025, Title: "A Field Guide to Frost", Position: 2, Released: sd.date(0, 60), Readers: 44},
	}}.series)
	sd.unfollow("Field Guides")

	// A series on Hardcover, also a collection of the user's.
	daughter, _ := sd.catalog(hardcoverBook{ID: 970002, Title: "The Cartographer's Daughter", Slug: "the-cartographers-daughter",
		Released: fmt.Sprintf("%d-09-01", y(10)), Pages: 412, Authors: []string{"Tomás Ferrer"}, Translator: "Ana Lind",
		Series: "The Mapmakers", SeriesID: 975001, Position: 1,
		Description: "A girl who can draw maps of places that don't exist yet.",
	}.work(), false)
	sd.pass(daughter, store.PassInput{Status: "done", Started: sd.day(310), Finished: sd.day(290), Score: 5, Format: "ebook"})
	copper, _ := sd.catalog(hardcoverBook{ID: 970003, Title: "Under the Copper Sky", Slug: "under-the-copper-sky",
		Released: fmt.Sprintf("%d-05-20", y(8)), Pages: 288, Authors: []string{"Tomás Ferrer"}, Translator: "Ana Lind",
		Series: "The Mapmakers", SeriesID: 975001, Position: 2,
		Description: "The maps start coming true.",
	}.work(), false)
	sd.pass(copper, store.PassInput{Status: "done", Started: sd.day(200), Finished: sd.day(180), Score: 7, Format: "ebook"})
	sd.collect("The Mapmakers", "series", daughter, copper)
	// The same series as Hardcover lists it, shared: a translation, a split
	// edition, novellas between the books (one out since the user read
	// the second book: news) and a sequel announced.
	sd.series("hardcover", 975001, hardcoverSeries{ID: 975001, Name: "The Mapmakers", Slug: "the-mapmakers", Books: []seriesBook{
		{ID: 970002, Title: "The Cartographer's Daughter", Position: 1, Released: fmt.Sprintf("%d-09-01", y(10)), Readers: 812},
		{ID: 970020, Title: "La filla del cartògraf", Position: 1, Released: fmt.Sprintf("%d-02-10", y(9))},
		{ID: 970021, Title: "The Surveyor's Apprentice", Position: 1.5, Released: fmt.Sprintf("%d-11-03", y(9)), Readers: 96},
		{ID: 970003, Title: "Under the Copper Sky", Position: 2, Released: fmt.Sprintf("%d-05-20", y(8)), Readers: 540},
		{ID: 970022, Title: "Under the Copper Sky, Part 1 of 2", Position: 2.1, Released: fmt.Sprintf("%d-05-20", y(8)), Readers: 14},
		{ID: 970024, Title: "Notes from the Margin", Position: 2.5, Released: sd.date(0, 30), Readers: 41},
		{ID: 970023, Title: "The Unmapped Coast", Position: 3, Readers: 230},
	}}.series)
	// Two of its new members fetched since, as the sync goes on to do: Add's
	// sheet on the collection page describes them. The announced one isn't.
	sd.fetched(hardcoverBook{ID: 970021, Title: "The Surveyor's Apprentice", Slug: "the-surveyors-apprentice",
		Released: fmt.Sprintf("%d-11-03", y(9)), Authors: []string{"Tomás Ferrer"}, Series: "The Mapmakers", SeriesID: 975001, Position: 1.5,
		Description: "Between the first two books: an apprentice surveyor is sent alone to chart a valley the maps insist isn't there.",
	}.work())
	sd.fetched(hardcoverBook{ID: 970024, Title: "Notes from the Margin", Slug: "notes-from-the-margin",
		Released: sd.date(0, 30), Authors: []string{"Tomás Ferrer"}, Series: "The Mapmakers", SeriesID: 975001, Position: 2.5,
		Description: "Letters, sketches and field notes from the expedition, with the maps that never made it into the atlas.",
	}.work())

	// Open Library works: no description.
	lanterns, _ := sd.catalog(openLibraryBook{Key: "OL999800001W", Title: "Ninety Lanterns", Author: "June Okafor", Year: y(9), Cover: 999800001,
		Description: "A lamplighter's daughter keeps a harbour town lit through the longest winter on record."}.work(), false)
	sd.pass(lanterns, store.PassInput{Status: "done", Started: sd.day(255), Finished: sd.day(235), Score: 6, Format: "audio", Hours: 11.5})
	boat, _ := sd.catalog(openLibraryBook{Key: "OL999800002W", Title: "How to Build a Boat", Author: "Peter Lindqvist", Year: y(7), Cover: 999800002,
		Description: "A practical guide to building a small wooden rowing boat in a garage, from lofting the lines to the first launch."}.work(), false)
	sd.pass(boat, store.PassInput{Status: "done", Started: sd.day(145), Finished: sd.day(125), Score: 8, Format: "print"})
	sd.tag(boat, "nonfiction")
	// A custom book.
	feathers := sd.add("book", "The Weight of Feathers", sd.released(6), 0, false)
	sd.pass(feathers, store.PassInput{Status: "done", Started: sd.day(90), Finished: sd.day(70), Score: 9})

	letters, _ := sd.catalog(hardcoverBook{ID: 970004, Title: "Letters from the Lowlands", Slug: "letters-from-the-lowlands",
		Released: sd.date(0, 240), Authors: []string{"Hedda Brink"},
		Description: "Letters a lock-keeper wrote to her brother at sea, 1890–1911.",
	}.work(), false)
	sd.pass(letters, store.PassInput{Status: "in_progress", Started: sd.day(19), Progress: "p. 140", Format: "print"})

	// Titles at both extremes, under way: one that wraps three times on a
	// phone, with a cover, and a custom one of two letters with no cover
	// or year.
	companion, _ := sd.catalog(hardcoverBook{ID: 970005, Slug: "a-lamplighters-companion",
		Title:    "A Lamplighter's Companion to the Northern Harbours: Being a Practical Primer on Wicks, Weather and the Keeping of Small Lights",
		Released: sd.date(1, 30), Authors: []string{"Ida Varga"}, Description: "Everything a harbour lamplighter needs, in order of urgency.",
	}.work(), false)
	sd.pass(companion, store.PassInput{Status: "in_progress", Started: sd.day(12), Format: "ebook"})
	ox := sd.add("book", "Ox", "", 0, false)
	sd.pass(ox, store.PassInput{Status: "in_progress", Started: sd.day(9)})
	// Stalled: put down years ago, more of them than Stats lists at first.
	for i, title := range []string{"The Long Thaw", "Notes from a Lighthouse", "Gravel and Glass", "The Quiet Engine", "Saltmarsh Letters"} {
		e := sd.add("book", title, sd.released(8), 0, false)
		sd.pass(e, store.PassInput{Status: "paused", Started: sd.year(365 * (3 + i)), Progress: "p. 80"})
	}

	sd.rank("book", feathers, boat, copper)
}

func (sd *seeder) comics() {
	y := sd.yearsAgo
	vol1, _ := sd.catalog(comicVineVolume{ID: 4900001, Name: "Starfall Saga, Vol. 1", StartYear: y(4), Issues: 6,
		Publisher: "Example Comics", Slug: "starfall-saga-vol-1", Deck: "A comet's tail is a road, if you have the right ship."}.work(), false)
	sd.done(vol1, 150, 7)
	vol2, _ := sd.catalog(comicVineVolume{ID: 4900002, Name: "Starfall Saga, Vol. 2", StartYear: y(3), Issues: 6,
		Publisher: "Example Comics", Slug: "starfall-saga-vol-2", Deck: "The road runs out."}.work(), true)
	sd.collect("Starfall Saga", "series", vol1, vol2)

	// A manga, from AniList.
	moth, _ := sd.catalog(aniListMedia{ID: 961001, Mal: 861001, Format: "MANGA", Status: "RELEASING",
		Romaji: "Ga to Rantan", Native: "蛾とランタン", Start: [3]int{y(6), 2, 1}, Chapters: 0, Volumes: 0, Staff: "Aoi Morimoto",
		Description: "A moth spirit falls in love with the lantern-maker's light.<br>A gentle fantasy about craft.",
		Plain:       "A moth spirit falls in love with the lantern-maker's light.\nA gentle fantasy about craft.",
	}.manga(), false)
	sd.pass(moth, store.PassInput{Status: "in_progress", Ongoing: true, Started: sd.month(380), Progress: "ch. 48", Format: "ebook"})
}

func (sd *seeder) games() {
	y := sd.yearsAgo
	pc := [2]string{"PC (Microsoft Windows)", "PC"}
	sw := [2]string{"Nintendo Switch", "Switch"}
	ps := [2]string{"PlayStation 5", "PS5"}
	orbit, _ := sd.catalog(igdbGame{ID: 9910001, Name: "Orbit Gardener", Released: fmt.Sprintf("%d-04-11", y(3)), Steam: 3910001,
		Platforms: [][2]string{pc, sw}, Collection: 9915001, SeriesName: "Gardener",
		Summary: "Grow a garden on a tiny planet whose gravity changes with every plant."}.work(), false)
	sd.pass(orbit, store.PassInput{Status: "done", Started: sd.day(510), Finished: sd.day(470), Score: 9, Completion: "100%", Hours: 42, Service: "steam", Platform: "PC"})
	tide, _ := sd.catalog(igdbGame{ID: 9910002, Name: "Tidebound", Released: fmt.Sprintf("%d-09-30", y(2)),
		Platforms: [][2]string{sw, ps}, Summary: "A lighthouse, a tide that won't stop rising, and forty days."}.work(), false)
	sd.pass(tide, store.PassInput{Status: "done", Started: sd.day(290), Finished: sd.day(245), Score: 8, Completion: "beaten", Hours: 25.5, Service: "physical", Platform: "Switch"})
	lantern, _ := sd.catalog(igdbGame{ID: 9910003, Name: "Lantern Market", Released: fmt.Sprintf("%d-02-02", y(1)), Steam: 3910003,
		Platforms: [][2]string{pc}, Summary: "Run a night market stall in a city of paper lanterns."}.work(), false)
	// Under way with someone, and scored already: the done sheet shows both.
	sd.pass(lantern, store.PassInput{Status: "in_progress", Started: sd.day(45), Service: "steam", Platform: "PC", Score: 8, Companions: []string{"Alex"}})
	pastures, _ := sd.catalog(igdbGame{ID: 9910004, Name: "Endless Pastures", Released: fmt.Sprintf("%d-06-15", y(5)), Steam: 3910004,
		Platforms: [][2]string{pc}, Summary: "A farming game with no ending and no hurry."}.work(), false)
	sd.pass(pastures, store.PassInput{Status: "done", Started: sd.day(700), Finished: sd.day(520), Score: 7, Completion: "endless", Hours: 130, Service: "gog", Platform: "PC"})
	paused := sd.pass(pastures, store.PassInput{Status: "in_progress", Started: sd.day(210), Hours: 9, Service: "steam", Platform: "PC"})
	sd.do("pausing a playthrough months ago", func() error {
		_, err := sd.s.DB.ExecContext(sd.ctx, `UPDATE passes SET status = 'paused', stopped_at = ? WHERE id = ?`, db.Time(sd.now.AddDate(0, 0, -160)), paused)
		return err
	})
	var depot int64
	sd.do("adding a game of one's own from Steam", func() (err error) {
		depot, err = sd.s.AddEntry(sd.ctx, sd.u, store.NewEntry{Type: "game", Title: "Harbor Tram Depot", ExternalIDs: map[string]any{"steam": "3910016"}})
		return err
	})
	sd.pass(depot, store.PassInput{Status: "in_progress", Started: sd.day(60), Hours: 14, Service: "steam", Platform: "PC", Companions: []string{"Alex"}})
	sd.pass(depot, store.PassInput{Status: "in_progress", Started: sd.day(25), Hours: 6, Service: "steam", Platform: "PC"})
	// Played, and never logged: Library health says so.
	sd.catalog(igdbGame{ID: 9910007, Name: "Copper Canyon Line", Released: fmt.Sprintf("%d-10-03", y(4)), Steam: 3910007,
		Platforms: [][2]string{pc}, Summary: "Run the last railway through the canyon, one stubborn engine at a time."}.work(), false)
	// Logged with no hours or dates, which Steam knows; one with a long break.
	moth, _ := sd.catalog(igdbGame{ID: 9910017, Name: "Moth Hotel", Released: fmt.Sprintf("%d-02-20", y(3)), Steam: 3910017,
		Platforms: [][2]string{pc}, Summary: "Check in at dusk, and mind the lamps."}.work(), false)
	sd.pass(moth, store.PassInput{Status: "done", Score: 8})
	tin, _ := sd.catalog(igdbGame{ID: 9910018, Name: "Brass Orchard", Released: fmt.Sprintf("%d-05-08", y(2)), Steam: 3910018,
		Platforms: [][2]string{pc}, Summary: "Keep a rusting hillside in bloom."}.work(), false)
	sd.pass(tin, store.PassInput{Status: "done", Score: 7, Platform: "PC"})
	kettle, _ := sd.catalog(igdbGame{ID: 9910019, Name: "Kettle Station", Released: fmt.Sprintf("%d-03-12", y(1)), Steam: 3910019,
		Platforms: [][2]string{pc}, Summary: "Brew tea for everyone who misses their train."}.work(), false)
	sd.pass(kettle, store.PassInput{Status: "in_progress", Started: sd.day(140), Hours: 9, Service: "steam", Platform: "PC"})
	sd.playHistories()
	// One played somewhere its playthrough doesn't say, and one for who knows
	// how long.
	for _, g := range []struct {
		title string
		in    store.PassInput
	}{
		{"Attic Arcade", store.PassInput{Status: "done", Started: sd.month(130), Finished: sd.month(130), Hours: 2.5}},
		{"Cardboard Grand Prix", store.PassInput{Status: "done", Finished: sd.month(100), Platform: "PS5", Service: "playstation"}},
	} {
		sd.do("adding a game of one's own", func() error {
			id, err := sd.s.AddEntry(sd.ctx, sd.u, store.NewEntry{Type: "game", Title: g.title, ReleaseDate: sd.year(800)})
			if err == nil {
				sd.entries[g.title] = id
				sd.pass(id, g.in)
			}
			return err
		})
	}
	sd.owns(orbit, "", "gog", "epic")
	// Sold on, though its playthrough was there; bought again elsewhere.
	sd.do("saying a game was sold", func() error {
		platform := "Switch"
		return sd.s.SetOwned(sd.ctx, sd.u, tide, store.OwnedEdit{Add: []string{"playstation"}, Remove: []string{"physical"}, Platform: &platform})
	})
	// Owned, on playthroughs that don't say where they were.
	sd.owns(moth, "", "epic")
	sd.owns(sd.entries["Attic Arcade"], "Switch", "physical")
	sd.tag(orbit, "cosy")
	sd.tag(lantern, "cosy")
	sd.tag(pastures, "cosy")
	sd.do("adding a recommendation", func() error {
		return sd.s.AddRecommendation(sd.ctx, sd.u, tide, "Jordan", "", "", sd.month(320))
	})
}

// owns says the user owns a game on stores, the physical copy for a console.
func (sd *seeder) owns(entry int64, platform string, stores ...string) {
	sd.do("saying where a game is owned", func() error {
		return sd.s.SetOwned(sd.ctx, sd.u, entry, store.OwnedEdit{Add: stores, Platform: &platform})
	})
}

func (sd *seeder) podcasts() {
	// A podcast followed for years, also counted in last year.
	pod, _ := sd.catalog(podcastFeed{ID: 7700001, Title: "Field Notes Radio", Author: "Example Audio",
		URL: "https://podcasts.example.com/field-notes/feed.xml", ITunes: 1770000001,
		Description: "Naturalists record what they hear on a morning walk, and explain it."}.work(), false)
	sd.pass(pod, store.PassInput{Status: "in_progress", Ongoing: true, Started: sd.month(800)})
	sd.do("adding an activity", func() error { return sd.s.AddActivity(sd.ctx, sd.u, pod, sd.year(365), "", false) })
	sd.do("adding an activity", func() error {
		return sd.s.AddActivity(sd.ctx, sd.u, pod, sd.month(35), "The owl episode", false)
	})
	// As an import leaves it: a sighting in the year the pass started, which the page doesn't repeat.
	sd.do("adding an imported activity", func() error {
		_, err := sd.s.DB.ExecContext(sd.ctx, `INSERT INTO activity (entry_id, pass_id, date, source_ref)
			SELECT ?1, id, ?2, 'demo:sighting' FROM passes WHERE entry_id = ?1`, pod, string(sd.year(800)))
		return err
	})
	sd.do("adding a recommendation", func() error {
		return sd.s.AddRecommendation(sd.ctx, sd.u, pod, "", "A newsletter", "", sd.month(420))
	})
}

func (sd *seeder) events() {
	// Concerts, with company, in two cities.
	gig := sd.add("live_event", "Paper Kites in Spring", sd.day(165), 0, false)
	sd.pass(gig, store.PassInput{Status: "done", Started: sd.day(165), Finished: sd.day(165), Score: 9,
		Venue: "Riverside Hall", City: "Chicago", Performers: "The Paper Kites", Companions: []string{"Alex", "Sam"}})
	fado := sd.add("live_event", "Fado at the Old Depot", sd.day(390), 0, false)
	sd.pass(fado, store.PassInput{Status: "done", Started: sd.day(390), Finished: sd.day(390), Score: 8,
		Venue: "The Old Tram Depot", City: "Lisbon", Performers: "Marta Pinto Trio", Companions: []string{"the twins"}})

	// An old one with only the venue remembered, no city.
	choir := sd.add("live_event", "The Lantern Choir", sd.day(1130), 0, false)
	sd.pass(choir, store.PassInput{Status: "done", Started: sd.day(1130), Finished: sd.day(1130), Score: 7, Venue: "St Orla's"})

	other := sd.add("other", "Museum of Small Things (exhibition)", sd.released(0), 0, false)
	sd.done(other, 75, 7)
}

func (sd *seeder) boardGames() {
	y := sd.yearsAgo
	// Board games: plays, competitive and co-op, and an entry score.
	harbour, _ := sd.catalog(bggGame{ID: 8800001, Name: "Harbour Masters", Year: y(5), Players: [2]int{2, 5}, Minutes: 60,
		Designer: "Lena Hart", Description: "Build piers, bid for cargo and race the tide.\n\n\"Ships don't wait.\"",
		Escaped: "Build piers, bid for cargo and race the tide.&#10;&#10;&quot;Ships don't wait.&quot;"}.work(), false)
	sd.play(harbour, store.PlayInput{Date: sd.day(90), Outcome: "competitive", Played: true, IWon: true, MyScore: 54, Others: []string{"Alex", "Sam"}})
	jordans := store.PlayInput{Date: sd.day(47), Outcome: "competitive", Played: true, MyScore: 41, Others: []string{"Alex", "Jordan"}, Winners: []string{"Alex"}}
	misheard := sd.play(harbour, jordans)
	sd.play(harbour, store.PlayInput{Date: sd.day(12), Outcome: "unfinished", Played: true, Others: []string{"the twins"}, Notes: "Called it at midnight."})
	sd.play(harbour, store.PlayInput{Date: sd.day(150), Outcome: "competitive", Played: true, MyScore: 38, Others: []string{"Sam"}, Winners: []string{"Sam"}})
	sd.play(harbour, store.PlayInput{Date: sd.day(210), Outcome: "competitive", Played: true, IWon: true, MyScore: 47, Others: []string{"Alex", "Riley"}, Notes: "First game with the long pier."})
	// Logged with the wrong winner, and put right since.
	jordans.Winners = []string{"Jordan"}
	sd.do("correcting a play", func() error { return sd.s.UpdatePlay(sd.ctx, sd.u, misheard, jordans) })
	sd.do("scoring a board game", func() error { return sd.s.RateEntry(sd.ctx, sd.u, harbour, store.Rating{Score: 8}) })
	rescue, _ := sd.catalog(bggGame{ID: 8800002, Name: "Lighthouse Rescue", Year: y(3), Players: [2]int{1, 4}, Minutes: 45,
		Designer: "Oskar Brandt", Description: "Keep the lamp lit and the boats off the rocks, together.",
		Escaped: "Keep the lamp lit and the boats off the rocks, together."}.work(), false)
	sd.play(rescue, store.PlayInput{Date: sd.day(28), Outcome: "coop_win", Played: true, Others: []string{"Sam"}})
	sd.play(rescue, store.PlayInput{Date: sd.day(400), Outcome: "coop_loss", Played: true, Others: []string{"Sam", "Riley"}})
	sd.do("giving a board game no score", func() error { return sd.s.RateEntry(sd.ctx, sd.u, rescue, store.Rating{Declined: true}) })
	// A play logged by mistake, in the Trash.
	oops := sd.play(rescue, store.PlayInput{Date: sd.day(27), Outcome: "coop_win", Played: true, Others: []string{"Sam"}})
	sd.do("trashing a play", func() error { _, err := sd.s.TrashPlay(sd.ctx, sd.u, oops); return err })
	// Sam came along twice, once as the duplicate Sammy: merged, the
	// play keeps Sam once and Sam keeps Sammy's notes.
	sd.play(rescue, store.PlayInput{Date: sd.day(200), Outcome: "coop_win", Played: true, Others: []string{"Sam", "Sammy"}})
	sd.do("merging people", func() error { return sd.s.MergePeople(sd.ctx, sd.u, sd.persons["Sam"], sd.persons["Sammy"]) })
}

func (sd *seeder) backlog() {
	// The backlog, in order: provider works and custom ones.
	sd.catalog(tmdbWork{ID: 910020, Title: "The Unfinished Map", Released: sd.date(0, 10), Catalan: "El mapa inacabat", Runtime: 142,
		Overview: "A sequel nobody expected to the film nobody saw."}.movie(), true)
	sd.catalog(openLibraryBook{Key: "OL999800003W", Title: "Orchards of the North", Author: "June Okafor", Year: sd.yearsAgo(2), Cover: 999800003,
		Description: "Three generations tend the same apple orchard while the valley around it empties."}.work(), true)
	clockwork, _ := sd.catalog(igdbGame{ID: 9910005, Name: "Clockwork Lighthouse", Released: sd.date(0, 90), Steam: 3910005,
		Platforms: [][2]string{{"PC (Microsoft Windows)", "PC"}}, Summary: "Wind the lighthouse, or the sea wins."}.work(), true)
	sd.catalog(igdbGame{ID: 9910006, Name: "Paper Comet", Released: strconv.Itoa(sd.now.Year() + 2),
		Platforms: [][2]string{{"PC (Microsoft Windows)", "PC"}}, Summary: "Fold a comet and see how far it flies."}.work(), true)
	sd.owns(clockwork, "", "gog", "epic", "itch")
	sd.catalog(tmdbWork{ID: 930004, Title: "Kites over Lisbon", Original: "Papagaios sobre Lisboa", Lang: "pt",
		Released: sd.date(1, 70), Status: "Returning Series", Catalan: "Estels sobre Lisboa",
		Overview: "A kite-maker's family, three generations, one shop.",
		Seasons:  []tmdbSeason{{930041, "Temporada 1", sd.date(1, 70), 8}}}.show(sd.now), true)
	// One nobody has started, a sitting of whose is an episode.
	sd.catalog(tmdbWork{ID: 930009, Title: "The Signal Box", Released: sd.date(3, 40), Status: "Ended", Runtime: 47,
		Overview: "A branch line closes, and its last signalman keeps the lamps lit.",
		Seasons:  []tmdbSeason{{930091, "Season 1", sd.date(3, 40), 6}, {930092, "Season 2", sd.date(2, 30), 6}}}.show(sd.now), true)
	sd.add("book", "A Year of Small Rooms", sd.released(3), 0, true)
	sd.add("comic", "There's No Way I'm Inheriting the Lighthouse! Unless..., Vol. 2", sd.released(1), 0, true)
	// An event still to go to: logged on its date, never started.
	sd.add("live_event", "Lanterns on the Water", sd.day(-20), 0, true)
	sd.catalog(tmdbWork{ID: 910021, Title: "Ferryman's Song", Released: sd.date(4, 33), IMDb: "tt9100021", Runtime: 88,
		Overview: "A river ferryman's last crossing."}.movie(), true)
	sd.catalog(tmdbWork{ID: 910022, Title: "Return to the Glass Orchard", Released: sd.date(0, 3), Runtime: 118,
		Collection: 920001, CollectionOf: "The Glass Orchard Collection",
		Overview: "The apprentice, now a master, finds the orchard has stopped growing."}.movie(), true)
	// Short enough for tonight, but not out yet.
	sd.catalog(tmdbWork{ID: 910024, Title: "The Last Timetable", Released: sd.date(-1, 0), Runtime: 96,
		Overview: "A station clerk writes one more timetable for trains that no longer run."}.movie(), true)
	// The Glass Orchard's TMDB collection, shared, with a third film still to come.
	sd.series("tmdb", 920001, tmdbCollection{ID: 920001, Name: "The Glass Orchard Collection", Parts: []tmdbWork{
		{ID: 910090, Title: "The Glass Orchard: Last Harvest", Released: sd.date(-1, 0),
			Overview: "The orchard's last season, and the workshop's."},
		{ID: 910005, Title: "The Glass Orchard", Released: sd.date(5, 60)},
		{ID: 910022, Title: "Return to the Glass Orchard", Released: sd.date(0, 3)},
	}}.series)
	sd.catalog(bggGame{ID: 8800003, Name: "Harbour Masters: Storm Season", Year: sd.yearsAgo(1), Players: [2]int{2, 5}, Minutes: 75,
		Designer: "Lena Hart", Expansion: true, Description: "Storms, insurance, and a sixth player.",
		Escaped: "Storms, insurance, and a sixth player."}.work(), true)
	sd.do("adding a recommendation", func() error {
		return sd.s.AddRecommendation(sd.ctx, sd.u, sd.entries["Ferryman's Song"], "Alex, Sam", "", "Said it's best on a big screen.", sd.month(60))
	})
	// Reordered, and a show's news marked seen: lines in their histories.
	sd.do("moving up the backlog", func() error {
		return sd.s.MoveBacklog(sd.ctx, sd.u, sd.entries["Ferryman's Song"], store.BacklogFilter{}, store.MoveUp)
	})
	sd.do("marking news seen", func() error { return sd.s.SkipNews(sd.ctx, sd.u, sd.entries["The Tidewater Inn"]) })
}

// organize adds what's kept around the entries: tags, recommendations,
// collections, saved views, an edit and the Trash.
func (sd *seeder) organize() {
	ctx, s, u := sd.ctx, sd.s, sd.u
	ferry := sd.entries["Night Ferry"]
	sd.tag(ferry, "cosy")
	sd.do("adding a recommendation", func() error {
		return s.AddRecommendation(ctx, u, ferry, "Alex", "", "Said season 2 is the best.", sd.month(450))
	})
	// A franchise across types, a creator, and a list of the user's own.
	sd.collect("Glass Orchard", "franchise", sd.entries["The Glass Orchard"], sd.entries["Return to the Glass Orchard"])
	sd.collect("Tomás Ferrer", "creator", sd.entries["The Cartographer's Daughter"], sd.entries["Under the Copper Sky"])
	sd.collect("Rainy Sunday", "custom", sd.entries["Atlas of Rain"], sd.entries["Field Notes Radio"], sd.entries["Tidebound"])
	sd.do("describing a collection", func() error {
		col, err := s.CollectionByName(ctx, u, "Rainy Sunday", "custom")
		if err != nil {
			return err
		}
		return s.UpdateCollection(ctx, u, col, "Rainy Sunday", "custom",
			"For when it's pouring. <b>Not bold</b>, <script>alert(1)</script>, [not a link](javascript:alert(1)), "+
				"[nor this](/../../etc/passwd), # not a heading, `not code`. Forecast: "+
				"https://example.com/weather/the-complete-hourly-rainfall-forecast-for-every-valley-in-the-region-this-season")
	})
	sd.do("saving a view", func() error {
		_, err := s.SaveView(ctx, u, "Finished games", "status=done&type=game") // as the library encodes it
		return err
	})
	sd.do("saving a view", func() error {
		_, err := s.SaveView(ctx, u, "Gigs in Lisbon", "city=Lisbon&type=live_event")
		return err
	})
	// Everything so far was logged a few days back, so the edits below
	// give their entries' histories more than one day.
	sd.do("aging the history", func() error {
		_, err := s.DB.ExecContext(ctx, `UPDATE change_log SET at = strftime('%Y-%m-%dT%H:%M:%SZ', at, '-3 days') WHERE user_id = ?`, u)
		return err
	})
	// A custom work renamed and given genres: its history has an edit to undo.
	sd.do("editing an entry", func() error {
		_, err := s.UpdateEntry(ctx, u, sd.entries["Harbour Lights"], store.EntryEdit{Title: "Harbour Lights", ReleaseDate: sd.released(1),
			Notes: "Saw it on a plane.", Genres: []string{"drama", "music"}})
		return err
	})
	// A custom work entered as the wrong type, then corrected.
	miniseries := sd.add("movie", "The Long Tide", sd.released(30), 0, false)
	sd.do("changing a work's type", func() error {
		_, err := s.UpdateEntry(ctx, u, miniseries, store.EntryEdit{Title: "The Long Tide", ReleaseDate: sd.released(30), Type: "show"})
		return err
	})
	// Something in the Trash, and a pass trashed from a kept entry.
	dup := sd.add("movie", "Paper Moons (duplicate)", sd.released(2), 0, false)
	sd.do("trashing an entry", func() error { return s.TrashEntry(ctx, u, dup) })
	extra := sd.done(sd.entries["A Quiet Orbit"], 499, 7)
	sd.do("trashing a pass", func() error { return s.TrashPass(ctx, u, extra) })
}

// health adds what the library health page finds (the custom works
// without a cover are already there): a film in twice, from TMDB and
// entered by hand, a book read the year before it came out, a person
// typed twice and one named like another's alias; and a title without a
// cover the user said isn't a problem. A pass dated in the
// future would be one too, but nothing here is dated after now
// (TestSeed).
func (sd *seeder) health() {
	crossing, _ := sd.catalog(tmdbWork{ID: 910040, Title: "Low Tide Crossing", Released: sd.date(4, 20), IMDb: "tt9100040",
		Overview: "Strangers share a cabin on the overnight crossing."}.movie(), false)
	// Zoe, typed without the accent, becomes a second Zoë.
	sd.pass(crossing, store.PassInput{Status: "done", Started: sd.day(1200), Finished: sd.day(1200), Score: 7,
		Companions: []string{"Zoe"}})
	// The same film added by hand before, with no year: that watch, scored
	// otherwise, and an earlier one.
	again := sd.add("movie", "Low Tide Crossing", "", 0, false)
	sd.done(again, 1300, 0)
	sd.done(again, 1200, 8)
	sd.tag(again, "ferries")
	sd.do("recommending", func() error { return sd.s.AddRecommendation(sd.ctx, sd.u, again, "Morgan", "", "", "") })
	sd.do("noting", func() error {
		_, err := sd.s.UpdateEntry(sd.ctx, sd.u, again, store.EntryEdit{Title: "Low Tide Crossing", Notes: "The one with the lighthouse at the end."})
		return err
	})

	// A book from both of its sources, wanted again.
	sd.catalog(hardcoverBook{ID: 970030, Title: "Ninety Lanterns", Slug: "ninety-lanterns",
		Released: fmt.Sprintf("%d-10-08", sd.yearsAgo(9)), Pages: 344, Authors: []string{"June Okafor"},
		Description: "A lamplighter's daughter keeps a harbour town lit through the longest winter on record."}.work(), true)

	// The anime show entered by hand before, its seasons numbered as they
	// were watched: two that AniList has too, and one it doesn't.
	courier := sd.entries["Starlight Courier"]
	byHand := sd.add("show", "Starlight Courier", "", 5, false)
	sd.entries["Starlight Courier"] = courier
	if ss := sd.seasons(byHand); len(ss) == 5 {
		sd.pass(byHand, store.PassInput{SeasonID: ss[0].ID, Status: "done", Started: sd.day(600), Finished: sd.day(560), Score: 8, Companions: []string{"Alex"}})
		sd.pass(byHand, store.PassInput{SeasonID: ss[1].ID, Status: "done", Started: sd.day(120), Finished: sd.day(95), Score: 7})
		sd.pass(byHand, store.PassInput{SeasonID: ss[4].ID, Status: "done", Finished: sd.day(210), Notes: "The recap special."})
	}

	// Read the year before it came out, as written down.
	salt := sd.add("book", "The Salt Archive", sd.released(0), 0, false)
	sd.pass(salt, store.PassInput{Status: "done", Started: sd.day(400), Finished: sd.day(390), Score: 6})

	// Mo, added on their own, is also Morgan's alias.
	sd.do("adding a person", func() error { _, err := sd.s.AddPerson(sd.ctx, sd.u, "Mo"); return err })
	sd.do("editing a person", func() error {
		return sd.s.UpdatePerson(sd.ctx, sd.u, sd.persons["Morgan"], "Morgan", "", []string{"the twins", "Mo"})
	})

	// A home video entered by hand will never have a cover: not a
	// problem, the user said.
	trip := sd.add("movie", "Lake Weekend (home video)", "", 0, false)
	sd.done(trip, 220, 0)
	sd.do("dismissing a problem", func() error {
		_, err := sd.s.DismissHealth(sd.ctx, sd.u, sd.day(0), store.HealthCovers, trip, 0)
		return err
	})
}
