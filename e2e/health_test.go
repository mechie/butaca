package e2e

import (
	"testing"
)

// TestHealthMerge finds a film in the library twice, from TMDB and
// entered by hand, on Library health, reached from the menu, and merges
// them there: the watch on both counts once, with the score picked, and
// the page has nothing left to show.
func TestHealthMerge(t *testing.T) {
	tmdb := fakeTMDB(t)
	s := start(t, withEnv("TMDB_READ_ACCESS_TOKEN=e2e-tmdb-token", "BUTACA_TMDB_API_BASE="+tmdb.URL))
	s.open("/add?type=movie&q=Northbound&src=tmdb")
	s.tap(`[data-key="tmdb:101"] summary`)
	s.tapToLoad(`[data-key="tmdb:101"] button[name=then][value=none]`)
	kept := s.entryID()
	s.addByHand("movie", "Northbound", "none", "")
	byHand := s.entryID()
	for id, score := range map[string]string{kept: "7", byHand: "9"} {
		s.open("/entries/" + id + "/finish")
		s.tapToLoad(`button[name=score][value="` + score + `"]:not([hidden])`)
	}

	s.open("/")
	s.tap(`[data-hook=more] > summary`)
	s.tapToLoad(`[data-hook=more] a[href="/health"]`)
	merge := `a[href="/entries/` + kept + `/merge?from=` + byHand + `"]`
	s.tapToLoad(merge)
	// Counted once unless unticked, which leaves no score to pick.
	pick := `label:has(input[name^=score_][value="9"])`
	s.tap(`label:has(input[name=same])`)
	if s.shown(pick) != 0 {
		t.Error("a score to pick with the two kept apart")
	}
	s.tap(`label:has(input[name=same])`)
	s.tap(pick)
	s.tapToLoad(`[data-hook=confirm]`)
	if p := s.path(); p != "/health?show=twice" {
		t.Fatalf("after merging: %s", p)
	}
	if n := s.count(merge); n != 0 {
		t.Error("the pair is still on Library health")
	}
	s.open("/entries/" + kept)
	if got := s.text(`[data-hook=badges] [data-hook=score]`); got != "9" {
		t.Errorf("scored %q", got)
	}
	if n := s.count(`#watches a[href$="/edit"]`); n != 1 {
		t.Errorf("%d watches", n)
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
