package e2e

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// batchOf10 makes long lists load ten rows at a time, so the demo
// library's grow in a few batches.
var batchOf10 = withEnv("BUTACA_LIST_BATCH=10")

const libraryRows = `#library-rows li.row`

// shownN is the n in the address: how many rows the list says it shows.
func (s *session) shownN() int {
	s.t.Helper()
	u, err := url.Parse(s.path())
	if err != nil {
		s.t.Fatal(err)
	}
	n, _ := strconv.Atoi(u.Query().Get("n"))
	return n
}

// scrollDown scrolls to the end of the page, as a thumb flicking down.
func (s *session) scrollDown() {
	s.t.Helper()
	step(s, "scroll down", chromedp.Evaluate[bool](`window.scrollTo(0, document.body.scrollHeight), true`))
}

// A long list loads more as it's scrolled, well before its end, and the
// address follows it: Back from an item comes back to as many rows, where
// they were. Sorted by type, a type's heading isn't repeated where a
// batch starts within it.
func TestListGrows(t *testing.T) {
	s := start(t, seeded, batchOf10)
	s.open("/library?sort=title")
	s.eventually("more rows as the list nears", func(context.Context) bool { return s.count(libraryRows) > 10 })
	for range 3 {
		before := s.count(libraryRows)
		s.scrollDown()
		s.eventually("rows as it's scrolled", func(context.Context) bool { return s.count(libraryRows) > before })
	}
	s.settle()
	shown := s.count(libraryRows)
	if n := s.shownN(); n < shown || n >= shown+10 {
		t.Errorf("the address says n=%d, the list shows %d", n, shown)
	}
	if n := s.count(`.grow-failed`); n != 0 {
		t.Errorf("%d failed loads", n)
	}

	// An item well down the list, and Back.
	far := libraryRows + `:nth-child(` + strconv.Itoa(shown-5) + `) a[href^="/entries/"]`
	item := s.attr(far, "href")
	s.reach(far)
	s.tapToLoad(`a[href="` + item + `"]`)
	step(s, "back", chromedp.WaitEvent(page.LoadEventFired, nil, chromedp.Evaluate[bool](`history.back(), true`)))
	s.settle()
	if n := s.count(libraryRows); n < shown {
		t.Errorf("back on the list: %d rows, had %d", n, shown)
	}
	onScreen := `(() => { const r = document.querySelector('` + libraryRows + ` a[href="` + item + `"]').getBoundingClientRect();
		return r.top >= 0 && r.bottom <= innerHeight; })()`
	for i := 0; !step(s, "the item on screen", chromedp.Evaluate[bool](onScreen)); i++ {
		if i == 100 {
			t.Fatalf("back on the list, %s isn't on screen", item)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Every batch of a grouped list, each type's heading once.
	s.open("/library?sort=type")
	for s.count(`[data-hook=grow]`) > 0 {
		before := s.count(libraryRows)
		s.scrollDown()
		s.eventually("rows as it's scrolled", func(context.Context) bool {
			return s.count(libraryRows) > before || s.count(`[data-hook=grow]`) == 0
		})
	}
	keys := s.attrs(`[data-hook=group]`, "data-key")
	seen := map[string]bool{}
	for _, k := range keys {
		if seen[k] {
			t.Errorf("heading %s twice: %v", k, keys)
		}
		seen[k] = true
	}
	if len(keys) < 2 {
		t.Errorf("headings %v, want each type's", keys)
	}
}

// Without JavaScript, Show more is a link to the list with more rows.
func TestListGrowsWithoutJS(t *testing.T) {
	s := start(t, seeded, batchOf10, withoutJS)
	s.open("/library?sort=title")
	if n := s.count(libraryRows); n != 10 {
		t.Fatalf("%d rows, want 10", n)
	}
	s.tapToLoad(`[data-hook=grow]`)
	if n := s.count(libraryRows); n != 20 {
		t.Errorf("%d rows after Show more, want 20", n)
	}
}

// A list's search runs on the server as it's typed, finding rows not
// loaded yet; what finds nothing says so in a line.
func TestListSearch(t *testing.T) {
	s := start(t, seeded, batchOf10)
	s.open("/people")
	names := s.texts(`#people-rows [data-hook=title]`)
	if len(names) < 2 {
		t.Fatalf("people %v, want a few", names)
	}
	want := names[len(names)-1]
	s.typeIn(`input[name=q]`, want)
	s.eventually("the search redrawn", func(ctx context.Context) bool {
		return s.textNow(ctx, `#people-rows`) != "" && s.count(`#people-rows [data-hook=title]`) < len(names)
	})
	if got := s.texts(`#people-rows [data-hook=title]`); !slices.Contains(got, want) { // Zoe too, for Zoë
		t.Errorf("searching %q found %v", want, got)
	}
	if p := s.path(); p != "/people?q="+url.QueryEscape(want) {
		t.Errorf("address %s", p)
	}
	// Read out from an element that was there before.
	const said = `body > [aria-live]`
	s.wantText(said, s.text(`#people-list .list-count`))
	// Enter reads the same count again. (A typed "\r" would also send the
	// form, which a real key's stopped keydown doesn't.)
	step(s, "press Enter", chromedp.Evaluate[bool](`(new MutationObserver(() => { window.readAgain = true; })
		.observe(document.querySelector("`+said+`"), {childList: true}),
		document.querySelector("input[name=q]").dispatchEvent(new KeyboardEvent("keydown", {key: "Enter", bubbles: true, cancelable: true})), true)`))
	s.eventually("the count read again", func(ctx context.Context) bool {
		again, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`!!window.readAgain`))
		return err == nil && again && s.textNow(ctx, said) == s.textNow(ctx, `#people-list .list-count`)
	})

	s.open("/collections")
	s.typeIn(`input[name=q]`, "zzzz")
	s.eventually("nothing found", func(ctx context.Context) bool {
		return s.textNow(ctx, `#collections-list .empty`) != ""
	})
	s.wantText(said, s.text(`#collections-list h2`))
	if n := s.count(`#collections-list svg, #collections-list .empty-icon`); n != 0 {
		t.Error("a search that finds nothing shows the page's empty-state picture")
	}

	s.open("/library")
	s.wantText(said, "")
	s.typeIn(`input[name=q]`, "zzzz")
	s.eventually("nothing in the library", func(ctx context.Context) bool {
		return s.textNow(ctx, `#library-list .empty`) != ""
	})
	s.wantText(said, "0 titles. "+s.text(`#library-list h2`))

	// A tab of the inbox finds games in lists of their own too.
	for tab, title := range map[string]string{"played": "Orbit Gardener", "ignored": "Ninepin Wizards"} {
		s.open("/inbox?show=" + tab)
		s.typeIn(`input[name=q]`, title)
		s.eventually("1 game read out on "+tab, func(ctx context.Context) bool { return s.textNow(ctx, said) == "1 game" })
		s.typeIn(`input[name=q]`, "zzzz")
		s.eventually("Nothing matches. read out on "+tab, func(ctx context.Context) bool { return s.textNow(ctx, said) == "Nothing matches." })
	}
}

const backlogRows = `#backlog-rows ol[data-reorder] > li`

// The backlog loads more as it's scrolled too, and a row it loaded later
// drags like the first ones.
func TestBacklogGrows(t *testing.T) {
	s := start(t, seeded, batchOf10)
	s.open("/backlog")
	s.eventually("the backlog's next rows", func(context.Context) bool { return s.count(backlogRows) > 10 })
	s.settle()
	ids := s.attrs(backlogRows, "data-id")
	if n := s.count(backlogRows + ` > [data-hook=handle]`); n != len(ids) {
		t.Errorf("%d drag handles for %d rows", n, len(ids))
	}
	if ranks := s.texts(backlogRows + ` .rank`); ranks[len(ranks)-1] != strconv.Itoa(len(ids)) {
		t.Errorf("ranks %v", ranks)
	}
	last, before := ids[len(ids)-1], ids[len(ids)-2]
	s.dragRow(last, before, 0.25) // a row of the second batch, up one
	all := "/backlog?n=" + strconv.Itoa(len(ids))
	s.reloadUntil("the drop saved", all, func() bool {
		now := s.attrs(backlogRows, "data-id")
		return len(now) == len(ids) && now[len(now)-2] == last && now[len(now)-1] == before
	})
}

// A row dropped under the last one loaded, before the next ones come,
// goes just below it, not to the bottom of the rows not loaded yet.
func TestBacklogDropBelowLoaded(t *testing.T) {
	s := start(t, seeded, batchOf10)
	release := s.hold(func(r *http.Request) bool { return r.URL.Path == "/backlog" && r.URL.Query().Has("from") })
	s.open("/backlog")
	ids := s.attrs(backlogRows, "data-id")
	if len(ids) != 10 {
		t.Fatalf("%d rows, want the first 10", len(ids))
	}
	s.dragRow(ids[5], ids[9], 0.75)
	release()
	s.reloadUntil("the drop saved", "/backlog?n=20", func() bool {
		now := s.attrs(backlogRows, "data-id")
		return len(now) > len(ids) && now[8] == ids[9] && now[9] == ids[5]
	})
}

// Drops are saved even if the page is left at once, also one still waiting
// for the drop before it.
func TestBacklogDropThenLeave(t *testing.T) {
	s := start(t, seeded, batchOf10)
	s.open("/backlog")
	ids := s.attrs(backlogRows, "data-id")
	var sent atomic.Int32
	release := s.hold(func(r *http.Request) bool {
		move := strings.HasSuffix(r.URL.Path, "/move")
		if move {
			sent.Add(1)
		}
		return move
	})
	s.dragRow(ids[2], ids[0], 0.25)
	s.eventually("the first drop sent", func(context.Context) bool { return sent.Load() == 1 })
	s.dragRow(ids[5], ids[4], 0.25)
	if n := sent.Load(); n != 1 {
		t.Errorf("%d drops sent at once", n)
	}
	s.open("/people")
	s.eventually("both drops sent", func(context.Context) bool { return sent.Load() == 2 })
	release()
	s.reloadUntil("both drops saved", "/backlog", func() bool {
		now := s.attrs(backlogRows, "data-id")
		return now[0] == ids[2] && now[1] == ids[0] && now[4] == ids[5] && now[5] == ids[4]
	})
}

// backlogNow is the backlog's rows, or none while the page reloads itself.
func (s *session) backlogNow(ctx context.Context) []string {
	ids, _ := chromedp.Run(ctx, chromedp.Evaluate[[]string](`[...document.querySelectorAll('`+backlogRows+`')].map(e => e.dataset.id)`))
	return ids
}

// Leaving called off, a drop that was sent for it and refused reloads the
// list as it is.
func TestBacklogDropRefusedThenStay(t *testing.T) {
	s := start(t, seeded, batchOf10)
	s.open("/backlog")
	ids := s.attrs(backlogRows, "data-id")
	release := s.hold(func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/move") })
	s.dragRow(ids[2], ids[0], 0.25)
	step(s, "point a row at no entry", chromedp.Evaluate[any](`document.querySelector('`+row(ids[5])+`').dataset.move = "/entries/none/move"`))
	s.dragRow(ids[5], ids[4], 0.25)
	step(s, "start leaving", chromedp.Evaluate[any](`window.dispatchEvent(new Event("beforeunload"))`))
	release()
	s.eventually("the list as saved", func(ctx context.Context) bool {
		now := s.backlogNow(ctx)
		return len(now) > 5 && now[0] == ids[2] && now[4] == ids[4] && now[5] == ids[5]
	})
	s.wantStatus(http.StatusNotFound)
}

// Leaving called off, the next drop waits for those sent for it.
func TestBacklogDropsThenStay(t *testing.T) {
	s := start(t, seeded, batchOf10)
	s.open("/backlog")
	ids := s.attrs(backlogRows, "data-id")
	step(s, "count the drops sent and saved", chromedp.Evaluate[any](`(() => {
		const send = window.fetch;
		window.sent = window.saved = 0;
		window.fetch = (...args) => {
			const move = String(args[0]).endsWith("/move");
			if (move) window.sent++;
			return send(...args).then(r => {
				if (move && r.ok) window.saved++;
				return r;
			});
		};
	})()`))
	saved := func(want int) {
		t.Helper()
		s.eventually(fmt.Sprintf("%d drops saved", want), func(ctx context.Context) bool {
			n, err := chromedp.Run(ctx, chromedp.Evaluate[int](`window.saved`))
			return err == nil && n == want
		})
	}
	hold := func(id string) (release func(), held *atomic.Int32) {
		held = new(atomic.Int32)
		return s.hold(func(r *http.Request) bool {
			ok := r.URL.Path == "/entries/"+id+"/move"
			if ok {
				held.Add(1)
			}
			return ok
		}), held
	}
	first, sent := hold(ids[2])
	s.dragRow(ids[2], ids[0], 0.25)
	s.eventually("the first drop sent", func(context.Context) bool { return sent.Load() == 1 })
	second, held := hold(ids[5])
	s.dragRow(ids[5], ids[4], 0.25)
	step(s, "start leaving", chromedp.Evaluate[any](`window.dispatchEvent(new Event("beforeunload"))`))
	s.eventually("the second drop sent", func(context.Context) bool { return held.Load() == 1 })
	s.dragRow(ids[5], ids[3], 0.25)
	first()
	saved(1)
	s.settle() // time for the last drop to go too early
	if n := step(s, "drops sent", chromedp.Evaluate[int](`window.sent`)); n != 2 {
		t.Errorf("%d drops sent with the second still being saved, want 2", n)
	}
	second()
	saved(3)
	s.reloadUntil("the last drop saved last", "/backlog", func() bool {
		now := s.attrs(backlogRows, "data-id")
		return now[0] == ids[2] && now[3] == ids[5] && now[4] == ids[3]
	})
}

// Phones can skip beforeunload: pagehide sends what waits too.
func TestBacklogDropsThenHide(t *testing.T) {
	s := start(t, seeded, batchOf10)
	s.open("/backlog")
	ids := s.attrs(backlogRows, "data-id")
	var sent atomic.Int32
	s.hold(func(r *http.Request) bool {
		move := strings.HasSuffix(r.URL.Path, "/move")
		if move {
			sent.Add(1)
		}
		return move
	})
	s.dragRow(ids[2], ids[0], 0.25)
	s.dragRow(ids[5], ids[4], 0.25)
	step(s, "hide the page", chromedp.Evaluate[any](`window.dispatchEvent(new PageTransitionEvent("pagehide"))`))
	s.eventually("both drops sent", func(context.Context) bool { return sent.Load() == 2 })
}

// After a refused drop the list reloads once those after it are saved.
func TestBacklogDropRefusedThenSaved(t *testing.T) {
	s := start(t, seeded, batchOf10)
	s.open("/backlog")
	ids := s.attrs(backlogRows, "data-id")
	refused, refuse := context.WithCancel(t.Context())
	defer refuse()
	s.hold(func(r *http.Request) bool {
		if r.URL.Path == "/entries/none/move" {
			<-refused.Done()
		} else if strings.HasSuffix(r.URL.Path, "/move") {
			time.Sleep(time.Second)
		}
		return false
	})
	step(s, "point a row at no entry", chromedp.Evaluate[any](`document.querySelector('`+row(ids[2])+`').dataset.move = "/entries/none/move"`))
	s.dragRow(ids[2], ids[0], 0.25)
	s.dragRow(ids[5], ids[4], 0.25)
	refuse()
	s.eventually("the list as saved", func(ctx context.Context) bool {
		now := s.backlogNow(ctx)
		return len(now) > 5 && now[2] == ids[2] && now[4] == ids[5] && now[5] == ids[4]
	})
	s.wantStatus(http.StatusNotFound)
}

// A refused drop doesn't load the list again under a row being dragged:
// only after that.
func TestBacklogDropRefusedUnderAnother(t *testing.T) {
	s := start(t, seeded, batchOf10)
	s.open("/backlog")
	ids := s.attrs(backlogRows, "data-id")
	release := s.hold(isMove)
	step(s, "point a row at no entry", chromedp.Evaluate[any](`(sessionStorage.removeItem("changed"), window.here = 1, document.querySelector('`+row(ids[2])+`').dataset.move = "/entries/none/move")`))
	s.dragRow(ids[2], ids[0], 0.25)
	x, y := s.middle(handle(ids[5]))
	_, to := s.middle(row(ids[4]))
	s.fingers(input.DispatchTouchEventTypeTouchStart, finger(0, x, y))
	release()
	s.eventually("the drop refused", func(context.Context) bool { return s.numbers(`[Number(sessionStorage.getItem("changed"))]`)[0] > 0 })
	time.Sleep(700 * time.Millisecond) // time to load it too early
	if s.numbers(`[window.here || 0]`)[0] != 1 {
		t.Error("loaded again under a row being dragged")
	}
	s.fingers(input.DispatchTouchEventTypeTouchMove, finger(0, x, to-10))
	s.fingers(input.DispatchTouchEventTypeTouchEnd)
	s.eventually("the list as saved", func(ctx context.Context) bool {
		now := s.backlogNow(ctx)
		return len(now) > 5 && now[2] == ids[2] && now[4] == ids[5] && now[5] == ids[4]
	})
	s.wantStatus(http.StatusNotFound)
}

// Gone back to, a list shows a drop that's refused as it was at once.
func TestBacklogDropRefusedAfterBack(t *testing.T) {
	s := start(t, seeded, batchOf10)
	s.open("/backlog")
	ids := s.attrs(backlogRows, "data-id")
	release := s.hold(isMove)
	step(s, "point a row at no entry", chromedp.Evaluate[any](`document.querySelector('`+row(ids[2])+`').dataset.move = "/entries/none/move"`))
	s.dragRow(ids[2], ids[0], 0.25)
	step(s, "leave, and come back", chromedp.Evaluate[any](`(window.dispatchEvent(new PageTransitionEvent("pagehide", {persisted: true})),
		window.dispatchEvent(new PageTransitionEvent("pageshow", {persisted: true})))`))
	release()
	from := time.Now()
	s.eventually("the list as saved", func(ctx context.Context) bool {
		now := s.backlogNow(ctx)
		return len(now) > 5 && now[2] == ids[2]
	})
	if took := time.Since(from); took > 3*time.Second {
		t.Errorf("it took %v", took)
	}
	s.wantStatus(http.StatusNotFound)
}

// A drop that fails on the way out doesn't call the user back.
func TestBacklogDropRefusedThenLeave(t *testing.T) {
	s := start(t, seeded, batchOf10)
	s.open("/backlog")
	ids := s.attrs(backlogRows, "data-id")
	var release func()
	release = s.hold(func(r *http.Request) bool {
		if r.URL.Path == "/entries/none/move" {
			time.AfterFunc(time.Second, release) // the browser answers nothing until then
		}
		return r.URL.Path == "/people"
	})
	step(s, "point a row at no entry, and leave once its drop fails", chromedp.Evaluate[any](`(() => {
		document.querySelector('`+row(ids[2])+`').dataset.move = "/entries/none/move";
		const send = window.fetch;
		window.fetch = (...args) => {
			location.href = "/people";
			return new Promise(done => setTimeout(done, 300)).then(() => send(...args));
		};
	})()`))
	s.dragRow(ids[2], ids[0], 0.25)
	s.eventually("the page left for", func(context.Context) bool { return s.path() == "/people" })
	s.wantStatus(http.StatusNotFound)
}

// Without JavaScript, the backlog's Show more is a link to more rows.
func TestBacklogGrowsWithoutJS(t *testing.T) {
	s := start(t, seeded, batchOf10, withoutJS)
	s.open("/backlog")
	if n := s.count(backlogRows); n != 10 {
		t.Fatalf("%d rows, want 10", n)
	}
	s.tapToLoad(`[data-hook=grow]`)
	if n := s.count(backlogRows); n <= 10 {
		t.Errorf("%d rows after Show more, want more than 10", n)
	}
}
