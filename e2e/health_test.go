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
	// It opens with that search done.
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

// TestHealthNotAProblem says a title entered by hand needs no cover:
// it leaves Library health for Dismissed, and Show again brings it back.
func TestHealthNotAProblem(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Lake Weekend", "none", "")
	id := s.entryID()
	row := `li:has(input[name=check][value=covers]):has(input[name=a][value="` + id + `"])`

	s.open("/health?show=covers")
	if s.count(row) != 1 {
		t.Fatal("a title entered by hand isn't listed without a cover")
	}
	s.tap(row + ` [data-hook=row-menu] > summary`)
	s.tapToLoad(row + ` form[action="/health/dismiss"] button`)
	if s.count(row) != 0 {
		t.Error("a dismissed title is still listed")
	}

	s.tapToLoad(`a[href="/health?dismissed=1"]`)
	if s.count(row) != 1 {
		t.Fatal("Dismissed doesn't list it")
	}
	s.tap(row + ` [data-hook=row-menu] > summary`)
	s.tapToLoad(row + ` form[action="/health/restore"] button`)
	s.open("/health?show=covers")
	if s.count(row) != 1 {
		t.Error("Show again didn't bring it back")
	}
}
