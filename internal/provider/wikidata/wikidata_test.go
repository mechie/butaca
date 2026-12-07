package wikidata

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/provider"
)

// fake answers queries from testdata: the batch query with anime.json, a
// show lookup for TMDB 5001 with show.json, anything else with empty.json.
func fake(t *testing.T) (*Linker, *[]string) {
	t.Helper()
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Accept") != "application/sparql-results+json" {
			t.Errorf("request: %s, Accept %q", r.Method, r.Header.Get("Accept"))
		}
		q := r.FormValue("query")
		queries = append(queries, q)
		file := "empty.json"
		switch {
		case strings.Contains(q, "VALUES ?al"):
			file = "anime.json"
		case strings.Contains(q, `wdt:P4983 "5001"`):
			file = "show.json"
		}
		data, err := os.ReadFile("testdata/" + file)
		if err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/sparql-results+json")
		w.Write(data)
	}))
	t.Cleanup(srv.Close)
	l := New(provider.NewClient("wikidata", "Butaca/test", provider.Limits{}, nil, slog.New(slog.DiscardHandler)))
	l.Endpoint = srv.URL
	return l, &queries
}

func TestAnime(t *testing.T) {
	l, queries := fake(t)
	got, err := l.Anime(t.Context(), []string{"9003", "9001", "9002", "9004"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]AnimeLinks{
		// A season: the series' IDs.
		"9001": {Items: []string{"Q101"}, TMDBTV: []int64{5001}, IMDb: []string{"tt0000501"}},
		// Its own IDs win over the series'.
		"9002": {Items: []string{"Q102"}, TMDBTV: []int64{5002}, IMDb: []string{"tt0000502"}},
		// A film; a malformed IMDb ID is dropped.
		"9003": {Items: []string{"Q103"}, TMDBMovie: []int64{7003}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if !strings.Contains((*queries)[0], `VALUES ?al { "9001" "9002" "9003" "9004" }`) {
		t.Errorf("query not sorted: %s", (*queries)[0])
	}
}

func TestAnimeRejectsBadIDs(t *testing.T) {
	l, queries := fake(t)
	if _, err := l.Anime(t.Context(), []string{"1", `1" } ?x ?y ?z . { "`}); err == nil {
		t.Error("an ID that isn't digits went through")
	}
	if _, err := l.AniListFor(t.Context(), "show", "1 OR 1"); err == nil {
		t.Error("a TMDB ID that isn't digits went through")
	}
	if len(*queries) != 0 {
		t.Errorf("queries sent: %d", len(*queries))
	}
}

func TestAniListFor(t *testing.T) {
	l, _ := fake(t)
	// The earliest dated season wins over later and undated ones.
	if got, err := l.AniListFor(t.Context(), "show", "5001"); err != nil || got != "9011" {
		t.Errorf("show: %q, %v", got, err)
	}
	if got, err := l.AniListFor(t.Context(), "movie", "7003"); err != nil || got != "" {
		t.Errorf("unknown film: %q, %v", got, err)
	}
	if _, err := l.AniListFor(t.Context(), "book", "1"); err == nil {
		t.Error("a book went through")
	}
}
