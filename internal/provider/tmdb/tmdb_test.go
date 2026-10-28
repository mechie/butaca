package tmdb

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/mechie/butaca/internal/provider"
)

// fake serves the synthetic responses in testdata, like TMDB would.
func fake(t *testing.T) *Source {
	t.Helper()
	routes := map[string]string{
		"/search/movie":   "search_movie.json",
		"/search/tv":      "search_tv.json",
		"/movie/101":      "movie_101.json",
		"/tv/201":         "tv_201.json",
		"/find/tt0000101": "find_tt0000101.json",
		"/find/tt0000301": "find_tt0000301.json",
		"/find/tt0000999": "find_tt0000999.json",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("language") != "en-US" {
			t.Errorf("%s: language %q", r.URL.Path, r.URL.Query().Get("language"))
		}
		f, ok := routes[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		b, err := os.ReadFile("testdata/" + f)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	c := provider.NewClient("tmdb", "Butaca/test", provider.Limits{}, nil, slog.New(slog.DiscardHandler))
	s := New(c, "test-token")
	s.Base = srv.URL
	return s
}

func TestSearch(t *testing.T) {
	s := fake(t)
	movies, err := s.Search(t.Context(), "movie", "northbound")
	if err != nil {
		t.Fatal(err)
	}
	if len(movies) != 2 {
		t.Fatalf("%d results", len(movies))
	}
	m := movies[0]
	if m.ID != "101" || m.Title != "Northbound" || m.OriginalTitle != "" || m.ReleaseDate != "2024-03-08" ||
		m.CoverURL != "https://image.tmdb.org/t/p/w500/north.jpg" || m.Type != "movie" || m.Source != "tmdb" {
		t.Errorf("first result %+v", m)
	}
	if m := movies[1]; m.OriginalTitle != "Cap al Nord" || m.ReleaseDate != "" || m.CoverURL != "" {
		t.Errorf("second result %+v", m)
	}
	shows, err := s.Search(t.Context(), "show", "paper moons")
	if err != nil || len(shows) != 1 || shows[0].Title != "Paper Moons" || shows[0].OriginalTitle != "Lunas de Papel" || shows[0].ReleaseDate != "2022-04-01" {
		t.Errorf("shows %+v %v", shows, err)
	}
	if _, err := s.Search(t.Context(), "book", "x"); err == nil {
		t.Error("searched books")
	}
}

func TestFetch(t *testing.T) {
	s := fake(t)
	m, err := s.Fetch(t.Context(), "movie", "101")
	if err != nil {
		t.Fatal(err)
	}
	if m.ExternalIDs["tmdb"] != int64(101) || m.ExternalIDs["imdb"] != "tt0000101" || m.ExternalIDs["tmdb_collection"] != int64(901) || len(m.Raw) == 0 {
		t.Errorf("movie %+v", m.ExternalIDs)
	}
	tv, err := s.Fetch(t.Context(), "show", "201")
	if err != nil {
		t.Fatal(err)
	}
	if len(tv.Seasons) != 2 || tv.Seasons[0].Number != 1 || tv.Seasons[0].CoverURL == "" || tv.Seasons[1].ReleaseDate != "2024-05-10" {
		t.Errorf("seasons %+v", tv.Seasons)
	}
	if tv.Seasons[1].ExternalIDs["tmdb"] != int64(3002) || tv.ExternalIDs["tvdb"] != int64(40201) {
		t.Errorf("ids %+v / %+v", tv.ExternalIDs, tv.Seasons[1].ExternalIDs)
	}
	if _, err := s.Fetch(t.Context(), "movie", "999"); err == nil {
		t.Error("missing movie fetched")
	}
	if _, err := s.Fetch(t.Context(), "movie", "../tv/201"); err == nil {
		t.Error("path in an id accepted")
	}
}

func TestResolve(t *testing.T) {
	s := fake(t)
	for ref, want := range map[string][2]string{
		"tt0000101": {"movie", "101"},
		"tt0000301": {"show", "201"}, // an episode: its show
	} {
		typ, id, err := s.Resolve(t.Context(), provider.RefIMDb, ref)
		if err != nil || typ != want[0] || id != want[1] {
			t.Errorf("%s: %s %s %v", ref, typ, id, err)
		}
	}
	if _, _, err := s.Resolve(t.Context(), provider.RefIMDb, "tt0000999"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("unknown IMDb ID: %v", err)
	}
	for _, bad := range [][2]string{{provider.RefIMDb, "tt1/../x"}, {provider.RefIMDb, "nm0000001"}, {provider.RefSlug, "dune"}} {
		if _, _, err := s.Resolve(t.Context(), bad[0], bad[1]); err == nil || errors.Is(err, provider.ErrNotFound) {
			t.Errorf("%v accepted: %v", bad, err)
		}
	}
}
