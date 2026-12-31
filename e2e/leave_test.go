package e2e

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// behind is how many pages of the app are behind the current one.
func (s *session) behind() int {
	return int(s.numbers(`[navigation.currentEntry.index - navigation.entries().findIndex(e => e.url && e.url.startsWith(location.origin))]`)[0])
}

// wantPlace checks the page and how many are behind it.
func (s *session) wantPlace(what, path string, behind int) {
	s.t.Helper()
	s.eventually(what+": "+path, func(context.Context) bool { return s.path() == path })
	if n := s.behind(); n != behind {
		s.t.Errorf("%s: %d pages behind, want %d", what, n, behind)
	}
}

// Saving or cancelling a form, or deleting what it was about, leaves the
// browser's history as it was before the form was opened.
func TestFormsLeaveHistory(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Glass Orchard", "none", "")
	id := s.entryID()
	here := "/entries/" + id
	s.open("/library")
	home := s.behind()
	s.tapToLoad(row(id) + ` ` + entryLink(id))
	s.wantPlace("opened", here, home+1)

	edit := func() {
		s.tap(`[data-hook=item-menu] > summary`)
		s.tapToLoad(`[data-hook=item-menu] a[href="` + here + `/edit"]`)
	}
	edit()
	s.set(`input[name=title]`, "Glass Orchard II")
	s.tapToLoad(saveForm)
	s.wantPlace("saved", here, home+1)
	s.wantText("h1", "Glass Orchard II")

	edit()
	s.tapToLoad(`main form a[data-leave]`)
	s.wantPlace("cancelled", here, home+1)

	// The heading's back link leaves a form page as Cancel does.
	edit()
	s.tapToLoad(`.heading a.back`)
	s.wantPlace("back from the form", here, home+1)

	// A form with something to fix stays, and is one step still.
	s.allDetails(doneSheet)
	s.setDate("main", "started", "2025", "5", "")
	s.setDate("main", "finished", "2025", "4", "")
	s.tapToLoad(saveForm)
	s.wantRejected()
	s.setDate("main", "finished", "2025", "6", "")
	s.tapToLoad(saveForm)
	s.wantPlace("fixed and saved", here, home+1)
	s.wantText("article[id^=pass-] [data-hook=dates]", "Watched May 2025 – Jun 2025")

	// Deleting a pass passes through its edit form and a question.
	s.tapToLoad(`#watches article a[href^="/passes/"][href$="/edit"]`)
	s.tapToLoad(`main a[href$="/delete"]`)
	s.tapToLoad(`[data-hook=confirm]`)
	s.wantPlace("pass deleted", here, home+1)
	if n := s.count(passes); n != 0 {
		t.Errorf("%d passes left", n)
	}

	// A form on the page itself draws it again in place.
	s.tap(`details:has(form[action="` + here + `/tags"]) > summary`)
	s.typeIn(`input[name=tag]`, "cosy")
	s.tapToLoad(`form[action="` + here + `/tags"] button`)
	s.wantPlace("tagged", here, home+1)
	s.wantContains("[data-hook=tags]", "cosy")

	s.tap(`[data-hook=item-menu] > summary`)
	s.tapToLoad(`a[href="` + here + `/delete"]`)
	s.tapToLoad(`[data-hook=confirm]`)
	s.wantPlace("deleted", "/library", home)
	if s.count(row(id)) != 0 {
		t.Error("the library still shows the deleted item")
	}
}

// Going back to a page shows what was saved since it was left.
func TestBackShowsChanges(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Glass Orchard", "none", "")
	id := s.entryID()
	s.open("/library")
	s.tapToLoad(row(id) + ` ` + entryLink(id))
	s.tap(`[data-hook=item-menu] > summary`)
	s.tapToLoad(`[data-hook=item-menu] a[href$="/edit"]`)
	s.set(`input[name=title]`, "Glass Orchard II")
	s.tapToLoad(saveForm)
	s.history("back", "/library")
	s.eventually("the new title", func(ctx context.Context) bool {
		v, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`document.querySelector("main").textContent.includes("Glass Orchard II")`))
		return err == nil && v
	})
}

// A form that can't be sent says so and keeps what was typed.
func TestFormOffline(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Glass Orchard", "none", "")
	s.tap(`[data-hook=item-menu] > summary`)
	s.tapToLoad(`[data-hook=item-menu] a[href$="/edit"]`)
	s.set(`input[name=title]`, "Glass Orchard II")
	step(s, "go offline", chromedp.Evaluate[bool](`(window.fetch = () => Promise.reject(new TypeError("offline")), true)`))
	s.tap(saveForm)
	s.eventually("the message", func(context.Context) bool { return s.count(`[data-hook=toast][role=alert]`) == 1 })
	if v := s.value(`input[name=title]`); v != "Glass Orchard II" {
		t.Errorf("title %q", v)
	}
	if s.count(`form[data-sent]`) != 0 {
		t.Error("the form can't be sent again")
	}
}

// A save whose answer is lost on the way back is saved once, however
// often it's tried again; logging the same again on purpose is another
// time.
func TestLostAnswer(t *testing.T) {
	s := start(t)
	// tryTwice taps a save button without the answer coming back, twice,
	// and then with it.
	tryTwice := func(button string) {
		t.Helper()
		back := s.loseAnswers(func(r *http.Request) bool { return r.Method == http.MethodPost })
		for range 2 {
			s.tap(button)
			s.eventually("the message", func(context.Context) bool { return s.count(`[data-hook=toast][role=alert]`) == 1 })
			// It floats over the button for a few seconds.
			step(s, "put the message away", chromedp.Evaluate[bool](`(document.querySelector("[data-hook=toast]").remove(), true)`))
		}
		back()
		s.tapToLoad(button)
		for _, p := range s.takeProblems() {
			if !strings.Contains(p, "ERR_EMPTY_RESPONSE") {
				t.Errorf("browser: %s", p)
			}
		}
	}

	// A hand-typed title.
	s.open("/add")
	s.tap(`form[action="/add"] label:has(input[name=type][value=movie])`)
	s.tap(`details:has(> ` + addForm + `) > summary`)
	s.typeIn(addForm+` input[name=title]`, "Glass Orchard")
	tryTwice(addForm + ` button[name=then][value=none]`)
	here := s.path()
	s.open("/library")
	if got := s.texts(`main li [data-hook=title]`); len(got) != 1 {
		t.Errorf("the library after adding one title: %q", got)
	}

	// Changed after the first try, it goes where that one led, and says so.
	s.open("/add")
	s.tap(`form[action="/add"] label:has(input[name=type][value=movie])`)
	s.tap(`details:has(> ` + addForm + `) > summary`)
	s.typeIn(addForm+` input[name=title]`, "Velvet Tide")
	back := s.loseAnswers(func(r *http.Request) bool { return r.Method == http.MethodPost })
	s.tap(addForm + ` button[name=then][value=none]`)
	s.eventually("the message", func(context.Context) bool { return s.count(`[data-hook=toast][role=alert]`) == 1 })
	step(s, "put the message away", chromedp.Evaluate[bool](`(document.querySelector("[data-hook=toast]").remove(), true)`))
	back()
	s.tapToLoad(addForm + ` button[name=then][value=done]`)
	s.wantText("h1", "Velvet Tide")
	if n := s.count(`[data-toast]`); n != 1 || s.count(sheet) != 0 {
		t.Errorf("changed and sent again: %d messages, %d sheets", n, s.count(sheet))
	}
	s.takeProblems()

	// A film watched, then watched again.
	s.open(here + "/log?status=done")
	tryTwice(saveForm)
	if p, n := s.path(), s.count(`article[id^=pass-]`); p != here || n != 1 {
		t.Errorf("%s after logging a film: %d passes, want 1", p, n)
	}
	s.open(here + "/log?status=done")
	s.tapToLoad(saveForm)
	if n := s.count(`article[id^=pass-]`); n != 2 {
		t.Errorf("%d passes after a rewatch, want 2", n)
	}

	// A play from its game's own page, whose toast still undoes it.
	s.addByHand("board_game", "Lighthouse Keepers", "none", "")
	s.tap(`#log-play > summary`)
	tryTwice(`#log-play [data-hook=save]`)
	if n := s.count(`article[data-hook=play]`); n != 1 {
		t.Errorf("%d plays after logging one", n)
	}
	s.tapToLoad(`[data-toast] form[action$="/undo"] button`)
	if n := s.count(`article[data-hook=play]`); n != 0 {
		t.Errorf("%d plays after undoing it", n)
	}
}

// answerWith has the page's requests answered by a proxy while the app is
// away.
func (s *session) answerWith(status int, contentType string) {
	s.t.Helper()
	step(s, "answer from a proxy", chromedp.Evaluate[bool](fmt.Sprintf(
		`(window.answered = window.answered || window.fetch, window.fetch = () => Promise.resolve(new Response("Bad Gateway", {status: %d, headers: {"Content-Type": %q}})), true)`, status, contentType)))
}

// answerAgain has the app answer again, after answerWith.
func (s *session) answerAgain() {
	s.t.Helper()
	step(s, "the app is back", chromedp.Evaluate[bool](`(window.fetch = window.answered, true)`))
}

// A form answered by a server's error, or by something that isn't a page
// of the app, stays, with what was typed.
func TestFormServerError(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Glass Orchard", "none", "")
	s.tap(`[data-hook=item-menu] > summary`)
	s.tapToLoad(`[data-hook=item-menu] a[href$="/edit"]`)
	s.set(`input[name=title]`, "Glass Orchard II")
	for _, answer := range []struct {
		status      int
		contentType string
	}{{502, "text/html"}, {500, "text/html; charset=utf-8"}, {200, "text/plain"}} {
		s.answerWith(answer.status, answer.contentType)
		s.tap(saveForm)
		s.eventually("the message", func(context.Context) bool { return s.count(`[data-hook=toast][role=alert]`) == 1 })
		if v := s.value(`input[name=title]`); v != "Glass Orchard II" {
			t.Errorf("%v: title %q", answer, v)
		}
		if s.count(`form[data-sent]`) != 0 {
			t.Errorf("%v: the form can't be sent again", answer)
		}
		// It floats over the button for a few seconds.
		step(s, "put the message away", chromedp.Evaluate[bool](`(document.querySelector("[data-hook=toast]").remove(), true)`))
	}
}

// theme picks a theme in Settings, which saves itself.
func theme(v string) string {
	return `form[action="/settings"] input[name=theme][value="` + v + `"] + span`
}

// savedTheme waits for Settings drawn with a theme.
func (s *session) savedTheme(v string) {
	s.t.Helper()
	s.eventually("the "+v+" theme", func(context.Context) bool {
		return s.count(`html[data-theme="`+v+`"] form[action="/settings"]:not([data-sent])`) == 1
	})
}

// A choice made while the one before is being saved is saved too.
func TestAutosaveWhileSaving(t *testing.T) {
	s := start(t)
	s.open("/settings")
	release := s.hold(func(r *http.Request) bool { return r.Method == http.MethodPost })
	s.tap(theme("light"))
	s.eventually("the first save", func(context.Context) bool { return s.count(`form[action="/settings"][data-sent]`) == 1 })
	s.tap(theme("dark"))
	release()
	s.savedTheme("dark")
	s.open("/settings")
	s.savedTheme("dark")
}

// After a save that failed, Settings shows what's saved, and the same or
// another choice can be made again.
func TestAutosaveAfterFailure(t *testing.T) {
	s := start(t)
	fail := func() {
		t.Helper()
		s.answerWith(502, "text/html")
		s.tap(theme("light"))
		s.eventually("the message", func(context.Context) bool { return s.count(`[data-hook=toast][role=alert]`) == 1 })
	}
	s.open("/settings")
	fail()
	s.answerAgain()
	s.tap(theme("dark"))
	s.savedTheme("dark")

	fail()
	if s.count(`input[name=theme][value=dark]:checked`) != 1 {
		t.Error("it shows the choice that wasn't saved")
	}
	s.answerAgain()
	s.tap(theme("light"))
	s.savedTheme("light")

	// Saved, and only the answer lost.
	back := s.loseAnswers(func(r *http.Request) bool { return r.Method == http.MethodPost })
	step(s, "mark the page", chromedp.Evaluate[bool](`window.same = true`))
	s.tap(theme("dark"))
	s.eventually("the page to be loaded again", func(ctx context.Context) bool {
		again, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`!window.same && document.readyState === "complete"`))
		return err == nil && again
	})
	back()
	s.savedTheme("dark")
	if n := s.count(`[data-hook=toast]`); n != 0 {
		t.Errorf("saved, and %d messages", n)
	}
	s.tap(theme("light"))
	s.savedTheme("light")

	// Put back before a save that gets no answer fails: still Settings.
	release := s.hold(func(r *http.Request) bool { return r.Method == http.MethodPost })
	s.loseAnswers(func(r *http.Request) bool { return r.URL.Path == "/settings" })
	s.tap(theme("dark"))
	s.eventually("the save", func(context.Context) bool { return s.count("form[data-sent]") == 1 })
	s.tap(theme("light"))
	release()
	s.eventually("the message", func(context.Context) bool { return s.count(`[data-hook=toast][role=alert]`) == 1 })
	s.wantContains(`[data-hook=toast]`, "Not saved")
	if s.count(`input[name=theme][value=light]:checked`) != 1 {
		t.Error("it doesn't show what's saved")
	}
	s.takeProblems() // the answers lost
}

// The page shown offline follows the language and theme of Settings.
func TestOfflinePageFollowsSettings(t *testing.T) {
	s := start(t)
	s.open("/settings")
	s.eventually("the service worker", func(ctx context.Context) bool {
		on, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`!!navigator.serviceWorker.controller`))
		return err == nil && on
	})
	s.tap(theme("dark"))
	s.savedTheme("dark")
	s.tap(`form[action="/settings"] input[name=locale][value="ca"] + span`)
	s.eventually("the offline page", func(ctx context.Context) bool {
		page, err := chromedp.Run(ctx, chromedp.Evaluate[string](`caches.match("/offline").then(r => r.text())`, chromedp.EvalAwaitPromise))
		return err == nil && strings.Contains(page, `<html lang="ca" data-theme="dark"`)
	})
}

// A page that can't be reached gives way to the one kept for that, whose
// Try again asks for the page that was wanted.
func TestOfflineTryAgain(t *testing.T) {
	s := start(t)
	s.open("/library")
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
	// The page has its script though the browser's own cache let it go.
	step(s, "empty the browser's cache", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, network.ClearBrowserCache, cdp.Empty{})
		return err
	}))
	offline.Store(true)
	s.open("/people/new?back=%2Fpeople#kept")
	s.wantContains("h1", "can't be reached")
	offline.Store(false)
	s.takeProblems() // what couldn't be loaded
	s.tapToLoad(`[data-hook=error-page] a`)
	if p := s.path(); p != "/people/new?back=%2Fpeople" || s.count(`input[name=name]`) != 1 {
		t.Errorf("Try again leads to %s", p)
	}
	if h := step(s, "the address's fragment", chromedp.Evaluate[string](`location.hash`)); h != "#kept" {
		t.Errorf("Try again leaves the fragment %q", h)
	}
}

// A toast stays while the keyboard is on its Undo, whatever the pointer
// does, and while the pointer is on it.
func TestToastStays(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Glass Orchard", "start", "")
	s.tapToLoad(saveForm)
	s.tap(topDone)
	s.tapToLoad(`[role=dialog] button[name=score][value="8"]`)
	do := func(what, js string) {
		step(s, what, chromedp.Evaluate[bool](`((t) => { `+js+`; return true; })(document.querySelector("[data-toast]"))`))
	}
	stays := func(when string) {
		t.Helper()
		time.Sleep(500 * time.Millisecond) // its 4.5 seconds are 45 ms by now
		if s.count("[data-toast]:not(.gone)") != 1 {
			t.Fatalf("the toast went %s", when)
		}
	}
	// Its time from the page's load is still 4.5 seconds: the focus coming
	// and going starts it again, for the pointer to stop.
	do("the pointer on it", `const real = window.setTimeout; window.setTimeout = (f, ms) => real(f, ms / 100);
		const undo = t.querySelector("button"); undo.focus(); undo.blur(); t.dispatchEvent(new PointerEvent("pointerenter"))`)
	stays("under the pointer")
	do("the keyboard on its Undo", `t.querySelector("button").focus()`)
	do("the pointer off it", `t.dispatchEvent(new PointerEvent("pointerleave"))`)
	stays("with the keyboard on its Undo")
	do("the pointer passing", `t.dispatchEvent(new PointerEvent("pointerenter")); t.dispatchEvent(new PointerEvent("pointerleave"))`)
	stays("as the pointer passed")
	do("the keyboard elsewhere", `t.querySelector("button").blur()`)
	s.eventually("the toast to go", func(context.Context) bool { return s.count("[data-toast]") == 0 })
}

// A cover that's downloaded fades in; one the browser kept doesn't.
func TestCoversFadeIn(t *testing.T) {
	s := start(t, seeded)
	// Held until the page's scripts have run: a cover there before them just
	// appears, as one kept does.
	release := s.hold(func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, "/covers/") })
	s.open("/library")
	if s.count("img.coming") == 0 || s.count("img.came") != 0 {
		t.Fatal("no cover on its way")
	}
	release()
	allIn := func(context.Context) bool {
		return len(s.numbers(`[...document.querySelectorAll("img.coming")].map(i => i.getBoundingClientRect().top).filter(top => top < innerHeight)`)) == 0
	}
	s.eventually("the covers on the screen", allIn)
	kept := s.attrs("img.came", "src")
	if len(kept) == 0 {
		t.Fatal("no cover faded in")
	}
	s.open("/library")
	s.eventually("the covers on the screen again", allIn)
	// Those further down may be downloaded only now, and fade in.
	for _, src := range s.attrs("img.came", "src") {
		if slices.Contains(kept, src) {
			t.Errorf("%s, a kept cover, faded in", src)
		}
	}
}

// Add's provider menu follows the type picked and what's ticked.
func TestProviderMenu(t *testing.T) {
	url, release := slowTMDB(t)
	close(release)
	s := start(t, withEnv("TMDB_READ_ACCESS_TOKEN=e2e-tmdb-token", "BUTACA_TMDB_API_BASE="+url))
	s.open("/add?type=movie&q=northbound&src=tmdb")
	if s.count(`[data-key="tmdb:101"]`) != 1 {
		t.Fatal("no result")
	}
	const label = "[data-hook=source-pick] > summary"
	s.wantText(label, "TMDB")
	s.tap(label)
	s.tap(`input[name=src][value=anilist]`)
	s.wantText(label, "TMDB +1")
	s.tap("h1")
	if s.count("[data-hook=source-pick][open]") != 0 {
		t.Error("a tap elsewhere leaves the menu open")
	}

	s.tap(`form[action="/add"] label:has(input[name=type][value=book])`)
	if s.count(`[data-hook=source-pick]:not([hidden])`) != 0 || s.count(`[data-hook=source-pick] input:enabled`) != 1 || s.count(`[data-hook=source-pick] input[value=openlibrary]:enabled:checked`) != 1 {
		t.Error("books offer more than their one provider")
	}
	if s.count("[data-key]") != 0 {
		t.Error("a movie's results stay under books")
	}
	if s.count(`#by-hand input[name=type][value=book]:checked`) != 1 {
		t.Error("adding by hand keeps the old type")
	}
	s.tap(`form[action="/add"] label:has(input[name=type][value=show])`)
	s.wantText(label, "TMDB +1")
}

// Companions nobody touched are saved as they were, though their chips
// read a name as an alias that has come to share it.
func TestUntouchedCompanions(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Glass Orchard", "none", "")
	s.allDetails(doneSheet)
	s.typeIn(`main input[name=companions]`, "Alex\r")
	s.tapToLoad(saveForm)
	if status := step(s, "give someone the alias", chromedp.Evaluate[float64](`(async () => {
		const post = (url, f) => fetch(url, { method: "POST", body: new URLSearchParams(f) });
		const person = await post("/people", { name: "Alexandra" });
		return (await post(new URL(person.url).pathname + "/edit", { name: "Alexandra", aliases: "Alex" })).status;
	})()`, chromedp.EvalAwaitPromise)); status != 200 {
		t.Fatalf("the alias: %v", status)
	}

	sends := func(want string) {
		t.Helper()
		got := step(s, "read the companions", chromedp.Evaluate[string](`new FormData(document.querySelector("main form")).get("companions")`))
		if got != want {
			t.Errorf("sends companions %q, want %q", got, want)
		}
	}
	s.tapToLoad(`#watches article a[href^="/passes/"][href$="/edit"]`)
	sends("Alex")
	// Adding who's there again adds nothing.
	s.typeIn(`main input[name=companions]`, "Alexandra\r")
	sends("Alex")
	// Someone picked anew is who the chip says.
	s.tap(`main [data-hook=person-chip] button`)
	sends("")
	s.typeIn(`main input[name=companions]`, "Alexandra\r")
	sends("Alexandra")
	s.typeIn(`main input[name=companions]`, "Sam\r")
	sends("Alexandra, Sam")
}

// Saving a form left open keeps what was changed elsewhere meanwhile.
func TestStaleForm(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Glass Orchard", "none", "")
	s.allDetails(doneSheet)
	s.setDate("main", "finished", "2025", "4", "")
	s.typeIn(`main input[name=companions]`, "Alex\rSam\r")
	s.tapToLoad(saveForm)

	s.tapToLoad(`#watches article a[href^="/passes/"][href$="/edit"]`)
	edit := s.path()
	if status := step(s, "save another copy of the form", chromedp.Evaluate[float64](`(async () => {
		const form = document.querySelector("main form"), sent = new URLSearchParams(new FormData(form));
		sent.set("companions", "Alex, Jordan");
		sent.set("finished_d", "9");
		sent.set("score", "7");
		return (await fetch(form.action, { method: "POST", body: sent })).status;
	})()`, chromedp.EvalAwaitPromise)); status != 200 {
		t.Fatalf("the other copy: %v", status)
	}
	s.typeIn(`main textarea[name=notes]`, "Better the second time.")
	s.tapToLoad(saveForm)

	s.open(edit)
	if d := s.date("main", "finished"); d != [3]string{"2025", "4", "9"} {
		t.Errorf("finished %v", d)
	}
	for name, want := range map[string]string{"companions": "Alex, Jordan", "score": "7", "notes": "Better the second time."} {
		got := step(s, "read "+name, chromedp.Evaluate[string](`[...new FormData(document.querySelector("main form")).getAll("`+name+`")].filter(Boolean).join(", ")`))
		if got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}
