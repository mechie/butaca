package podcastindex

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider"
)

func fake(t *testing.T) *Source {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		date := r.Header.Get("X-Auth-Date")
		sum := sha1.Sum([]byte("pi-key" + "pi-secret" + date))
		if r.Header.Get("X-Auth-Key") != "pi-key" || r.Header.Get("Authorization") != hex.EncodeToString(sum[:]) || r.Header.Get("User-Agent") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		file := "feed_missing.json"
		if r.URL.Path == "/podcasts/byfeedurl" && r.URL.Query().Get("url") != "https://feeds.example.com/small-hours.rss" {
			w.WriteHeader(http.StatusBadRequest)
			file = "feed_url_not_found.json"
		}
		switch {
		case r.URL.Path == "/search/byterm":
			file = "search.json"
		case r.URL.Path == "/podcasts/byfeedid" && r.URL.Query().Get("id") == "5001",
			r.URL.Path == "/podcasts/byfeedurl" && r.URL.Query().Get("url") == "https://feeds.example.com/small-hours.rss":
			file = "feed_5001.json"
		}
		b, _ := os.ReadFile("testdata/" + file)
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	c := provider.NewClient("podcastindex", "Butaca/test", provider.Limits{}, nil, slog.New(slog.DiscardHandler))
	c.Now = func() time.Time { return time.Unix(1793016000, 0) }
	s := New(c, "pi-key", "pi-secret")
	s.Base = srv.URL
	return s
}

func TestSearch(t *testing.T) {
	got, err := fake(t).Search(t.Context(), "podcast", "small hours")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%d results (dead feed should be dropped)", len(got))
	}
	if p := got[0]; p.ID != "5001" || p.Hint != "Night Owl Audio" || p.CoverURL != "https://img.example.com/sh.jpg" {
		t.Errorf("first %+v", p)
	}
	if p := got[1]; p.CoverURL != "https://img.example.org/shr.png" {
		t.Errorf("image fallback %+v", p)
	}
}

func TestFetch(t *testing.T) {
	s := fake(t)
	w, err := s.Fetch(t.Context(), "podcast", "5001")
	if err != nil {
		t.Fatal(err)
	}
	if w.ExternalIDs["podcastindex"] != int64(5001) || w.ExternalIDs["itunes"] != int64(777001) || w.ExternalIDs["feed_url"] != "https://feeds.example.com/small-hours.rss" {
		t.Errorf("ids %v", w.ExternalIDs)
	}
	if got := Describe(w.Raw); got == "" || got != w.Overview {
		t.Errorf("Describe: %q, want %q", got, w.Overview)
	}
	if _, err := s.Fetch(t.Context(), "podcast", "9"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
}

func TestByFeedURL(t *testing.T) {
	s := fake(t)
	c, err := s.ByFeedURL(t.Context(), "https://feeds.example.com/small-hours.rss")
	if err != nil {
		t.Fatal(err)
	}
	if c.ID != "5001" || c.Title != "Small Hours" || c.Source != "podcastindex" {
		t.Errorf("found %+v", c)
	}
	if _, err := s.ByFeedURL(t.Context(), "https://feeds.example.com/unknown.rss"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
}
