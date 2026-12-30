package comicvine

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/provider"
	_ "github.com/mechie/butaca/internal/provider/providertest" // a test's server closing breaks no other's request
)

func fake(t *testing.T) *Source {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("api_key") != "cv-secret" || q.Get("format") != "json" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		file := "not_found.json"
		switch {
		case r.URL.Path == "/search/" && q.Get("resources") == "volume":
			file = "search.json"
		case r.URL.Path == "/volume/4050-4001/":
			file = "volume_4001.json"
		}
		b, err := os.ReadFile("testdata/" + file)
		if err != nil {
			t.Error(err)
		}
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	d := dbtest.Migrated(t)
	cache := &provider.Cache{DB: d}
	s := New(func(name string) *provider.Client {
		return provider.NewClient(name, "Butaca/test", provider.Limits{}, cache, slog.New(slog.DiscardHandler))
	}, "cv-secret")
	s.Base = srv.URL
	return s
}

func TestSearch(t *testing.T) {
	t.Parallel()
	s := fake(t)
	got, err := s.Search(t.Context(), "comic", "lantern city")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%d results", len(got))
	}
	if v := got[0]; v.ID != "4001" || v.ReleaseDate != "2015" || v.Hint != "Nightjar Press · 12 #" || !strings.HasSuffix(v.CoverURL, "lantern.jpg") {
		t.Errorf("first %+v", v)
	}
	if v := got[1]; v.ReleaseDate != "" || v.Hint != "" || v.CoverURL != "" {
		t.Errorf("second (placeholder image) %+v", v)
	}
	// The key never reaches the cache.
	var n int
	s.SearchAPI.Cache.DB.QueryRow(`SELECT count(*) FROM provider_cache WHERE key LIKE '%cv-secret%' OR CAST(body AS TEXT) LIKE '%cv-secret%'`).Scan(&n)
	if n != 0 {
		t.Error("API key stored in the cache")
	}
}

func TestFetch(t *testing.T) {
	t.Parallel()
	s := fake(t)
	w, err := s.Fetch(t.Context(), "comic", "4001")
	if err != nil {
		t.Fatal(err)
	}
	if w.ExternalIDs["comicvine"] != int64(4001) || w.ExternalIDs["comicvine_url"] != "https://comicvine.gamespot.com/lantern-city/4050-4001/" {
		t.Errorf("ids %v", w.ExternalIDs)
	}
	if got := Describe(w.Raw); got == "" || got != w.Overview {
		t.Errorf("Describe: %q, want %q", got, w.Overview)
	}
	if _, err := s.Fetch(t.Context(), "comic", "9"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	if _, err := s.Fetch(t.Context(), "comic", "../x"); err == nil {
		t.Error("bad id accepted")
	}
}

// ComicVine reports errors with HTTP 200: one is never served from the
// cache, while a missing volume is.
func TestErrorsNotCached(t *testing.T) {
	t.Parallel()
	s := fake(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/volume/4050-4001/":
			if hits.Load() == 1 {
				w.Write([]byte(`{"error":"Invalid API Key","status_code":100,"results":[]}`))
				return
			}
			b, err := os.ReadFile("testdata/volume_4001.json")
			if err != nil {
				t.Error(err)
			}
			w.Write(b)
		default:
			b, err := os.ReadFile("testdata/not_found.json")
			if err != nil {
				t.Error(err)
			}
			w.Write(b)
		}
	}))
	t.Cleanup(srv.Close)
	s.Base = srv.URL
	if _, err := s.Fetch(t.Context(), "comic", "4001"); err == nil || errors.Is(err, provider.ErrNotFound) {
		t.Fatalf("error document: %v", err)
	}
	for range 2 {
		if _, err := s.Fetch(t.Context(), "comic", "4001"); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if _, err := s.Fetch(t.Context(), "comic", "9"); !errors.Is(err, provider.ErrNotFound) {
			t.Fatalf("missing: %v", err)
		}
	}
	if n := hits.Load(); n != 3 {
		t.Errorf("%d requests, want 3: the error was cached, or an answer wasn't", n)
	}
}
