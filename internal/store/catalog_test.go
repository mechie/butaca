package store

import "testing"

func TestCatalogWorkIdentified(t *testing.T) {
	t.Parallel()
	ids := map[string]any{"tmdb": 7}
	for _, c := range []struct {
		name string
		w    CatalogWork
		ok   bool
	}{
		{"complete", CatalogWork{Title: "T", Source: "tmdb", ExternalIDs: ids}, true},
		{"no title", CatalogWork{Source: "tmdb", ExternalIDs: ids}, false},
		{"no source", CatalogWork{Title: "T", ExternalIDs: ids}, false},
		{"no ID at its source", CatalogWork{Title: "T", Source: "tmdb", ExternalIDs: map[string]any{"imdb": "tt1"}}, false},
		{"no IDs", CatalogWork{Title: "T", Source: "tmdb"}, false},
	} {
		if err := c.w.identified(); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestAddFromCatalogTwice(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex, sam := user(t, s, "alex@example.com"), user(t, s, "sam@example.com")
	// A season's ID equal to the show's: only a season-keyed source reads
	// the picked season from it.
	w := CatalogWork{Type: "show", Title: "Harbour Lights", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 5}, Seasons: []CatalogSeason{
		{Number: 1, Title: "One", ExternalIDs: map[string]any{"tmdb": 5}},
		{Number: 2, Title: "Two", ExternalIDs: map[string]any{"tmdb": 6}},
	}}
	first := must[Added](t)(s.AddFromCatalog(ctx, alex, w, false))
	if !first.Created || first.Existed || first.Season != 0 || len(first.Seasons) != 2 {
		t.Errorf("first %+v", first)
	}
	again := must[Added](t)(s.AddFromCatalog(ctx, alex, w, false))
	if again.Created || !again.Existed || again.EntryID != first.EntryID {
		t.Errorf("same user again %+v", again)
	}
	other := must[Added](t)(s.AddFromCatalog(ctx, sam, w, false))
	if other.Created || other.Existed || other.WorkID != first.WorkID || other.EntryID == first.EntryID {
		t.Errorf("another user %+v", other)
	}
	for i, id := range other.Seasons {
		if id != first.Seasons[i] {
			t.Errorf("season %d is work %d the second time, %d the first", i+1, id, first.Seasons[i])
		}
	}
	var n int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM works WHERE parent_id = ?`, first.WorkID).Scan(&n))
	if n != 2 {
		t.Errorf("%d season works, want 2", n)
	}
}
