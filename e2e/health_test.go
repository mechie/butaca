package e2e

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/chromedp/chromedp"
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

// TestHealthMergeSeasons merges a show entered by hand into AniList's: the
// page has each season's likeliest counterpart picked, and picking another
// says what's logged twice then. The seasons' watches move as picked.
func TestHealthMergeSeasons(t *testing.T) {
	var requests atomic.Int32
	anilist := fakeAniList(t, &requests)
	s := start(t, withEnv("BUTACA_ANILIST_API_BASE="+anilist.URL), withImported(longRiver))
	s.open("/add?type=show&q=Long+River&src=anilist")
	s.tap(`[data-key="anilist:9301"] summary`)
	s.tapToLoad(`[data-key="anilist:9301"] button[name=then][value=none]`)
	entry := "/entries/" + s.entryID()
	seasons := `#seasons li[data-hook=season]`
	s.reloadUntil("AniList's seasons", entry, func() bool { return s.count(seasons) == 2 })
	s.open(entry + "/finish")
	s.set(`main input[name=finished]`, "2023-06-01")
	s.set(`main select[name=season]`, s.value(`main select[name=season] option:nth-of-type(2)`))
	s.tapToLoad(`button[name=score][value="7"]:not([hidden])`)

	s.open("/health?show=twice")
	s.tapToLoad(`a[href^="` + entry + `/merge?from="]`)
	pick := func(n int) string { return `.season-picks label:nth-of-type(` + strconv.Itoa(n) + `) select` }
	first, second := s.value(pick(1)), s.value(pick(2))
	if n := s.count(`.season-picks select`); n != 3 || first == second || s.value(pick(3)) != "0" {
		t.Fatalf("%d seasons to place, the first two on %s and %s, the third on %s", n, first, second, s.value(pick(3)))
	}
	same := `#merge-rest input[name=same]`
	if n := s.count(same); n != 1 {
		t.Fatalf("%d watches on both, want the first season's", n)
	}
	// Unticked while a pick is looked up, it stays so.
	release := s.hold(func(r *http.Request) bool {
		return r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/merge")
	})
	s.set(pick(3), second)
	s.eventually("the pick looked up", func(context.Context) bool { return s.count(`#merge-rest[aria-busy]`) == 1 })
	step(s, "untick", chromedp.Evaluate[bool](`(document.querySelector("input[name=same]").click(), true)`))
	release()
	s.eventually("redrawn", func(context.Context) bool { return s.count(`#merge-rest[aria-busy]`) == 0 })
	if n := s.count(same + `:checked`); n != 0 {
		t.Error("ticked again as the page was redrawn")
	}
	s.tap(`label:has(input[name=same])`)
	s.set(pick(3), "0")
	s.set(pick(1), "0")
	s.eventually("no watch on both", func(context.Context) bool { return s.count(same) == 0 })
	s.set(pick(1), first)
	s.eventually("the watch on both", func(context.Context) bool { return s.count(same) == 1 })
	// Merged while a pick is looked up, that no longer matters.
	release = s.hold(func(r *http.Request) bool {
		return r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/merge")
	})
	s.set(pick(3), second) // the epilogue was part of the second
	s.eventually("the last pick looked up", func(context.Context) bool { return s.count(`#merge-rest[aria-busy]`) == 1 })
	s.tapToLoad(`[data-hook=confirm]`)
	release()
	if p := s.path(); p != "/health?show=twice" {
		t.Fatalf("after merging: %s", p)
	}
	s.open(entry)
	if n := s.count(seasons); n != 2 {
		t.Errorf("%d seasons, want AniList's two", n)
	}
	if n := s.count(`#watches a[href$="/edit"]`); n != 3 {
		t.Errorf("%d watches, want 3", n)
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
