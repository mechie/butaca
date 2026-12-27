package e2e

import (
	"context"
	"testing"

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
