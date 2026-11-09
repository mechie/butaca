package e2e

import (
	"context"
	"testing"

	"github.com/chromedp/cdproto/animation"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/chromedp"
)

// TestFoldsSlide checks that a long description opens and shuts by
// sliding (app.js), clipped while it moves, and ends as a plain <details>
// would: open with all of it and Less, shut with three lines and More.
func TestFoldsSlide(t *testing.T) {
	s := start(t, seeded)
	s.open("/library?q=Atlas+of+Rain")
	s.tapToLoad(`a.title[href^="/entries/"]`)
	const d = `details.description`
	state := func() string {
		t.Helper()
		return step(s, "fold state", chromedp.Evaluate[string](`(() => {
			const d = document.querySelector("details.description");
			return (d.open ? "open" : "shut") + "/" + (d.dataset.folding || "") + "/" + getComputedStyle(d).overflow;
		})()`))
	}
	height := func() float64 {
		t.Helper()
		return s.numbers(`[document.querySelector("details.description").getBoundingClientRect().height]`)[0]
	}
	// Slowed down, a tap leaves it moving long enough to look at.
	slow := func(rate float64) {
		t.Helper()
		step(s, "animation rate", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
			_, err := cdp.Call(ctx, tg, animation.SetPlaybackRate, animation.SetPlaybackRateParams{PlaybackRate: rate})
			return err
		}))
	}
	shut := height()
	slow(0.05)
	s.tap(d + ` summary`)
	if got := state(); got != "open/open/hidden" {
		t.Errorf("opening: %s, want open/open/hidden", got)
	}
	slow(1)
	s.settle()
	if got := state(); got != "open//visible" {
		t.Errorf("opened: %s", got)
	}
	open := height()
	if open <= shut {
		t.Errorf("opened to %.0fpx from %.0fpx", open, shut)
	}
	s.wantText(d+` .less`, "Less")

	slow(0.05)
	s.tap(d + ` summary`)
	if got := state(); got != "open/shut/hidden" {
		t.Errorf("shutting: %s, want open/shut/hidden (still open, clipped)", got)
	}
	slow(1)
	s.settle()
	if got := state(); got != "shut//visible" {
		t.Errorf("shut: %s", got)
	}
	if h := height(); h != shut {
		t.Errorf("shut to %.0fpx, was %.0fpx", h, shut)
	}
	s.wantText(d+` .more`, "More")
}

// TestMenuOverPage checks the menu drops down over the page, not under
// it: on the demo's Home, the strip and cards lie under its links, and
// none of them may cover a tap (reach fails if one does).
func TestMenuOverPage(t *testing.T) {
	s := start(t, seeded)
	s.open("/")
	s.tap(`details.menu summary`)
	for _, p := range []string{"/stats", "/rate", "/people", "/collections", "/trash", "/settings"} {
		s.reach(`details.menu a[href="` + p + `"]`)
	}
}
