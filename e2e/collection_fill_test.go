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
	pickRow  = `#picker-list li:has(input.tick)`
	pickSave = `form.picker [data-hook=save]`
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
	s.set(`form.picker input[name=q]`, q)
	s.eventually("the search for "+q, func(context.Context) bool {
		return s.count(`#picker-list:not([data-old])`) == 1 && s.count(`form.picker [aria-busy]`) == 0
	})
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
	if found := s.axe(`document.querySelector(".sheet")`); len(found) > 0 {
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
	s.wantText(`.sheet > [aria-live]`, "1 title")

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
	if n := s.count(`form.picker input:checked`); n != 0 {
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
	asked := func(q string) func(*http.Request) bool {
		return func(r *http.Request) bool {
			return strings.HasSuffix(r.URL.Path, "/add") && r.URL.Query().Get("q") == q && r.URL.Query().Get("from") == ""
		}
	}
	click := func(sel string) {
		t.Helper()
		step(s, "click "+sel, chromedp.Evaluate[bool](`(document.querySelector(`+strconv.Quote(sel)+`).click(), true)`))
	}
	const busy = `#picker-list[aria-busy]`

	// Two searches under way: the first's answer, dropped, leaves the list
	// waiting for the second's.
	first := s.hold(asked("har"))
	s.set(`form.picker input[name=q]`, "har")
	s.eventually("the first search under way", func(context.Context) bool { return s.count(busy) == 1 })
	var sent atomic.Bool
	second := s.hold(func(r *http.Request) bool {
		if !asked("lantern")(r) {
			return false
		}
		sent.Store(true)
		return true
	})
	s.set(`form.picker input[name=q]`, "lantern")
	s.eventually("the second search sent", func(context.Context) bool { return sent.Load() })
	first()
	time.Sleep(300 * time.Millisecond)
	if s.count(busy) != 1 {
		t.Error("the first search's answer lets the list be tapped while the second is under way")
	}
	title := s.text(pickRow + ` label`)
	click(pickRow + ` input`) // a keyboard still reaches it
	second()
	s.eventually("the second search", func(context.Context) bool { return s.count(busy) == 0 })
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
	if n := s.count(`form.picker input:checked`); n != 0 {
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
			const shut = `.sheet > .close`
			at := `(sel => { const r = document.querySelector(sel).getBoundingClientRect(); return [r.left, r.top, r.right, r.bottom]; })`
			x, field := s.numbers(at+`("`+shut+`")`), s.numbers(at+`("form.picker label.search")`)
			if x[3] > field[1] && x[0] < field[2] {
				t.Errorf("the X (%v) is over the search (%v)", x, field)
			}
			inReach := func(when string) {
				t.Helper()
				save, sheet := s.numbers(at+`(".picker-foot button")`), s.numbers(at+`(".sheet")`)
				if save[1] < sheet[1] || save[3] > sheet[3] {
					t.Errorf("%s, the save button (%v) is out of the sheet (%v)", when, save, sheet)
				}
			}
			inReach("just opened")
			s.reach(pickRow + `:nth-child(30)`)
			if now := s.numbers(at + `("form.picker label.search")`); !slices.Equal(now, field) {
				t.Errorf("scrolled, the search moved from %v to %v", field, now)
			}

			s.search("lantern")
			s.tick(1)
			s.search("harbour")
			s.shot("collection-fill-" + name)
			inReach("with a chip")
			if list := s.numbers(at + `("#picker-list")`); list[3]-list[1] < 120 {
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
				if !step(s, "focus", chromedp.Evaluate[bool](`document.querySelector(".sheet").contains(document.activeElement)`)) {
					t.Fatal("Tab left the sheet")
				}
			}
			s.search("")
			s.reach(pickRow + `:nth-child(30)`)
			s.tap(shut)
			if n := s.count(".sheet"); n != 0 {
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
	release := s.hold(func(r *http.Request) bool { return r.URL.Query().Get("q") == "lantern" })
	s.set(`form.picker input[name=q]`, "lantern")
	s.eventually("the search under way", func(context.Context) bool { return s.count(`#picker-list[aria-busy]`) == 1 })
	step(s, "shut", chromedp.Evaluate[bool](`(document.querySelector(".sheet > .close").click(), true)`))
	release()
	time.Sleep(500 * time.Millisecond)
	if p := s.path(); p != here || s.count(".sheet") != 0 {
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
		release = s.hold(func(r *http.Request) bool { return r.URL.Query().Get("q") == q })
		s.set(`form.picker input[name=q]`, q)
		s.eventually("the search under way", func(context.Context) bool { return s.count(`#picker-list[aria-busy]`) == 1 })
		return release
	}
	first := search("lantern")
	step(s, "shut", chromedp.Evaluate[bool](`(document.querySelector(".sheet > .close").click(), true)`))
	second := search("harbour")
	first()
	s.eventually("the first search answered", func(ctx context.Context) bool {
		ok, _ := chromedp.Run(ctx, chromedp.Evaluate[bool](`performance.getEntriesByType("resource").some(e => e.name.includes("q=lantern"))`))
		return ok
	})
	time.Sleep(200 * time.Millisecond) // the page reads it
	if s.count(`#picker-list[aria-busy]`) != 1 {
		t.Error("the list stopped looking busy with its search still under way")
	}
	second()
	s.eventually("the second search", func(context.Context) bool { return s.count(`#picker-list[aria-busy]`) == 0 })
	if got := s.text(pickRow + ` [data-hook=title], ` + pickRow + ` .title`); !strings.Contains(got, "Harbour") {
		t.Errorf("the list starts with %q, want what the second search found", got)
	}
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
	s.typeIn(`form.picker input[name=q]`, "lantern")
	step(s, "Enter", chromedp.SendKeys(chromedp.CSS(`form.picker input[name=q]`), "\r"))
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
	if q := s.value(`form.picker input[name=q]`); q != "lantern" {
		t.Errorf("search %q after a refusal", q)
	}
}
