package e2e

import (
	"context"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
)

// TestStripArrows: with a mouse, a strip wider than the page gets an
// arrow at each end it can scroll to, and the arrow scrolls it.
func TestStripArrows(t *testing.T) {
	s := start(t, seeded)
	step(s, "a desktop with a mouse", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		if _, err := cdp.Call(ctx, tg, emulation.SetTouchEmulationEnabled, emulation.SetTouchEmulationEnabledParams{Enabled: false}); err != nil {
			return err
		}
		_, err := cdp.Call(ctx, tg, emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{Width: 1100, Height: 800, DeviceScaleFactor: 1})
		return err
	}))
	s.open("/")
	const wrap = "main [data-hook=strip]:has(nav)"
	// Headless Chrome reports no mouse, so the arrows wait for one to move.
	if s.count(wrap+" [data-hook=strip-next]") != 1 {
		t.Fatal("the strip has no arrows")
	}
	step(s, "move the mouse", chromedp.MouseEvent(input.DispatchMouseEventTypeMouseMoved, 600, 400))
	if s.count(wrap+".can-next:not(.can-prev)") != 1 {
		t.Fatalf("the type strip at its start: %q", s.attr(wrap, "class"))
	}
	s.tap(wrap + " [data-hook=strip-next]")
	s.eventually("the strip to scroll", func(context.Context) bool { return s.count(wrap+".can-prev") == 1 })
	s.tap(wrap + " [data-hook=strip-prev]")
	s.eventually("the strip back at its start", func(context.Context) bool { return s.count(wrap+":not(.can-prev)") == 1 })
}
