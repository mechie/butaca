package e2e

import (
	"testing"
)

// TestHealthFixMatch finds a film in the library twice, from TMDB and
// entered by hand, on Library health, reached from the menu, and fixes
// the one by hand's match onto the other: the two merge, and the page
// has nothing left to show.
func TestHealthFixMatch(t *testing.T) {
	tmdb := fakeTMDB(t)
	s := start(t, withEnv("TMDB_READ_ACCESS_TOKEN=e2e-tmdb-token", "BUTACA_TMDB_API_BASE="+tmdb.URL))
	s.open("/add?type=movie&q=Northbound&src=tmdb")
	s.tap(`[data-key="tmdb:101"] summary`)
	s.tapToLoad(`[data-key="tmdb:101"] button[name=then][value=none]`)
	kept := s.entryID()
	s.addByHand("movie", "Northbound", "none", "")
	byHand := s.entryID()

	s.open("/")
	s.tap(`[data-hook=more] > summary`)
	s.tapToLoad(`[data-hook=more] a[href="/health"]`)
	fix := `a[href="/entries/` + byHand + `/match"]`
	s.tapToLoad(fix)
	if v := s.value(`input[name=q]`); v != "Northbound" {
		t.Errorf("the search starts with %q", v)
	}
	s.tap(`form[data-swap] button`)
	s.tap(`[data-key="tmdb:101"] summary`)
	s.tapToLoad(`[data-key="tmdb:101"] form[action="/entries/` + byHand + `/match"] button`)
	if p := s.path(); p != "/entries/"+kept {
		t.Fatalf("after picking: %s, want the TMDB entry", p)
	}

	s.open("/health")
	if n := s.count(fix); n != 0 {
		t.Error("the pair is still on Library health")
	}
}
