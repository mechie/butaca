package e2e

import (
	"context"
	"encoding/base64"
	"net/url"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// A store that signed the user out says so in the inbox, whose notice
// leads to its form: a bad paste is refused, a store that doesn't answer
// leaves the form as it was, and a good paste sends itself and syncs.
func TestStoreConnect(t *testing.T) {
	s := start(t, seeded)
	const page, field = "/settings/stores/epic", `input[name=input]`
	form := `form[action="` + page + `"]`
	s.open("/inbox")
	s.tapToLoad(`main a[data-hook="signed-out"]`)
	if p := s.path(); p != page {
		t.Fatalf("the notice leads to %s", p)
	}

	s.typeIn(field, "??")
	s.tapToLoad(form + " button")
	s.wantRejected()
	s.wantContains("main > .error[role=alert]", "Epic Games")
	if v := s.value(field); v != "" {
		t.Errorf("what may be a secret came back: %q", v)
	}

	step(s, "a store that doesn't answer", chromedp.Evaluate[bool](`(window.answered = window.fetch, window.fetch = () => Promise.resolve(new Response(
		'<main><p class="error" role="alert">Nobody home</p></main>', {status: 502, headers: {"Content-Type": "text/html"}})), true)`))
	s.typeIn(field, "a code")
	s.tap(form + " button")
	s.eventually("why it failed", func(context.Context) bool { return s.count(`[data-hook=toast][role=alert]`) == 1 })
	s.wantContains("[data-hook=toast]", "Nobody home")
	if s.count("main > .error") != 0 {
		t.Error("what was wrong with the paste before is still there")
	}
	if v := s.value(field); v != "a code" {
		t.Errorf("the form lost what was typed: %q", v)
	}
	step(s, "it's back", chromedp.Evaluate[bool](`(window.fetch = window.answered, document.querySelector("[data-hook=toast]").remove(), true)`))

	step(s, "paste", chromedp.Evaluate[bool](`(() => {
		const f = document.querySelector("`+field+`");
		f.dispatchEvent(new ClipboardEvent("paste", {bubbles: true}));
		return true;
	})()`))
	s.eventually("the account, synced", func(context.Context) bool { return s.count(`form[action="`+page+`/sync"]`) == 1 })
	if s.count(form) != 0 {
		t.Error("connected, and the form is still there")
	}
	s.open("/inbox")
	if s.count(`main a[data-hook="signed-out"]`) != 0 {
		t.Error("the notice stays")
	}

	s.open("/settings")
	s.tapToLoad(`[data-hook=stores] a.title[href="` + page + `"]`)
	s.tapToLoad(`form[action="` + page + `/disconnect"] button`)
	if p := s.path(); p != "/settings" {
		t.Errorf("disconnected, on %s", p)
	}
	s.tapToLoad(`[data-hook=stores] a.button[href="` + page + `"]`)
	if s.count(form) != 1 {
		t.Error("no form to connect it again")
	}
}

// From a store's page to its games that aren't in the library, and one of
// them onto the backlog in one tap.
func TestStoreBacklog(t *testing.T) {
	s := start(t, seeded)
	s.open("/settings/stores/gog")
	s.tapToLoad(`main a[href^="/inbox?"][href*="store=gog"]`)
	tab := s.attr(`main nav a[aria-current=page][href*="store=gog"]`, "href")
	track := `form[action$="/track"]`
	before := s.count(track + ` > button[value=backlog]`)
	row := `li:has([data-hook=row-menu]):has(` + track + ` > button[value=backlog])`
	title := s.text(row + " .title")
	s.tapToLoad(row + ` .trail > form > button[value=backlog]`)
	s.wantContains("[data-toast]", title)
	if s.attr(`main nav a[aria-current=page][href*="store=gog"]`, "href") != tab {
		t.Error("Backlog left the tab")
	}
	if n := s.count(track + ` > button[value=backlog]`); n >= before {
		t.Errorf("%d games before, %d after", before, n)
	}
	s.open("/backlog")
	s.wantContains("main", title)

	s.open(tab)
	s.tapToLoad("main a.chip.removable")
	if s.count("main a.chip.removable") != 0 {
		t.Error("the store's filter stays")
	}
}

// A toast that asks for something to be done elsewhere is there until the
// next page; others go by themselves. The demo's stores have no sign-in to
// end, so the toast is left here as the app leaves it.
func TestToastThatStays(t *testing.T) {
	s := start(t, seeded)
	leave := func(msg string) {
		t.Helper()
		v := base64.RawURLEncoding.EncodeToString([]byte(url.Values{"m": {msg}, "t": {"Epic Games"}}.Encode()))
		step(s, "leave a toast", func(ctx context.Context, tg *chromedp.Target) (cdp.Empty, error) {
			return cdp.Call(ctx, tg, network.SetCookie, network.SetCookieParams{Name: "toast", Value: v, URL: s.base, Path: "/"})
		})
		s.open("/settings")
	}
	const shown = `[data-hook=toast].float`
	leave("toast.store_disconnected")
	s.eventually("the toast floats", func(context.Context) bool { return s.count(shown) == 1 })
	started := time.Now()
	s.eventually("the toast goes", func(context.Context) bool { return s.count(shown) == 0 })
	gone := time.Since(started)

	leave("toast.store_not_ended")
	time.Sleep(gone + time.Second)
	s.wantContains(shown, "Sign out everywhere")
	s.open("/settings")
	if s.count(shown) != 0 {
		t.Error("it's on the next page too")
	}
}

// A title of one word wider than the toast breaks, so Undo stays beside
// it and in reach.
func TestToastKeepsUndo(t *testing.T) {
	s := start(t)
	s.emulate(tourSetup{name: "narrow", width: 280, height: 653, mobile: true})
	const title = "Rindfleischetikettierungsueberwachungsaufgabenuebertragungsgesetz"
	s.addByHand("movie", title, "start", "")
	s.tapToLoad(saveForm)
	s.tap(topDone)
	s.tapToLoad(`[role=dialog] button[name=score][value="6"]`)
	s.wantContains("[data-hook=toast]", title)
	if out := step(s, "Undo's place", chromedp.Evaluate[string](`(() => {
		const box = e => e.getBoundingClientRect(), t = box(document.querySelector("[data-hook=toast]")), u = box(document.querySelector("[data-hook=toast] button"));
		return t.left >= 0 && t.right <= innerWidth && u.left >= t.left && u.right <= t.right && u.height < 60 ? "" : JSON.stringify([innerWidth, t, u]);
	})()`)); out != "" {
		t.Errorf("Undo isn't in view: %s", out)
	}
	s.tapToLoad("[data-hook=toast] button")
	if s.count(topDone) != 1 {
		t.Error("Undo didn't take the finish back")
	}
}
