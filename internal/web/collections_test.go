package web

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// A shared series says where it comes from, links there, and numbers
// its entries; the user's own collection of it doesn't.
func TestSharedSeries(t *testing.T) {
	ctx := t.Context()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(ctx, d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	st := &store.Store{DB: d}
	u, err := st.EnsureUser(ctx, alex, "")
	if err != nil {
		t.Fatal(err)
	}
	a, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: "book", Title: "The Long Orbit", Source: "hardcover",
		ExternalIDs: map[string]any{"hardcover": 501, "hardcover_series": 77}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CollectEntry(ctx, u.ID, a.EntryID, "Orbit books", "series"); err != nil {
		t.Fatal(err)
	}
	m := func(id, n, title string) provider.SeriesMember {
		return provider.SeriesMember{Number: n, Candidate: provider.Candidate{Source: "hardcover", ID: id, Type: "book", Title: title}}
	}
	if _, err := st.ApplySeries(ctx, "hardcover", "77", &provider.Series{Name: "Orbit Cycle", Slug: "orbit-cycle",
		Members: []provider.SeriesMember{m("501", "1", "The Long Orbit"), m("514", "1.5", "Between Stations")}}); err != nil {
		t.Fatal(err)
	}
	ids := testIDs(t, d)
	h := New(Config{DB: d, IDs: ids, AllowedLogins: []string{alex}, Version: "test",
		Log: slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)), Now: func() time.Time { return time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC) }})
	c := &client{t: t, h: h, login: alex, ids: ids}

	list := c.get("/collections")
	contains(t, "list", list, "Orbit Cycle", "Hardcover · 0 of 2 done", "Orbit books", "Series · 0 of 1 done")
	shared := regexp.MustCompile(`href="(/collections/` + idRE + `)">Orbit Cycle`).FindStringSubmatch(list)[1]
	page := c.get(shared)
	contains(t, "shared page", page, `href="https://hardcover.app/series/orbit-cycle" target="_blank" rel="noreferrer"`,
		"View on Hardcover", "No. 1\n", "No. 1.5 · not in your library")
	own := regexp.MustCompile(`href="(/collections/` + idRE + `)">Orbit books`).FindStringSubmatch(list)[1]
	contains(t, "own page", c.get(own), "Book")
	lacks(t, "own page", c.get(own), "View on", "No. 1")
}
