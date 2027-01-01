package e2e

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

const (
	pickForm  = `form[action$="/works"]`
	pickRow   = `#picker-list li:has(input[name=entry])`
	pickSave  = pickForm + ` [data-hook=save]`
	pickBusy  = `#picker-list[aria-busy]`
	pickSheet = `[role=dialog]`
	pickShut  = pickSheet + ` [data-hook=close]`
)

// ownCollection opens the demo's collection with this name and returns
// its path.
func (s *session) ownCollection(name string) string {
	s.t.Helper()
	s.open("/collections?show=yours&q=" + name)
	s.tapToLoad(`#collections-list [data-hook=title]`)
	return s.path()
}

// tick ticks (or unticks) the title a search shows as row n of those to
// tick, from 1, by tapping its name, and returns it.
func (s *session) tick(n int) string {
	s.t.Helper()
	label := pickRow + `:nth-child(` + strconv.Itoa(n) + `) label`
	title := s.text(label)
	s.tap(label)
	return title
}

// search replaces the sheet's search and waits for what it finds.
func (s *session) search(q string) {
	s.t.Helper()
	step(s, "mark the list", chromedp.Evaluate[string](`document.getElementById("picker-list").dataset.old = "1"`))
	s.set(pickForm+` input[name=q]`, q)
	s.eventually("the search for "+q, func(context.Context) bool {
		return s.count(`#picker-list:not([data-old])`) == 1 && s.count(pickForm+` [aria-busy]`) == 0
	})
}

// searchHeld replaces the sheet's search with one that isn't answered
// until release, and returns once it's under way.
func (s *session) searchHeld(q string) (release func()) {
	s.t.Helper()
	var sent atomic.Bool
	release = s.hold(func(r *http.Request) bool {
		if !searchFor(q)(r) {
			return false
		}
		sent.Store(true)
		return true
	})
	s.set(pickForm+` input[name=q]`, q)
	s.eventually("the search for "+q+" under way", func(context.Context) bool { return sent.Load() && s.count(pickBusy) == 1 })
	return release
}

// searchFor matches the sheet's searches for q, not the rows that join
// what one found.
func searchFor(q string) func(*http.Request) bool {
	return func(r *http.Request) bool {
		return strings.HasSuffix(r.URL.Path, "/add") && r.URL.Query().Get("q") == q && r.URL.Query().Get("from") == ""
	}
}

// A collection of the user's own is filled from its page: a sheet
// searches the library, keeps what's ticked through other searches, says
// how many, and adds them all at once.
func TestFillCollection(t *testing.T) {
	s := start(t, seeded, batchOf10)
	here := s.ownCollection("Rainy")
	held := s.texts(`main ol [data-hook=title]`)
	s.tap(`a[href="` + here + `/add"]`)
	s.reach(pickRow)
	if got := s.focused(); got != "q" {
		t.Errorf("the sheet opens on %q, want its search", got)
	}
	if s.count(pickSave+`[disabled]`) != 1 {
		t.Error("nothing is ticked, and the button can be tapped")
	}

	s.search("lantern")
	want := append(held, s.tick(1), s.tick(3))
	s.wantText(pickSave, "Add 2 titles")
	s.tick(2)
	s.wantText(pickSave, "Add 3 titles")
	s.tick(2)
	s.wantText(pickSave, "Add 2 titles")
	s.shot("collection-fill")

	// Another search keeps them, above what it finds.
	s.search("harbour")
	if got := s.texts(`#picker-others label`); len(got) != 2 {
		t.Errorf("ticked before: %q", got)
	}
	want = append(want, s.tick(1))
	s.wantText(pickSave, "Add 3 titles")
	s.shot("collection-fill-others")
	if found := s.axe(`document.querySelector("` + pickSheet + `")`); len(found) > 0 {
		t.Errorf("accessibility: %v", found)
	}
	if p := s.path(); p != here {
		t.Errorf("a search in the sheet moved the page to %s", p)
	}

	// Those it has can't be ticked again.
	s.search("atlas of rain")
	if s.count(`#picker-list [data-hook=in-it]`) != 1 {
		t.Error("a title in the collection doesn't say so")
	}
	// Read out in the sheet, as the page under it isn't.
	s.wantText(pickSheet+` > [aria-live]`, "1 title")

	s.tapToLoad(pickSave)
	if p := s.path(); p != here {
		t.Errorf("after adding: %s, want %s", p, here)
	}
	s.wantContains("[data-toast]", "Added to Rainy Sunday · 3 titles")
	got := s.texts(`main ol [data-hook=title]`)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the collection holds %q, want %q", got, want)
	}
}

// What a search in a sheet found isn't read out from the page under it
// once the sheet is shut.
func TestFillCollectionShutWhileSaying(t *testing.T) {
	s := start(t, seeded)
	here := s.ownCollection("Rainy")
	s.tap(`a[href="` + here + `/add"]`)
	s.reach(pickRow)
	s.search("lantern")
	// The same search again empties what's read out for a moment.
	step(s, "shut the sheet right then", chromedp.Evaluate[any](`(() => {
		const live = document.querySelector('`+pickSheet+` > [aria-live]');
		new MutationObserver((_, o) => {
			if (live.textContent) return;
			o.disconnect();
			document.querySelector('`+pickShut+`').click();
		}).observe(live, {childList: true, characterData: true, subtree: true});
	})()`))
	s.tap(pickForm + ` input[name=q]`)
	step(s, "search again", chromedp.KeyEvent(kb.Enter))
	s.eventually("the sheet to shut", func(context.Context) bool { return s.count(pickSheet) == 0 })
	time.Sleep(300 * time.Millisecond) // time to read it out
	if got := s.texts(`body > [aria-live]`); strings.Join(got, "") != "" {
		t.Errorf("the page reads out %q", got)
	}
}

// The sheet's list grows as it's scrolled, keeping what's ticked, and one
// ticked both there and among those picked before counts once.
func TestFillCollectionGrows(t *testing.T) {
	s := start(t, seeded, batchOf10)
	here := s.ownCollection("Rainy")
	s.tap(`a[href="` + here + `/add"]`)
	s.reach(pickRow)
	s.eventually("the next rows", func(context.Context) bool { return s.count(`#picker-list li`) > 10 })
	ids := s.attrs(`#picker-list li`, "data-key")
	far := `#picker-list li[data-key="` + ids[10] + `"]`
	title := s.text(far + ` [data-hook=title]`)
	s.tap(far + ` label`)
	s.wantText(pickSave, "Add 1 title")

	// Searched for something else and back, it's below the first rows.
	s.search("zzzz")
	s.search("")
	s.eventually("the list again, grown", func(context.Context) bool { return s.count(far+` input:checked`) == 1 })
	if got := s.texts(`#picker-others label`); !slices.Equal(got, []string{title}) {
		t.Errorf("ticked before: %q, want %q", got, title)
	}
	s.wantText(pickSave, "Add 1 title")
	s.tap(far + ` label`)
	if n := s.count(pickForm + ` input:checked`); n != 0 {
		t.Errorf("%d still ticked", n)
	}
	s.wantText(pickSave, "Add titles")
	if p := s.path(); p != here {
		t.Errorf("the sheet's list moved the page to %s", p)
	}
}

// What's ticked or unticked while the list is being redrawn or grown
// stays so, and the button counts it.
func TestFillCollectionMeanwhile(t *testing.T) {
	s := start(t, seeded, batchOf10)
	here := s.ownCollection("Rainy")
	s.tap(`a[href="` + here + `/add"]`)
	s.reach(pickRow)
	click := func(sel string) {
		t.Helper()
		step(s, "click "+sel, chromedp.Evaluate[bool](`(document.querySelector(`+strconv.Quote(sel)+`).click(), true)`))
	}

	// Two searches under way: the first's answer, dropped, leaves the list
	// waiting for the second's.
	first := s.searchHeld("har")
	second := s.searchHeld("lantern")
	first()
	time.Sleep(300 * time.Millisecond)
	if s.count(pickBusy) != 1 {
		t.Error("the first search's answer lets the list be tapped while the second is under way")
	}
	title := s.text(pickRow + ` label`)
	click(pickRow + ` input`) // a keyboard still reaches it
	second()
	s.eventually("the second search", func(context.Context) bool { return s.count(pickBusy) == 0 })
	if got := s.texts(`#picker-others label`); !slices.Equal(got, []string{title}) {
		t.Errorf("ticked meanwhile: %q, want %q", got, title)
	}
	s.wantText(pickSave, "Add 1 title")
	click(`#picker-others input`)

	// Unticked above the list while its row is on the way.
	s.search("")
	s.eventually("the next rows", func(context.Context) bool { return s.count(`#picker-list li`) > 10 })
	far := `#picker-list li[data-key="` + s.attrs(`#picker-list li`, "data-key")[10] + `"]`
	s.tap(far + ` label`)
	s.search("zzzz")
	rows := s.hold(func(r *http.Request) bool { return r.URL.Query().Get("from") != "" })
	s.search("")
	click(`#picker-others input`)
	s.wantText(pickSave, "Add titles")
	rows()
	s.eventually("the row again", func(context.Context) bool { return s.count(far) == 1 })
	if n := s.count(pickForm + ` input:checked`); n != 0 {
		t.Errorf("%d ticked again as the rows arrived", n)
	}
}

// Scrolled, the sheet keeps its heading, its search and its X where they
// were; the keyboard stays in it, whatever is redrawn or can't be tapped.
func TestFillCollectionSheet(t *testing.T) {
	for name, opts := range map[string][]option{
		"phone":    {seeded},
		"sideways": {seeded, withViewport(640, 320)},
		"wide":     {seeded, withViewport(1280, 700)},
		"short":    {seeded, withViewport(1000, 400)},
	} {
		t.Run(name, func(t *testing.T) {
			s := start(t, opts...)
			here := s.ownCollection("Rainy")
			s.tap(`a[href="` + here + `/add"]`)
			s.reach(pickRow)
			box := func(sel string) []float64 {
				t.Helper()
				return s.numbers(`(r => [r.left, r.top, r.right, r.bottom])(document.querySelector(` + strconv.Quote(sel) + `).getBoundingClientRect())`)
			}
			const search = pickForm + ` label:has(input[name=q])`
			x, field := box(pickShut), box(search)
			if x[3] > field[1] && x[0] < field[2] {
				t.Errorf("the X (%v) is over the search (%v)", x, field)
			}
			inReach := func(when string) {
				t.Helper()
				save, sheet := box(pickSave), box(pickSheet)
				if save[1] < sheet[1] || save[3] > sheet[3] {
					t.Errorf("%s, the save button (%v) is out of the sheet (%v)", when, save, sheet)
				}
			}
			inReach("just opened")
			s.reach(pickRow + `:nth-child(30)`)
			if now := box(search); !slices.Equal(now, field) {
				t.Errorf("scrolled, the search moved from %v to %v", field, now)
			}

			s.search("lantern")
			s.tick(1)
			s.search("harbour")
			s.shot("collection-fill-" + name)
			inReach("with a chip")
			if list := box(`#picker-list`); list[3]-list[1] < 120 {
				t.Errorf("with a chip above it, the list is %v px high", list[3]-list[1])
			}
			s.search("zzzz")
			step(s, "untick from the keyboard", chromedp.Evaluate[bool](`(() => {
				const chip = document.querySelector("#picker-others input");
				chip.focus();
				chip.click();
				return true;
			})()`))
			for range 3 {
				step(s, "Tab", chromedp.KeyEvent(kb.Tab))
				if !step(s, "focus", chromedp.Evaluate[bool](`document.querySelector("`+pickSheet+`").contains(document.activeElement)`)) {
					t.Fatal("Tab left the sheet")
				}
			}
			s.search("")
			s.reach(pickRow + `:nth-child(30)`)
			s.tap(pickShut)
			if n := s.count(pickSheet); n != 0 {
				t.Error("the X doesn't shut the sheet once it's scrolled")
			}
		})
	}
}

// Shut while a search is under way, the sheet leaves its page alone.
func TestFillCollectionShut(t *testing.T) {
	s := start(t, seeded)
	here := s.ownCollection("Rainy")
	s.tap(`a[href="` + here + `/add"]`)
	s.reach(pickRow)
	release := s.searchHeld("lantern")
	step(s, "shut", chromedp.Evaluate[bool](`(document.querySelector("`+pickShut+`").click(), true)`))
	release()
	time.Sleep(500 * time.Millisecond)
	if p := s.path(); p != here || s.count(pickSheet) != 0 {
		t.Errorf("after shutting the sheet: %s", p)
	}
}

// A search the sheet was shut on, answered late, leaves the list of the
// sheet opened since looking busy while its own search is under way.
func TestFillCollectionLate(t *testing.T) {
	s := start(t, seeded)
	here := s.ownCollection("Rainy")
	search := func(q string) (release func()) {
		t.Helper()
		s.tap(`a[href="` + here + `/add"]`)
		s.reach(pickRow)
		return s.searchHeld(q)
	}
	first := search("lantern")
	step(s, "shut", chromedp.Evaluate[bool](`(document.querySelector("`+pickShut+`").click(), true)`))
	second := search("harbour")
	first()
	s.eventually("the first search answered", func(ctx context.Context) bool {
		ok, _ := chromedp.Run(ctx, chromedp.Evaluate[bool](`performance.getEntriesByType("resource").some(e => e.name.includes("q=lantern"))`))
		return ok
	})
	time.Sleep(200 * time.Millisecond) // the page reads it
	if s.count(pickBusy) != 1 {
		t.Error("the list stopped looking busy with its search still under way")
	}
	second()
	s.eventually("the second search", func(context.Context) bool { return s.count(pickBusy) == 0 })
	if got := s.text(pickRow + ` [data-hook=title]`); !strings.Contains(got, "Harbour") {
		t.Errorf("the list starts with %q, want what the second search found", got)
	}
}

// A title ticked and then added in another tab is no longer counted once
// the list is searched again.
func TestFillCollectionElsewhere(t *testing.T) {
	s := start(t, seeded)
	here := s.ownCollection("Rainy")
	s.tap(`a[href="` + here + `/add"]`)
	s.reach(pickRow)
	s.search("lantern")
	s.tick(1)
	s.wantText(pickSave, "Add 1 title")
	step(s, "add it in another tab", chromedp.Evaluate[bool](`(fetch(`+strconv.Quote(here+"/works")+`, {
		method: "POST", body: new URLSearchParams({entry: document.querySelector("#picker-list input:checked").value}),
	}).then(r => { if (r.ok) document.body.dataset.elsewhere = "1"; }), true)`))
	s.eventually("it's added", func(context.Context) bool { return s.count(`body[data-elsewhere]`) == 1 })
	s.search("harbour")
	s.wantText(pickSave, "Add titles")
	if s.count(pickSave+`[disabled]`) != 1 {
		t.Error("nothing is ticked any more, and the button can be tapped")
	}
}

// A search that fails gives way to the page, which keeps what's ticked by
// then; one that a later search has replaced changes nothing.
func TestFillCollectionFails(t *testing.T) {
	s := start(t, seeded)
	here := s.ownCollection("Rainy")
	s.tap(`a[href="` + here + `/add"]`)
	s.reach(pickRow)
	want := []string{s.tick(1)}

	back := s.loseAnswers(searchFor("har"))
	old := s.searchHeld("har")
	s.search("lantern")
	old()
	s.eventually("the first search to fail", func(context.Context) bool { return len(s.takeProblems()) > 0 })
	time.Sleep(300 * time.Millisecond)
	if p := s.path(); p != here || s.count(pickSheet) != 1 {
		t.Fatalf("an old search that failed left the sheet for %s", p)
	}
	back()

	// The search as it was asked for gets no answer; the page, with the
	// title ticked since, does.
	back = s.loseAnswers(func(r *http.Request) bool {
		return searchFor("harbour")(r) && len(r.URL.Query()["entry"]) == 1
	})
	last := s.searchHeld("harbour")
	want = append(want, s.text(pickRow+` label`))
	step(s, "tick meanwhile", chromedp.Evaluate[bool](`(document.querySelector("#picker-list input[name=entry]").click(), true)`))
	last()
	s.eventually("the page", func(context.Context) bool { return s.count(pickSheet) == 0 && s.count(pickSave) == 1 })
	back()
	s.takeProblems()
	got := s.texts(`#picker-others label`)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("after a search that failed, ticked: %q, want %q", got, want)
	}
	if q := s.value(pickForm + ` input[name=q]`); q != "harbour" {
		t.Errorf("after a search that failed, the search is %q", q)
	}
}

// Titles are added once though a search ends while they're being added,
// and one that fails then doesn't leave the page.
func TestFillCollectionOnce(t *testing.T) {
	for name, fails := range map[string]bool{"answered": false, "failed": true} {
		t.Run(name, func(t *testing.T) {
			s := start(t, seeded)
			here := s.ownCollection("Rainy")
			s.tap(`a[href="` + here + `/add"]`)
			s.reach(pickRow)
			s.tick(1)
			back := func() {}
			if fails {
				back = s.loseAnswers(searchFor("lantern"))
			}
			found := s.searchHeld("lantern")
			var sent atomic.Int32
			saved := s.hold(func(r *http.Request) bool {
				if r.Method != http.MethodPost {
					return false
				}
				sent.Add(1)
				return true
			})
			add := chromedp.Evaluate[bool](`(document.querySelector(` + strconv.Quote(pickSave) + `).click(), true)`)
			step(s, "add", add)
			s.eventually("it being added", func(context.Context) bool { return sent.Load() == 1 })
			found()
			s.eventually("the search to end", func(context.Context) bool { return s.count(pickBusy) == 0 })
			back()
			if p := s.path(); p != here || s.count(pickSheet) != 1 {
				t.Fatalf("a search that ended while saving left the sheet for %s", p)
			}
			step(s, "add again", add)
			time.Sleep(300 * time.Millisecond)
			if n := sent.Load(); n != 1 {
				t.Errorf("sent %d times", n)
			}
			saved()
			s.wantContains("[data-toast]", "Added to Rainy Sunday · 1 title")
			if fails {
				s.takeProblems()
			}
		})
	}
}

// Titles that couldn't be added: the sheet says so over its list, clear of
// the button that tries again.
func TestFillCollectionRefused(t *testing.T) {
	for name, opts := range map[string][]option{
		"phone":    {seeded},
		"sideways": {seeded, withViewport(640, 320)},
		"wide":     {seeded, withViewport(1280, 700)},
	} {
		t.Run(name, func(t *testing.T) {
			s := start(t, opts...)
			here := s.ownCollection("Rainy")
			s.tap(`a[href="` + here + `/add"]`)
			s.reach(pickRow)
			s.tick(1)
			back := s.loseAnswers(func(r *http.Request) bool { return r.Method == http.MethodPost })
			s.tap(pickSave)
			const toast = `[data-hook=toast][role=alert]`
			s.eventually("the message", func(context.Context) bool { return s.count(toast) == 1 })
			back()
			s.takeProblems()
			step(s, "let it rise", chromedp.Evaluate[bool](`(document.getAnimations().forEach(a => a.finish()), true)`))
			s.shot("collection-fill-refused-" + name)
			// The middle of each edge is on screen with nothing over it.
			covered := s.numbers(`["` + toast + `", ` + strconv.Quote(pickSave) + `].map(sel => {
				const e = document.querySelector(sel), r = e.getBoundingClientRect(), x = (r.left + r.right) / 2, y = (r.top + r.bottom) / 2;
				return [[x, r.top + 1], [x, r.bottom - 1], [r.left + 1, y], [r.right - 1, y]]
					.filter(([x, y]) => document.elementFromPoint(x, y) !== e).length;
			})`)
			if covered[0] > 0 || covered[1] > 0 {
				t.Errorf("edges covered or off the screen: %v of the message, %v of the button", covered[0], covered[1])
			}
			s.tapToLoad(pickSave)
			s.wantContains("[data-toast]", "Rainy Sunday")
		})
	}
}

// Titles that couldn't be added after a search that failed meanwhile: the
// list is searched again, not left as it was.
func TestFillCollectionBothFail(t *testing.T) {
	s := start(t, seeded)
	here := s.ownCollection("Rainy")
	s.tap(`a[href="` + here + `/add"]`)
	s.reach(pickRow)
	s.tick(1)
	old := `#picker-list li:first-child[data-key="` + s.attrs(pickRow, "data-key")[0] + `"]`
	back := s.loseAnswers(searchFor("lantern"))
	found := s.searchHeld("lantern")
	var sent atomic.Bool
	saved := s.hold(func(r *http.Request) bool {
		if r.Method != http.MethodPost {
			return false
		}
		sent.Store(true)
		return true
	})
	step(s, "add", chromedp.Evaluate[bool](`(document.querySelector(`+strconv.Quote(pickSave)+`).click(), true)`))
	s.eventually("it being added", func(context.Context) bool { return sent.Load() })
	found()
	s.eventually("the search to end", func(context.Context) bool { return s.count(pickBusy) == 0 })
	back()
	back = s.loseAnswers(func(r *http.Request) bool { return r.Method == http.MethodPost })
	saved()
	s.eventually("the search again", func(context.Context) bool {
		return s.count(old) == 0 && s.count(pickRow) > 0 && s.count(pickBusy) == 0
	})
	back()
	s.takeProblems()
	if p := s.path(); p != here || s.count(pickSheet) != 1 {
		t.Errorf("after both failed: %s", p)
	}
}

// Enter on a ticked title searches; titles can still be added while that's
// under way.
func TestFillCollectionEnter(t *testing.T) {
	s := start(t, seeded)
	here := s.ownCollection("Rainy")
	s.tap(`a[href="` + here + `/add"]`)
	s.reach(pickRow)
	s.search("lantern")
	s.tick(1)
	var sent atomic.Bool
	s.hold(func(r *http.Request) bool {
		if !searchFor("lantern")(r) {
			return false
		}
		sent.Store(true)
		return true
	})
	step(s, "focus", chromedp.Evaluate[bool](`(document.querySelector("#picker-list input:checked").focus(), true)`))
	step(s, "Enter", chromedp.KeyEvent(kb.Enter))
	s.eventually("the search under way", func(context.Context) bool { return sent.Load() })
	s.tapToLoad(pickSave)
	s.wantContains("[data-toast]", "Added to Rainy Sunday · 1 title")
}

// Without JavaScript it's a page: searching and showing more keep what's
// ticked.
func TestFillCollectionNoJS(t *testing.T) {
	s := start(t, seeded, batchOf10, withoutJS)
	here := s.ownCollection("Rainy")
	s.tapToLoad(`a[href="` + here + `/add"]`)
	first := s.tick(1)
	s.tapToLoad(`#picker-list [data-hook=grow]`)
	if n := s.count(`#picker-list li`); n != 20 {
		t.Errorf("%d rows after Show more, want 20", n)
	}
	s.typeIn(pickForm+` input[name=q]`, "lantern")
	step(s, "Enter", chromedp.SendKeys(chromedp.CSS(pickForm+` input[name=q]`), "\r"))
	s.eventually("the search", func(context.Context) bool { return s.count(`#picker-others label`) == 1 })
	s.wantText(`#picker-others label`, first)
	s.wantText(pickSave, "Add 1 title")
	s.tick(1)
	s.tapToLoad(pickSave)
	if p := s.path(); p != here {
		t.Errorf("after adding: %s, want %s", p, here)
	}
	s.wantContains("main", "2 titles")

	// None ticked is refused, the search kept.
	s.open(here + "/add?q=lantern")
	s.tapToLoad(pickSave)
	s.wantRejected()
	if q := s.value(pickForm + ` input[name=q]`); q != "lantern" {
		t.Errorf("search %q after a refusal", q)
	}
}
