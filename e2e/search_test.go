package e2e

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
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
	if s.count("[data-search-pending]") != 1 || s.count("[data-result]") != 0 {
		t.Fatalf("while searching: %d pending, %d results", s.count("[data-search-pending]"), s.count("[data-result]"))
	}
	close(release)
	s.eventually("the results to fill in", func(context.Context) bool {
		return s.count(`[data-result="tmdb:101"]`) == 1 && s.count("[data-search-pending]") == 0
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
	s.tapToLoad("[data-search-again] a")
	if s.count(`[data-result="tmdb:101"]`) != 1 {
		t.Errorf("no result after checking again")
	}
}
