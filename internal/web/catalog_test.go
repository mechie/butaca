package web

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/provider"
)

// fakeSource is a provider with two shows and a movie.
type fakeSource struct {
	err error
}

func (f *fakeSource) ID() string      { return "tmdb" }
func (f *fakeSource) Types() []string { return []string{"movie", "show"} }

var fakeWorks = map[string]provider.Work{
	"201": {Candidate: provider.Candidate{Source: "tmdb", ID: "201", Type: "show", Title: "Paper Moons",
		OriginalTitle: "Lunas de Papel", ReleaseDate: "2022-04-01", Overview: "Two sisters run a lighthouse."},
		ExternalIDs: map[string]any{"tmdb": 201},
		Seasons: []provider.Season{
			{Number: 1, Title: "Season 1", ReleaseDate: "2022-04-01", ExternalIDs: map[string]any{"tmdb": 3001}},
			{Number: 2, Title: "Season 2", ReleaseDate: "2024-05-10", ExternalIDs: map[string]any{"tmdb": 3002}},
		},
		Raw: []byte(`{"id":201}`)},
	"101": {Candidate: provider.Candidate{Source: "tmdb", ID: "101", Type: "movie", Title: "Northbound", ReleaseDate: "2024-03-08"},
		ExternalIDs: map[string]any{"tmdb": 101}, Raw: []byte(`{"id":101}`)},
}

func (f *fakeSource) Search(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []provider.Candidate
	for _, w := range fakeWorks {
		if w.Type == typ && strings.Contains(strings.ToLower(w.Title), strings.ToLower(query)) {
			out = append(out, w.Candidate)
		}
	}
	return out, nil
}

func (f *fakeSource) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	if f.err != nil {
		return nil, f.err
	}
	w, ok := fakeWorks[id]
	if !ok || w.Type != typ {
		return nil, provider.ErrNotFound
	}
	return &w, nil
}

func newCatalogClient(t *testing.T, src *fakeSource) (*client, *client, *sql.DB) {
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(t.Context(), d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	h := New(Config{
		DB: d, AllowedLogins: []string{alex, "robin@example.com"}, Version: "test",
		Log:     slog.New(slog.NewJSONHandler(&logs, nil)),
		Now:     func() time.Time { return time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC) },
		Sources: []provider.Source{src},
	})
	a := &client{t: t, h: h, login: alex}
	return a, a.as("robin@example.com"), d
}

func TestSearchAndAdd(t *testing.T) {
	src := &fakeSource{}
	alexC, robin, d := newCatalogClient(t, src)

	page := alexC.get("/add?type=show&q=paper")
	contains(t, "results", page, "Paper Moons", "Lunas de Papel", "(2022)", "Two sisters", `action="/add/catalog"`)
	contains(t, "books have no source yet", alexC.get("/add?type=book&q=orbit"), "Add by hand")
	contains(t, "no results", alexC.get("/add?type=movie&q=zzz"), "Nothing found")

	loc := alexC.post("/add/catalog", form("source", "tmdb", "id", "201", "type", "show", "then", "start"))
	if !strings.HasSuffix(loc, "/log?status=in_progress") {
		t.Fatalf("after add: %s", loc)
	}
	entry := strings.TrimSuffix(loc, "/log?status=in_progress")
	item := alexC.get(entry)
	contains(t, "item", item, "Paper Moons", "Lunas de Papel", "Season 1", "Season 2", "1 Apr 2022",
		`href="https://www.themoviedb.org/tv/201"`, "View on TMDB")
	settings := alexC.get("/settings")
	contains(t, "credits", settings, `src="/static/brands/tmdb.svg"`, `href="https://www.themoviedb.org/"`,
		"This product uses the TMDB API but is not endorsed or certified by TMDB.")
	if w := alexC.req(http.MethodGet, "/static/brands/tmdb.svg", nil); w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "image/svg+xml") {
		t.Errorf("TMDB logo: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	lacks(t, "item", item, "Specials")
	contains(t, "search again", alexC.get("/add?type=show&q=paper"), "In your library", entry)

	// Adding it again goes to the existing entry.
	if again := alexC.post("/add/catalog", form("source", "tmdb", "id", "201", "type", "show", "then", "start")); again != entry {
		t.Errorf("second add went to %s", again)
	}
	// Another user gets their own entry for the same shared work.
	theirs := robin.post("/add/catalog", form("source", "tmdb", "id", "201", "type", "show", "then", "none"))
	if theirs == entry {
		t.Error("shared the entry, not just the work")
	}
	contains(t, "robin's item", robin.get(theirs), "Season 2")
	var shows, seasons int
	d.QueryRow(`SELECT count(*) FILTER (WHERE parent_id IS NULL), count(*) FILTER (WHERE parent_id IS NOT NULL) FROM works`).Scan(&shows, &seasons)
	if shows != 1 || seasons != 2 {
		t.Errorf("%d shows and %d seasons in the catalog, want 1 and 2", shows, seasons)
	}
	contains(t, "edit shared work", alexC.get(entry+"/edit"), "details come from a provider")

	// Provider errors leave adding by hand open.
	src.err = provider.ErrUnavailable
	contains(t, "provider down", alexC.get("/add?type=movie&q=north"), "isn&#39;t answering", "<details open>")
	w := alexC.req(http.MethodPost, "/add/catalog", form("source", "tmdb", "id", "101", "type", "movie", "then", "start"))
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "isn&#39;t answering") {
		t.Errorf("fetch failure: %d", w.Code)
	}
	// Unknown sources and mismatched types are refused.
	for _, f := range [][]string{
		{"source", "nope", "id", "101", "type", "movie"},
		{"source", "tmdb", "id", "101", "type", "book"},
		{"source", "tmdb", "id", "", "type", "movie"},
	} {
		if w := alexC.req(http.MethodPost, "/add/catalog", form(f...)); w.Code != http.StatusNotFound {
			t.Errorf("%v: %d", f, w.Code)
		}
	}
}
