//go:build live

// The live tests call the real providers, which every other test fakes:
// they catch an API that changed under the synthetic fixtures. Not part
// of make test; CI runs them weekly (.github/workflows/live.yml). By hand,
// with the app's keys, a few requests per provider, through the app's
// own clients and budgets:
//
//	set -a; . ./.env; set +a
//	make live
//
// A provider without its key is skipped. BUTACA_LIVE_STEAM_ID (a public
// profile) adds the Steam library call.
package main

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
	"github.com/mechie/butaca/internal/provider/epic"
	"github.com/mechie/butaca/internal/provider/gog"
	"github.com/mechie/butaca/internal/provider/igdb"
	"github.com/mechie/butaca/internal/provider/itch"
	"github.com/mechie/butaca/internal/provider/registry"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/provider/tmdb"
	"github.com/mechie/butaca/internal/steamsync"
	"github.com/mechie/butaca/internal/storesync"
)

// liveQueries are well-known works to search for, by "source/type" or
// by type.
var liveQueries = map[string]string{
	"anilist/comic": "Berserk", // AniList's comics are manga
	"movie":         "Spirited Away",
	"show":          "Cowboy Bebop",
	"book":          "The Left Hand of Darkness",
	"comic":         "Watchmen",
	"game":          "Hollow Knight",
	"board_game":    "Carcassonne",
	"podcast":       "Radiolab",
}

func liveSetup(t *testing.T) (config, []provider.Source) {
	t.Helper()
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	// A fresh cache, so every answer is today's.
	d := dbtest.Migrated(t)
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	return cfg, providers(cfg, d, log)
}

// TestLiveProviders searches each provider for a known work of each type
// it serves, fetches the first hit, and checks what the app stores from
// it: an ID, a title, the source's own external ID, the raw snapshot, and
// a description.
func TestLiveProviders(t *testing.T) {
	_, sources := liveSetup(t)
	for _, src := range sources {
		for _, typ := range src.Types() {
			q, ok := liveQueries[src.ID()+"/"+typ]
			if !ok {
				q, ok = liveQueries[typ]
			}
			if !ok {
				continue
			}
			t.Run(src.ID()+"/"+typ, func(t *testing.T) {
				ctx := t.Context()
				cands, err := src.Search(ctx, typ, q)
				if err != nil {
					t.Fatalf("search %q: %v", q, err)
				}
				if len(cands) == 0 {
					t.Fatalf("search %q: no results", q)
				}
				c := cands[0]
				if c.ID == "" || c.Title == "" || c.Source != src.ID() {
					t.Errorf("first candidate: %+v", c)
				}
				w, err := src.Fetch(ctx, typ, c.ID)
				if err != nil {
					t.Fatalf("fetch %s: %v", c.ID, err)
				}
				if w.Title == "" || w.ExternalIDs[src.ID()] == nil || len(w.Raw) == 0 || !json.Valid(w.Raw) {
					t.Errorf("fetched %s: title %q, external IDs %v, %d bytes of snapshot", c.ID, w.Title, w.ExternalIDs, len(w.Raw))
				}
				if src.ID() == "anilist" && typ != "comic" && c.Format == "" {
					t.Errorf("first candidate has no format: %+v", c)
				}
				if typ == "show" && src.ID() == "tmdb" && len(w.Seasons) == 0 {
					t.Errorf("fetched show %s has no seasons", c.ID)
				}
				liveLengths(t, src, typ, c.ID, w.Raw)
				liveGenres(t, src, typ, c.ID, w.Raw)
				if strings.TrimSpace(registry.Lookup(src.ID()).Describe(w.Raw)) == "" {
					t.Errorf("fetched %s: its snapshot no longer describes it", c.ID)
				}
				t.Logf("%s %q (%s): %d candidates, cover %t", c.ID, w.Title, w.ReleaseDate, len(cands), w.CoverURL != "")
			})
		}
	}
}

// liveLengths checks what works' lengths come from: a TMDB film's
// runtime and a show's first season's episodes, an AniList film's
// duration.
func liveLengths(t *testing.T, src provider.Source, typ, id string, raw json.RawMessage) {
	t.Helper()
	var snap struct {
		Runtime int
		Media   struct{ Duration int }
	}
	switch src.ID() + "/" + typ {
	case "tmdb/movie":
		if err := json.Unmarshal(raw, &snap); err != nil || snap.Runtime == 0 {
			t.Errorf("%s has no runtime (%v)", id, err)
		}
	case "anilist/movie":
		if err := json.Unmarshal(raw, &snap); err != nil || snap.Media.Duration == 0 {
			t.Errorf("%s has no duration (%v)", id, err)
		}
	case "tmdb/show":
		body, err := src.(*tmdb.Source).Episodes(t.Context(), id, 1)
		if err != nil {
			t.Fatalf("season 1 of %s: %v", id, err)
		}
		var se tmdb.SeasonEpisodes
		if err := json.Unmarshal(body, &se); err != nil || len(se.Episodes) == 0 || se.Episodes[0].Runtime == nil || se.Episodes[0].AirDate == "" {
			t.Errorf("season 1 of %s: %.200s (%v)", id, body, err)
		}
	}
}

// liveGenres checks that the snapshot holds genres where the provider has
// them, in the shape the migration's views read (0035_genres.sql): a
// work stored with it gets some of Butaca's. It logs the provider's
// names that map to none.
func liveGenres(t *testing.T, src provider.Source, typ, id string, raw json.RawMessage) {
	t.Helper()
	if src.ID() == "comicvine" {
		return // none
	}
	d := dbtest.Migrated(t)
	ctx := t.Context()
	// The triggers set genres after the insert, so RETURNING can't see them.
	res, err := d.ExecContext(ctx, `INSERT INTO works (type, title, external_ids, metadata) VALUES (?, 'Live', json_object(?, ?), ?)`,
		typ, src.ID(), id, string(raw))
	if err != nil {
		t.Fatal(err)
	}
	work, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	var genres sql.NullString
	if err := d.QueryRowContext(ctx, `SELECT genres FROM works WHERE id = ?`, work).Scan(&genres); err != nil {
		t.Fatal(err)
	}
	if !genres.Valid {
		t.Errorf("%s: no genres from its snapshot", id)
	}
	// TMDB's and IGDB's genres are matched by ID: each must still be
	// the genre genre_names names.
	var misnamed sql.NullString
	if err := d.QueryRowContext(ctx, `SELECT group_concat(v.key || ' is ' || v.name || ', not ' || n.name, '; ')
		FROM v_metadata_genres v JOIN genre_names n ON n.vocabulary = v.vocabulary AND n.key = v.key
		WHERE v.work_id = ? AND n.name IS NOT NULL AND n.name <> v.name`, work).Scan(&misnamed); err != nil {
		t.Fatal(err)
	}
	if misnamed.Valid {
		t.Errorf("%s: genre IDs renamed: %s", id, misnamed.String)
	}
	rows, err := d.QueryContext(ctx, `SELECT vocabulary || ': ' || key || ' ' || coalesce(name, '') FROM v_unmapped_genres ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var unmapped []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		unmapped = append(unmapped, n)
	}
	t.Logf("%s genres %s; unmapped %q", id, genres.String, unmapped)
	switch src.ID() {
	case "hardcover":
		// cached_tags isn't in Hardcover's docs: its shape is checked here.
		var snap struct {
			Books []struct {
				CachedTags map[string][]struct {
					Tag   string
					Count int
				} `json:"cached_tags"`
			}
		}
		if err := json.Unmarshal(raw, &snap); err != nil || len(snap.Books) == 0 {
			t.Fatalf("%s: %v", id, err)
		}
		tags := snap.Books[0].CachedTags["Genre"]
		if len(tags) == 0 || tags[0].Tag == "" || tags[0].Count == 0 {
			t.Errorf("%s: cached_tags.Genre %+v", id, tags)
		}
		for i := 1; i < len(tags); i++ {
			if tags[i].Count > tags[i-1].Count {
				t.Errorf("%s: Genre tags not most used first: %+v", id, tags)
				break
			}
		}
	case "anilist":
		if typ != "show" {
			return
		}
		seed, _ := strconv.ParseInt(id, 10, 64)
		ch, err := src.(*anilist.Source).Walk(ctx, seed)
		if err != nil {
			t.Fatalf("walk %s: %v", id, err)
		}
		if len(ch.Seasons) == 0 || len(ch.Seasons[0].Genres) == 0 {
			t.Errorf("walk %s: no genres on its first season", id)
		}
	}
}

// TestLiveWikidata asks Wikidata for Cowboy Bebop's AniList entry from
// its TMDB ID, as the anime linking does.
func TestLiveWikidata(t *testing.T) {
	cfg, _ := liveSetup(t)
	d := dbtest.Migrated(t)
	l := linker(cfg, d, slog.New(slog.DiscardHandler))
	got, err := l.AniListFor(t.Context(), "show", "30991")
	if err != nil || got != "1" {
		t.Errorf("Cowboy Bebop (TMDB 30991) on AniList: %q, %v; want 1", got, err)
	}
}

// TestLiveWikidataDates asks for a film out on a 1 January (Sherlock: The
// Abominable Bride) and one known only to its year (Film, Film, Film).
func TestLiveWikidataDates(t *testing.T) {
	cfg, _ := liveSetup(t)
	l := linker(cfg, dbtest.Migrated(t), slog.New(slog.DiscardHandler))
	got, err := l.ReleaseDays(t.Context(), []string{"379170", "90001"}, []string{"65715"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got.Movies["379170"], "2016-01-01") || len(got.Movies["90001"]) != 0 || !slices.Contains(got.Shows["65715"], "2016-01-01") {
		t.Errorf("release days %+v", got)
	}
}

// TestLiveIGDBSteam maps Steam apps to IGDB games and their covers, as
// the Steam sync does: Portal 2 (620) and an app ID no game has.
func TestLiveIGDBSteam(t *testing.T) {
	_, sources := liveSetup(t)
	var m steamsync.Matcher
	for _, src := range sources {
		if mm, ok := src.(steamsync.Matcher); ok {
			m = mm
		}
	}
	if m == nil {
		t.Skip("needs IGDB")
	}
	got, err := m.SteamGames(t.Context(), []int64{620, 1})
	if err != nil {
		t.Fatal(err)
	}
	g, ok := got[620]
	if !ok || g.ID <= 0 || !strings.HasPrefix(g.CoverURL, "https://images.igdb.com/") || len(got) != 1 {
		t.Errorf("mapped %+v", got)
	}
	t.Logf("620 is IGDB %d, cover %s", g.ID, g.CoverURL)
}

// TestLiveEpicRefusals checks, without an account, that Epic still takes
// the launcher's client and names what it refuses as the sync expects.
func TestLiveEpicRefusals(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	api := epic.New(provider.NewClient("epic-account", userAgent(), epic.AuthLimits, nil, log),
		provider.NewClient("epic", userAgent(), epic.Limits, nil, log))
	if _, err := api.Connect(t.Context(), strings.Repeat("0", 32)); !errors.Is(err, storesync.ErrInput) {
		t.Errorf("a made-up code: %v", err)
	}
	if _, err := api.Games(t.Context(), "made-up", func(string) error { return nil }); !errors.Is(err, storesync.ErrSignedOut) {
		t.Errorf("a made-up refresh token: %v", err)
	}
	if err := api.End(t.Context(), "made-up"); err != nil {
		t.Errorf("ending with a made-up refresh token: %v", err)
	}
}

// TestLiveIGDBStores finds other stores' games by their IDs and titles, as
// their syncs do.
func TestLiveIGDBStores(t *testing.T) {
	_, sources := liveSetup(t)
	var m storesync.Matcher
	for _, src := range sources {
		if mm, ok := src.(storesync.Matcher); ok {
			m = mm
		}
	}
	if m == nil {
		t.Skip("needs IGDB")
	}
	ctx := t.Context()
	// The Witcher 3, its Game of the Year Edition, and an ID no game has.
	byID, err := m.StoreGames(ctx, igdb.StoreSources["gog"], []string{"1207664643", "1640424747", "9999999999999"})
	if err != nil {
		t.Fatal(err)
	}
	if g := byID["1640424747"]; g.ID != 1942 || !strings.HasPrefix(g.CoverURL, "https://images.igdb.com/") || len(byID) > 2 {
		t.Errorf("by ID %+v", byID)
	}
	// Other numerals, another case, an edition, two games of which one is on
	// Epic, two that both are, a DLC and a soundtrack.
	byTitle, err := m.GamesByTitle(ctx, []string{"Baldur's Gate 3", "OUTER WILDS", "Dishonored® - Definitive Edition", "Hades", "Doom",
		"Cyberpunk 2077: Phantom Liberty", "Celeste Original Soundtrack"}, igdb.StoreSources["epic"])
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for name, g := range byTitle {
		got[name] = g.ID
	}
	if want := map[string]int64{"Baldur's Gate 3": 119171, "OUTER WILDS": 11737, "Dishonored® - Definitive Edition": 533, "Hades": 113112}; !maps.Equal(got, want) {
		t.Errorf("by title %v, want %v", got, want)
	}
	covers, err := m.GamesByID(ctx, []int64{1942})
	if err != nil || !strings.HasPrefix(covers[1942].CoverURL, "https://images.igdb.com/") {
		t.Errorf("covers %v, %v", covers, err)
	}
}

// TestLiveItch checks that itch.io still refuses a token and a sign-in as
// the client expects; what it answers good ones takes an account.
func TestLiveItch(t *testing.T) {
	a := itch.New(provider.NewClient("itch", userAgent(), itch.Limits, nil, slog.New(slog.DiscardHandler)))
	if _, err := a.Games(t.Context(), strings.Repeat("notoken", 6), nil); !errors.Is(err, storesync.ErrSignedOut) {
		t.Errorf("an invented token: %v", err)
	}
	if _, err := a.SignedIn(t.Context(), "nocode", strings.Repeat("v", 43)); !errors.Is(err, storesync.ErrInput) {
		t.Errorf("an invented sign-in: %v", err)
	}
	if err := a.End(t.Context(), strings.Repeat("notoken", 6)); err != nil {
		t.Errorf("ending an invented token: %v", err)
	}
}

// TestLiveGOG checks that GOG still answers the client, with no such
// profile, and cuts a game's image to a cover. A library takes an account.
func TestLiveGOG(t *testing.T) {
	a := gog.New(provider.NewClient("gog", userAgent(), gog.Limits, nil, slog.New(slog.DiscardHandler)))
	if _, err := a.Connect(t.Context(), "butaca-no-such-user-7f3a9c"); !errors.Is(err, storesync.ErrInput) {
		t.Errorf("an invented name: %v", err)
	}
	const image = "7f24b74f699678450a1750d71cce31bdbe56d9a0403e9512637edb010207747d" // Biing!
	body, err := a.Client.Do(t.Context(), provider.Request{URL: "https://" + gog.CoverHost + "/" + image + "_glx_vertical_cover.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := covers.Shrink(body); err != nil {
		t.Errorf("the cover: %v", err)
	}
}

// TestLiveSteam reads a public profile's library, as the sync does.
func TestLiveSteam(t *testing.T) {
	cfg, _ := liveSetup(t)
	id := os.Getenv("BUTACA_LIVE_STEAM_ID")
	if cfg.SteamKey == "" || id == "" {
		t.Skip("needs STEAM_API_KEY and BUTACA_LIVE_STEAM_ID")
	}
	log := slog.New(slog.DiscardHandler)
	api := steam.New(provider.NewClient("steam", userAgentWith(cfg.Contact), steam.Limits, nil, log),
		provider.NewClient("steam-icons", userAgent(), steam.IconLimits, nil, log),
		provider.NewClient("steam-replay", userAgentWith(cfg.Contact), steam.Limits, nil, log), cfg.SteamKey)
	ctx := t.Context()
	games, err := api.OwnedGames(ctx, id)
	if err != nil {
		t.Fatal(accountErr(err))
	}
	if len(games) == 0 {
		t.Fatal("no games: is the profile's game list public?")
	}
	for _, g := range games {
		if g.AppID == 0 {
			t.Error("a game with no app ID")
			break
		}
	}
	if !slices.ContainsFunc(games, func(g steam.Game) bool { return g.Name != "" }) {
		t.Error("no game has a name")
	}

	// The game played most, then its achievements, as the sync reads them.
	most := slices.MaxFunc(games, func(a, b steam.Game) int { return cmp.Compare(a.Minutes, b.Minutes) })
	progress, err := api.Progress(ctx, id, []int64{most.AppID})
	if err != nil || len(progress) != 1 || progress[0].AppID != most.AppID {
		t.Fatalf("the progress of a game: %s", accountErr(err))
	}
	unlocks, err := api.Unlocks(ctx, id, most.AppID)
	if err != nil && !errors.Is(err, steam.ErrPrivate) && !errors.Is(err, steam.ErrNoAchievements) {
		t.Errorf("unlocks: %s", accountErr(err))
	}
	if err == nil && len(unlocks) != len(progress[0].Unlocked) {
		t.Error("a game's unlocks aren't as many as counted")
	}
}

// TestLiveSteamReplay reads last year's play by month. Logs are public:
// it prints no games or playtimes.
func TestLiveSteamReplay(t *testing.T) {
	cfg, _ := liveSetup(t)
	id := os.Getenv("BUTACA_LIVE_STEAM_ID")
	if cfg.SteamKey == "" || id == "" {
		t.Skip("needs STEAM_API_KEY and BUTACA_LIVE_STEAM_ID")
	}
	log := slog.New(slog.DiscardHandler)
	api := steam.New(provider.NewClient("steam", userAgentWith(cfg.Contact), steam.Limits, nil, log),
		provider.NewClient("steam-icons", userAgent(), steam.IconLimits, nil, log),
		provider.NewClient("steam-replay", userAgentWith(cfg.Contact), steam.Limits, nil, log), cfg.SteamKey)
	// The last whole year whose Replay is surely out.
	y, err := api.Replay(t.Context(), id, time.Now().UTC().Year()-1)
	if err != nil {
		t.Fatal(accountErr(err))
	}
	var sum time.Duration
	sessions := 0
	for _, m := range y.Months {
		sum += m.Played
		sessions += m.Sessions
	}
	if len(y.Months) == 0 || sessions == 0 {
		t.Fatal("no months or no sessions: has the answer changed?")
	}
	if sum != y.Played || !y.Whole {
		t.Error("the months don't add up to the year")
	}
}

// TestLiveSteamWishlist reads the profile's wishlist, and what Steam's
// store says of Portal 2 (620). Logs are public: it prints no games or
// counts.
func TestLiveSteamWishlist(t *testing.T) {
	cfg, _ := liveSetup(t)
	id := os.Getenv("BUTACA_LIVE_STEAM_ID")
	if id == "" {
		t.Skip("needs BUTACA_LIVE_STEAM_ID")
	}
	log := slog.New(slog.DiscardHandler)
	api := steam.New(provider.NewClient("steam", userAgentWith(cfg.Contact), steam.Limits, nil, log),
		provider.NewClient("steam-icons", userAgent(), steam.IconLimits, nil, log),
		provider.NewClient("steam-replay", userAgentWith(cfg.Contact), steam.Limits, nil, log), cfg.SteamKey)
	wishes, err := api.Wishlist(t.Context(), id)
	if errors.Is(err, steam.ErrNoWishlist) {
		t.Error("no wishlist: is it public and not empty, or has the answer changed?")
	} else if err != nil {
		t.Error(accountErr(err))
	} else if !slices.ContainsFunc(wishes, func(w steam.Wish) bool { return !w.Added.IsZero() }) {
		t.Error("no game says when it was added")
	}
	items, err := api.StoreItems(t.Context(), []int64{620})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].AppID != 620 || items[0].Name == "" || items[0].Release.Precision() != fuzzy.Day || items[0].Coming ||
		items[0].Cover == "" {
		t.Error("the store's answer about 620 has changed")
	}
	// Some of what isn't out has a date; of a few, maybe none.
	var apps []int64
	for _, w := range wishes[:min(len(wishes), steam.MaxStoreApps)] {
		apps = append(apps, w.AppID)
	}
	if len(apps) == 0 {
		return
	}
	if items, err = api.StoreItems(t.Context(), apps); err != nil || len(items) == 0 {
		t.Errorf("the store has none of the wishlist: %s", accountErr(err))
	}
	coming := slices.DeleteFunc(items, func(it steam.StoreItem) bool { return !it.Coming })
	if len(coming) >= 5 && !slices.ContainsFunc(coming, func(it steam.StoreItem) bool { return it.Release != "" }) {
		t.Error("no game to come has a date: has coming_soon_display changed?")
	}
}

// TestLiveSteamAchievements reads what a game's achievements are and one
// of their icons: Portal 2 (620).
func TestLiveSteamAchievements(t *testing.T) {
	cfg, _ := liveSetup(t)
	if cfg.SteamKey == "" {
		t.Skip("needs STEAM_API_KEY")
	}
	log := slog.New(slog.DiscardHandler)
	api := steam.New(provider.NewClient("steam", userAgentWith(cfg.Contact), steam.Limits, nil, log),
		provider.NewClient("steam-icons", userAgent(), steam.IconLimits, nil, log),
		provider.NewClient("steam-replay", userAgentWith(cfg.Contact), steam.Limits, nil, log), cfg.SteamKey)
	list, err := api.Achievements(t.Context(), 620)
	if err != nil || len(list) < 51 {
		t.Fatalf("%d achievements, %v", len(list), err)
	}
	a := list[0]
	if a.Key == "" || a.Name == "" || a.Icon == "" || a.Rarity < 0 {
		t.Errorf("first %+v", a)
	}
	body, err := api.Icon(t.Context(), 620, a.Icon)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := covers.SavePhoto(t.TempDir(), body, nil); err != nil {
		t.Errorf("icon: %v", err)
	}
}

// accountErr is an error from reading an account, for a test's output. CI's
// logs are public, and Butaca's own errors can tell what the account has:
// there it's only the kind.
func accountErr(err error) string {
	if err == nil {
		return "not as expected"
	}
	if os.Getenv("CI") == "" {
		return err.Error()
	}
	for _, kind := range []error{storesync.ErrSignedOut, storesync.ErrPrivate, storesync.ErrInput, provider.ErrUnavailable,
		provider.ErrRateLimited, provider.ErrNotFound, provider.ErrTooLarge, provider.ErrRefused} {
		if errors.Is(err, kind) {
			return kind.Error()
		}
	}
	var status *provider.StatusError
	if errors.As(err, &status) {
		return status.Error()
	}
	return "an error (run it by hand to see it)"
}

// liveGames checks a store account's list, as a sync would read it: it has
// games, each with an ID and a name, and some with covers.
func liveGames(t *testing.T, games []storesync.Game, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(accountErr(err))
	}
	if len(games) == 0 || slices.ContainsFunc(games, func(g storesync.Game) bool { return g.ID == "" || g.Name == "" }) ||
		!slices.ContainsFunc(games, func(g storesync.Game) bool { return g.CoverURL != "" }) {
		t.Fatal("the account's games aren't as expected: some, all with IDs and names, and covers")
	}
}

// TestLiveItchLibrary reads an account's games. The token is what a sign-in
// saves: it only reads, and doesn't expire.
func TestLiveItchLibrary(t *testing.T) {
	token := os.Getenv("BUTACA_LIVE_ITCH_TOKEN")
	if token == "" {
		t.Skip("needs BUTACA_LIVE_ITCH_TOKEN")
	}
	a := itch.New(provider.NewClient("itch", userAgent(), itch.Limits, nil, slog.New(slog.DiscardHandler)))
	games, err := a.Games(t.Context(), token, func(string) error { return nil })
	liveGames(t, games, err)
}

func TestLiveAccountErr(t *testing.T) {
	t.Setenv("CI", "true")
	for want, err := range map[string]error{
		storesync.ErrPrivate.Error():          fmt.Errorf("page 3 of 12: %w", storesync.ErrPrivate),
		"gog: HTTP 500":                       fmt.Errorf("page 3 of 12: %w", &provider.StatusError{Provider: "gog", Status: 500}),
		"an error (run it by hand to see it)": errors.New("none of the 12 games were listed"),
	} {
		if got := accountErr(err); got != want {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
}

// TestLiveGOGLibrary reads a public profile's games.
func TestLiveGOGLibrary(t *testing.T) {
	name := os.Getenv("BUTACA_LIVE_GOG_NAME")
	if name == "" {
		t.Skip("needs BUTACA_LIVE_GOG_NAME")
	}
	a := gog.New(provider.NewClient("gog", userAgent(), gog.Limits, nil, slog.New(slog.DiscardHandler)))
	games, err := a.Games(t.Context(), name, func(string) error { return nil })
	liveGames(t, games, err)
	wishes, err := a.Wishes(t.Context(), name, func(string) error { return nil })
	liveWishes(t, wishes, err)
}

// liveWishes checks a store account's wishlist as liveGames does its games.
func liveWishes(t *testing.T, wishes []storesync.Wish, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(accountErr(err))
	}
	if len(wishes) == 0 || slices.ContainsFunc(wishes, func(w storesync.Wish) bool { return w.ID == "" || w.Name == "" || len(w.IGDBUIDs) == 0 }) ||
		!slices.ContainsFunc(wishes, func(w storesync.Wish) bool { return w.CoverURL != "" && !w.Release.IsZero() }) {
		t.Fatal("the account's wishlist isn't as expected: some games, all with IDs and names, and covers and dates")
	}
}

// TestLiveGOGPrivate checks that a profile whose games and wishlist aren't
// public still reads as one.
func TestLiveGOGPrivate(t *testing.T) {
	name := os.Getenv("BUTACA_LIVE_GOG_PRIVATE_NAME")
	if name == "" {
		t.Skip("needs BUTACA_LIVE_GOG_PRIVATE_NAME")
	}
	a := gog.New(provider.NewClient("gog", userAgent(), gog.Limits, nil, slog.New(slog.DiscardHandler)))
	if _, err := a.Games(t.Context(), name, func(string) error { return nil }); !errors.Is(err, storesync.ErrPrivate) {
		t.Errorf("a private profile: %s", accountErr(err))
	}
	if _, err := a.Wishes(t.Context(), name, func(string) error { return nil }); !errors.Is(err, storesync.ErrPrivate) {
		t.Errorf("a private profile's wishlist: %s", accountErr(err))
	}
}

// TestLiveEpicLibrary reads an account's games. The token can do what
// Epic's launcher can, so it's from an account made for this. It lasts a
// year, and using it leaves it working.
func TestLiveEpicLibrary(t *testing.T) {
	token := os.Getenv("BUTACA_LIVE_EPIC_TOKEN")
	if token == "" {
		t.Skip("needs BUTACA_LIVE_EPIC_TOKEN")
	}
	log := slog.New(slog.DiscardHandler)
	api := epic.New(provider.NewClient("epic-account", userAgent(), epic.AuthLimits, nil, log),
		provider.NewClient("epic", userAgent(), epic.Limits, nil, log))
	games, err := api.Games(t.Context(), token, func(string) error { return nil })
	if errors.Is(err, storesync.ErrSignedOut) {
		t.Fatal("signed out: BUTACA_LIVE_EPIC_TOKEN needs a new sign-in")
	}
	liveGames(t, games, err)
	if !slices.ContainsFunc(games, func(g storesync.Game) bool { return len(g.IGDBUIDs) > 0 }) {
		t.Error("no game has an offer")
	}
	wishes, err := api.Wishes(t.Context(), token, func(string) error { return nil })
	liveWishes(t, wishes, err)
}
