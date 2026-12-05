package e2e

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
)

// slowTMDB answers a movie search once release is closed.
func slowTMDB(t *testing.T) (url string, release chan struct{}) {
	t.Helper()
	release = make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"page":1,"total_pages":1,"results":[{"id":101,"title":"Northbound","release_date":"2024-03-08"}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, release
}

const slowSearch = "/add?type=movie&q=northbound&src=tmdb"

func TestSlowSearchFillsIn(t *testing.T) {
	url, release := slowTMDB(t)
	s := start(t, withEnv("TMDB_READ_ACCESS_TOKEN=e2e-tmdb-token", "BUTACA_TMDB_API_BASE="+url))
	s.open(slowSearch)
	if s.count("[data-poll]") != 1 || s.count("#search-results [data-key]") != 0 {
		t.Fatalf("while searching: %d pending, %d results", s.count("[data-poll]"), s.count("#search-results [data-key]"))
	}
	close(release)
	s.eventually("the results to fill in", func(context.Context) bool {
		return s.count(`[data-key="tmdb:101"]`) == 1 && s.count("[data-poll]") == 0
	})
	if s.path() != slowSearch {
		t.Errorf("left the page: %s", s.path())
	}
}

func TestSlowSearchWithoutJS(t *testing.T) {
	url, release := slowTMDB(t)
	s := start(t, withoutJS, withEnv("TMDB_READ_ACCESS_TOKEN=e2e-tmdb-token", "BUTACA_TMDB_API_BASE="+url))
	s.open(slowSearch)
	close(release)
	s.tapToLoad("[data-fallback] a")
	if s.count(`[data-key="tmdb:101"]`) != 1 {
		t.Errorf("no result after checking again")
	}
}

// TestMoreResultsJoin: More results adds the next page under the first,
// and the heading above them counts both pages.
func TestMoreResultsJoin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var results []string
		for i := 1; i <= 8; i++ {
			results = append(results, fmt.Sprintf(`{"id":%d,"title":"Harbour %d","release_date":"2020-01-01"}`, 200+i, i))
		}
		_, _ = fmt.Fprintf(w, `{"page":1,"total_pages":1,"total_results":8,"results":[%s]}`, strings.Join(results, ","))
	}))
	t.Cleanup(srv.Close)
	s := start(t, withEnv("TMDB_READ_ACCESS_TOKEN=e2e-tmdb-token", "BUTACA_TMDB_API_BASE="+srv.URL))
	s.open("/add?type=movie&q=harbour&src=tmdb")
	const heading = "#search-results > h2"
	s.wantContains(heading, "1–5 of 8")
	s.tap(`a[data-more]`)
	s.eventually("the second page", func(context.Context) bool { return s.count("#search-results [data-key]") == 8 })
	s.wantContains(heading, "1–8 of 8")
	// None has a poster: each gets the ticket that stands in for a cover.
	if n := s.count("#search-results .result .thumb.ph.c-movie"); n != 16 {
		t.Errorf("%d placeholder covers in the results and their previews, want 16", n)
	}
	if !step(s, "heading above the list", chromedp.Evaluate[bool](
		`document.querySelector("#search-results > :first-child").matches("h2")`)) {
		t.Error("the heading moved under the results")
	}
}
