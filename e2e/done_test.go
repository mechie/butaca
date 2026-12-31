package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

const (
	sheet     = `section[role=dialog]`
	rateUp    = `details[data-hook=rate][open]`
	rateTitle = `header details[data-hook=rate]`
)

// sheetScore is the done sheet's score n.
func sheetScore(n string) string {
	return sheet + ` .score-buttons button[name=score][value="` + n + `"]`
}

// A film just watched, from a search result to its score in three taps:
// the result, Already finished, the score.
func TestAlreadyFinishedFromSearch(t *testing.T) {
	s := start(t, withEnv("TMDB_READ_ACCESS_TOKEN=e2e-tmdb-token", "BUTACA_TMDB_API_BASE="+fakeTMDB(t).URL))
	s.open("/add?type=movie&q=ferry")
	result := `#search-results li:has(button[value=done])`
	before := s.taps
	s.tap(result + ` summary`)
	s.tap(result + ` button[value=done]`)
	s.eventually("the done sheet", func(context.Context) bool { return s.count(sheet) == 1 })
	if p := s.path(); !strings.HasPrefix(p, "/add?") {
		t.Errorf("the sheet opened on %s", p)
	}
	if n := s.count(`details.sheet-menu[open]`); n != 0 {
		t.Error("the result's own sheet is still up under it")
	}
	title := s.text(sheet + ` h1`)
	s.tapToLoad(sheetScore("8"))
	if taps := s.taps - before; taps != 3 {
		t.Errorf("%d taps, want 3", taps)
	}
	s.wantText("h1", title)
	s.wantText("header [data-hook=score]", "8")
	s.wantContains("[data-toast]", title)

	// Undo takes the watch back, not the title.
	s.tapToLoad(`[data-toast] form[action$="/undo"] button`)
	if n := s.count(passes); n != 0 {
		t.Errorf("%d watches after Undo", n)
	}
}

// The sheet closed instead, the page under it shows the title was added.
func TestAlreadyFinishedClosed(t *testing.T) {
	s := start(t, withEnv("TMDB_READ_ACCESS_TOKEN=e2e-tmdb-token", "BUTACA_TMDB_API_BASE="+fakeTMDB(t).URL))
	s.open("/add?type=movie&q=ferry")
	results := `#search-results li:has(button[value=done])`
	n := s.count(results)
	s.tap(results + ` summary`)
	s.tap(results + ` button[value=done]`)
	s.tapToLoad(sheet + ` > button`)
	if p := s.path(); !strings.HasPrefix(p, "/add?") {
		t.Errorf("closing the sheet went to %s", p)
	}
	if got := s.count(results); got != n-1 {
		t.Errorf("%d results left to add, want %d", got, n-1)
	}

	// Added by hand, the form is done with: closed, the title shows.
	s.open("/add")
	s.tap(`details:has(> ` + addForm + `) > summary`)
	s.typeIn(addForm+` input[name=title]`, "Copper Sky")
	s.tap(addForm + ` button[name=then][value=done]`)
	form := s.behind()
	s.tapToLoad(sheet + ` > button`)
	s.wantText("h1", "Copper Sky")
	if n := s.behind(); n != form {
		t.Errorf("%d pages behind the title, want %d: the form stays", n, form)
	}

	// From the title's own page nothing was sent: closing it just closes.
	s.addByHand("movie", "Velvet Tide", "none", "")
	s.tap(doneSheet)
	s.tap(sheet + ` > button`)
	s.eventually("the sheet closed", func(context.Context) bool { return s.count(sheet) == 0 })
	if n := s.count(passes); n != 0 {
		t.Errorf("%d watches logged by closing the sheet", n)
	}
}

// A live event's whole form replaces Add, as the sheet would; the season
// and date picked on the sheet go along to its whole form.
func TestAlreadyFinishedWholeForm(t *testing.T) {
	s := start(t)
	s.open("/library")
	before := s.behind()
	s.addByHand("live_event", "The Glass Opera", "done", "")
	s.tapToLoad(saveForm)
	s.wantText("h1", "The Glass Opera")
	if n := s.behind(); n != before+1 {
		t.Errorf("%d pages behind the event, want %d: the form stays", n, before+1)
	}

	s.addByHand("show", "Paper Moons", "none", "")
	s.tapToLoad(`form[action$="/seasons"] button`)
	s.tapToLoad(`form[action$="/seasons"] button`)
	s.tap(doneSheet)
	s.eventually("the done sheet", func(context.Context) bool { return s.count(sheet) == 1 })
	s.pick("season", "")
	s.pick("finished", "2025-03-04")
	s.tapToLoad(sheet + ` form > a[href]`)
	if got := s.date("main", "finished"); got != [3]string{"2025", "3", "4"} {
		t.Errorf("the whole form is dated %q", got)
	}
	if n := s.count(`main select[name=season] option[value=""]:checked`); n != 1 {
		t.Error("the whole form has another season than the sheet")
	}

	// So do a game's hours, and the date of one under way.
	s.addByHand("game", "Dune Drift", "none", "")
	s.tap(doneSheet)
	s.eventually("the done sheet", func(context.Context) bool { return s.count(sheet) == 1 })
	s.pick("hours", "12,5")
	s.tapToLoad(sheet + ` form > a[href]`)
	if got := s.value(`main input[name=hours]`); got != "12.5" {
		t.Errorf("the whole form has %q hours", got)
	}
	s.addByHand("game", "Velvet Tide", "start", "")
	s.tapToLoad(saveForm)
	s.tap(topDone)
	s.eventually("the done sheet", func(context.Context) bool { return s.count(sheet) == 1 })
	s.pick("finished", "2025-03-04")
	s.pick("hours", "7")
	s.tapToLoad(sheet + ` form > a[href]`)
	if got, hours := s.date("main", "finished"), s.value(`main input[name=hours]`); got != [3]string{"2025", "3", "4"} || hours != "7" {
		t.Errorf("one under way: the whole form is dated %q, with %q hours", got, hours)
	}
}

// What's typed on the sheet goes along to the whole form, not through its
// address, and to no other form.
func TestAllDetailsKeepsWhatWasTyped(t *testing.T) {
	s := start(t)
	up := func(sel string) {
		t.Helper()
		s.tap(sel)
		s.eventually("the done sheet", func(context.Context) bool { return s.count(sheet) == 1 })
	}
	want := s.wantSent

	s.addByHand("book", "Salt Roads", "none", "")
	up(doneSheet)
	s.typeIn(sheet+` textarea[name=notes]`, "Slow start.\nWorth it")
	s.typeIn(sheet+` input[name=with]`, "Alex, ")
	s.typeIn(sheet+` input[name=with]`, "Sam")
	s.typeIn(sheet+` input[name=format_new]`, "Zine")
	s.tapToLoad(sheet + ` form > a[href]`)
	want("a new book", map[string]string{"notes": "Slow start.\nWorth it", "companions": "Alex, Sam", "format_new": "Zine"})
	address := step(s, "its address", chromedp.Location())
	if strings.Contains(address, "Slow") || strings.Contains(address, "Alex") {
		t.Errorf("what was typed is in the address: %s", address)
	}
	// Gone from the tab once it's there: the same page opened again is new.
	s.open(strings.TrimPrefix(address, s.base))
	want("opened by itself", map[string]string{"notes": "", "companions": ""})

	// Picked chips too, and what a playthrough under way had, emptied.
	s.addByHand("game", "Dune Drift", "start", "")
	s.typeIn(`main textarea[name=notes]`, "Stuck")
	s.typeIn(`main input[name=companions]`, "Jordan")
	s.tapToLoad(saveForm)
	game := s.path()
	up(topDone)
	s.set(sheet+` textarea[name=notes]`, "")
	s.tap(sheet + ` label:has(input[name=completion][value=beaten]) span`)
	s.tapToLoad(sheet + ` form > a[href]`)
	want("one under way", map[string]string{"notes": "", "completion": "beaten", "companions": "Jordan", "status": "done"})

	// Back from there leaves it, and the sheet, unsaved: opened again, what's
	// typed by then goes along, and not what was.
	s.history("back", game)
	up(topDone)
	if got := s.value(sheet + ` textarea[name=notes]`); got != "Stuck" {
		t.Errorf("the sheet opened again has %q, want what's saved", got)
	}
	s.set(sheet+` textarea[name=notes]`, "Second try")
	s.tapToLoad(sheet + ` form > a[href]`)
	want("gone back and in again", map[string]string{"notes": "Second try", "companions": "Jordan", "completion": ""})
	s.tapToLoad(saveForm)
	s.wantContains("#watches", "Second try")
}

// wantSent checks what fields of the page's form would send.
func (s *session) wantSent(what string, fields map[string]string) {
	s.t.Helper()
	for name, v := range fields {
		if got := step(s, "what "+name+" would send", chromedp.Evaluate[string](`new FormData(document.querySelector("main form[data-task=page]")).get("`+name+`") || ""`)); got != v {
			s.t.Errorf("%s: %s is %q, want %q", what, name, got, v)
		}
	}
}

// What the sheet left alone is as it is by now on the whole form, though
// it was changed elsewhere while the sheet was up. Its notes have the line
// ends a form sent without JavaScript has, which the page doesn't.
func TestAllDetailsKeepsWhatChangedElsewhere(t *testing.T) {
	s := start(t)
	s.addByHand("game", "Dune Drift", "start", "")
	s.tapToLoad(saveForm)
	save := func(notes, with string) {
		t.Helper()
		args, _ := json.Marshal([]string{notes, with})
		if status := step(s, "save it elsewhere", chromedp.Evaluate[float64](`(async ([notes, companions]) => {
			const edit = document.querySelector('#watches a[href^="/passes/"][href$="/edit"]').getAttribute("href");
			return (await fetch(edit, { method: "POST", body: new URLSearchParams({ status: "in_progress", notes, companions }) })).status;
		})(`+string(args)+`)`, chromedp.EvalAwaitPromise)); status != 200 {
			t.Fatalf("saving it elsewhere: %v", status)
		}
	}
	save("One\r\ntwo", "Jordan")
	s.tap(topDone)
	s.eventually("the done sheet", func(context.Context) bool { return s.count(sheet) == 1 })
	save("Three", "Kim")
	s.tap(sheet + ` label:has(input[name=completion][value=beaten]) span`)
	s.tapToLoad(sheet + ` form > a[href]`)
	s.wantSent("changed elsewhere", map[string]string{"notes": "Three", "companions": "Kim", "completion": "beaten"})
}

// Without a connection, what was typed waits for Try again, unless the
// tab goes to another page instead.
func TestAllDetailsOffline(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Velvet Tide", "none", "")
	other := s.path()
	s.addByHand("movie", "Paper Moons", "none", "")
	here := s.path()
	s.eventually("the service worker", func(ctx context.Context) bool {
		on, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`!!navigator.serviceWorker.controller`))
		return err == nil && on
	})
	var offline atomic.Bool
	s.hold(func(*http.Request) bool {
		if offline.Load() {
			panic(http.ErrAbortHandler) // hangs up
		}
		return false
	})
	lose := func() {
		t.Helper()
		s.open(here)
		s.tap(doneSheet)
		s.eventually("the done sheet", func(context.Context) bool { return s.count(sheet) == 1 })
		s.typeIn(sheet+` textarea[name=notes]`, "Slow start")
		offline.Store(true)
		s.tapToLoad(sheet + ` form > a[href]`)
		s.wantContains("h1", "can't be reached")
		offline.Store(false)
		s.takeProblems() // what couldn't be loaded
	}
	lose()
	s.tapToLoad(`[data-hook=error-page] a`)
	s.wantSent("tried again", map[string]string{"notes": "Slow start"})

	lose()
	address := strings.TrimPrefix(step(s, "its address", chromedp.Location()), s.base)
	s.open(other + "/log?status=done")
	s.wantSent("another title's", map[string]string{"notes": ""})
	s.open(address)
	s.wantSent("opened by itself later", map[string]string{"notes": ""})
}

// pick changes a field of the sheet, as picking in it would.
func (s *session) pick(name, value string) {
	s.t.Helper()
	args, _ := json.Marshal([]string{sheet + " [name=" + name + "]", value})
	step(s, "pick "+name, chromedp.Evaluate[bool](`(([sel, value]) => {
		const e = document.querySelector(sel);
		e.value = value;
		e.dispatchEvent(new Event("change", { bubbles: true }));
		return true;
	})(`+string(args)+`)`))
}

// Its sheet on the way, a button can't be tapped again: one sheet opens.
func TestAlreadyFinishedTappedTwice(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Velvet Tide", "none", "")
	twice := func(sel string) {
		t.Helper()
		release := s.hold(func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/finish") })
		s.tap(sel)
		s.eventually("the page loading", func(context.Context) bool { return s.count(`html.loading`) == 1 })
		step(s, "wait past the post", chromedp.Sleep(500*time.Millisecond))
		step(s, "tap it again", chromedp.Evaluate[bool](`document.querySelector(`+"`"+sel+"`"+`).click() || true`))
		step(s, "wait for another", chromedp.Sleep(300*time.Millisecond))
		release()
		s.eventually("the sheet", func(context.Context) bool { return s.count(sheet) > 0 })
		step(s, "wait for a second", chromedp.Sleep(300*time.Millisecond))
		if n := s.count(sheet); n != 1 {
			t.Errorf("%s: %d sheets", sel, n)
		}
	}
	twice(doneSheet)
	s.open("/add")
	s.tap(`form[action="/add"] label:has(input[name=type][value=movie])`)
	s.tap(`details:has(> ` + addForm + `) > summary`)
	s.typeIn(addForm+` input[name=title]`, "Copper Sky")
	twice(addForm + ` button[name=then][value=done]`)
}

// Without JavaScript the sheet is a page, with the whole form behind it.
func TestAlreadyFinishedWithoutJavaScript(t *testing.T) {
	s := start(t, withoutJS)
	s.open("/add")
	s.tap(`details:has(> ` + addForm + `) > summary`)
	s.tap(addForm + ` label:has(input[value=movie]) span`)
	s.typeIn(addForm+` input[name=title]`, "Velvet Tide")
	s.tapToLoad(addForm + ` button[name=then][value=done]`)
	s.tapToLoad(`main .score-buttons button[value="7"]`)
	s.wantText("h1", "Velvet Tide")
	s.wantText("header [data-hook=score]", "7")

	s.open("/")
	s.wantContains("main", "Velvet Tide")
}

// Rate on Home and in Library is two taps to a score: the badge opens the
// title with its score sheet up, and Back doesn't bring that up again.
func TestRateBadges(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Kettle Weather", "none", "")
	id := s.entryID()
	here := "/entries/" + id
	s.tap(doneSheet)
	s.tapToLoad(sheetScore("0"))
	if n := s.count(`article[id^=pass-] details[data-hook=rate]`); n != 1 || s.count(rateTitle) != 1 {
		t.Fatalf("Rate on %d watches and %d titles, want both", n, s.count(rateTitle))
	}

	s.open("/")
	badge := `a[href^="` + here + `?rate="]`
	s.tapToLoad(badge)
	if s.count(rateUp) != 1 || s.path() != here {
		t.Fatalf("the badge led to %s with %d score sheets up", s.path(), s.count(rateUp))
	}
	home := s.behind()
	if s.numbers(`[+document.activeElement.matches("details[data-hook=rate] > .panel")]`)[0] != 1 {
		t.Error("the focus isn't in the sheet")
	}
	// Escape shuts it, back on its button, which opens it again.
	step(s, "Escape", chromedp.KeyEvent(kb.Escape))
	s.eventually("the sheet shut", func(context.Context) bool { return s.count(rateUp) == 0 })
	if s.numbers(`[+document.activeElement.matches("header details[data-hook=rate] > summary")]`)[0] != 1 {
		t.Error("the focus isn't on Rate")
	}
	// Also while it's still sliding up.
	step(s, "open it and press Escape", chromedp.Evaluate[bool](`new Promise(done => {
		document.querySelector("header details[data-hook=rate] > summary").click();
		setTimeout(() => {
			document.activeElement.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
			setTimeout(() => done(true), 600);
		}, 80);
	})`, chromedp.EvalAwaitPromise))
	if n := s.count(rateUp); n != 0 {
		t.Error("shut while it slid up, the sheet is up again")
	}
	s.tap(rateTitle + ` > summary`)
	s.tapToLoad(rateUp + ` button[value="8"]`)
	s.wantPlace("rated", here, home)
	s.wantText("header [data-hook=score]", "8")
	if n := s.count(`details[data-hook=rate]`); n != 0 {
		t.Errorf("rated, still %d Rate buttons", n)
	}
	s.tapToLoad(`[data-toast] form[action$="/undo"] button`)

	// Library's; tapped beside the sheet, it's just the title's page.
	s.open("/library")
	s.tapToLoad(badge)
	s.tap(rateUp + ` button[value=none]`)
	s.eventually("no score", func(context.Context) bool { return s.count("[data-hook=no-score]") == 1 })
	s.open("/library")
	if n := s.count(badge); n != 0 {
		t.Error("what won't be scored still asks for it")
	}
}

// Giving up is in the title's menu, dated today; closing its sheet leaves
// the focus on the menu it came from.
func TestGiveUp(t *testing.T) {
	s := start(t)
	s.addByHand("book", "The Copper Atlas", "start", "")
	s.tapToLoad(saveForm)
	here := s.path()
	menu := `[data-hook=item-menu]`
	giveUp := menu + ` a[href*="/finish?status=dropped"]`
	s.tap(menu + ` > summary`)
	s.tap(giveUp)
	s.eventually("the sheet", func(context.Context) bool { return s.count(sheet) == 1 })
	if s.count(menu+`[open]`) != 0 {
		t.Error("the menu is still open under the sheet")
	}
	s.tap(sheet + ` > button`)
	s.eventually("focus on the menu", func(context.Context) bool {
		return s.numbers(`[+document.activeElement.matches('[data-hook=item-menu] > summary')]`)[0] == 1
	})

	s.tap(menu + ` > summary`)
	s.tap(giveUp)
	s.tapToLoad(sheetScore("0"))
	if p := s.path(); p != here {
		t.Errorf("after giving up: %s, want %s", p, here)
	}
	s.wantText("[data-hook=status]", "Gave up")
	s.open("/library?no_finish=1")
	if n := s.count(`main a[href="` + here + `"]`); n != 0 {
		t.Error("given up, it has no finish date")
	}
}

// Picking Done or Gave up in the form fills in today, unless there's a
// date; back to In progress takes it off again.
func TestEndingFillsToday(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Paper Moons", "start", "")
	today := s.date("main", "started")
	s.tapToLoad(saveForm)
	s.tapToLoad(`article[id^=pass-] a[href$="/edit"]`)
	status := func(v string) string { return `label:has(input[name=status][value=` + v + `]) span` }
	none := [3]string{}
	for _, x := range []struct {
		status string
		want   [3]string
	}{{"paused", none}, {"dropped", today}, {"done", today}, {"in_progress", none}, {"done", today}} {
		s.tap(status(x.status))
		if got := s.date("main", "finished"); got != x.want {
			t.Errorf("%s: finished %q, want %q", x.status, got, x.want)
		}
	}
	s.tapToLoad(saveForm)
	s.wantText("[data-hook=status]", "Done")

	// On its way to Done from the sheet, back to In progress takes today
	// off as well.
	s.addByHand("movie", "Velvet Tide", "start", "")
	s.tapToLoad(saveForm)
	s.allDetails(topDone)
	if got := s.date("main", "finished"); got != today {
		t.Errorf("from the sheet: finished %q, want %q", got, today)
	}
	s.tap(status("in_progress"))
	if got := s.date("main", "finished"); got != none {
		t.Errorf("from the sheet, back to in progress: finished %q", got)
	}
	s.tap(status("done"))
	s.setDate("main", "finished", "", "", "")
	s.tapToLoad(saveForm)
	// It ended, nobody knows when: given up rather than done, still so.
	s.tapToLoad(`article[id^=pass-] a[href$="/edit"]`)
	for _, v := range []string{"dropped", "paused", "done", "dropped"} {
		s.tap(status(v))
		if got := s.date("main", "finished"); got != none {
			t.Errorf("done before, undated, now %s: finished %q", v, got)
		}
	}

	// One's own date stays, whatever is picked.
	s.setDate("main", "finished", "2030", "", "")
	for _, v := range []string{"in_progress", "dropped", "paused"} {
		s.tap(status(v))
		if got := s.date("main", "finished"); got != [3]string{"2030", "", ""} {
			t.Errorf("%s: the date typed is now %q", v, got)
		}
	}

	// So does a Today of one's own, and only that, in a form sent back.
	for _, x := range []struct {
		title string
		own   bool
		want  [3]string
	}{{"Tin Harbor", true, today}, {"Glass Orchard", false, none}} {
		s.addByHand("movie", x.title, "start", "")
		s.tapToLoad(saveForm)
		s.tapToLoad(`article[id^=pass-] a[href$="/edit"]`)
		s.setDate("main", "started", "2099", "", "") // ends before it started
		if x.own {
			s.tap(`label:has(input[name=finished_today])`)
		}
		s.tap(status("done"))
		s.tapToLoad(saveForm)
		s.wantRejected()
		if got := s.date("main", "finished"); got != today {
			t.Errorf("%s: sent back with finished %q, want %q", x.title, got, today)
		}
		s.tap(status("in_progress"))
		if got := s.date("main", "finished"); got != x.want {
			t.Errorf("%s: in progress again, finished %q, want %q", x.title, got, x.want)
		}
	}
}

// A show's seasons still being fetched redraw as they come, but not from
// under a season's score sheet.
func TestRateSeasonWhileFetching(t *testing.T) {
	s := start(t, seeded)
	s.open("/library?q=Moonlit+Relay")
	s.tapToLoad(`li.row a.title`)
	s.tap(`[data-hook=item-menu] > summary`)
	s.tap(`[data-hook=item-menu] a[href*="/finish?back="]`)
	s.tapToLoad(sheetScore("0"))
	if s.count(`[data-poll=seasons]`) != 1 {
		t.Fatal("its seasons aren't being fetched")
	}
	rate := `#seasons details[data-hook=rate]`
	s.tap(rate + ` > summary`)
	step(s, "two more looks", chromedp.Sleep(2500*time.Millisecond))
	if s.count(rate+`[open]`) != 1 {
		t.Fatal("the sheet went as the seasons were redrawn")
	}
	s.tapToLoad(rate + ` button[value="8"]`)
	s.wantText(`#seasons [data-hook=score]`, "8")
}
