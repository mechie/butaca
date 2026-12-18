package anilist

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider"
)

func fake(t *testing.T, remaining string) (*Source, *[]time.Duration) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &req)
		file := "search.json"
		if strings.Contains(req.Query, "type: ANIME") {
			file = "anime_search.json"
		}
		if strings.Contains(req.Query, "Media(id:") && !strings.Contains(req.Query, " genres") {
			t.Errorf("a fetch without genres: %s", req.Query)
		}
		if strings.Contains(req.Query, "Media(id: $id, type: ANIME)") {
			file = "media_missing.json"
			switch req.Variables["id"] {
			case 7001.0:
				file = "anime_7001.json"
			case 7004.0:
				file = "anime_7004.json"
			}
		} else if strings.Contains(req.Query, "Media(id:") {
			file = "media_missing.json"
			if req.Variables["id"] == 9001.0 {
				file = "media_9001.json"
			}
		}
		w.Header().Set("X-RateLimit-Limit", "30")
		w.Header().Set("X-RateLimit-Remaining", remaining)
		data, err := os.ReadFile("testdata/" + file)
		if err != nil {
			t.Error(err)
		}
		w.Write(data)
	}))
	t.Cleanup(srv.Close)
	c := provider.NewClient("anilist", "Butaca/test", provider.Limits{}, nil, slog.New(slog.DiscardHandler))
	now := time.Now()
	var slept []time.Duration
	c.Now = func() time.Time { return now }
	c.Sleep = func(_ context.Context, d time.Duration) error { slept = append(slept, d); now = now.Add(d); return nil }
	s := New(c)
	s.Endpoint = srv.URL
	return s, &slept
}

func TestSearch(t *testing.T) {
	t.Parallel()
	s, _ := fake(t, "29")
	got, err := s.Search(t.Context(), "comic", "iron garden")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%d results", len(got))
	}
	m := got[0]
	if m.Title != "Iron Garden" || m.OriginalTitle != "Tetsu no Niwa" || m.ReleaseDate != "2021-04" || m.Hint != "Rin Sato" ||
		m.Overview != "A gardener tends metal plants.\nOngoing." || !strings.HasPrefix(m.CoverURL, "https://s4.anilist.co/") {
		t.Errorf("first %+v", m)
	}
	if m := got[1]; m.Title != "Tetsu no Hana" || m.OriginalTitle != "鉄の花" || m.ReleaseDate != "" || m.Hint != "1 vol." || m.CoverURL != "" {
		t.Errorf("second %+v", m)
	}
	if _, err := s.Search(t.Context(), "game", "x"); err == nil {
		t.Error("searched games")
	}
}

func TestFetch(t *testing.T) {
	t.Parallel()
	s, _ := fake(t, "29")
	w, err := s.Fetch(t.Context(), "comic", "9001")
	if err != nil {
		t.Fatal(err)
	}
	if w.ReleaseDate != "2021-04-12" || w.Hint != "Rin Sato, Kai Mori · 7 vol." || w.ExternalIDs["anilist"] != int64(9001) || w.ExternalIDs["mal"] != int64(19001) {
		t.Errorf("%+v %v", w.Candidate, w.ExternalIDs)
	}
	if got := Describe(w.Raw); got == "" || got != w.Overview {
		t.Errorf("Describe: %q, want %q", got, w.Overview)
	}
	if _, err := s.Fetch(t.Context(), "comic", "1"); err == nil {
		t.Error("missing media fetched")
	}
}

func TestPausesWhenLow(t *testing.T) {
	t.Parallel()
	s, slept := fake(t, "1")
	s.Search(t.Context(), "comic", "a")
	s.Search(t.Context(), "comic", "b")
	if len(*slept) != 1 || (*slept)[0] != time.Minute {
		t.Errorf("slept %v, want a minute", *slept)
	}
}

func TestSearchAnime(t *testing.T) {
	t.Parallel()
	s, _ := fake(t, "29")
	shows, err := s.Search(t.Context(), "show", "kaze")
	if err != nil {
		t.Fatal(err)
	}
	// The 3-episode ONA is a film; the airing ONA of unknown length a show.
	if len(shows) != 2 || shows[0].ID != "7001" || shows[1].ID != "7003" {
		t.Fatalf("shows %+v", shows)
	}
	if m := shows[0]; m.Type != "show" || m.Title != "The Wind Library" || m.Format != "TV" || m.Episodes != 24 || m.Hint != "Studio Kumo" || m.ReleaseDate != "2022-10-07" {
		t.Errorf("first %+v", m)
	}
	films, err := s.Search(t.Context(), "movie", "kaze")
	if err != nil {
		t.Fatal(err)
	}
	if len(films) != 2 || films[0].ID != "7002" || films[1].ID != "7004" || films[1].Format != "MOVIE" || films[0].CoverURL != "" {
		t.Errorf("films %+v", films)
	}
}

func TestFetchAnimeShow(t *testing.T) {
	t.Parallel()
	s, _ := fake(t, "29")
	w, err := s.Fetch(t.Context(), "show", "7001")
	if err != nil {
		t.Fatal(err)
	}
	if w.Type != "show" || w.ExternalIDs["anilist"] != int64(7001) || w.ExternalIDs["mal"] != int64(17001) || len(w.Seasons) != 1 {
		t.Fatalf("%+v", w)
	}
	if se := w.Seasons[0]; se.Number != 1 || se.Title != "The Wind Library" || se.ExternalIDs["anilist"] != int64(7001) || se.ReleaseDate != "2022-10-07" {
		t.Errorf("season %+v", se)
	}
	if got := Describe(w.Raw); got == "" || got != w.Overview {
		t.Errorf("Describe: %q, want %q", got, w.Overview)
	}
	if _, err := s.Fetch(t.Context(), "show", "1"); err == nil {
		t.Error("missing anime fetched")
	}
}

// An anilist.co/anime/<id> link resolves to a show or a film.
func TestResolveAnime(t *testing.T) {
	t.Parallel()
	s, _ := fake(t, "29")
	for id, want := range map[string]string{"7001": "show", "7004": "movie"} {
		if typ, got, err := s.Resolve(t.Context(), provider.RefAnime, id); err != nil || typ != want || got != id {
			t.Errorf("%s: %s %s %v, want %s", id, typ, got, err, want)
		}
	}
	for _, bad := range [][2]string{{provider.RefAnime, "1"}, {provider.RefAnime, "x"}, {provider.RefSlug, "7001"}} {
		if _, _, err := s.Resolve(t.Context(), bad[0], bad[1]); err == nil {
			t.Errorf("resolved %s %q", bad[0], bad[1])
		}
	}
}
