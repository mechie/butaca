package demo

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/mechie/butaca/internal/antennapod"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/jobs"
	matching "github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/store/storetest"
)

// The imports and syncs: history the Keep import brought in (custom
// works, matched afterwards), and, through the same store calls the
// commands make, an AntennaPod import, the review queue in every state,
// and a Steam library.

// keepHistory adds history from years before the app, as the Keep import
// left it.
func (sd *seeder) keepHistory() {
	ctx, s, u := sd.ctx, sd.s, sd.u
	y := func(n int) fuzzy.Date { return fuzzy.Date(fmt.Sprint(sd.yearsAgo(n))) }
	done := func(years int, companions ...string) []storetest.ImportedPass {
		return []storetest.ImportedPass{{PassInput: store.PassInput{Status: "done", Started: y(years), Finished: y(years),
			Companions: companions}}}
	}
	pass := func(season int, in store.PassInput) storetest.ImportedPass {
		return storetest.ImportedPass{Season: season, PassInput: in}
	}
	entry := func(typ, title string) store.NewEntry { return store.NewEntry{Type: typ, Title: title} }
	works := []storetest.ImportedWork{
		{NewEntry: entry("movie", "The Long Way Round"), Hints: store.ImportHints{Key: "movie:the-long-way-round", Year: sd.yearsAgo(9)},
			Passes: done(4, "A")},
		{NewEntry: entry("book", "Winter in the Valley"), Hints: store.ImportHints{Key: "book:winter-in-the-valley", Year: sd.yearsAgo(6),
			Creator: "R. Okafor", Series: "Valley Quartet", SeriesIndex: 1}, Recommenders: []string{"Sam"}, Passes: done(5)},
		{NewEntry: store.NewEntry{Type: "show", Title: "Harbour Watch", Seasons: 2}, Hints: store.ImportHints{Key: "show:harbour-watch"},
			Passes: []storetest.ImportedPass{
				pass(1, store.PassInput{Status: "done", Started: y(4), Finished: y(4)}),
				pass(2, store.PassInput{Status: "done", Started: y(3), Finished: y(3), Companions: []string{"S&J"}}),
			}},
		{NewEntry: entry("game", "Ironbark"), Hints: store.ImportHints{Key: "game:ironbark"},
			Passes: []storetest.ImportedPass{pass(0, store.PassInput{Status: "done", Started: y(3), Finished: y(3),
				Platform: "PC", Hours: 30, Completion: "beaten"})}},
		{NewEntry: entry("board_game", "Lantern Lake"), Hints: store.ImportHints{Key: "board_game:lantern-lake"},
			Plays: []store.PlayInput{{Date: y(4), Outcome: "competitive", Played: true, IWon: true, Others: []string{"S&J"}}}},
		{NewEntry: entry("movie", "Sunday Rain"), Hints: store.ImportHints{Key: "movie:sunday-rain"}, Passes: done(4)},
		{NewEntry: store.NewEntry{Type: "show", Title: "Clockwork Moon", Seasons: 2},
			Hints: store.ImportHints{Key: "show:clockwork-moon", Anime: true, SeasonTitles: map[int]string{2: "The Silver Arc"}},
			Passes: []storetest.ImportedPass{
				pass(1, store.PassInput{Status: "done", Started: y(5), Finished: y(5)}),
				pass(2, store.PassInput{Status: "dropped", Started: y(4), Notes: "Lost track."}),
			}},
		{NewEntry: store.NewEntry{Type: "show", Title: "Paper Comet", Seasons: 1},
			Hints:  store.ImportHints{Key: "show:paper-comet", Anime: true},
			Passes: []storetest.ImportedPass{pass(1, store.PassInput{Status: "done", Started: y(3), Finished: y(3)})}},
		{NewEntry: entry("movie", "Velvet Tide"), Hints: store.ImportHints{Key: "movie:velvet-tide"}, Passes: done(6)},
		{NewEntry: entry("movie", "Lighthouse Keeper"),
			Hints: store.ImportHints{Key: "movie:the-lighthouse-keeper", AltTitles: []string{"The Lighthouse Keeper"}}, Passes: done(6, "Alex")},
		{NewEntry: store.NewEntry{Type: "book", Title: "The Salt Road", Backlog: true},
			Hints: store.ImportHints{Key: "book:the-salt-road", Creator: "Hedda Brink"}},
		// Real works, for the demo site's review queue (see matches).
		{NewEntry: entry("book", "Wind in the Willows"),
			Hints: store.ImportHints{Key: "book:wind-in-the-willows", Creator: "Kenneth Grahame"}, Passes: done(8)},
		{NewEntry: entry("movie", "Kumo to Tulip"), Hints: store.ImportHints{Key: "movie:kumo-to-tulip", Anime: true}, Passes: done(2)},
	}
	for _, w := range works {
		sd.do("adding imported history", func() error { _, err := storetest.Add(ctx, s, u, w); return err })
	}
}

// antennaPod imports three podcasts from a backup: one finished, one
// paused, one still being listened to.
func (sd *seeder) antennaPod() {
	ago := func(days int) time.Time { return sd.now.AddDate(0, 0, -days).Truncate(time.Hour) }
	feeds := []antennapod.Feed{
		{URL: "https://podcasts.example.com/tidepool/feed.xml", Title: "The Tidepool Hour", Author: "Example Audio",
			Link: "https://podcasts.example.com/tidepool", State: antennapod.Subscribed, Episodes: 20, Played: 20,
			Newest: ago(420), Listens: []time.Time{ago(700), ago(560), ago(450)}},
		{URL: "https://podcasts.example.com/night-shift/feed.xml", Title: "Night Shift Stories", Author: "Two Nurses",
			State: antennapod.NotSubscribed, Episodes: 50, Played: 12, Newest: ago(10), Listens: []time.Time{ago(300), ago(250)}},
		{URL: "https://podcasts.example.com/commute-quiz/feed.xml", Title: "Morning Commute Quiz", Author: "Example Audio",
			State: antennapod.Subscribed, Episodes: 200, Played: 40, Newest: ago(2), Listens: []time.Time{ago(90), ago(30), ago(5)}},
	}
	plan := antennapod.Assemble(feeds, sd.now.Location())
	sd.do("importing from AntennaPod", func() error {
		_, err := sd.s.ImportAntennaPod(sd.ctx, sd.u, plan, false)
		return err
	})
}

// matches queues the imported works for matching and settles each the
// way the matching jobs and the review queue would.
func (sd *seeder) matches() {
	ctx, s, u := sd.ctx, sd.s, sd.u
	sd.do("queueing matches", func() error { _, err := s.QueueImportMatches(ctx, u); return err })
	if sd.err != nil {
		return
	}
	pending, err := s.Matches(ctx, u, store.MatchPending, store.Window{Limit: 100})
	if err != nil {
		sd.err = err
		return
	}
	byTitle := map[string]int64{}
	for _, m := range pending {
		byTitle[m.Title] = m.ID
	}
	match := func(title string) int64 {
		id, ok := byTitle[title]
		if !ok && sd.err == nil {
			sd.err = fmt.Errorf("no match for %q", title)
		}
		return id
	}
	y := sd.released
	accept := func(title string, cw catalogWork, by string, score float64) {
		// A second library in the database: its AntennaPod import found
		// the Podcast Index work the first one's match made, so there is
		// nothing to accept.
		if _, ok := byTitle[title]; !ok && cw.Source == "podcastindex" {
			return
		}
		sd.do("accepting "+title, func() error {
			res, err := s.AcceptMatch(ctx, u, match(title), cw.CatalogWork, by, score)
			sd.entries[cw.Title] = res.EntryID
			return err
		})
	}
	review := func(title, note string, cands ...store.MatchCandidate) {
		sd.do("reviewing "+title, func() error { return s.SetMatchReview(ctx, u, match(title), cands, note) })
	}

	// Matched by the job, unseen: now a TMDB film, its passes kept.
	accept("The Long Way Round", tmdbWork{ID: 910030, Title: "The Long Way Round", Released: sd.date(9, 80), IMDb: "tt9100030",
		Overview: "Two brothers drive their late father's van across the country, the slow way."}.movie(), "auto", 0.97)
	// Picked in the review queue: the same TMDB film as an entry already
	// in the library, so the two merge and the older watch joins it.
	accept("Velvet Tide", tmdbWork{ID: 910010, Title: "Velvet Tide", Released: sd.date(11, 90), IMDb: "tt9100010",
		Overview: "A jazz singer returns to the seaside town where her band broke up."}.movie(), "user", 0.92)
	accept("The Tidepool Hour", podcastFeed{ID: 7700002, Title: "The Tidepool Hour", Author: "Example Audio",
		URL: "https://podcasts.example.com/tidepool/feed.xml", ITunes: 1770000002,
		Description: "A marine biologist and a comedian go rock-pooling, every week, whatever the weather."}.work(), "auto", 1)

	// Waiting for the user, with candidates: each links to its page at
	// the provider, but a Hardcover one only with the slug its search
	// gave (the second has none).
	review("Winter in the Valley", "",
		store.MatchCandidate{Source: "hardcover", ID: "970010", Title: "Winter in the Valley", ReleaseDate: y(6),
			Hint: "Rosa Okafor · Valley Quartet", Overview: "A schoolteacher snowed in with the village's only radio.", Score: 0.86,
			URL: "https://hardcover.app/books/winter-in-the-valley"},
		store.MatchCandidate{Source: "openlibrary", ID: "OL999800010W", Title: "Winter in the Valley", ReleaseDate: y(6), Hint: "Rosa Okafor", Score: 0.81},
		store.MatchCandidate{Source: "hardcover", ID: "970011", Title: "Winter in the Valley: Stories", ReleaseDate: y(31), Hint: "M. Okafor", Score: 0.58},
	)
	review("Harbour Watch", "Two shows share this title.",
		store.MatchCandidate{Source: "tmdb", ID: "930010", Title: "Harbour Watch", ReleaseDate: y(6), Hint: "2 seasons",
			Overview: "Coastguard volunteers on a small island.", Score: 0.74},
		store.MatchCandidate{Source: "tmdb", ID: "930011", Title: "Harbour Watch", OriginalTitle: "Havnevagten", ReleaseDate: y(24),
			Overview: "A 1990s Danish police drama.", Score: 0.55},
	)
	// The best candidate is already in the library: picking it opens the
	// page that merges the two.
	review("Lighthouse Keeper", "",
		store.MatchCandidate{Source: "tmdb", ID: "910001", Title: "The Lighthouse Keeper", ReleaseDate: y(7), Score: 0.93},
		store.MatchCandidate{Source: "tmdb", ID: "910031", Title: "The Lighthouse Keepers", ReleaseDate: y(40), Score: 0.71},
	)
	review("Morning Commute Quiz", "",
		store.MatchCandidate{Source: "podcastindex", ID: "7700003", Title: "Morning Commute Quiz", Hint: "Example Audio", Score: 0.9},
		store.MatchCandidate{Source: "podcastindex", ID: "7700004", Title: "The Commute Quiz", Hint: "Another Network", Score: 0.62},
	)
	// Real works with their real Open Library and AniList IDs: the demo
	// site has those two providers and fetches a pick live, which an
	// invented ID would fail.
	review("Wind in the Willows", "",
		store.MatchCandidate{Source: "openlibrary", ID: "OL28570037W", Title: "The Wind in the Willows", ReleaseDate: "1908",
			Hint: "Kenneth Grahame", Score: 0.95},
		store.MatchCandidate{Source: "openlibrary", ID: "OL476840W", Title: "Toad of Toad Hall", ReleaseDate: "1929",
			Hint: "A. A. Milne", Score: 0.41},
	)
	review("Kumo to Tulip", "",
		aniListMedia{ID: 3990, Format: "MOVIE", Romaji: "Kumo to Tulip", Episodes: 1}.described(
			store.MatchCandidate{Source: "anilist", ID: "3990", Title: "Kumo to Tulip", OriginalTitle: "くもとちゅうりっぷ",
				ReleaseDate: "1943-04-15", Score: 0.9}, "movie"),
	)
	sd.animeReview(match("Clockwork Moon"))
	sd.animeGone(match("Paper Comet"))

	// A TMDB film that is anime, found by the daily job: review offers
	// AniList's entry, or keeping it on TMDB.
	sd.do("finding anime on TMDB", func() error { _, err := sd.shared.QueueAnimeMoves(ctx, 20); return err })
	if sd.err == nil {
		moving, err := s.Matches(ctx, u, store.MatchPending, store.Window{Limit: 100})
		if err != nil {
			sd.err = err
			return
		}
		for _, m := range moving {
			if m.Hints.FromTMDB {
				sd.do("reviewing a move", func() error {
					festival := aniListMedia{ID: 963001, Format: "MOVIE", English: "Lantern Festival", Romaji: "Chouchin Matsuri",
						Episodes: 1, Studio: "Studio Example"}
					return s.SetMatchReview(ctx, u, m.ID, []store.MatchCandidate{
						festival.described(store.MatchCandidate{Source: "anilist", ID: "963001", Title: "Lantern Festival",
							OriginalTitle: "Chouchin Matsuri", ReleaseDate: y(3), Score: 0.88}, "movie"),
					}, "")
				})
			}
		}
	}

	sd.do("failing a match", func() error { return s.FailMatch(ctx, u, match("Ironbark"), "igdb: HTTP 503") })
	sd.do("keeping a work custom", func() error { return s.KeepCustom(ctx, u, match("Lantern Lake")) })
	// Left pending, their jobs for when no demo runs any more, under a
	// key of their own so that asking again matches them at once.
	q := &jobs.Queue{DB: s.DB}
	for _, title := range []string{"Sunday Rain", "The Salt Road", "Night Shift Stories"} {
		sd.do("queueing "+title, func() error {
			id := match(title)
			return q.Enqueue(ctx, matching.Kind, fmt.Sprint("later:", id), map[string]any{"user_id": u, "match_id": id}, sd.now.AddDate(100, 0, 0))
		})
	}
}

// animeReview puts an imported anime show in review with its proposal:
// the picked AniList entry, its walked chain, and which imported season
// is which chain season (one by number, one by its title).
func (sd *seeder) animeReview(matchID int64) {
	ctx, s, u := sd.ctx, sd.s, sd.u
	y := sd.yearsAgo
	moon := []aniListMedia{
		{ID: 962001, Mal: 862001, Format: "TV", Status: "FINISHED", English: "Clockwork Moon", Romaji: "Tokei Jikake no Tsuki",
			Native: "時計仕掛けの月", Start: [3]int{y(6), 4, 2}, Episodes: 12, Studio: "Studio Example"},
		{ID: 962002, Mal: 862002, Format: "TV", Status: "FINISHED", Romaji: "Tokei Jikake no Tsuki: Gin no Shou",
			English: "Clockwork Moon: The Silver Arc", Native: "時計仕掛けの月 銀の章", Start: [3]int{y(5), 10, 5}, Episodes: 12, Studio: "Studio Example"},
		{ID: 962003, Mal: 862003, Format: "MOVIE", Status: "FINISHED", English: "Clockwork Moon: Eclipse", Romaji: "Tokei Jikake no Tsuki: Gesshoku",
			Native: "時計仕掛けの月 月食", Start: [3]int{y(4), 8, 20}, Episodes: 1, Studio: "Studio Example"},
	}
	sd.do("reviewing Clockwork Moon", func() error {
		return s.SetMatchReview(ctx, u, matchID, []store.MatchCandidate{
			moon[0].described(store.MatchCandidate{Source: "anilist", ID: "962001", Title: "Clockwork Moon",
				OriginalTitle: "Tokei Jikake no Tsuki", ReleaseDate: sd.released(6), Score: 0.91}, "show"),
			moon[2].described(store.MatchCandidate{Source: "anilist", ID: "962003", Title: "Clockwork Moon: Eclipse",
				ReleaseDate: sd.released(4), Score: 0.66}, "movie"),
		}, "")
	})
	if sd.err != nil {
		return
	}
	seasons, err := s.KeepSeasons(ctx, u, matchID)
	if err != nil || len(seasons) != 2 {
		sd.err = fmt.Errorf("the seasons of Clockwork Moon: %d, %v", len(seasons), err)
		return
	}
	walked, err := json.Marshal(chain(moon))
	if err != nil {
		sd.err = err
		return
	}
	// The entry is picked first (its walk queued), then the walk's result
	// fills the proposal in.
	sd.do("picking an anime entry", func() error {
		return s.PickAnime(ctx, u, matchID, 962001, 0.91, "auto")
	})
	sd.do("proposing seasons", func() error {
		_, err := s.SetAnimeWalk(ctx, u, matchID, store.AnimeProposal{Seed: 962001, Chain: walked,
			Seasons: []store.SeasonMapping{
				{WorkID: seasons[0].WorkID, AniList: 962001, How: "number", Sure: true},
				{WorkID: seasons[1].WorkID, AniList: 962002, How: "title", Score: 0.84},
			}})
		return err
	})
}

// animeGone puts an imported anime show in review on an AniList entry
// whose walk found it gone: the review shows the walk's note.
func (sd *seeder) animeGone(matchID int64) {
	ctx, s, u := sd.ctx, sd.s, sd.u
	comet := aniListMedia{ID: 964001, Mal: 864001, Format: "TV", Status: "FINISHED", English: "Paper Comet", Romaji: "Kami no Suisei",
		Start: [3]int{sd.yearsAgo(4), 1, 8}, Episodes: 12, Studio: "Studio Example"}
	sd.do("reviewing Paper Comet", func() error {
		return s.SetMatchReview(ctx, u, matchID, []store.MatchCandidate{
			comet.described(store.MatchCandidate{Source: "anilist", ID: "964001", Title: "Paper Comet",
				OriginalTitle: "Kami no Suisei", ReleaseDate: sd.released(4), Score: 0.89}, "show"),
		}, "")
	})
	sd.do("picking a gone anime entry", func() error { return s.PickAnime(ctx, u, matchID, 964001, 0.89, "auto") })
	sd.do("noting the entry gone", func() error {
		// "not_found" is match.NotFound, as the walk job saves it.
		_, err := s.SetAnimeWalk(ctx, u, matchID, store.AnimeProposal{Seed: 964001, Error: "not_found"})
		return err
	})
}

// demoSteamID is account 0's: valid-looking, never anyone's.
const demoSteamID = "76561197960265728"

// steam gives the user a Steam library as a sync would leave it: games
// already tracked (by their Steam app or IGDB game), others played and
// untracked (the inbox), one never played, one ignored, one IGDB hasn't
// been asked about yet. Then the hours sync onto first playthroughs.
func (sd *seeder) steam() {
	ctx, s, u := sd.ctx, sd.s, sd.u
	sd.do("setting the Steam ID", func() error { return s.SetSteamID(ctx, u, demoSteamID) })
	ago := func(days int) time.Time { return sd.now.AddDate(0, 0, -days).Truncate(time.Minute) }
	games := []store.SteamOwned{
		{AppID: 3910001, Name: "Orbit Gardener", Minutes: 2680, LastPlayed: ago(460)},
		{AppID: 3910003, Name: "Lantern Market", Minutes: 810, LastPlayed: ago(2)},
		{AppID: 3910004, Name: "Endless Pastures", Minutes: 7900, LastPlayed: ago(30)},
		{AppID: 3910005, Name: "Clockwork Lighthouse"},
		{AppID: 3910006, Name: "Tidebound", Minutes: 620, LastPlayed: ago(40)},
		{AppID: 3910007, Name: "Copper Canyon Line", Minutes: 340, LastPlayed: ago(75)},
		{AppID: 3910010, Name: "Ridge Runner", Minutes: 600, LastPlayed: ago(15)},
		{AppID: 3910011, Name: "Quiet Harbor Tycoon", Minutes: 95, LastPlayed: ago(120)},
		{AppID: 3910012, Name: "Fog Lamp"},
		{AppID: 3910013, Name: "Benchmark Utility", Minutes: 3, LastPlayed: ago(800)},
		{AppID: 3910014, Name: "Pebble Kingdoms", Minutes: 1500, LastPlayed: ago(60)},
		{AppID: 3910015, Name: "Kite Season", Minutes: 240, LastPlayed: ago(200)},
		{AppID: 3910016, Name: "Harbor Tram Depot", Minutes: 1385, LastPlayed: ago(4)},
		{AppID: 3910017, Name: "Moth Hotel", Minutes: 1950, LastPlayed: ago(590)},
		{AppID: 3910019, Name: "Kettle Station", Minutes: 540, LastPlayed: ago(100)},
		{AppID: 3910018, Name: "Brass Orchard", Minutes: 760, LastPlayed: ago(330)},
	}
	played := sd.playedGames()
	for _, g := range played {
		games = append(games, sd.owned(g))
	}
	sd.steamPlay(games)
	asked := []int64{3910001, 3910003, 3910004, 3910005, 3910006, 3910007, 3910010, 3910012, 3910013, 3910014}
	// Each game with its IGDB cover, but for one IGDB has none of.
	found := map[int64]store.SteamMatch{}
	for app, game := range map[int64]int64{3910001: 9910001, 3910003: 9910003, 3910004: 9910004, 3910005: 9910005, 3910006: 9910002, 3910007: 9910007,
		3910010: 9910010, 3910012: 9910012, 3910014: 9910014} {
		found[app] = store.SteamMatch{Game: game, CoverURL: igdbCoverURL(game)}
	}
	for _, g := range played {
		asked = append(asked, g.app)
		found[g.app] = store.SteamMatch{Game: g.app + 6000000, CoverURL: igdbCoverURL(g.app + 6000000)}
	}
	found[3910014] = store.SteamMatch{Game: 9910014}
	sd.do("matching Steam games", func() error { return s.SetSteamMatches(ctx, u, asked, found, sd.now) })
	sd.do("ignoring a Steam game", func() error { return s.SetSteamIgnored(ctx, u, 3910013, true) })
	sd.do("settling Steam play", func() error { _, err := s.SettleSteamPlay(ctx, u); return err })
	sd.achievements()
}
