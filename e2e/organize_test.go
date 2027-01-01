package e2e

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// Flows that organize the library: saved views, collections, people,
// tags and recommendations.

// logDone adds a work by hand and saves the log sheet as done with a score
// (0: none) and companions (""), and returns the entry's ID.
func (s *session) logDone(typ, title string, score int, companions string) string {
	s.t.Helper()
	s.addByHand(typ, title, "done", "")
	if score > 0 {
		s.tap(scoreChip(score))
	}
	if companions != "" {
		s.typeIn(`input[name=companions]`, companions)
	}
	s.tapToLoad(saveForm)
	return s.entryID()
}

// confirmDelete taps the danger button of a confirmation page.
func (s *session) confirmDelete() {
	s.t.Helper()
	s.tapToLoad(`[data-hook=confirm]`)
}

// restore restores an item of kind with id from the Trash.
func (s *session) restore(kind, id string) {
	s.t.Helper()
	s.open("/trash")
	s.tapToLoad(`li:has(input[name=kind][value=` + kind + `]):has(input[name=id][value="` + id + `"]) button`)
}

func TestSavedViews(t *testing.T) {
	s := start(t)
	film := s.logDone("movie", "Paper Moons", 8, "")
	book := s.logDone("book", "Salt Roads", 7, "")

	// Filter the library to movies and save that as a view.
	s.open("/library")
	s.tap(`form[action="/library"] details summary`)
	s.wantText(`form[action="/library"] button[data-count]`, "Show 2 titles")
	s.tap(`form[action="/library"] label:has(input[name=type][value=movie]) span`)
	s.eventually("the filter sheet to count one title", func(context.Context) bool {
		return s.text(`form[action="/library"] button[data-count]`) == "Show 1 title"
	})
	// A typed filter counts as it's typed, before the field is left.
	s.typeIn(`form[action="/library"] input[name=score_min]`, "9")
	s.eventually("the filter sheet to count no titles", func(context.Context) bool {
		return s.text(`form[action="/library"] button[data-count]`) == "Show 0 titles"
	})
	s.set(`form[action="/library"] input[name=score_min]`, "")
	// So does Unscored, on and off again.
	s.set(`form[action="/library"] select[name=unscored]`, "1")
	s.eventually("Unscored to count no titles", func(context.Context) bool {
		return s.text(`form[action="/library"] button[data-count]`) == "Show 0 titles"
	})
	s.set(`form[action="/library"] select[name=unscored]`, "")
	s.eventually("the count back after Unscored", func(context.Context) bool {
		return s.text(`form[action="/library"] button[data-count]`) == "Show 1 title"
	})
	s.tapToLoad(`form[action="/library"] button[data-count]`)
	if s.count(row(film)) != 1 || s.count(row(book)) != 0 {
		t.Fatalf("filtering to movies on %s: movie %d, book %d rows", s.path(), s.count(row(film)), s.count(row(book)))
	}
	s.tap(`[data-hook=save-view] > summary`)
	s.typeIn(`[data-hook=save-view] input[name=name]`, "Films")
	s.tapToLoad(`[data-hook=save-view] button`)
	const view = "/library?type=movie"
	if p := s.path(); p != view {
		t.Errorf("after saving: %s, want %s", p, view)
	}
	chip := `main nav a[href="` + view + `"]`
	s.wantText(chip, "Films")
	if got := s.attr(chip, "aria-current"); got != "page" {
		t.Errorf("the saved view's chip isn't current: aria-current = %q", got)
	}
	if s.count(`[data-hook=save-view]`) != 0 {
		t.Error("a saved view offers to save it again")
	}

	// From the unfiltered library, the chip brings the view back.
	s.tapToLoad(`[data-hook=tabs] a[href="/library"]`)
	if s.count(row(book)) != 1 {
		t.Error("the unfiltered library misses the book")
	}
	if s.count(chip+`[aria-current]`) != 0 {
		t.Error("the view's chip is current on the unfiltered library")
	}
	s.tapToLoad(chip)
	if s.count(row(film)) != 1 || s.count(row(book)) != 0 {
		t.Errorf("the saved view shows movie %d, book %d rows", s.count(row(film)), s.count(row(book)))
	}

	// Deleting asks first; the Trash brings it back.
	del := `a[href^="/views/"][href$="/delete"]`
	viewID := strings.Split(s.attr(del, "href"), "/")[2]
	s.tapToLoad(del)
	s.confirmDelete()
	if p := s.path(); p != view {
		t.Errorf("after deleting the view: %s, want %s", p, view)
	}
	if s.count(chip) != 0 {
		t.Error("the deleted view still has a chip")
	}
	s.restore("view", viewID)
	s.open("/library")
	s.wantText(chip, "Films")
}

func TestCollections(t *testing.T) {
	s := start(t)
	collect := func(name string) {
		t.Helper()
		form := `form[action="/entries/` + s.entryID() + `/collections"]`
		s.tap(`details:has(` + form + `) > summary`)
		s.typeIn(form+` input[name=name]`, name)
		s.tapToLoad(form + ` button`)
	}

	// The first work names a new collection; the others find it by name,
	// whatever the case.
	s.addByHand("book", "The Lantern Road", "none", "")
	first := s.entryID()
	collect("Lantern Cycle")
	link := `[data-hook=title][href^="/collections/"]`
	s.wantText(link, "Lantern Cycle")
	s.wantText(`li:has(`+link+`) [data-hook=meta]`, "Series · 0 of 1 done")
	here := s.attr(link, "href")

	s.logDone("book", "The Ember Gate", 9, "")
	collect("lantern cycle")
	s.addByHand("book", "The Last Lamp", "backlog", "")
	third := s.entryID()
	collect("Lantern Cycle")
	s.wantText(`li:has([data-hook=title][href="`+here+`"]) [data-hook=meta]`, "Series · 1 of 3 done")

	s.tapToLoad(`[data-hook=title][href="` + here + `"]`)
	s.wantText("h1", "Lantern Cycle")
	s.wantText("[data-hook=meta]", "Series · 1 of 3 done")
	order := func(want ...string) {
		t.Helper()
		if got := s.texts(`main ol [data-hook=title]`); !slices.Equal(got, want) {
			t.Errorf("collection order: %q, want %q", got, want)
		}
	}
	order("The Lantern Road", "The Ember Gate", "The Last Lamp")
	if s.count(`main ol button`) != 0 {
		t.Error("reorder buttons show outside edit mode")
	}

	// Reorder and remove in edit mode.
	s.tapToLoad(`a[href="` + here + `?edit=1"]`)
	s.tap(row(third) + ` [data-hook=row-menu] > summary`)
	s.tapToLoad(row(third) + ` button[name=move][value=up]`)
	if p := s.path(); p != here+"?edit=1" {
		t.Errorf("after moving: %s, want %s?edit=1", p, here)
	}
	order("The Lantern Road", "The Last Lamp", "The Ember Gate")

	// Dragged by its handle too, and what's typed below stays.
	s.set(`form[action="`+here+`/edit"] input[name=name]`, "Lantern Saga")
	s.dragRow(first, third, 0.75)
	order("The Last Lamp", "The Lantern Road", "The Ember Gate")
	cancel := `form[action="` + here + `/edit"] [data-leave]`
	s.wantText(cancel, "Cancel")
	s.tapToLoad(cancel)
	s.wantText("h1", "Lantern Cycle")
	order("The Last Lamp", "The Lantern Road", "The Ember Gate")

	s.tapToLoad(`a[href="` + here + `?edit=1"]`)
	s.tap(row(first) + ` [data-hook=row-menu] > summary`)
	s.tapToLoad(row(first) + ` form[action$="/remove"] button`)
	order("The Last Lamp", "The Ember Gate")

	// Rename and change the kind.
	s.set(`form[action="`+here+`/edit"] input[name=name]`, "Lantern Saga")
	s.set(`form[action="`+here+`/edit"] select[name=kind]`, "franchise")
	s.tapToLoad(`form[action="` + here + `/edit"] [data-hook=save]`)
	s.wantText("h1", "Lantern Saga")
	s.wantText("[data-hook=meta]", "Franchise · 1 of 2 done")

	// The removed book no longer lists it; the others do.
	s.open("/entries/" + first)
	if s.count(`[data-hook=title][href="`+here+`"]`) != 0 {
		t.Error("the removed book still lists the collection")
	}
	s.open("/collections")
	s.wantText(`[data-hook=title][href="`+here+`"]`, "Lantern Saga")
	s.wantText(`li:has([data-hook=title][href="`+here+`"]) [data-hook=meta]`, "Franchise · 1 of 2 done")

	// Delete it, then restore it from the Trash.
	s.open(here + "?edit=1")
	s.tapToLoad(`a[href="` + here + `/delete"]`)
	s.wantContains("main form p", "Lantern Saga")
	s.confirmDelete()
	if p := s.path(); p != "/collections" {
		t.Errorf("after deleting: %s, want /collections", p)
	}
	if s.count(`[data-hook=title][href="`+here+`"]`) != 0 {
		t.Error("the deleted collection is still listed")
	}
	s.restore("collection", strings.TrimPrefix(here, "/collections/"))
	s.open("/collections")
	s.wantText(`li:has([data-hook=title][href="`+here+`"]) [data-hook=meta]`, "Franchise · 1 of 2 done")

	// A collection made from its own page starts empty.
	s.tap(`header a[href="/collections/new"]`)
	s.typeIn(`form[action="/collections"] input[name=name]`, "Rainy Day Picks")
	s.tapToLoad(`form[action="/collections"] [data-hook=save]`)
	s.wantText("h1", "Rainy Day Picks")
	s.wantText("[data-hook=meta]", "Collection · 0 of 0 done")
}

// isMove says whether a request moves a row of a list.
func isMove(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/move") }

// rowOrder is the data-id of each row of the list that drags, in order.
func (s *session) rowOrder() []string {
	s.t.Helper()
	return s.attrs(`ol[data-reorder] > li`, "data-id")
}

// dropRow drags a row to just above another, both by data-id.
func (s *session) dropRow(id, onto string) {
	s.t.Helper()
	at := func(id string) string { return `li[data-id="` + id + `"]` }
	s.dragOnto(at(id), at(onto), 0.25)
}

// Beside a form, a drop that isn't saved leaves what's typed alone, and
// the page the form is left for shows the drops made just before.
func TestCollectionDrops(t *testing.T) {
	s := start(t, seeded)
	here := s.ownCollection("Rainy")
	s.open(here + "?edit=1")
	becomes := func(what string, want ...string) {
		t.Helper()
		s.eventually(what, func(ctx context.Context) bool {
			ids, _ := chromedp.Run(ctx, chromedp.Evaluate[[]string](`[...document.querySelectorAll("ol[data-reorder] > li")].map(e => e.dataset.id)`))
			return slices.Equal(ids, want)
		})
	}
	const (
		notes   = `textarea[name=notes]`
		typed   = "For when it rains, and only then."
		message = `[data-hook=toast][role=alert]`
	)
	said := func(want string) {
		t.Helper()
		s.eventually("the message", func(context.Context) bool { return s.count(message) == 1 })
		s.wantText(message, want)
		step(s, "put the message away", chromedp.Evaluate[bool](`(document.querySelector("[data-hook=toast]").remove(), true)`))
		if v := s.value(notes); v != typed {
			t.Errorf("after %q, the notes typed are %q", want, v)
		}
	}
	ids := s.rowOrder()
	a, b, c := ids[0], ids[1], ids[2]
	s.set(notes, typed)

	// Refused: the row goes back.
	step(s, "point a row at no work", chromedp.Evaluate[any](`document.querySelector('li[data-id="`+c+`"]').dataset.move += "/none"`))
	s.dropRow(c, a)
	said("Something went wrong, please retry")
	becomes("the order saved", a, b, c)
	s.wantStatus(http.StatusNotFound)

	// Saved, but its answer lost: it stays, and there's nothing to say.
	back := s.loseAnswers(isMove)
	step(s, "mark the rows", chromedp.Evaluate[any](`document.querySelectorAll("ol[data-reorder] > li").forEach(li => { li.dataset.old = ""; })`))
	s.dropRow(c, a)
	s.eventually("the list drawn again", func(context.Context) bool {
		return s.count(`ol[data-reorder] > li`) == len(ids) && s.count(`li[data-old]`) == 0
	})
	back()
	becomes("the order saved", c, a, b)
	if s.count(message) != 0 {
		t.Error("a drop that was saved is said not to be")
	}

	// Dropped while the list is on its way to be drawn again: that one stays.
	step(s, "mark the rows", chromedp.Evaluate[any](`document.querySelectorAll("ol[data-reorder] > li").forEach(li => { li.dataset.old = ""; })`))
	step(s, "keep the page's answer", chromedp.Evaluate[any](`(() => {
		const send = window.fetch;
		window.fetch = (url, opts) => send(url, opts).then(r => opts.method === "POST" ? r : new Promise(done => {
			window.fetch = send;
			window.release = () => done(r);
		}));
	})()`))
	back = s.loseAnswers(isMove)
	s.dropRow(a, c)
	ready := func(what, js string) {
		t.Helper()
		s.eventually(what, func(ctx context.Context) bool {
			ok, _ := chromedp.Run(ctx, chromedp.Evaluate[bool](js))
			return ok
		})
	}
	ready("the page answered", `!!window.release`)
	back()
	s.dropRow(b, a)
	ready("the second drop saved", `!window.butaca.drops`)
	step(s, "let the page come", chromedp.Evaluate[any](`window.release()`))
	s.eventually("the list drawn again", func(context.Context) bool {
		return s.count(`ol[data-reorder] > li`) == len(ids) && s.count(`li[data-old]`) == 0
	})
	becomes("the order saved", b, a, c)
	if s.count(message) != 0 {
		t.Error("a drop that was saved is said not to be")
	}
	s.dropRow(a, b)
	s.dropRow(c, a)
	becomes("back as it was", c, a, b)
	ready("both saved", `!window.butaca.drops`)
	// Come back to, the page the browser kept shows them already.
	step(s, "come back", chromedp.Evaluate[any](`window.dispatchEvent(new PageTransitionEvent("pageshow", {persisted: true}))`))
	s.settle()
	if v := s.value(notes); v != typed {
		t.Errorf("back on the page, the notes typed are %q", v)
	}

	// No connection at all.
	back = s.loseAnswers(func(*http.Request) bool { return true })
	s.dropRow(b, a)
	said("Couldn't reach Butaca. Nothing was lost: try again.")
	becomes("the order last saved", c, a, b)
	back()
	for _, p := range s.takeProblems() {
		if !strings.Contains(p, "ERR_EMPTY_RESPONSE") {
			t.Errorf("browser: %s", p)
		}
	}

	// That one was saved, though the page couldn't tell: it finds out with
	// the next drop that is.
	s.dropRow(c, b)
	becomes("the order the server has", c, b, a)
	if s.count(message) != 0 {
		t.Error("drops that were all saved are said not to be")
	}
	s.dropRow(a, b)
	becomes("back as it was", c, a, b)
	ready("it saved", `!window.butaca.drops`)

	// Refused, and the page to draw the list from never comes: the row goes
	// back all the same.
	step(s, "point a row at no work", chromedp.Evaluate[any](`document.querySelector('li[data-id="`+b+`"]').dataset.move += "/none"`))
	release := s.hold(func(r *http.Request) bool { return r.Method == http.MethodGet && r.URL.Path == here })
	s.dropRow(b, c)
	said("Couldn't reach Butaca. Nothing was lost: try again.")
	becomes("the order last saved", c, a, b)
	release()
	s.wantStatus(http.StatusNotFound)
	s.open(here + "?edit=1")
	s.set(notes, typed)

	// One refused, the next saved, and only then no connection: the list is
	// left as the server has it, without the first and with the second.
	step(s, "point a row at no work", chromedp.Evaluate[any](`document.querySelector('li[data-id="`+b+`"]').dataset.move += "/none"`))
	step(s, "keep the page from coming", chromedp.Evaluate[any](`(() => {
		const send = window.fetch, off = () => Promise.reject(new TypeError("offline"));
		window.fetch = (url, opts) => opts.method === "POST" ? send(url, opts) : new Promise((_, fail) => {
			window.cut = () => {
				window.fetch = (url, opts) => opts.method === "POST" ? send(url, opts) : off();
				fail(new TypeError("offline"));
			};
			window.online = () => { window.fetch = send; };
		});
	})()`))
	s.dropRow(b, c)
	ready("the page asked for", `!!window.cut`)
	s.dropRow(a, c)
	ready("the second drop saved", `!window.butaca.drops`)
	step(s, "lose the connection", chromedp.Evaluate[any](`window.cut()`))
	said("Couldn't reach Butaca. Nothing was lost: try again.")
	becomes("the order the server has", a, c, b)
	step(s, "find it again", chromedp.Evaluate[any](`window.online()`))
	s.wantStatus(http.StatusNotFound)

	s.open(here + "?edit=1")
	becomes("the same order from the server", a, c, b)

	// Cancel, tapped with a drop on its way, waits for it.
	for i, leave := range []string{`[data-leave].button`, `[data-hook=save]`} {
		if i > 0 {
			s.tapToLoad(`a[href="` + here + `?edit=1"]`)
		}
		ids = s.rowOrder()
		release := s.hold(isMove)
		s.dropRow(ids[2], ids[0])
		s.tap(`form[data-task] ` + leave)
		s.settle()
		if p := s.path(); p != here+"?edit=1" {
			t.Errorf("%s: left for %s before the drop was saved", leave, p)
		}
		titles := s.texts(`ol[data-reorder] [data-hook=title]`)
		release()
		s.eventually("the collection", func(context.Context) bool { return s.path() == here && s.count(`ol[data-reorder]`) == 0 })
		s.settle()
		if got := s.texts(`main ol [data-hook=title]`); !slices.Equal(got, titles) {
			t.Errorf("%s: the collection shows %q, want %q", leave, got, titles)
		}
	}

	// A row dropped once Save is tapped is waited for too, whether Save is
	// still waiting for the drop before it or is on its way itself.
	for name, first := range map[string]func(string) string{
		"waiting":    func(id string) string { return here + "/works/" + id + "/move" },
		"on its way": func(string) string { return here + "/edit" },
	} {
		s.tapToLoad(`a[href="` + here + `?edit=1"]`)
		ids = s.rowOrder()
		var asked atomic.Int32
		path := first(ids[2])
		release := s.hold(func(r *http.Request) bool {
			ok := r.Method == http.MethodPost && r.URL.Path == path
			if ok {
				asked.Add(1)
			}
			return ok
		})
		if name == "waiting" {
			s.dropRow(ids[2], ids[1])
		}
		s.tap(`form[data-task] [data-hook=save]`)
		s.eventually("the first request", func(context.Context) bool { return asked.Load() == 1 })
		last := s.hold(isMove)
		s.dropRow(ids[1], ids[0])
		titles := s.texts(`ol[data-reorder] [data-hook=title]`)
		release()
		time.Sleep(500 * time.Millisecond) // time to leave too early
		if p := s.path(); p != here+"?edit=1" {
			t.Errorf("Save %s: left for %s before the last drop was saved", name, p)
		}
		last()
		s.eventually("the collection", func(context.Context) bool { return s.path() == here && s.count(`ol[data-reorder]`) == 0 })
		s.settle()
		if got := s.texts(`main ol [data-hook=title]`); !slices.Equal(got, titles) {
			t.Errorf("Save %s: the collection shows %q, want %q", name, got, titles)
		}
	}

}

// A drop that's never answered is given up on by Save.
func TestCollectionDropUnanswered(t *testing.T) {
	s := start(t, seeded)
	here := s.ownCollection("Rainy")

	// Once, not again after the form is sent.
	s.tapToLoad(`a[href="` + here + `?edit=1"]`)
	ids := s.rowOrder()
	s.hold(isMove)
	s.dropRow(ids[2], ids[0])
	s.tap(`form[data-task] [data-hook=save]`)
	from := time.Now()
	s.eventually("the collection", func(context.Context) bool { return s.path() == here && s.count(`ol[data-reorder]`) == 0 })
	if took := time.Since(from); took > 8*time.Second {
		t.Errorf("Save took %v with a drop unanswered, want about 5s", took)
	}

	// Nor does it hold back one made once it's been given up on.
	s.tapToLoad(`a[href="` + here + `?edit=1"]`)
	ids = s.rowOrder()
	var moved, sent atomic.Bool
	s.hold(func(r *http.Request) bool {
		if isMove(r) {
			moved.Store(true)
		}
		return isMove(r)
	})
	s.dropRow(ids[2], ids[0])
	s.eventually("the drop sent", func(context.Context) bool { return moved.Load() })
	release := s.hold(func(r *http.Request) bool {
		ok := r.Method == http.MethodPost && r.URL.Path == here+"/edit"
		if ok {
			sent.Store(true)
		}
		return ok
	})
	s.tap(`form[data-task] [data-hook=save]`)
	s.eventually("the form sent", func(context.Context) bool { return sent.Load() })
	title := s.text(`li[data-id="` + ids[1] + `"] [data-hook=title]`)
	s.dropRow(ids[1], ids[0])
	release()
	from = time.Now()
	s.eventually("the collection", func(context.Context) bool { return s.path() == here && s.count(`ol[data-reorder]`) == 0 })
	if took := time.Since(from); took > 3*time.Second {
		t.Errorf("the page took %v to be left, waiting for the drop given up on", took)
	}
	s.settle()
	if got := s.texts(`main ol [data-hook=title]`); got[0] != title {
		t.Errorf("the collection starts with %q, want %q, dropped there last", got[0], title)
	}

	// Those behind it still go one at a time, though it's answered after all.
	s.tapToLoad(`a[href="` + here + `?edit=1"]`)
	ids = s.rowOrder()
	moved.Store(false)
	late := s.hold(func(r *http.Request) bool {
		if isMove(r) {
			moved.Store(true)
		}
		return isMove(r)
	})
	s.dropRow(ids[2], ids[0])
	s.eventually("the drop sent", func(context.Context) bool { return moved.Load() })
	var behind atomic.Int32
	release = s.hold(func(r *http.Request) bool {
		if isMove(r) {
			behind.Add(1)
		}
		return isMove(r)
	})
	s.dropRow(ids[1], ids[2])
	s.dropRow(ids[0], ids[2])
	titles := s.texts(`ol[data-reorder] [data-hook=title]`)
	s.tap(`form[data-task] [data-hook=save]`)
	s.eventually("the next drop sent", func(context.Context) bool { return behind.Load() > 0 })
	late()
	time.Sleep(500 * time.Millisecond) // time to send the last too early
	if n := behind.Load(); n != 1 {
		t.Errorf("%d drops sent at once, want them one at a time", n)
	}
	release()
	s.eventually("the collection", func(context.Context) bool { return s.path() == here && s.count(`ol[data-reorder]`) == 0 })
	s.settle()
	if got := s.texts(`main ol [data-hook=title]`); !slices.Equal(got, titles) {
		t.Errorf("the collection shows %q, want %q", got, titles)
	}
}

// A drop given up on by a Save that then fails: the list shows the order
// the server has, now and once the drop gets there after all.
func TestCollectionDropLate(t *testing.T) {
	s := start(t, seeded)
	here := s.ownCollection("Rainy")
	s.tapToLoad(`a[href="` + here + `?edit=1"]`)
	ids := s.rowOrder()
	a, b, c := ids[0], ids[1], ids[2]
	becomes := func(what string, want ...string) {
		t.Helper()
		s.eventually(what, func(ctx context.Context) bool {
			ids, _ := chromedp.Run(ctx, chromedp.Evaluate[[]string](`[...document.querySelectorAll("ol[data-reorder] > li")].map(e => e.dataset.id)`))
			return slices.Equal(ids, want)
		})
	}
	var moved atomic.Bool
	late := s.hold(func(r *http.Request) bool {
		if isMove(r) {
			moved.Store(true)
		}
		return isMove(r)
	})
	s.dropRow(c, a)
	s.eventually("the drop sent", func(context.Context) bool { return moved.Load() })
	s.hold(func(*http.Request) bool { return false }) // it alone is held
	back := s.loseAnswers(func(r *http.Request) bool { return r.Method == http.MethodPost && r.URL.Path == here+"/edit" })
	s.tap(`form[data-task] [data-hook=save]`)
	becomes("without the drop, as Save failed", a, b, c)
	back()
	s.takeProblems()
	said := func(when string, want int) {
		t.Helper()
		if n := step(s, "put the messages away", chromedp.Evaluate[int](`(all => { all.forEach(e => e.remove()); return all.length; })(document.querySelectorAll("[data-hook=toast][role=alert]"))`)); n != want {
			t.Errorf("%s: %d messages, want %d", when, n, want)
		}
	}
	said("Save failed", 1)

	// Another that's refused goes back too, with the first still out.
	step(s, "point a row at no work", chromedp.Evaluate[any](`document.querySelector('li[data-id="`+b+`"]').dataset.move += "/none"`))
	s.dropRow(b, a)
	becomes("without the one refused", a, b, c)
	said("a drop refused", 1)
	s.wantStatus(http.StatusNotFound)

	// One that's saved stays, until the first is saved as well.
	s.dropRow(b, a)
	becomes("with the last drop", b, a, c)
	s.eventually("it saved", func(ctx context.Context) bool {
		ok, _ := chromedp.Run(ctx, chromedp.Evaluate[bool](`!window.butaca.drops`))
		return ok
	})
	late()
	becomes("with both", b, c, a)
	said("all saved", 0)

	// Neither the drop nor Save gets there.
	back = s.loseAnswers(func(r *http.Request) bool { return r.URL.Path != "/sw.js" })
	s.dropRow(a, b)
	s.tap(`form[data-task] [data-hook=save]`)
	s.eventually("both to fail", func(context.Context) bool {
		return s.count(`form[data-sent]`) == 0 && s.count(`[data-hook=toast][role=alert]`) > 0
	})
	becomes("without the drop", b, c, a)
	time.Sleep(300 * time.Millisecond) // time for another message
	said("neither saved", 1)
	back()
	s.takeProblems()
}

// A list drawn again after a refused drop keeps a row's menu open, and
// the focus where it was.
func TestCollectionDropMenu(t *testing.T) {
	s := start(t, seeded)
	here := s.ownCollection("Rainy")
	s.open(here + "?edit=1")
	ids := s.rowOrder()
	menu := `li[data-id="` + ids[1] + `"] .row-menu`

	// Of two rows with the same title, the one it was on.
	step(s, "give two rows one title", chromedp.Evaluate[any](`(() => {
		const same = doc => doc.querySelectorAll("ol[data-reorder] .row-menu > summary").forEach(e => e.setAttribute("aria-label", "Twin Ferry"));
		same(document);
		window.butaca.fetchPage = (real => (...args) => real(...args).then(doc => (same(doc), doc)))(window.butaca.fetchPage);
		document.querySelectorAll("ol[data-reorder] > li").forEach(li => { li.dataset.old = ""; });
		document.querySelector('li[data-id="`+ids[2]+`"]').dataset.move += "/none";
	})()`))
	release := s.hold(func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/move/none") })
	s.dropRow(ids[2], ids[0])
	s.tap(menu + ` > summary`)
	step(s, "focus it", chromedp.Evaluate[any](`document.querySelector('`+menu+` > summary').focus()`))
	release()
	s.eventually("the list drawn again", func(context.Context) bool {
		return slices.Equal(s.rowOrder(), ids) && s.count(`li[data-old]`) == 0
	})
	if !step(s, "focus", chromedp.Evaluate[bool](`document.activeElement === document.querySelector('`+menu+` > summary')`)) {
		t.Error("the focus went to another row of the same title")
	}
	s.takeProblems()
	s.tap(menu + ` > summary`)

	for _, offline := range []bool{false, true} {
		step(s, "mark the rows, and point one at no work", chromedp.Evaluate[any](`(document.querySelectorAll("ol[data-reorder] > li").forEach(li => { li.dataset.old = ""; }),
			document.querySelector('li[data-id="`+ids[2]+`"]').dataset.move += "/none")`))
		release := s.hold(func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/move/none") })
		s.dropRow(ids[2], ids[0])
		if s.count(menu+`[open]`) == 0 {
			s.tap(menu + ` > summary`)
		}
		step(s, "go to its last button", chromedp.Evaluate[any](`document.querySelector('`+menu+` button.danger').focus()`))
		back := func() {}
		if offline {
			back = s.loseAnswers(func(r *http.Request) bool { return r.Method == http.MethodGet })
		}
		release()
		s.eventually("the list drawn again", func(context.Context) bool {
			return slices.Equal(s.rowOrder(), ids) && (offline || s.count(`li[data-old]`) == 0)
		})
		s.settle()
		if open := s.count(`.row-menu[open]`); open != 1 || s.count(menu+`[open]`) != 1 {
			t.Errorf("offline %v: %d menus open, want the one that was", offline, open)
		}
		if !step(s, "focus", chromedp.Evaluate[bool](`document.activeElement === document.querySelector('`+menu+` button.danger')`)) {
			t.Errorf("offline %v: the focus went to %q", offline, s.focused())
		}
		back()
		s.takeProblems()
	}
}

// Leaving called off, Save waits for the drops sent for it.
func TestCollectionDropsThenStay(t *testing.T) {
	s := start(t, seeded)
	here := s.ownCollection("Rainy")
	s.tapToLoad(`a[href="` + here + `?edit=1"]`)
	ids := s.rowOrder()
	first := s.hold(func(r *http.Request) bool { return r.URL.Path == here+"/works/"+ids[2]+"/move" })
	s.dropRow(ids[2], ids[0])
	var sent atomic.Bool
	second := s.hold(func(r *http.Request) bool {
		ok := r.URL.Path == here+"/works/"+ids[1]+"/move"
		if ok {
			sent.Store(true)
		}
		return ok
	})
	s.dropRow(ids[1], ids[2])
	titles := s.texts(`ol[data-reorder] [data-hook=title]`)
	step(s, "start leaving", chromedp.Evaluate[any](`window.dispatchEvent(new Event("beforeunload"))`))
	s.eventually("the second drop sent", func(context.Context) bool { return sent.Load() })
	s.tap(`form[data-task] [data-hook=save]`)
	first()
	time.Sleep(500 * time.Millisecond) // time to leave too early
	if p := s.path(); p != here+"?edit=1" {
		t.Errorf("left for %s before the second drop was saved", p)
	}
	second()
	s.eventually("the collection", func(context.Context) bool { return s.path() == here && s.count(`ol[data-reorder]`) == 0 })
	s.settle()
	if got := s.texts(`main ol [data-hook=title]`); !slices.Equal(got, titles) {
		t.Errorf("the collection shows %q, want %q", got, titles)
	}
}

func TestTags(t *testing.T) {
	s := start(t)
	tagged := s.logDone("movie", "Velvet Hours", 8, "")
	other := s.logDone("movie", "Granite Bay", 6, "")
	s.open("/entries/" + tagged)
	s.tap(`details:has(form[action$="/tags"]) > summary`)
	s.typeIn(`form[action$="/tags"] input[name=tag]`, "comfort")
	s.tapToLoad(`form[action$="/tags"] button`)
	tag := `[data-hook=tags] a[href^="/library?tag="]`
	s.wantText(tag, "comfort")

	// The tag links to the library filtered by it.
	s.tapToLoad(tag)
	if s.count(row(tagged)) != 1 || s.count(row(other)) != 0 {
		t.Errorf("the tag's library on %s: tagged %d, other %d rows", s.path(), s.count(row(tagged)), s.count(row(other)))
	}

	// Its chip removes it.
	s.open("/entries/" + tagged)
	s.tapToLoad(`form[action*="/tags/"][action$="/remove"] button`)
	if s.count(tag) != 0 {
		t.Error("the tag is still on the item")
	}
}
