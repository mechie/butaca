package hardcover

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider"
)

// fake answers like Hardcover's GraphQL endpoint, from testdata.
func fake(t *testing.T, rateLimit string) (*Source, *[]time.Duration) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer hc_pat_test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &req)
		if strings.Count(req.Query, "{") < 2 {
			t.Errorf("odd query %q", req.Query)
		}
		file := "error.json"
		switch {
		case strings.Contains(req.Query, "search("):
			file = "search.json"
		case strings.Contains(req.Query, "series(where") && req.Variables["id"] == 77.0:
			file = "series_77.json"
		case strings.Contains(req.Query, "series(where"):
			file = "series_missing.json"
		case strings.Contains(req.Query, "slug: {_eq: $slug}") && req.Variables["slug"] == "the-long-orbit":
			file = "slug_501.json"
		case strings.Contains(req.Query, "books(where: {id:") && !strings.Contains(req.Query, " cached_tags"):
			t.Errorf("a fetch without cached_tags: %s", req.Query)
		case strings.Contains(req.Query, "books(") && req.Variables["id"] == 501.0:
			file = "book_501.json"
		case strings.Contains(req.Query, "books("):
			file = "book_missing.json"
		}
		if rateLimit != "" {
			w.Header().Set("RateLimit", rateLimit)
		}
		data, err := os.ReadFile("testdata/" + file)
		if err != nil {
			t.Error(err)
		}
		w.Write(data)
	}))
	t.Cleanup(srv.Close)
	c := provider.NewClient("hardcover", "Butaca/test", provider.Limits{}, nil, slog.New(slog.DiscardHandler))
	var slept []time.Duration
	now := time.Now()
	c.Now = func() time.Time { return now }
	c.Sleep = func(_ context.Context, d time.Duration) error { slept = append(slept, d); now = now.Add(d); return nil }
	s := New(c, "Bearer hc_pat_test")
	s.Endpoint = srv.URL
	return s, &slept
}

func TestSearch(t *testing.T) {
	s, _ := fake(t, "")
	got, err := s.Search(t.Context(), "book", "long orbit")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%d results (box set should be dropped): %+v", len(got), got)
	}
	b := got[0]
	if b.ID != "501" || b.ReleaseDate != "2019-09-10" || b.Hint != "Ada Quill · Orbit Cycle" || !strings.HasPrefix(b.CoverURL, "https://assets.hardcover.app/") ||
		b.URL != "https://hardcover.app/books/the-long-orbit" {
		t.Errorf("first %+v", b)
	}
	if got[1].ReleaseDate != "2015" || got[1].CoverURL != "" || got[1].URL != "" {
		t.Errorf("second %+v", got[1])
	}
}

func TestFetch(t *testing.T) {
	s, _ := fake(t, "")
	w, err := s.Fetch(t.Context(), "book", "501")
	if err != nil {
		t.Fatal(err)
	}
	if w.Hint != "Ada Quill · Orbit Cycle" || w.ExternalIDs["hardcover"] != 501 || w.ExternalIDs["hardcover_series"] != 77 || len(w.Raw) == 0 ||
		w.URL != "https://hardcover.app/books/the-long-orbit" {
		t.Errorf("%+v %v", w.Candidate, w.ExternalIDs)
	}
	if got := Describe(w.Raw); got == "" || got != w.Overview {
		t.Errorf("Describe: %q, want %q", got, w.Overview)
	}
	if _, err := s.Fetch(t.Context(), "book", "9"); err != provider.ErrNotFound {
		t.Errorf("missing: %v", err)
	}
	if _, err := s.Fetch(t.Context(), "book", "x"); err == nil {
		t.Error("bad id accepted")
	}
}

func TestSeries(t *testing.T) {
	s, _ := fake(t, "")
	sr, err := s.Series(t.Context(), "77")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range sr.Members {
		got = append(got, m.Number+" "+m.ID+" "+m.Title+" "+string(m.ReleaseDate))
	}
	want := []string{
		"0.5 510 A Short Way Round 2018-06-01",
		"1 501 The Long Orbit 2019-09-10",
		"2 502 Wide Orbit 2021-03-02",
		"2.5 514 Between Stations 2022",
		"3 503 Last Orbit ",
	}
	if !slices.Equal(got, want) {
		t.Errorf("members:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if sr.Name != "Orbit Cycle" || sr.Slug != "orbit-cycle" || sr.Members[1].CoverURL == "" || sr.Members[1].URL != "https://hardcover.app/books/the-long-orbit" {
		t.Errorf("%+v", sr)
	}
	if _, err := s.Series(t.Context(), "9"); err != provider.ErrNotFound {
		t.Errorf("missing: %v", err)
	}
}

func TestResolve(t *testing.T) {
	s, _ := fake(t, "")
	typ, id, err := s.Resolve(t.Context(), provider.RefSlug, "the-long-orbit")
	if err != nil || typ != "book" || id != "501" {
		t.Errorf("slug: %s %s %v", typ, id, err)
	}
	if _, _, err := s.Resolve(t.Context(), provider.RefSlug, "no-such-book"); err != provider.ErrNotFound {
		t.Errorf("missing: %v", err)
	}
	for _, bad := range []string{"", "Upper", `x"}) { id }`, "../x"} {
		if _, _, err := s.Resolve(t.Context(), provider.RefSlug, bad); err == nil {
			t.Errorf("slug %q accepted", bad)
		}
	}
	if _, _, err := s.Resolve(t.Context(), provider.RefIMDb, "tt1"); err == nil {
		t.Error("IMDb ID accepted")
	}
}

func TestReleaseDate(t *testing.T) {
	for _, c := range []struct {
		date string
		year int
		want string
	}{
		{"2019-09-10", 2019, "2019-09-10"},
		{"1818-01-01", 1818, "1818"},
		{"", 2015, "2015"},
		{"", 0, ""},
		{"garbage", 2001, "2001"},
	} {
		if got := releaseDate(c.date, c.year); string(got) != c.want {
			t.Errorf("releaseDate(%q, %d) = %q, want %q", c.date, c.year, got, c.want)
		}
	}
}

func TestGraphQLError(t *testing.T) {
	s, _ := fake(t, "")
	var out any
	if _, err := s.query(t.Context(), "query { nope { id } }", nil, time.Hour, &out); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("error response: %v", err)
	}
}

func TestQuotaPause(t *testing.T) {
	s, slept := fake(t, `"Free";r=1;t=12, "daily";r=4000;t=50000`)
	s.Search(t.Context(), "book", "a")
	s.Search(t.Context(), "book", "b")
	if len(*slept) != 1 || (*slept)[0] != 12*time.Second {
		t.Errorf("slept %v, want 12s", *slept)
	}
}

func TestQuotaWait(t *testing.T) {
	cases := map[string]time.Duration{
		``:                                       0,
		`"Free";r=9;t=0, "daily";r=4999;t=74555`: 0,
		`"Free";r=0;t=30, "daily";r=4999;t=74555`: 30 * time.Second,
		`"Free";r=0;t=30, "daily";r=0;t=3600`:     time.Hour,
		`garbage`:                                 0,
	}
	for in, want := range cases {
		if got := quotaWait(in); got != want {
			t.Errorf("quotaWait(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestHintLeavesOutUnknownAuthors(t *testing.T) {
	for _, c := range []struct {
		authors, series []string
		want            string
	}{
		{[]string{"Unknown Author"}, nil, ""},
		{[]string{" unknown "}, []string{"Orbit Cycle"}, "Orbit Cycle"},
		{[]string{"N/A", "Ada Quill", "Author Unknown"}, nil, "Ada Quill"},
		{[]string{"Anonymous", "Various"}, nil, "Anonymous, Various"},
		{[]string{"The Unknown Author Club"}, nil, "The Unknown Author Club"},
	} {
		if got := hint(c.authors, c.series); got != c.want {
			t.Errorf("hint(%q, %q) = %q, want %q", c.authors, c.series, got, c.want)
		}
	}
}
