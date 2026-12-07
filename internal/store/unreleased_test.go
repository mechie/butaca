package store

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider/anilist"
)

func unreleased(seasons []Work) []bool {
	var out []bool
	for _, w := range seasons {
		out = append(out, w.Unreleased)
	}
	return out
}

// A TMDB season with no air date or no episodes isn't out, whatever its
// date; once a refresh brings both, it is, dated.
func TestUnreleasedTMDBSeasons(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	const today = fuzzy.Date("2026-11-28")
	raw := must[[]byte](t)(os.ReadFile("../provider/tmdb/testdata/tv_201.json"))
	show := func(raw string) CatalogWork {
		w := CatalogWork{Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201}, Metadata: json.RawMessage(raw)}
		for i, d := range []fuzzy.Date{"2022-04-01", "2024-05-10", ""} {
			w.Seasons = append(w.Seasons, CatalogSeason{Number: i + 1, Title: "Season", ReleaseDate: d, ExternalIDs: map[string]any{"tmdb": 3001 + i}})
		}
		return w
	}
	a := must[Added](t)(s.AddFromCatalog(ctx, u, show(string(raw)), false))
	e := must[Entry](t)(s.Entry(ctx, u, a.EntryID))
	if got := unreleased(e.Seasons); !slices.Equal(got, []bool{false, false, true}) {
		t.Fatalf("unreleased %v", got)
	}
	for _, se := range e.Seasons[:2] {
		must[int64](t)(s.AddPass(ctx, u, a.EntryID, PassInput{SeasonID: se.ID, Status: "done", Finished: "2024-06"}))
	}
	if n := must[[]NewSeasons](t)(s.NewSeasons(ctx, u, today)); len(n) != 1 || len(n[0].Out) != 0 || len(n[0].Coming) != 1 {
		t.Fatalf("news %+v", n)
	}

	// Dated, but no episodes listed yet: still to come.
	dated := strings.Replace(string(raw), `{"air_date":null,"episode_count":0`, `{"air_date":"2026-11-20","episode_count":0`, 1)
	w := show(dated)
	w.Seasons[2].ReleaseDate = "2026-11-20"
	check(t, shared(s).RefreshWork(ctx, a.WorkID, w))
	e = must[Entry](t)(s.Entry(ctx, u, a.EntryID))
	if se := e.Seasons[2]; !se.Unreleased || se.ReleaseDate != "2026-11-20" {
		t.Errorf("dated, no episodes: %+v", se)
	}
	if n := must[[]NewSeasons](t)(s.NewSeasons(ctx, u, today)); len(n) != 1 || len(n[0].Coming) != 1 {
		t.Errorf("news, dated without episodes: %+v", n)
	}

	// Out.
	check(t, shared(s).RefreshWork(ctx, a.WorkID, show(strings.Replace(dated, `"episode_count":0`, `"episode_count":8`, 1))))
	e = must[Entry](t)(s.Entry(ctx, u, a.EntryID))
	if se := e.Seasons[2]; se.Unreleased || se.ReleaseDate != "2026-11-20" {
		t.Errorf("aired: %+v", se)
	}
	if n := must[[]NewSeasons](t)(s.NewSeasons(ctx, u, today)); len(n) != 1 || len(n[0].Out) != 1 || len(n[0].Coming) != 0 {
		t.Errorf("news once aired: %+v", n)
	}
}

// An AniList season is unreleased while its walk says NOT_YET_RELEASED,
// dated or not.
func TestUnreleasedAniListSeasons(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	a := anime(t, s, u, 10)
	walk := func(status string, start fuzzy.Date) {
		t.Helper()
		entries := map[int64]*anilist.Entry{
			10: {ID: 10, Format: "TV", Status: "FINISHED", Romaji: "Hoshi", Start: "2020-04-02", Edges: []anilist.Edge{{Rel: "SEQUEL", ID: 11}}},
			11: {ID: 11, Format: "TV", Status: status, Romaji: "Hoshi 2", Start: start, Edges: []anilist.Edge{{Rel: "PREQUEL", ID: 10}}},
		}
		ch := anilist.Build(entries, 10, false)
		snapshot := must[[]byte](t)(json.Marshal(ch))
		ac := AnimeChain{Open: ch.Open, Snapshot: snapshot}
		for _, e := range ch.Seasons {
			ac.Seasons = append(ac.Seasons, ChainEntry{AniList: e.ID, Title: e.Romaji, ReleaseDate: e.Start})
		}
		ac.Root = ac.Seasons[0]
		must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, a.WorkID, ac))
	}
	walk("NOT_YET_RELEASED", "")
	if got := unreleased(must[Entry](t)(s.Entry(ctx, u, a.EntryID)).Seasons); !slices.Equal(got, []bool{false, true}) {
		t.Errorf("announced: %v", got)
	}
	walk("RELEASING", "2026-10-03")
	if got := unreleased(must[Entry](t)(s.Entry(ctx, u, a.EntryID)).Seasons); !slices.Equal(got, []bool{false, false}) {
		t.Errorf("airing: %v", got)
	}
}
