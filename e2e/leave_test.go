package e2e

import (
	"context"
	"testing"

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
	s.tapToLoad(logDone)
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

// A cover that's downloaded fades in; one the browser kept doesn't.
func TestCoversFadeIn(t *testing.T) {
	s := start(t, seeded)
	s.open("/library")
	s.eventually("the covers", func(context.Context) bool {
		return s.count("img.came") > 0 && len(s.numbers(`[...document.images].filter(i => i.getBoundingClientRect().top < innerHeight && !i.complete).map(() => 1)`)) == 0
	})
	s.open("/library")
	s.eventually("the covers again", func(context.Context) bool {
		return len(s.numbers(`[...document.images].filter(i => i.getBoundingClientRect().top < innerHeight && !i.complete).map(() => 1)`)) == 0
	})
	if n := s.count("img.came"); n != 0 {
		t.Errorf("%d kept covers faded in", n)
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
