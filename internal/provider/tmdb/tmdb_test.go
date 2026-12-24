package tmdb

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/provider"
)

// fake serves the synthetic responses in testdata, like TMDB would. A
// request in Catalan (language=ca-ES) gets the route's ".ca-ES" file.
// Movie 102 has no Catalan answer: TMDB refuses it.
func fake(t *testing.T) *Source {
	t.Helper()
	routes := map[string]string{
		"/search/movie":       "search_movie.json",
		"/search/movie?ca-ES": "search_movie.ca-ES.json",
		"/search/tv":          "search_tv.json",
		"/movie/101":          "movie_101.json",
		"/movie/101?ca-ES":    "movie_101.ca-ES.json",
		"/movie/102":          "movie_102.json",
		"/movie/103":          "movie_103.json",
		"/movie/103?ca-ES":    "movie_103.ca-ES.json",
		"/tv/201":             "tv_201.json",
		"/tv/201?ca-ES":       "tv_201.ca-ES.json",
		"/tv/201/season/1":    "tv_201_season_1.json",
		"/tv/201/season/2":    "tv_201_season_2.json",
		"/tv/201/season/3":    "tv_201_season_3.json",
		"/find/tt0000101":     "find_tt0000101.json",
		"/find/tt0000301":     "find_tt0000301.json",
		"/find/tt0000999":     "find_tt0000999.json",
		"/collection/920":     "collection_920.json",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		key := r.URL.Path
		switch lang := r.URL.Query().Get("language"); lang {
		case "en-US":
		case "ca-ES":
			if r.URL.Query().Has("append_to_response") {
				t.Errorf("%s: appended %q in Catalan", r.URL.Path, r.URL.Query().Get("append_to_response"))
			}
			if r.URL.Path == "/movie/102" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			key += "?" + lang
		default:
			t.Errorf("%s: language %q", r.URL.Path, lang)
		}
		f, ok := routes[key]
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
	// Asked in Catalan, the titles are Catalan.
	ca, err := s.Search(provider.WithLang(t.Context(), "ca"), "movie", "rumb al nord")
	if err != nil || len(ca) != 1 || ca[0].Title != "Rumb al Nord" || ca[0].OriginalTitle != "Northbound" {
		t.Errorf("Catalan search %+v %v", ca, err)
	}
	// A language TMDB isn't asked in: the default.
	if en, err := s.Search(provider.WithLang(t.Context(), "xx"), "movie", "northbound"); err != nil || len(en) != 2 {
		t.Errorf("search in an unknown language %+v %v", en, err)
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
	// The canonical record stays English; the Catalan title rides along.
	if m.Title != "Northbound" || m.CoverURL != "https://image.tmdb.org/t/p/w500/north.jpg" || len(m.Titles) != 1 || m.Titles["ca"] != "Rumb al Nord" {
		t.Errorf("movie %q %q, titles %v", m.Title, m.CoverURL, m.Titles)
	}
	if got := Describe(m.Raw); got == "" || got != m.Overview {
		t.Errorf("Describe: %q, want %q", got, m.Overview)
	}
	tv, err := s.Fetch(t.Context(), "show", "201")
	if err != nil {
		t.Fatal(err)
	}
	// Season 3 is announced: no air date, no episodes yet.
	if len(tv.Seasons) != 3 || tv.Seasons[0].Number != 1 || tv.Seasons[0].CoverURL == "" || tv.Seasons[1].ReleaseDate != "2024-05-10" ||
		tv.Seasons[2].ReleaseDate != "" {
		t.Errorf("seasons %+v", tv.Seasons)
	}
	if tv.Seasons[1].ExternalIDs["tmdb"] != int64(3002) || tv.ExternalIDs["tvdb"] != int64(40201) {
		t.Errorf("ids %+v / %+v", tv.ExternalIDs, tv.Seasons[1].ExternalIDs)
	}
	// The same title in Catalan: fetched, nothing kept. Seasons keep
	// TMDB's English names.
	if tv.Titles == nil || len(tv.Titles) != 0 || tv.Seasons[0].Title != "Season 1" {
		t.Errorf("show titles %v, season %q", tv.Titles, tv.Seasons[0].Title)
	}
	if got := Describe(tv.Raw); got == "" || got != tv.Overview {
		t.Errorf("Describe: %q, want %q", got, tv.Overview)
	}
	// The Catalan request failed: the fetch still works, with no titles.
	lantern, err := s.Fetch(t.Context(), "movie", "102")
	if err != nil || lantern.Title != "Lantern Drift" || lantern.Titles != nil {
		t.Errorf("fetch with a failed Catalan request: %+v %v", lantern, err)
	}
	// A Catalan film keeps its own title, though it is the original.
	salt, err := s.Fetch(t.Context(), "movie", "103")
	if err != nil || salt.Title != "Salt Road" || salt.Titles["ca"] != "El camí de la sal" {
		t.Errorf("Catalan film %+v %v", salt, err)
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

func TestSeries(t *testing.T) {
	s := fake(t)
	sr, err := s.Series(t.Context(), "920")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range sr.Members {
		got = append(got, m.ID+" "+string(m.ReleaseDate))
	}
	if sr.Name != "The Long Orbit Collection" || strings.Join(got, ",") != "101 2021-09-15,103 2024-02-01,104 " ||
		sr.Members[0].Type != "movie" || sr.Members[0].CoverURL == "" {
		t.Errorf("%+v: %v", sr, got)
	}
	if _, err := s.Series(t.Context(), "921"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
}

func TestEpisodes(t *testing.T) {
	s := fake(t)
	for n, want := range map[int]string{
		// Aired.
		1: `{"episodes":[{"episode_number":1,"air_date":"2022-04-01","runtime":59},{"episode_number":2,"air_date":"2022-04-08","runtime":49},` +
			`{"episode_number":3,"air_date":"2022-04-15","runtime":49},{"episode_number":4,"air_date":"2022-04-22","runtime":49},` +
			`{"episode_number":5,"air_date":"2022-05-01","runtime":49},{"episode_number":6,"air_date":"2022-05-08","runtime":49},` +
			`{"episode_number":7,"air_date":"2022-05-15","runtime":49},{"episode_number":8,"air_date":"2022-05-22","runtime":49}]}`,
		// Airing: episodes to come have no runtime yet.
		2: `{"episodes":[{"episode_number":1,"air_date":"2024-05-10","runtime":52},{"episode_number":2,"air_date":"2024-05-17","runtime":48},` +
			`{"episode_number":3,"air_date":"2024-05-24","runtime":47},{"episode_number":4,"air_date":"2024-05-31","runtime":50},` +
			`{"episode_number":5,"air_date":"2099-01-10","runtime":null},{"episode_number":6,"air_date":"2099-02-10","runtime":null},` +
			`{"episode_number":7,"air_date":"2099-03-10","runtime":null},{"episode_number":8,"air_date":"2099-04-10","runtime":null}]}`,
		// Announced, no episodes listed.
		3: `{"episodes":[]}`,
	} {
		got, err := s.Episodes(t.Context(), "201", n)
		if err != nil || string(got) != want {
			t.Errorf("season %d: %s %v", n, got, err)
		}
	}
	if _, err := s.Episodes(t.Context(), "201", 9); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("missing season: %v", err)
	}
	for _, bad := range []string{"../movie/101", ""} {
		if _, err := s.Episodes(t.Context(), bad, 1); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// TMDB writes a year it knows no day of as its 1 January.
func TestJanuaryFirstIsAYear(t *testing.T) {
	for _, c := range []struct{ typ, date, want string }{
		{"movie", "1968-01-01", "1968"},
		{"movie", "1968-01-02", "1968-01-02"},
		{"show", "1985-01-01", "1985"},
		{"show", "1985-11-01", "1985-11-01"},
		{"show", "", ""},
	} {
		got := result{ReleaseDate: c.date, FirstAirDate: c.date}.candidate(c.typ).ReleaseDate
		if string(got) != c.want {
			t.Errorf("a %s of %q is dated %q, want %q", c.typ, c.date, got, c.want)
		}
	}
}
