package demo

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/mechie/butaca/internal/antennapod"
	"github.com/mechie/butaca/internal/keep"
	"github.com/mechie/butaca/internal/store"
)

// The imports and syncs, through the same store calls the commands make:
// a Keep import of older history (custom works, matched afterwards), an
// AntennaPod import, the review queue in every state, and a Steam
// library.

// keepImport imports a small Keep plan: history from years before the
// app, as keep.Assemble would plan it.
func (sd *seeder) keepImport() {
	y := func(n int) string { return fmt.Sprint(sd.yearsAgo(n)) }
	ref := func(kind string, years, n int) string { return fmt.Sprintf("keep:%s:%s:demo%02d:0", kind, y(years), n) }
	done := func(kind string, n, years int, companions ...string) keep.PlanPass {
		r := ref(kind, years, n)
		return keep.PlanPass{Status: "done", Started: y(years), Finished: y(years), Companions: companions, Ref: r, Order: n,
			Seen: []keep.Sighting{{Year: sd.yearsAgo(years), Ref: r}}}
	}
	won := true
	plan := keep.Plan{Works: []keep.PlanWork{
		{Key: "movie:the-long-way-round", Type: "movie", Title: "The Long Way Round", Year: sd.yearsAgo(9),
			Passes: []keep.PlanPass{done("movies", 1, 4, "A")}},
		{Key: "book:winter-in-the-valley", Type: "book", Title: "Winter in the Valley", Year: sd.yearsAgo(6), Creator: "R. Okafor",
			Series: "Valley Quartet", SeriesIndex: 1, Recommenders: []keep.Rec{{Person: "Sam"}},
			Passes: []keep.PlanPass{done("books", 2, 5)}},
		{Key: "show:harbour-watch", Type: "show", Title: "Harbour Watch", Seasons: 2,
			Passes: []keep.PlanPass{
				{Season: 1, Status: "done", Started: y(4), Finished: y(4), Ref: ref("shows", 4, 3), Order: 3},
				{Season: 2, Status: "done", Started: y(3), Finished: y(3), Ref: ref("shows", 3, 3), Order: 3, Companions: []string{"S&J"}},
			}},
		{Key: "game:ironbark", Type: "game", Title: "Ironbark",
			Passes: []keep.PlanPass{{Status: "done", Started: y(3), Finished: y(3), Platform: "PC", Hours: 30, Completion: "beaten",
				Ref: ref("games", 3, 4), Order: 4}}},
		{Key: "board_game:lantern-lake", Type: "board_game", Title: "Lantern Lake",
			Plays: []keep.PlanPlay{{Play: keep.Play{Date: y(4), Players: []string{"S&J"}, Outcome: "competitive", Won: &won},
				Ref: ref("boardgames", 4, 5)}}},
		{Key: "movie:sunday-rain", Type: "movie", Title: "Sunday Rain", Passes: []keep.PlanPass{done("movies", 6, 4)}},
		{Key: "show:clockwork-moon", Type: "show", Title: "Clockwork Moon", Anime: true, Seasons: 2,
			SeasonTitles: map[int]string{2: "The Silver Arc"},
			Passes: []keep.PlanPass{
				{Season: 1, Status: "done", Started: y(5), Finished: y(5), Ref: ref("anime", 5, 7), Order: 7},
				{Season: 2, Status: "dropped", Started: y(4), Ref: ref("anime", 4, 7), Order: 7, Notes: "Lost track."},
			}},
		{Key: "movie:velvet-tide", Type: "movie", Title: "Velvet Tide", Passes: []keep.PlanPass{done("movies", 8, 6)}},
		{Key: "movie:the-lighthouse-keeper", Type: "movie", Title: "Lighthouse Keeper", AltTitles: []string{"The Lighthouse Keeper"},
			Passes: []keep.PlanPass{done("movies", 9, 6, "Alex")}},
		{Key: "book:the-salt-road", Type: "book", Title: "The Salt Road", Creator: "Hedda Brink", Backlog: true,
			BacklogOrder: [2]int{sd.yearsAgo(3), 10}},
	}}
	sd.do("importing from Keep", func() error {
		_, err := sd.s.ImportKeep(sd.ctx, sd.u, plan, map[string][]string{"S&J": {"Sam", "Jordan"}}, false)
		return err
	})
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
	pending, err := s.Matches(ctx, u, store.MatchPending, 100)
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
		store.MatchCandidate{Source: "openlibrary", ID: "OL9800010W", Title: "Winter in the Valley", ReleaseDate: y(6), Hint: "Rosa Okafor", Score: 0.81},
		store.MatchCandidate{Source: "hardcover", ID: "970011", Title: "Winter in the Valley: Stories", ReleaseDate: y(31), Hint: "M. Okafor", Score: 0.58},
	)
	review("Harbour Watch", "Two shows share this title.",
		store.MatchCandidate{Source: "tmdb", ID: "930010", Title: "Harbour Watch", ReleaseDate: y(6), Hint: "2 seasons",
			Overview: "Coastguard volunteers on a small island.", Score: 0.74},
		store.MatchCandidate{Source: "tmdb", ID: "930011", Title: "Harbour Watch", OriginalTitle: "Havnevagten", ReleaseDate: y(24),
			Overview: "A 1990s Danish police drama.", Score: 0.55},
	)
	// The best candidate is already in the library: accepting merges.
	review("Lighthouse Keeper", "",
		store.MatchCandidate{Source: "tmdb", ID: "910001", Title: "The Lighthouse Keeper", ReleaseDate: y(7), Score: 0.93},
		store.MatchCandidate{Source: "tmdb", ID: "910031", Title: "The Lighthouse Keepers", ReleaseDate: y(40), Score: 0.71},
	)
	review("Morning Commute Quiz", "",
		store.MatchCandidate{Source: "podcastindex", ID: "7700003", Title: "Morning Commute Quiz", Hint: "Example Audio", Score: 0.9},
		store.MatchCandidate{Source: "podcastindex", ID: "7700004", Title: "The Commute Quiz", Hint: "Another Network", Score: 0.62},
	)
	sd.animeReview(match("Clockwork Moon"))

	// A TMDB film that is anime, found by the daily job: review offers
	// AniList's entry, or keeping it on TMDB.
	sd.do("finding anime on TMDB", func() error { _, err := s.QueueAnimeMoves(ctx, 20); return err })
	if sd.err == nil {
		moving, err := s.Matches(ctx, u, store.MatchPending, 100)
		if err != nil {
			sd.err = err
			return
		}
		for _, m := range moving {
			if m.Hints.FromTMDB {
				sd.do("reviewing a move", func() error {
					return s.SetMatchReview(ctx, u, m.ID, []store.MatchCandidate{
						{Source: "anilist", ID: "963001", Title: "Lantern Festival", OriginalTitle: "Chouchin Matsuri", ReleaseDate: y(3),
							Hint: "MOVIE", Score: 0.88},
					}, "")
				})
			}
		}
	}

	sd.do("failing a match", func() error { return s.FailMatch(ctx, u, match("Ironbark"), "igdb: HTTP 503") })
	sd.do("keeping a work custom", func() error { return s.KeepCustom(ctx, u, match("Lantern Lake")) })
	// Left pending: "Sunday Rain", "The Salt Road", "Night Shift Stories".
}

// animeReview puts an imported anime show in review with its proposal:
// the picked AniList entry, its walked chain, and which imported season
// is which chain season (one by number, one by its title).
func (sd *seeder) animeReview(matchID int64) {
	ctx, s, u := sd.ctx, sd.s, sd.u
	y := sd.yearsAgo
	moon := []aniListMedia{
		{ID: 962001, Mal: 862001, Format: "TV", Status: "FINISHED", English: "Clockwork Moon", Romaji: "Tokei Jikake no Tsuki",
			Native: "時計仕掛けの月", Start: [3]int{y(6), 4, 2}, Episodes: 12},
		{ID: 962002, Mal: 862002, Format: "TV", Status: "FINISHED", Romaji: "Tokei Jikake no Tsuki: Gin no Shou",
			English: "Clockwork Moon: The Silver Arc", Native: "時計仕掛けの月 銀の章", Start: [3]int{y(5), 10, 5}, Episodes: 12},
		{ID: 962003, Mal: 862003, Format: "MOVIE", Status: "FINISHED", English: "Clockwork Moon: Eclipse", Romaji: "Tokei Jikake no Tsuki: Gesshoku",
			Native: "時計仕掛けの月 月食", Start: [3]int{y(4), 8, 20}, Episodes: 1},
	}
	sd.do("reviewing Clockwork Moon", func() error {
		return s.SetMatchReview(ctx, u, matchID, []store.MatchCandidate{
			{Source: "anilist", ID: "962001", Title: "Clockwork Moon", OriginalTitle: "Tokei Jikake no Tsuki", ReleaseDate: sd.released(6),
				Hint: "TV · 12 episodes", Score: 0.91},
			{Source: "anilist", ID: "962003", Title: "Clockwork Moon: Eclipse", ReleaseDate: sd.released(4), Hint: "MOVIE", Score: 0.66},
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
		return s.SetAnimeProposal(ctx, u, matchID, store.AnimeProposal{Seed: 962001, Score: 0.91, By: "auto"})
	})
	sd.do("proposing seasons", func() error {
		return s.SetAnimeProposal(ctx, u, matchID, store.AnimeProposal{Seed: 962001, Score: 0.91, By: "auto", Chain: walked,
			Seasons: []store.SeasonMapping{
				{WorkID: seasons[0].WorkID, AniList: 962001, How: "number", Sure: true},
				{WorkID: seasons[1].WorkID, AniList: 962002, How: "title", Score: 0.84},
			}})
	})
}

// steam gives the user a Steam library as a sync would leave it: games
// already tracked (by their Steam app or IGDB game), others played and
// untracked (the inbox), one never played, one ignored, one IGDB hasn't
// been asked about yet. Then the hours sync onto first playthroughs.
func (sd *seeder) steam() {
	ctx, s, u := sd.ctx, sd.s, sd.u
	// Account 0 in SteamID64 form: valid-looking, never anyone's.
	sd.do("setting the Steam ID", func() error { return s.SetSteamID(ctx, u, "76561197960265728") })
	ago := func(days int) time.Time { return sd.now.AddDate(0, 0, -days).Truncate(time.Minute) }
	games := []store.SteamOwned{
		{AppID: 3910001, Name: "Orbit Gardener", Minutes: 2580, LastPlayed: ago(460)},
		{AppID: 3910003, Name: "Lantern Market", Minutes: 810, LastPlayed: ago(2)},
		{AppID: 3910004, Name: "Endless Pastures", Minutes: 7900, LastPlayed: ago(30)},
		{AppID: 3910005, Name: "Clockwork Lighthouse"},
		{AppID: 3910010, Name: "Ridge Runner", Minutes: 600, LastPlayed: ago(15)},
		{AppID: 3910011, Name: "Quiet Harbor Tycoon", Minutes: 95, LastPlayed: ago(120)},
		{AppID: 3910012, Name: "Fog Lamp"},
		{AppID: 3910013, Name: "Benchmark Utility", Minutes: 3, LastPlayed: ago(800)},
		{AppID: 3910014, Name: "Pebble Kingdoms", Minutes: 1500, LastPlayed: ago(60)},
		{AppID: 3910015, Name: "Kite Season", Minutes: 240, LastPlayed: ago(200)},
	}
	sd.do("syncing Steam", func() error { return s.SaveSteamGames(ctx, u, games, sd.now) })
	asked := []int64{3910001, 3910003, 3910004, 3910005, 3910010, 3910012, 3910013, 3910014}
	found := map[int64]int64{3910001: 9910001, 3910003: 9910003, 3910004: 9910004, 3910005: 9910005,
		3910010: 9910010, 3910012: 9910012, 3910014: 9910014}
	sd.do("matching Steam games", func() error { return s.SetSteamMatches(ctx, u, asked, found, sd.now) })
	sd.do("ignoring a Steam game", func() error { return s.SetSteamIgnored(ctx, u, 3910013, true) })
	sd.do("syncing Steam hours", func() error { _, err := s.SyncSteamHours(ctx, u); return err })
}
