package e2e

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/chromedp/chromedp"
)

// A page another site opens is never compressed, even once the service
// worker fetches navigations: compressed sizes of a page loaded with
// guesses in its URL could give away what's beside them (BREACH).
func TestCrossSitePagesUncompressed(t *testing.T) {
	s := start(t)

	// The app behind a proxy that notes, for each /library request, how
	// the browser said it came and whether the app compressed it.
	var mu sync.Mutex
	var seen []string
	target := &url.URL{Scheme: "http", Host: "app"}
	proxy := httptest.NewServer(&httputil.ReverseProxy{Transport: s.app.transport,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Host = r.In.Host
			r.Out.Header.Set("Tailscale-User-Login", login)
			r.Out.Header.Set("Accept-Language", "en")
		},
		ModifyResponse: func(res *http.Response) error {
			if res.Request.URL.Path == "/library" {
				mu.Lock()
				seen = append(seen, fmt.Sprintf("%s %s: %q", res.Request.Header.Get("Sec-Fetch-Site"),
					res.Request.URL.Query().Get("q"), res.Header.Get("Content-Encoding")))
				mu.Unlock()
			}
			return nil
		}})
	t.Cleanup(proxy.Close)
	s.base = proxy.URL

	s.open("/")
	if !step(s, "service worker", chromedp.Evaluate[bool](`navigator.serviceWorker.ready.then(r => !!r.active)`, chromedp.EvalAwaitPromise)) {
		t.Fatal("service worker isn't active")
	}
	s.open("/library?q=typed") // the address bar: compressed
	if !step(s, "service worker control", chromedp.Evaluate[bool](`navigator.serviceWorker.controller !== null`)) {
		t.Fatal("the service worker doesn't control the page")
	}

	// Another site (localhost isn't 127.0.0.1's site) links to a page.
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><a id="go" href="%s/library?q=guess">go</a>`, proxy.URL)
	}))
	t.Cleanup(other.Close)
	step(s, "open the other site", chromedp.Navigate(strings.Replace(other.URL, "127.0.0.1", "localhost", 1)))
	step(s, "follow its link", chromedp.Click("#go"))
	s.eventually("the linked page to load", func(ctx context.Context) bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(strings.Join(seen, "\n"), "guess")
	})
	s.settle()
	if !step(s, "the worker fetched it", chromedp.Evaluate[bool](`performance.getEntriesByType("navigation")[0].workerStart > 0`)) {
		t.Error("the service worker didn't fetch the linked page")
	}

	mu.Lock()
	defer mu.Unlock()
	got := strings.Join(seen, "\n")
	for _, want := range []string{`typed: "gzip"`, `cross-site guess: ""`} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in what the app saw:\n%s", want, got)
		}
	}
	if strings.Contains(got, `guess: "gzip"`) {
		t.Errorf("a page another site opened was compressed:\n%s", got)
	}
}
