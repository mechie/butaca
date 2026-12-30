package bgg

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/provider"
	_ "github.com/mechie/butaca/internal/provider/providertest" // a test's server closing breaks no other's request
)

type server struct {
	requests []string // path?query, in order
	queued   atomic.Int32
}

func fake(t *testing.T) (*Source, *server) {
	t.Helper()
	fs := &server{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer bgg-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fs.requests = append(fs.requests, r.URL.Path+"?"+r.URL.RawQuery)
		q := r.URL.Query()
		file := "not_found.xml"
		switch {
		case r.URL.Path == "/search" && q.Get("type") == "boardgame" && q.Get("query") == "queued":
			if fs.queued.Add(1) == 1 {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			file = "search.xml"
		case r.URL.Path == "/search" && q.Get("type") == "boardgame" && q.Get("query") == "error":
			file = "error.xml"
		case r.URL.Path == "/search" && q.Get("type") == "boardgame" && strings.HasPrefix(strings.ToLower(q.Get("query")), "harbor"):
			file = "search.xml"
		case r.URL.Path == "/thing" && q.Get("stats") == "0" && q.Get("id") != "9999":
			file = "thing.xml"
		}
		b, err := os.ReadFile("testdata/" + file)
		if err != nil {
			t.Error(err)
		}
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	d := dbtest.Migrated(t)
	c := provider.NewClient("bgg", "Butaca/test", provider.Limits{}, &provider.Cache{DB: d}, slog.New(slog.DiscardHandler))
	// A clock that moves only when the client waits, so a 202's retry
	// doesn't spin through its real wait.
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	c.Now = func() time.Time { return now }
	c.Sleep = func(ctx context.Context, d time.Duration) error { now = now.Add(d); return ctx.Err() }
	s := New(c, "bgg-secret")
	s.Base = srv.URL
	return s, fs
}

func TestSearch(t *testing.T) {
	t.Parallel()
	s, fs := fake(t)
	got, err := s.Search(t.Context(), "board_game", "Harbor Lights")
	if err != nil {
		t.Fatal(err)
	}
	// Exact names first (the provider's order among them), then the
	// expansion whose name starts with the query; the RPG item and the
	// duplicate hit are gone.
	var ids []string
	for _, c := range got {
		ids = append(ids, c.ID)
	}
	if strings.Join(ids, ",") != "9003,9001,9002" {
		t.Fatalf("ids %v", ids)
	}
	if c := got[0]; c.Title != "Luces del Puerto" || c.OriginalTitle != "Harbor Lights" || c.ReleaseDate != "" || c.Hint != "" ||
		c.CoverURL != "https://cf.geekdo-images.com/c3__original/img/pic9003.jpg" {
		t.Errorf("found by another name %+v", c)
	}
	if c := got[1]; c.Source != "bgg" || c.Type != "board_game" || c.Title != "Harbor Lights" || c.OriginalTitle != "" ||
		c.ReleaseDate != "2019" || c.Hint != "Mara Quill, Theo Brandt" || !strings.HasSuffix(c.CoverURL, "pic9001.jpg") {
		t.Errorf("exact %+v", c)
	}
	if c := got[2]; c.Title != "Harbor Lights: Tidewater" || c.ReleaseDate != "2021" || c.CoverURL != "" || c.Overview != "" {
		t.Errorf("expansion %+v", c)
	}
	// Two requests: the search, and one batched thing for the hits.
	want := []string{"/search?query=Harbor+Lights&type=boardgame", "/thing?id=9003%2C9001%2C9002&stats=0"}
	if strings.Join(fs.requests, " ") != strings.Join(want, " ") {
		t.Errorf("requests %v", fs.requests)
	}
	// Cached, and the token never reaches the cache.
	if _, err := s.Search(t.Context(), "board_game", "Harbor Lights"); err != nil || len(fs.requests) != 2 {
		t.Errorf("again: %v, %d requests", err, len(fs.requests))
	}
	var n int
	s.Client.Cache.DB.QueryRow(`SELECT count(*) FROM provider_cache WHERE key LIKE '%bgg-secret%' OR CAST(body AS TEXT) LIKE '%bgg-secret%'`).Scan(&n)
	if n != 0 {
		t.Error("token stored in the cache")
	}

	if got, err := s.Search(t.Context(), "board_game", "nothing at all"); err != nil || len(got) != 0 {
		t.Errorf("no hits: %v %v", got, err)
	}
	if _, err := s.Search(t.Context(), "game", "x"); err == nil {
		t.Error("searched video games")
	}
}

func TestRank(t *testing.T) {
	t.Parallel()
	hits := make([]item, 0, 30)
	for i := range 30 {
		hits = append(hits, item{Type: "boardgame", ID: int64(i + 1), Names: []name{{"primary", "Tide " + string(rune('a'+i%26))}}})
	}
	hits[25].Names[0].Value = "Tide"
	rank(hits, "tide")
	if hits[0].ID != 26 {
		t.Errorf("exact name not first: %+v", hits[0])
	}
}

func TestQueuedAndErrors(t *testing.T) {
	t.Parallel()
	s, fs := fake(t)
	// 202: queued, asked again.
	got, err := s.Search(t.Context(), "board_game", "queued")
	if err != nil || len(got) != 3 || fs.queued.Load() != 2 {
		t.Errorf("queued: %d results, %v, %d tries", len(got), err, fs.queued.Load())
	}
	// An error document is an error, and isn't cached.
	for range 2 {
		if _, err := s.Search(t.Context(), "board_game", "error"); err == nil || !strings.Contains(err.Error(), "Rate limit exceeded.") {
			t.Errorf("error document: %v", err)
		}
	}
	var n int
	s.Client.Cache.DB.QueryRow(`SELECT count(*) FROM provider_cache WHERE key LIKE '%query=error%'`).Scan(&n)
	if n != 0 {
		t.Error("error document cached")
	}
}

func TestFetch(t *testing.T) {
	t.Parallel()
	s, fs := fake(t)
	w, err := s.Fetch(t.Context(), "board_game", "9001")
	if err != nil {
		t.Fatal(err)
	}
	if fs.requests[0] != "/thing?id=9001&stats=0" {
		t.Errorf("requests %v", fs.requests)
	}
	if w.ExternalIDs["bgg"] != int64(9001) || w.Title != "Harbor Lights" || w.ReleaseDate != "2019" || w.Hint != "Mara Quill, Theo Brandt" {
		t.Errorf("work %+v", w)
	}
	if want := "Keep the lighthouses burning — or the ships run aground.\n\nFor 1–4 players."; w.Overview != want {
		t.Errorf("overview %q", w.Overview)
	}
	var raw struct {
		ID         int64
		Names      []name
		MaxPlayers string
		Links      []link
	}
	if err := json.Unmarshal(w.Raw, &raw); err != nil || raw.ID != 9001 || len(raw.Names) != 3 || raw.MaxPlayers != "4" || len(raw.Links) != 4 {
		t.Errorf("snapshot %s: %v", w.Raw, err)
	}
	if got := Describe(w.Raw); got == "" || got != w.Overview {
		t.Errorf("Describe: %q, want %q", got, w.Overview)
	}
	if w, err := s.Fetch(t.Context(), "board_game", "9002"); err != nil || w.Title != "Harbor Lights: Tidewater" {
		t.Errorf("expansion: %+v %v", w, err)
	}
	if _, err := s.Fetch(t.Context(), "board_game", "9999"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	// The response must hold the asked-for ID.
	if _, err := s.Fetch(t.Context(), "board_game", "9004"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("other id: %v", err)
	}
	for _, id := range []string{"../x", "0", "-1", "9001,9002"} {
		if _, err := s.Fetch(t.Context(), "board_game", id); err == nil {
			t.Errorf("bad id %q accepted", id)
		}
	}
	if _, err := s.Fetch(t.Context(), "game", "9001"); err == nil {
		t.Error("fetched a video game")
	}
}
