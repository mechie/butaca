package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// Selectors shared by the flows.
const (
	addForm  = `form[method=post][action="/add"]`
	saveForm = `main [data-hook=save]` // the one save button of a form page
)

// entryLink is a link to entry id itself (a row's or tile's title).
func entryLink(id string) string { return `a[href="/entries/` + id + `"]` }

// row is a library-style row linking to entry id.
func row(id string) string { return `li:has(` + entryLink(id) + `)` }

// addByHand adds a work through the add page's by-hand form and taps the
// "then" button (start, done, backlog or none). release is a year or "".
func (s *session) addByHand(typ, title, then, release string) {
	s.t.Helper()
	s.open("/add")
	// The type is picked at the top; the by-hand form waits behind its
	// summary, and asks for the type again only without JavaScript.
	s.tap(`form[action="/add"] label:has(input[name=type][value=` + typ + `])`)
	s.tap(`details:has(> ` + addForm + `) > summary`)
	if s.count(addForm+` [data-type-hand]:not([hidden])`) == 1 {
		s.tap(addForm + ` label:has(input[value=` + typ + `]) span`)
	}
	s.typeIn(addForm+` input[name=title]`, title)
	if release != "" {
		s.typeIn(addForm+` input[name=release_y]`, release)
	}
	button := addForm + ` button[name=then][value=` + then + `]`
	if then == "done" && typ != "live_event" && typ != "board_game" {
		s.allDetails(button)
		return
	}
	s.tapToLoad(button)
}

// allDetails taps what opens the done sheet, and goes on to its whole form.
func (s *session) allDetails(sel string) {
	s.t.Helper()
	if s.c.noJS {
		s.tapToLoad(sel)
		s.tapToLoad(`main form.done > a[href]`)
		return
	}
	s.tap(sel)
	s.tapToLoad(`[role=dialog] form > a[href]`)
}

// scoreChip is the log sheet's score n.
func scoreChip(n int) string {
	return fmt.Sprintf(`label:has(input[name=score][value="%d"]) span`, n)
}

func TestHomeAndTabs(t *testing.T) {
	s := start(t)
	s.open("/")
	if n := s.count("main h2"); n < 2 {
		t.Errorf("home has %d section headings, want at least 2", n)
	}
	s.wantContains("main", "Nothing in progress")

	// app.js reports the device's zone and the service worker takes over.
	if v, ok := s.cookie("tz"); !ok || v != "UTC" {
		t.Errorf("tz cookie = %q (set: %v), want UTC", v, ok)
	}
	active := step(s, "service worker", chromedp.Evaluate[bool](
		`navigator.serviceWorker.ready.then(r => !!r.active)`, chromedp.EvalAwaitPromise))
	if !active {
		t.Error("service worker isn't active")
	}

	// Every tab and menu page renders, through the service worker.
	for _, tab := range []string{"/library", "/add", "/backlog", "/stats", "/"} {
		s.tapToLoad(`[data-hook=tabs] a[href="` + tab + `"]`)
		if got := s.attr(`[data-hook=tabs] a[href="`+tab+`"]`, "aria-current"); got != "page" {
			t.Errorf("tab %s: aria-current = %q", tab, got)
		}
	}
	if !step(s, "service worker control", chromedp.Evaluate[bool](`navigator.serviceWorker.controller !== null`)) {
		t.Error("the service worker doesn't control the page")
	}
	for _, p := range []string{"/people", "/health", "/trash", "/settings"} {
		s.tap(`[data-hook=more] > summary`)
		s.tapToLoad(`[data-hook=more] a[href="` + p + `"]`)
		if got := s.path(); got != p {
			t.Errorf("menu link %s went to %s", p, got)
		}
	}
	if p := s.takeProblems(); len(p) > 0 {
		t.Fatalf("browser problems on plain pages: %v", p)
	}

	// The watcher does catch a CSP violation: an inline style is refused.
	// (An inline script would be refused by Trusted Types first.)
	step(s, "inject inline style", chromedp.Evaluate[bool](
		`document.body.setAttribute("style", "outline: 1px solid"), true`))
	s.eventually("the CSP violation to be reported, by the log and the binding", func(context.Context) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return slices.ContainsFunc(s.problems, func(p string) bool { return strings.Contains(p, "Content Security Policy") }) &&
			slices.ContainsFunc(s.problems, func(p string) bool { return strings.HasPrefix(p, "CSP violation:") })
	})
	s.takeProblems()
}

// TestSimilarKeepsButtons: titles like the one typed by hand show as
// they're found, without moving the buttons a thumb is reaching for.
func TestSimilarKeepsButtons(t *testing.T) {
	s := start(t, seeded)
	s.open("/add?type=movie")
	s.tap(`details:has(> ` + addForm + `) > summary`)
	const start = addForm + ` button[name=then][value=start]`
	top := func() []float64 {
		return s.numbers(`[document.querySelector(` + "`" + start + "`" + `).getBoundingClientRect().top + scrollY]`)
	}
	before := top()
	s.typeIn(addForm+` input[name=title]`, "Glass Orchard")
	step(s, "wait for the similar titles", chromedp.WaitVisible(chromedp.CSS(`[data-hook=similar]`)))
	s.settle()
	if after := top(); after[0] != before[0] {
		t.Errorf("Start it moved from %v to %v", before[0], after[0])
	}
	more := s.text(`[data-hook=similar] details > summary`)
	s.tap(`[data-hook=similar] details > summary`)
	step(s, "the other titles", chromedp.WaitVisible(chromedp.CSS(`[data-hook=similar] details li a[href^="/entries/"]`)))
	if n := s.count(`[data-hook=similar] details li a[href^="/entries/"]`); more != fmt.Sprintf("+%d more", n) || n == 0 {
		t.Errorf("%q opens %d other titles", more, n)
	}
}

func TestAddByHandAndLogFinished(t *testing.T) {
	s := start(t)
	const title = "The Paper Lantern"
	s.addByHand("movie", title, "done", "2019")
	if p := s.path(); !strings.Contains(p, "/log?") {
		t.Fatalf("after adding: %s, want the log form", p)
	}
	if got := s.value(`input[name=status]:checked`); got != "done" {
		t.Errorf("log sheet status = %q, want done", got)
	}
	s.setDate("main", "finished", "2024", "3", "")
	s.tap(scoreChip(8))
	s.tapToLoad(saveForm)

	id := s.entryID()
	s.wantText("h1", title)
	s.wantText("header [data-hook=score]", "8")
	s.wantContains("[data-hook=meta]", "Movie · 2019")
	s.wantText("article[id^=pass-] [data-hook=dates]", "Watched Mar 2024")

	s.tapToLoad(`[data-hook=tabs] a[href="/library"]`)
	s.wantText(row(id)+" [data-hook=score]", "8")
	s.wantContains(row(id)+" [data-hook=meta]", "Done")

	s.open("/library?year_from=2024&year_to=2024&sort=type")
	s.wantText(`[data-hook=group]`, "Movies · 1")
	s.wantText(row(id)+" [data-hook=score]", "8")
	s.open("/library?year_from=2023&year_to=2023")
	if s.count(row(id)) != 0 {
		t.Error("the movie shows in 2023 too")
	}
}

// The done sheet shows who it's with: a score keeps them, and taking
// one off takes them off the pass.
func TestDoneSheetCompanions(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Saltwater Static", "start", "")
	s.typeIn(`input[name=companions]`, "Alex\r")
	s.tapToLoad(saveForm)
	const chip = `[role=dialog] [data-hook$=person-chip]`
	var first string

	s.tap(topDone)
	s.wantText(chip, "Alex")
	s.tapToLoad(`[role=dialog] button[name=score][value="8"]`)
	first = `#` + s.attr(`article[id^=pass-]`, "id")
	s.wantContains(`[data-toast]`, "with Alex · 8")
	s.wantText(first+` [data-hook=people]`, "With Alex")

	s.tapToLoad(startLink)
	s.typeIn(`input[name=companions]`, "Alex\r")
	s.tapToLoad(saveForm)
	first = `#` + s.attr(`article[id^=pass-]`, "id")
	s.tap(topDone)
	s.wantText(chip, "Alex")
	s.tap(chip + ` button`)
	s.tapToLoad(`[role=dialog] button[name=score][value="7"]`)
	if n := s.count(first + ` [data-hook=people]`); n != 0 {
		t.Errorf("the companion taken off on the done sheet is still on the pass")
	}
}

func TestHomeQuickDone(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Saltwater Static", "start", "")
	if got := s.value(`input[type=hidden][name=status]`); got != "in_progress" {
		t.Errorf("start sheet status = %q, want in_progress", got)
	}
	s.tapToLoad(saveForm)
	id := s.entryID()

	// Home: a tap shows the cover's title and its done button, which
	// opens the done sheet over home; a score saves it.
	s.open("/")
	tile := `li[data-hook=tile]:has(` + entryLink(id) + `)`
	before := s.taps
	s.tap(tile + ` ` + entryLink(id))
	s.tap(tile + ` a[href*="/finish"]`)
	s.tapToLoad(`[role=dialog] button[name=score][value="9"]`)
	if taps := s.taps - before; taps > 3 {
		t.Errorf("marking done with a score took %d taps, want at most 3", taps)
	}
	if p := s.path(); p != "/" {
		t.Errorf("after the score: %s, want back home", p)
	}
	if s.count(tile) != 0 {
		t.Error("still in progress on home")
	}
	s.wantText(`li:has(a[href="/entries/`+id+`"]) [data-hook=score]`, "9")

	// The toast's Undo puts it back in progress.
	s.tapToLoad(`[data-toast] form[action="/entries/` + id + `/undo"] button`)
	if s.count(tile) != 1 {
		t.Error("Undo didn't put it back in progress")
	}
	if s.count(`[data-toast]`) != 0 {
		t.Error("the toast came back after Undo")
	}
}

func TestPauseThenFinish(t *testing.T) {
	s := start(t)
	s.addByHand("book", "The Copper Atlas", "start", "")
	s.tapToLoad(saveForm)
	id := s.entryID()
	here := "/entries/" + id

	s.open(here)
	s.tapToLoad(`form[action$="/status"]:has(input[name=status][value=paused]) button`)
	s.open("/")
	if s.count(`li[data-hook=tile]:has(a[href="`+here+`"])`) != 0 {
		t.Error("a paused book is still in progress on home")
	}

	// The item page finishes it and comes back.
	s.open(here)
	s.wantText("[data-hook=status]", "Paused")
	// The top actions act on the current pass: resume it, or finish it.
	if s.count(`form[action$="/status"]:has(input[name=status][value=in_progress]) button`) != 1 {
		t.Error("a paused item offers no resume")
	}
	if n := s.count(`a[href$="/start"]`); n != 0 {
		t.Errorf("a paused item offers starting another pass (%d)", n)
	}
	s.tap(topDone)
	s.tapToLoad(`[role=dialog] button[name=score][value="6"]`)
	if p := s.path(); p != here {
		t.Errorf("after finishing: %s, want %s", p, here)
	}
	s.wantText("[data-hook=status]", "Done")
	s.wantText("article[id^=pass-] [data-hook=score]", "6")
}

func TestBacklogOrder(t *testing.T) {
	s := start(t)
	names := map[string]string{} // entry ID → title
	var ids []string
	for _, title := range []string{"Moss Garden", "Tin Harbor", "Quiet Orbit"} {
		s.addByHand("game", title, "backlog", "")
		id := s.entryID()
		s.wantContains("[data-hook=badges]", "Backlog")
		names[id] = title
		ids = append(ids, id)
	}
	a, b, c := ids[0], ids[1], ids[2]
	order := func(want ...string) {
		t.Helper()
		var titles []string
		for _, id := range want {
			titles = append(titles, names[id])
		}
		if got := s.texts(`ol[data-reorder] [data-hook=title]`); !slices.Equal(got, titles) {
			t.Errorf("backlog on %s: %q, want %q", s.path(), got, titles)
		}
	}
	move := func(id, how string) {
		t.Helper()
		s.tap(`ol[data-reorder] ` + row(id) + ` [data-hook=row-menu] > summary`)
		s.tapToLoad(`ol[data-reorder] ` + row(id) + ` button[value=` + how + `]`)
		if p := s.path(); p != "/backlog?type=game" {
			t.Errorf("after moving: %s", p)
		}
	}

	s.open("/backlog?type=game")
	order(a, b, c)
	if s.count(row(a)+` button[value=top][disabled]`) != 1 {
		t.Error("the first item's top button isn't disabled")
	}
	move(c, "top")
	order(c, a, b)
	move(b, "up")
	order(c, b, a)
	move(c, "down")
	order(b, c, a)
	// The toast's Undo puts the last move back, on the same page.
	s.tapToLoad(`[data-toast] form[action="/entries/` + c + `/undo"] button`)
	if p := s.path(); p != "/backlog?type=game" {
		t.Errorf("after Undo: %s", p)
	}
	order(c, b, a)
	move(c, "down")
	order(b, c, a)

	// It persists: a fresh load, the all-types backlog and home's "up next".
	s.open("/backlog?type=game")
	order(b, c, a)
	s.tapToLoad(`main nav a[href="/backlog"]`)
	order(b, c, a)
	s.open("/")
	if got, want := s.texts(`main section:has(a[href^="/backlog"]) ol [data-hook=title]`), []string{names[b], names[c], names[a]}; !slices.Equal(got, want) {
		t.Errorf("home's up next: %q, want %q", got, want)
	}
}

// touch puts a finger on the screen at x, y, moves it there or lifts it.
func touch(typ input.DispatchTouchEventType, x, y float64) chromedp.Action[chromedp.Void] {
	return chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		var points []*input.TouchPoint
		if typ != input.DispatchTouchEventTypeTouchEnd {
			points = []*input.TouchPoint{{X: x, Y: y}}
		}
		_, err := cdp.Call(ctx, tg, input.DispatchTouchEvent, input.DispatchTouchEventParams{Type: typ, TouchPoints: points})
		return err
	})
}

// dragRow drags a row of a reorderable list (the backlog, a year ranking)
// by its handle with a finger and drops it at frac (0 top, 1 bottom) of
// row onto's height. The dragged row is scrolled to the middle of the
// screen first, so onto should be near it.
func (s *session) dragRow(id, onto string, frac float64) {
	s.t.Helper()
	s.dragOnto(row(id), row(onto), frac)
}

// dragOnto is dragRow for rows named by selector.
func (s *session) dragOnto(li, onto string, frac float64) {
	s.t.Helper()
	handle := `ol[data-reorder] ` + li + ` [data-hook=handle]`
	step(s, "wait for "+handle, chromedp.WaitVisible(chromedp.CSS(handle)))
	args, _ := json.Marshal([]any{handle, `ol[data-reorder] ` + onto, frac})
	at := step(s, "measure the drag", chromedp.Evaluate[[]float64](`(([h, onto, frac]) => {
		document.querySelector(h).closest("li").scrollIntoView({block: "center"});
		const a = document.querySelector(h).getBoundingClientRect();
		const b = document.querySelector(onto).getBoundingClientRect();
		return [a.x + a.width / 2, a.y + a.height / 2, b.y + b.height * frac];
	})(`+string(args)+`)`))
	x, y, to := at[0], at[1], at[2]
	s.taps++
	step(s, "drag "+li, chromedp.Steps(
		touch(input.DispatchTouchEventTypeTouchStart, x, y),
		touch(input.DispatchTouchEventTypeTouchMove, x, (y+to)/2),
		touch(input.DispatchTouchEventTypeTouchMove, x, to),
		// The finger rests before it lifts: a flick can cost the next tap
		// its click.
		chromedp.Sleep(200*time.Millisecond),
		touch(input.DispatchTouchEventTypeTouchMove, x, to+1),
		touch(input.DispatchTouchEventTypeTouchEnd, 0, 0),
	))
	// The page can get the touch's end after the browser has answered for
	// it, and rows still gliding aren't where they'll be.
	s.settle()
}

func TestBacklogDrag(t *testing.T) {
	s := start(t)
	names := map[string]string{}
	var ids []string
	for _, title := range []string{"Fern Gully Run", "Brass Comet", "Low Tide Club"} {
		s.addByHand("game", title, "backlog", "")
		names[s.entryID()] = title
		ids = append(ids, s.entryID())
	}
	a, b, c := ids[0], ids[1], ids[2]
	order := func(want ...string) {
		t.Helper()
		var titles []string
		for _, id := range want {
			titles = append(titles, names[id])
		}
		if got := s.texts(`ol[data-reorder] [data-hook=title]`); !slices.Equal(got, titles) {
			t.Errorf("backlog: %q, want %q", got, titles)
		}
	}
	// app.js enables the first row's top and up buttons only once the
	// server has taken the move, so a new first row's disabled buttons
	// say the drop is saved.
	saved := func(first, was string) {
		t.Helper()
		step(s, "the move to be saved", chromedp.WaitReady(chromedp.CSS(row(first)+` button[value=up][disabled]`)))
		if s.count(row(was)+` button[value=top][disabled]`) != 0 {
			t.Errorf("the old first row's top button is still disabled")
		}
	}

	s.open("/backlog?type=game")
	if n := s.count(`ol[data-reorder] [data-hook=handle]`); n != 3 {
		t.Fatalf("%d drag handles, want 3", n)
	}
	s.dragRow(c, a, 0.25) // to the top
	order(c, a, b)
	saved(c, a)
	s.dragRow(c, b, 0.75) // to the bottom
	order(a, b, c)
	saved(a, c)
	s.dragRow(a, b, 0.75) // between two rows
	order(b, a, c)
	saved(b, a)

	s.open("/backlog?type=game")
	order(b, a, c)
}

func TestEditDeleteRestore(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Glass Orchard", "none", "")
	id := s.entryID()
	here := "/entries/" + id
	s.tap(`[data-hook=item-menu] > summary`)
	if h := s.numbers(`[...document.querySelectorAll("[data-hook=item-menu] a")].map(a => a.offsetHeight)`); len(h) == 0 || slices.Min(h) < 44 {
		s.t.Errorf("item menu links are %v px tall, want rows of at least 44", h)
	}
	s.tapToLoad(`[data-hook=item-menu] a[href="` + here + `/edit"]`)
	const renamed = "Glass Orchard (Extended)"
	s.set(`input[name=title]`, renamed)
	s.typeIn(`textarea[name=notes]`, "Watched the long cut with Sam.")
	s.tapToLoad(saveForm)
	s.wantText("h1", renamed)
	s.wantText("[data-hook=entry-notes]", "Watched the long cut with Sam.")

	s.tap(`[data-hook=item-menu] > summary`)
	s.tapToLoad(`a[href="` + here + `/delete"]`)
	s.wantContains("main form p", renamed)
	s.tapToLoad(`[data-hook=confirm]`)
	if p := s.path(); p != "/library" {
		t.Errorf("after deleting: %s, want /library", p)
	}
	if s.count(row(id)) != 0 {
		t.Error("deleted entry still in the library")
	}

	s.open("/trash")
	item := `li:has(input[name=kind][value=entry]):has(input[name=id][value="` + id + `"])`
	s.wantText(item+" [data-hook=title]", renamed)
	s.tapToLoad(item + ` button`)
	s.open("/trash")
	if s.count(item) != 0 {
		t.Error("restored entry still in the trash")
	}
	s.open("/library")
	if s.count(row(id)) != 1 {
		t.Error("restored entry missing from the library")
	}
}

func TestFuzzyDates(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Lantern Season", "done", "1999")
	s.setDate("main", "started", "2020", "", "")
	s.setDate("main", "finished", "2021", "7", "")
	s.tapToLoad(saveForm)
	id := s.entryID()
	here := "/entries/" + id

	s.wantText("[data-hook=meta]", "Movie · 1999")
	s.wantText("[data-hook=status]", "Done")
	s.wantText("article[id^=pass-] [data-hook=dates]", "Watched 2020 – Jul 2021")

	// The edit form holds just the stored parts.
	s.tapToLoad(`article[id^=pass-] a[href^="/passes/"][href$="/edit"]`)
	if got, want := s.date("main", "started"), [3]string{"2020", "", ""}; got != want {
		t.Errorf("started in the edit form: %q, want %q", got, want)
	}
	if got, want := s.date("main", "finished"), [3]string{"2021", "7", ""}; got != want {
		t.Errorf("finished in the edit form: %q, want %q", got, want)
	}

	// A day-precise date shows the day.
	s.open(here + "/log?status=done")
	s.setDate("main", "finished", "2022", "2", "5")
	s.tapToLoad(saveForm)
	if got := s.texts("article[id^=pass-] [data-hook=dates]"); !slices.Contains(got, "Watched 5 Feb 2022") {
		t.Errorf("passes' dates: %q, want one finished 5 Feb 2022", got)
	}
}

// A play logged wrong is put right from its pencil, in the sheet it was
// logged in, and the toast's Undo puts it back whole.
func TestEditPlay(t *testing.T) {
	s := start(t)
	s.addByHand("board_game", "Lighthouse Keepers", "none", "")
	here := "/entries/" + s.entryID()
	form := `form[action="` + here + `/plays"]`
	s.tap(`details:has(` + form + `) summary`)
	s.set(form+` input[name=date]`, "2025-05-10")
	s.typeIn(form+` input[name=players]`, "Alex, Sam")
	s.set(form+` input[name=my_score]`, "41")
	s.tap(form + ` label:has(input[name=others_won])`)
	s.tapToLoad(form + ` [data-hook=save]`)

	play := `article[data-hook=play]`
	winners := func(want ...string) {
		t.Helper()
		if got := s.texts(play + ` [data-hook=winner]`); !slices.Equal(got, want) {
			t.Errorf("won by %q, want %q", got, want)
		}
	}
	winners("Alex", "Sam")
	s.tap(play + ` a[href$="/edit"]`)
	edit := `.sheet form[action$="/edit"]`
	s.wantContains(edit+` h1`, "Lighthouse Keepers")
	if d, score := s.value(edit+` input[name=date]`), s.value(edit+` input[name=my_score]`); d != "2025-05-10" || score != "41" {
		t.Errorf("the sheet shows %s and %s points", d, score)
	}
	sam := s.attrs(edit+` input[name=winner]`, "value")[1] // after Alex
	was := func(field string) bool { return s.count(edit+` input[name=`+field+`][value="`+sam+`"]:checked`) == 1 }
	// Won and being there go together.
	s.tap(edit + ` label:has(input[name=player][value="` + sam + `"])`)
	if was("player") || was("winner") {
		t.Errorf("Sam, taken off: there %v, won %v", was("player"), was("winner"))
	}
	s.tap(edit + ` label:has(input[name=winner][value="` + sam + `"])`)
	if !was("player") || !was("winner") {
		t.Errorf("Sam, who won: there %v, won %v", was("player"), was("winner"))
	}
	s.tap(edit + ` label:has(input[name=player][value="` + sam + `"])`)
	s.set(edit+` input[name=my_score]`, "43")
	s.set(edit+` input[name=date]`, "2025-05-11")
	s.tapToLoad(edit + ` [data-hook=save]`)
	if p := s.path(); p != here {
		t.Errorf("after saving: %s, want %s", p, here)
	}
	winners("Alex")
	if got := s.texts(play + ` [data-hook=person]`); !slices.Equal(got, []string{"Me 43"}) {
		t.Errorf("who else is on it: %q, want just me with 43", got)
	}
	s.wantContains(play+` [data-hook=card-head]`, "11 May 2025")
	s.wantContains(play, "43")

	s.tapToLoad(`[data-toast] form[action="` + here + `/undo"] button`)
	winners("Alex", "Sam")
	s.wantContains(play+` [data-hook=card-head]`, "10 May 2025")
	s.wantContains(play, "41")
}

func TestBoardGamePlays(t *testing.T) {
	s := start(t)
	s.addByHand("board_game", "Lighthouse Keepers", "none", "")
	id := s.entryID()
	s.wantContains("main", "No plays logged yet.")

	form := `form[action="/entries/` + id + `/plays"]`
	// toggle: player rows to tap; typed: anyone else; won: the Won
	// toggles to tap (won is the user's own).
	play := func(date, outcome string, toggle []string, typed string, won ...string) {
		t.Helper()
		s.tap(`details:has(` + form + `) summary`)
		s.set(form+` input[name=date]`, date)
		s.tap(form + ` label:has(input[value=` + outcome + `]) span`)
		for _, name := range toggle {
			s.tap(form + ` label:has(input[name=player][value="` + name + `"])`)
		}
		for _, w := range won {
			s.tap(form + ` label:has(input[name=` + w + `])`)
		}
		if typed != "" {
			s.typeIn(form+` input[name=players]`, typed)
		}
		s.tapToLoad(form + ` [data-hook=save]`)
	}
	play("2025-05-10", "competitive", nil, "Alex, Sam", "won")

	// Who played last time come back as rows, already in; Won is only
	// for competitive plays.
	shownWon := func() int {
		t.Helper()
		return len(s.numbers(`[...document.querySelectorAll('` + form + ` label.won')].filter(l => l.offsetParent).map(() => 1)`))
	}
	s.tap(`details:has(` + form + `) summary`)
	if got := s.count(form + ` input[name=player]:checked`); got != 2 {
		t.Errorf("%d player rows start included, want Alex and Sam", got)
	}
	s.tap(form + ` label:has(input[value=coop_loss]) span`)
	if n := shownWon(); n != 0 {
		t.Errorf("%d Won toggles shown for a co-op play", n)
	}
	s.tap(form + ` label:has(input[value=competitive]) span`)
	if n := shownWon(); n != 4 {
		t.Errorf("%d Won toggles shown for a competitive play, want 4 (me, two rows, someone else)", n)
	}
	s.open("/entries/" + id)
	play("2025-06-01", "coop_loss", []string{"Alex"}, "")

	won := `article[data-hook=play]:has([data-hook=won])`
	s.wantContains(won+` [data-hook=card-head]`, "10 May 2025 · Competitive")
	s.wantText(won+` [data-hook=winner]`, "Me")
	if got := s.texts(won + ` [data-hook=person]`); !slices.Equal(got, []string{"Alex", "Sam"}) {
		t.Errorf("the won play's other players: %q", got)
	}
	lost := `article[data-hook=play]:not(:has([data-hook=won]))`
	s.wantContains(lost+` [data-hook=card-head]`, "1 Jun 2025 · Co-op")
	if got := s.texts(lost + ` [data-hook=person]`); !slices.Equal(got, []string{"Me", "Sam"}) {
		t.Errorf("the lost play's players: %q", got)
	}

	// The year in review counts the plays and the win rate.
	played := `#numbers li:has(a[href="/entries/` + id + `"])`
	s.open("/stats/2025")
	s.wantText(played+" [data-hook=value]", "2 plays")
	s.wantText(played+" [data-hook=meta]", "won 50%")

	// Delete the lost play (it asks first): the win rate follows, and the
	// Trash brings the play back.
	here := "/entries/" + id
	s.open(here)
	pencil := lost + ` a[href^="/plays/"]`
	playID := strings.Split(s.attr(pencil, "href"), "/")[2]
	s.tap(pencil)
	s.tapToLoad(`a[href="/plays/` + playID + `/delete"]`)
	s.tapToLoad(`[data-hook=confirm]`)
	if p := s.path(); p != here {
		t.Errorf("after deleting the play: %s, want %s", p, here)
	}
	if n := s.count("article[data-hook=play]"); n != 1 {
		t.Errorf("%d plays after deleting one of 2", n)
	}
	s.open("/stats/2025")
	s.wantText(played+" [data-hook=value]", "1 play")
	s.wantText(played+" [data-hook=meta]", "won 100%")
	s.restore("play", playID)
	s.open("/stats/2025")
	s.wantText(played+" [data-hook=value]", "2 plays")
	s.wantText(played+" [data-hook=meta]", "won 50%")

	// A play logged by mistake goes with its toast's Undo.
	s.open(here)
	play("2025-07-01", "coop_win", nil, "")
	s.tapToLoad(`[data-toast] form[action="/entries/` + id + `/undo"] button`)
	if n := s.count("article[data-hook=play]"); n != 2 {
		t.Errorf("%d plays after undoing the third, want 2", n)
	}
}

func TestTimeZoneFollowsDevice(t *testing.T) {
	// 25 hours apart, so the two zones never share a date.
	const server, device = "Pacific/Pago_Pago", "Pacific/Kiritimati"
	s := start(t, zones(server, device))
	step(s, "open /", chromedp.Navigate(s.base+"/"))
	// The page was drawn in the server's zone; app.js stores the device's
	// and reloads it once.
	s.eventually("the page redrawn in "+device, func(ctx context.Context) bool {
		tz, err := chromedp.Run(ctx, chromedp.Evaluate[string](
			`document.readyState === "complete" ? document.documentElement.dataset.tz : ""`))
		return err == nil && tz == device
	})
	s.checkPage()
	if v, _ := s.cookie("tz"); v != url.QueryEscape(device) {
		t.Errorf("tz cookie = %q, want %q", v, url.QueryEscape(device))
	}

	devLoc, err := time.LoadLocation(device)
	if err != nil {
		t.Fatal(err)
	}
	srvLoc, err := time.LoadLocation(server)
	if err != nil {
		t.Fatal(err)
	}
	day := func(t time.Time) [3]string {
		return [3]string{strconv.Itoa(t.Year()), strconv.Itoa(int(t.Month())), strconv.Itoa(t.Day())}
	}

	// A play's date defaults to today on the device.
	s.addByHand("board_game", "Clockwork Tides", "none", "")
	before := time.Now()
	got := s.value(`form[action$="/plays"] input[name=date]`)
	after := time.Now()
	today := after.In(devLoc).Format(time.DateOnly)
	if got != before.In(devLoc).Format(time.DateOnly) && got != today {
		t.Errorf("play date default %q, want today in %s (%q)", got, device, today)
	}
	if got == after.In(srvLoc).Format(time.DateOnly) {
		t.Errorf("play date default %q is today in the server's zone", got)
	}

	// The log sheet's finish defaults to today on the device.
	s.addByHand("movie", "Dateline Drift", "done", "")
	before = time.Now()
	finished := s.date("main", "finished")
	after = time.Now()
	if finished != day(before.In(devLoc)) && finished != day(after.In(devLoc)) {
		t.Errorf("log sheet finished default %q, want today in %s (%q)", finished, device, day(after.In(devLoc)))
	}
}

// A page opened by a link on another site is drawn for the device too: in
// its zone, and Wrapped to its screen. The cookies an older version left,
// which browsers hold back there, are replaced by any page opened first.
func TestLinkFromAnotherSite(t *testing.T) {
	const server, device = "Pacific/Pago_Pago", "Pacific/Kiritimati"
	s := start(t, zones(server, device))
	s.addByHand("movie", "Amber Coast", "done", "")
	s.setDate("main", "finished", "2025", "3", "4")
	s.tapToLoad(saveForm)
	step(s, "leave the cookies as before", chromedp.Evaluate[bool](`document.cookie.split("; ").forEach(function (c) {
		if (/^(tz|screen)=/.test(c)) document.cookie = c + "; Path=/; SameSite=Strict";
	}), true`))
	s.open("/")

	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<!doctype html><title>Elsewhere</title><a href="%s/stats/2025/wrapped">Wrapped</a>`, s.base)
	}))
	t.Cleanup(other.Close)
	// localhost isn't 127.0.0.1's site.
	step(s, "open another site", chromedp.Navigate(strings.Replace(other.URL, "127.0.0.1", "localhost", 1)))
	step(s, "follow its link", chromedp.WaitEvent(page.LoadEventFired, nil, chromedp.Tap(chromedp.CSS("a"), chromedp.NodeVisible)))
	s.settle()
	s.checkPage()
	if p := s.path(); p != "/stats/2025/wrapped" {
		t.Fatalf("the link led to %s", p)
	}
	if tz := s.attr("html", "data-tz"); tz != device {
		t.Errorf("drawn in %q, want %q", tz, device)
	}
	if s.count(`.wrapped.fill`) != 1 {
		t.Error("Wrapped isn't laid out to the screen")
	}
}

// An item opened from a list links back to that list, through the
// item's own steps (here, editing), so a list is worked through one tap
// per item.
func TestBackLink(t *testing.T) {
	s := start(t)
	s.addByHand("game", "Moss Garden", "backlog", "")
	id := s.entryID()
	s.open("/backlog?type=game")
	s.tapToLoad(row(id) + ` ` + entryLink(id))
	back := `a[data-back][href="/backlog?type=game"]`
	s.wantText(back, "Backlog")
	s.tap(`[data-hook=item-menu] > summary`)
	s.tapToLoad(`[data-hook=item-menu] a[href="/entries/` + id + `/history"]`)
	s.tapToLoad(`header a[href="/entries/` + id + `"]`)
	s.tapToLoad(back)
	if p := s.path(); p != "/backlog?type=game" {
		t.Errorf("back to %s", p)
	}
}

// A long list name cuts the back link short: the page doesn't scroll
// sideways, and focusing the header's links keeps the arrow in view.
func TestLongBackLinkFits(t *testing.T) {
	s := start(t, withViewport(400, 800))
	s.addByHand("movie", "The Extraordinary Voyage Through Forgotten Mountain Villages and Across the Great Northern Sea", "none", "")
	id := s.entryID()
	form := `form[action="/entries/` + id + `/collections"]`
	s.tap(`details:has(` + form + `) > summary`)
	s.typeIn(form+` input[name=name]`, "The Extraordinary Collection of Quiet Films for Long Winter Evenings and Rainy Sunday Afternoons")
	s.tapToLoad(form + ` button`)
	s.tapToLoad(`[data-hook=title][href^="/collections/"]`)
	here := s.path()
	s.tapToLoad(entryLink(id))
	back := `a[data-back][href="` + here + `"]`
	s.wantContains(back, "Extraordinary Collection")
	fits := func(when string) {
		t.Helper()
		got := s.numbers(`(() => {
			const r = document.querySelector('` + back + ` svg').getBoundingClientRect();
			const d = document.documentElement;
			return [d.scrollWidth - d.clientWidth, window.scrollX, r.left, d.clientWidth - r.right];
		})()`)
		if got[0] > 0 || got[1] != 0 || got[2] < 0 || got[3] < 0 {
			t.Errorf("%s: page scrolls sideways by %vpx, scrolled to %v, arrow at %v from the left and %v from the right", when, got[0], got[1], got[2], got[3])
		}
	}
	fits("on load")
	for _, sel := range []string{`[data-hook=item-menu] > summary`, back} {
		step(s, "focus "+sel, chromedp.Focus(chromedp.CSS(sel), chromedp.NodeVisible))
	}
	fits("after focusing the menu and the back link")
}
