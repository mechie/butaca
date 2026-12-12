//go:build site && live

package site

import (
	"context"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// TestSiteLive adds a book from Open Library and an anime from AniList in
// the browser, as a visitor would: the providers answer the worker's
// requests, covers download into fs.js, and both outlive the worker. It
// calls the real APIs (a dozen requests): make site, then
// cd e2e && go test -tags site,live -run TestSiteLive ./site.
func TestSiteLive(t *testing.T) {
	var newSchema atomic.Bool
	srv := httptest.NewServer(pages(&newSchema))
	t.Cleanup(srv.Close)
	base := srv.URL
	ctx := browser(t)

	run(t, ctx, "landing", chromedp.Navigate(base+"/"))
	run(t, ctx, "open the demo", chromedp.Click(chromedp.CSS("[data-open]")))
	run(t, ctx, "home", chromedp.WaitVisible(chromedp.CSS("nav a[href='/library']")))

	const cover = `[...document.querySelectorAll('img[src^="/covers/"]')].some(i => i.complete && i.naturalWidth > 0)`
	var added []string
	for _, w := range []struct{ typ, q string }{{"book", "Dune Frank Herbert"}, {"show", "Cowboy Bebop"}} {
		open(t, ctx, base+"/add?type="+w.typ+"&q="+url.QueryEscape(w.q))
		waitLong(t, ctx, w.typ+" results", `!!document.querySelector("li[data-key] details summary")`, false)
		waitLong(t, ctx, w.typ+" result pictures", `[...document.querySelectorAll("li[data-key] img")].some(i => i.complete && i.naturalWidth > 1)`, false)
		eval[bool](t, ctx, `(() => {
			const d = document.querySelector("li[data-key] details");
			d.open = true;
			d.querySelector('button[name=then][value=none]').click();
			return true;
		})()`)
		waitLong(t, ctx, "the added "+w.typ, `location.pathname.startsWith("/entries/")`, false)
		run(t, ctx, "entry page", chromedp.WaitVisible(chromedp.CSS("nav a[href='/library']")))
		entry := eval[string](t, ctx, `location.pathname`)
		added = append(added, entry)
		waitLong(t, ctx, w.typ+"'s cover", cover, true)
	}

	stopWorkers(t, ctx)
	for _, entry := range added {
		open(t, ctx, base+entry)
		waitLong(t, ctx, "the cover after the worker restarted", cover, false)
	}
}

// waitLong waits up to a minute for js to hold, reloading the page every
// few seconds if asked (a background job's result shows on the next load).
func waitLong(t *testing.T, ctx context.Context, what, js string, reload bool) {
	t.Helper()
	for i := range 120 {
		if ok, err := chromedp.Run(ctx, chromedp.Evaluate[bool](js)); err == nil && ok {
			return
		}
		if reload && i%10 == 9 {
			_, _ = chromedp.Run(ctx, chromedp.Reload())
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
