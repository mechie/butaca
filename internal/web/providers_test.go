package web

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/provider/registry"
	"github.com/mechie/butaca/internal/store"
)

func testWork(t *testing.T, typ, ids string) store.Work {
	t.Helper()
	w := store.Work{Type: typ}
	if err := json.Unmarshal([]byte(ids), &w.ExternalIDs); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestSourceFor(t *testing.T) {
	t.Parallel()
	work := func(typ, ids string) store.Work { return testWork(t, typ, ids) }
	cases := []struct {
		w    store.Work
		want string
	}{
		{work("movie", `{"tmdb": 438631, "imdb": "tt1160419"}`), "https://www.themoviedb.org/movie/438631"},
		{work("show", `{"tmdb": 63639}`), "https://www.themoviedb.org/tv/63639"},
		{work("book", `{"hardcover": 28722, "hardcover_slug": "frankenstein"}`), "https://hardcover.app/books/frankenstein"},
		{work("book", `{"openlibrary": "OL1001W"}`), "https://openlibrary.org/works/OL1001W"},
		{work("comic", `{"anilist": 9001, "mal": 1}`), "https://anilist.co/manga/9001"},
		{work("show", `{"anilist": 154587}`), "https://anilist.co/anime/154587"},
		{work("comic", `{"comicvine": 4001, "comicvine_url": "https://comicvine.gamespot.com/x/4050-4001/"}`), "https://comicvine.gamespot.com/x/4050-4001/"},
		{work("comic", `{"comicvine": 4001, "comicvine_url": "javascript:alert(1)"}`), "https://comicvine.gamespot.com/volume/4050-4001/"},
		{work("podcast", `{"podcastindex": 5001}`), "https://podcastindex.org/podcast/5001"},
		{work("board_game", `{"bgg": 9001}`), "https://boardgamegeek.com/boardgame/9001"},
		{work("book", `{"hardcover_slug": "a/b?c"}`), "https://hardcover.app/books/a%2Fb%3Fc"},
		{work("game", `{"igdb": 113112, "steam": "1145360"}`), ""},
		{work("game", `{"igdb": 113112, "igdb_url": "https://www.igdb.com/games/lantern-drift"}`), "https://www.igdb.com/games/lantern-drift"},
		{work("game", `{"igdb": 113112, "igdb_url": "javascript:alert(1)"}`), ""},
		{work("other", `{}`), ""},
	}
	for _, c := range cases {
		got, ok := sourceFor(c.w)
		if ok != (c.want != "") || got.URL != c.want {
			t.Errorf("%v: %q %v, want %q", c.w.ExternalIDs, got.URL, ok, c.want)
		}
	}
	for _, p := range registry.All {
		if p.Home == "" {
			t.Errorf("%s has no home page", p.ID)
		}
	}
}

func TestAlsoOn(t *testing.T) {
	t.Parallel()
	work := func(typ, ids, links string) store.Work {
		w := testWork(t, typ, ids)
		if err := json.Unmarshal([]byte(links), &w.Links); err != nil {
			t.Fatal(err)
		}
		return w
	}
	cases := []struct {
		w    store.Work
		want string
	}{
		// TMDB's own IMDb ID; never TMDB again.
		{work("movie", `{"tmdb": 438631, "imdb": "tt1160419", "tvdb": 1}`, `{}`), "imdb https://www.imdb.com/title/tt1160419/"},
		// An AniList show: Wikidata's TMDB and IMDb, AniList's MyAnimeList.
		{work("show", `{"anilist": 9011, "mal": 5001}`, `{"wikidata": ["Q1"], "tmdb": [7001, 7002], "imdb": ["tt0007001"]}`),
			"tmdb https://www.themoviedb.org/tv/7001 · imdb https://www.imdb.com/title/tt0007001/ · mal https://myanimelist.net/anime/5001"},
		{work("movie", `{"anilist": 9012}`, `{"tmdb": [7003]}`), "tmdb https://www.themoviedb.org/movie/7003"},
		{work("comic", `{"anilist": 9001, "mal": 1}`, `{}`), "mal https://myanimelist.net/manga/1"},
		// A game from IGDB (no source link) still gets Steam.
		{work("game", `{"igdb": 113112, "steam": "1145360"}`, `{}`), "steam https://store.steampowered.com/app/1145360/"},
		{work("podcast", `{"podcastindex": 5001, "itunes": 1001, "feed_url": "https://example.com/feed"}`, `{}`),
			"apple_podcasts https://podcasts.apple.com/podcast/id1001"},
		// Both book providers: the other one.
		{work("book", `{"hardcover_slug": "frankenstein", "openlibrary": "OL1001W"}`, `{}`), "openlibrary https://openlibrary.org/works/OL1001W"},
		// Malformed IDs and other types' IDs are left out.
		{work("show", `{"anilist": 1, "imdb": "javascript:x", "steam": "1"}`, `{"imdb": ["nm0000001"], "tmdb": ["x"]}`), ""},
		{work("other", `{}`, `{}`), ""},
	}
	for _, c := range cases {
		var got []string
		for _, l := range alsoOn(c.w) {
			got = append(got, l.Provider+" "+l.URL)
		}
		if g := strings.Join(got, " · "); g != c.want {
			t.Errorf("%v %v:\n got  %s\n want %s", c.w.ExternalIDs, c.w.Links, g, c.want)
		}
	}
	// At most maxAlsoOn.
	w := work("show", `{"anilist": 1, "mal": 2, "imdb": "tt1"}`, `{"tmdb": [3]}`)
	w.ExternalIDs["podcastindex"], w.ExternalIDs["bgg"], w.ExternalIDs["openlibrary"] = 4.0, 5.0, "OL1W"
	if n := len(alsoOn(w)); n != maxAlsoOn {
		t.Errorf("%d links", n)
	}
}

// A description is read from the stored snapshot whether or not its
// provider is configured now (here, none is).
func TestDescriptionWithoutSource(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := dbtest.Migrated(t)
	c := newApp(t, d)
	st := &store.Store{DB: d}
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, alex, "")
	if err != nil {
		t.Fatal(err)
	}
	added, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: "board_game", Title: "Harbour Masters", Source: "bgg",
		ExternalIDs: map[string]any{"bgg": 7}, Metadata: []byte(`{"type":"boardgame","id":7,"description":"Race the tide.&#10;Build piers."}`)}, false)
	if err != nil {
		t.Fatal(err)
	}
	if body := c.get("/entries/" + c.id(added.EntryID)); !strings.Contains(body, "Race the tide.\nBuild piers.") {
		t.Error("no description from the snapshot of a provider that isn't configured")
	}
}

func TestSeriesURL(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		c    store.Collection
		want string
	}{
		{store.Collection{Source: "hardcover", SourceID: "77", Slug: "orbit-cycle"}, "https://hardcover.app/series/orbit-cycle"},
		{store.Collection{Source: "hardcover", SourceID: "77"}, ""},
		{store.Collection{Source: "tmdb", SourceID: "920"}, "https://www.themoviedb.org/collection/920"},
		{store.Collection{Source: "anilist", SourceID: "10"}, "https://anilist.co/anime/10"},
		{store.Collection{Name: "Mine"}, ""},
	} {
		if got := seriesURL(tc.c); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.c, got, tc.want)
		}
	}
}

func TestResultPage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ source, typ, id, given, want string }{
		{"tmdb", "movie", "438631", "", "https://www.themoviedb.org/movie/438631"},
		{"tmdb", "show", "63639", "", "https://www.themoviedb.org/tv/63639"},
		{"openlibrary", "book", "OL1001W", "", "https://openlibrary.org/works/OL1001W"},
		{"anilist", "comic", "9001", "", "https://anilist.co/manga/9001"},
		{"anilist", "movie", "9002", "", "https://anilist.co/anime/9002"},
		{"comicvine", "comic", "4001", "", "https://comicvine.gamespot.com/volume/4050-4001/"},
		{"podcastindex", "podcast", "5001", "", "https://podcastindex.org/podcast/5001"},
		{"bgg", "board_game", "9001", "", "https://boardgamegeek.com/boardgame/9001"},
		{"hardcover", "book", "28722", "", ""},
		{"hardcover", "book", "28722", "https://hardcover.app/books/frankenstein", "https://hardcover.app/books/frankenstein"},
		{"igdb", "game", "113112", "", ""},
		{"igdb", "game", "113112", "javascript:alert(1)", ""},
		{"openlibrary", "book", "a/b", "", "https://openlibrary.org/works/a%2Fb"},
		{"wikidata", "show", "Q1", "", ""},
		{"", "other", "1", "", ""},
	} {
		if got := resultPage(tc.source, tc.typ, tc.id, tc.given); got != tc.want {
			t.Errorf("%+v: %q", tc, got)
		}
	}
}
