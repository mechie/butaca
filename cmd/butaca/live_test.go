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
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/registry"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/provider/tmdb"
	"github.com/mechie/butaca/internal/steamsync"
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
		Runtime *int `json:"runtime"`
		Media   struct {
			Duration *int `json:"duration"`
		}
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	switch src.ID() + "/" + typ {
	case "tmdb/movie":
		if snap.Runtime == nil || *snap.Runtime == 0 {
			t.Errorf("%s has no runtime", id)
		}
	case "anilist/movie":
		if snap.Media.Duration == nil || *snap.Media.Duration == 0 {
			t.Errorf("%s has no duration", id)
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

// TestLiveSteam reads a public profile's library, as the daily sync does.
func TestLiveSteam(t *testing.T) {
	cfg, _ := liveSetup(t)
	id := os.Getenv("BUTACA_LIVE_STEAM_ID")
	if cfg.SteamKey == "" || id == "" {
		t.Skip("needs STEAM_API_KEY and BUTACA_LIVE_STEAM_ID")
	}
	api := steam.New(provider.NewClient("steam", userAgentWith(cfg.Contact), steam.Limits, nil, slog.New(slog.DiscardHandler)), cfg.SteamKey)
	ctx := t.Context()
	games, err := api.OwnedGames(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(games) == 0 {
		t.Fatal("no games: is the profile's game list public?")
	}
	for _, g := range games {
		if g.AppID == 0 || g.Name == "" {
			t.Errorf("game %+v", g)
			break
		}
	}
	t.Logf("%d games, read at %s", len(games), time.Now().Format(time.RFC3339))
}
