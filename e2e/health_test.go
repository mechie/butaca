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
	entry, first := s.longRiverTwice()
	pick := func(n int) string { return `.season-picks label:nth-of-type(` + strconv.Itoa(n) + `) select` }
	second := s.value(pick(2))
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
	// Tagged since in another tab, as the next pick's answer says.
	if !step(s, "tag it", chromedp.Evaluate[bool](`fetch("/entries/" + document.querySelector(".entry-merge input[name=from]").value + "/tags",
		{method: "POST", body: new URLSearchParams({tag: "ferries"})}).then((r) => r.ok)`, chromedp.EvalAwaitPromise)) {
		t.Fatal("not tagged")
	}
	s.set(pick(3), "0")
	s.set(pick(1), "0")
	s.eventually("no watch on both", func(context.Context) bool { return s.count(same) == 0 })
	s.set(pick(1), first)
	s.eventually("the watch on both", func(context.Context) bool { return s.count(same) == 1 })
	s.eventually("it to be read out", func(ctx context.Context) bool {
		both := s.textNow(ctx, `.same-pass strong`)
		return both != "" && strings.Contains(s.textNow(ctx, `body > [aria-live]`), both)
	})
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
	if n := s.count(`#seasons li[data-hook=season]`); n != 2 {
		t.Errorf("%d seasons, want AniList's two", n)
	}
	on := map[string]int{}
	for _, edit := range step(s, "the watches", chromedp.Evaluate[[]string](`[...document.querySelectorAll('#watches a[href$="/edit"]')].map((a) => a.getAttribute("href"))`)) {
		s.open(edit)
		on[s.value(`main select[name=season]`)]++
	}
	if len(on) != 2 || on[first] != 1 || on[second] != 2 {
		t.Errorf("watches by season: %v, want one on %s and two on %s", on, first, second)
	}
}

// TestHealthMergeSeasonsUnsaved picks a season while the merge is being
// saved, which then fails: the page follows the pick, whether it was looked
// up meanwhile or couldn't be, and merges by it in the end. Before, a pick
// changed back under a slow answer leaves what was unticked so.
func TestHealthMergeSeasonsUnsaved(t *testing.T) {
	var requests atomic.Int32
	anilist := fakeAniList(t, &requests)
	s := start(t, withEnv("BUTACA_ANILIST_API_BASE="+anilist.URL), withImported(longRiver))
	entry, first := s.longRiverTwice()
	const (
		pick = `.season-picks label:nth-of-type(1) select`
		same = `#merge-rest input[name=same]`
		busy = `#merge-rest[aria-busy]`
		send = `[data-hook=confirm]`
	)
	lookup := func(r *http.Request) bool {
		return r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/merge")
	}

	s.tap(`label:has(input[name=same])`)
	release := s.hold(lookup)
	s.set(pick, "0")
	s.eventually("the pick looked up", func(context.Context) bool { return s.count(busy) == 1 })
	// Changed back, and not looked up again yet.
	step(s, "change it back", chromedp.Evaluate[bool](`(document.querySelector(`+strconv.Quote(pick)+`).value = `+strconv.Quote(first)+`, true)`))
	release()
	s.eventually("redrawn", func(context.Context) bool { return s.count(busy) == 0 })
	if n, on := s.count(same), s.count(same+`:checked`); n != 1 || on != 0 {
		t.Errorf("after changing it back: %d watches on both, %d ticked", n, on)
	}

	step(s, "have merges fail when told to", chromedp.Evaluate[bool](`((real) => {
		window.fetch = (url, how) => how && how.method === "POST" ? new Promise((done) => {
			window.fail = () => (window.fail = null, done(new Response("Bad Gateway", {status: 502, headers: {"Content-Type": "text/html"}})), true);
		}) : real(url, how);
		window.saves = () => window.fetch = real;
		return true;
	})(window.fetch)`))
	failed := func() {
		t.Helper()
		step(s, "fail", chromedp.Evaluate[bool](`window.fail()`))
		s.eventually("the message", func(context.Context) bool { return s.count(`[data-hook=toast][role=alert]`) == 1 })
		s.eventually("the page at rest", func(context.Context) bool {
			return s.count(busy) == 0 && s.count(`form[data-sent]`) == 0 && s.count(send+`.busy`) == 0
		})
	}
	s.tap(send)
	s.set(pick, "0")
	s.eventually("the pick looked up while it's saved", func(context.Context) bool { return s.count(same) == 0 })
	failed()
	if v, n := s.value(pick), s.count(same); v != "0" || n != 0 {
		t.Errorf("after failing: picked %q, %d watches on both", v, n)
	}

	s.tap(send)
	back := s.loseAnswers(lookup)
	var lost atomic.Bool
	release = s.hold(func(r *http.Request) bool {
		if lookup(r) {
			lost.Store(true)
		}
		return false
	})
	s.set(pick, first)
	s.eventually("the pick looked up in vain", func(context.Context) bool { return lost.Load() && s.count(busy) == 0 })
	back()
	release()
	failed()
	s.eventually("the watch on both again", func(context.Context) bool { return s.count(same) == 1 })
	s.takeProblems()

	step(s, "merges save again", chromedp.Evaluate[bool](`!!window.saves()`))
	s.tapToLoad(send)
	if p := s.path(); p != "/health?show=twice" {
		t.Fatalf("after merging: %s", p)
	}
	s.open(entry)
	if n := s.count(`#watches a[href$="/edit"]`); n != 3 {
		t.Errorf("%d watches, want 3: the first season's counted once", n)
	}
}

// longRiverTwice adds AniList's Long River beside the imported one, logs its
// first season as that one has it, and opens the page that merges them. It
// returns the entry kept, and what the first season is picked to be.
func (s *session) longRiverTwice() (entry, first string) {
	s.t.Helper()
	s.open("/add?type=show&q=Long+River&src=anilist")
	s.tap(`[data-key="anilist:9301"] summary`)
	s.tapToLoad(`[data-key="anilist:9301"] button[name=then][value=none]`)
	entry = "/entries/" + s.entryID()
	s.reloadUntil("AniList's seasons", entry, func() bool { return s.count(`#seasons li[data-hook=season]`) == 2 })
	s.open(entry + "/finish")
	s.set(`main input[name=finished]`, "2023-06-01")
	s.set(`main select[name=season]`, s.value(`main select[name=season] option:nth-of-type(2)`))
	s.tapToLoad(`button[name=score][value="7"]:not([hidden])`)
	s.open("/health?show=twice")
	s.tapToLoad(`a[href^="` + entry + `/merge?from="]`)
	return entry, s.value(`.season-picks label:nth-of-type(1) select`)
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
