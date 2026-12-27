//go:build site

package site

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/chromedp"
)

// standIn answers for itch.io and for a Butaca on another address.
func standIn(t *testing.T, ctx context.Context) {
	t.Helper()
	run(t, ctx, "stand in for other sites", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, fetch.Enable, fetch.EnableParams{Patterns: []*fetch.RequestPattern{{URLPattern: "https://itch.io/*"}, {URLPattern: "https://butaca.example:8443/*"}, {URLPattern: "http://plain.example/*"}}})
		return err
	}))
	if err := chromedp.Listen(ctx, func(ev any) {
		if ev, ok := ev.(*fetch.EventRequestPaused); ok {
			go chromedp.Run(ctx, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
				_, err := cdp.Call(ctx, tg, fetch.FulfillRequest, fetch.FulfillRequestParams{RequestID: ev.RequestID, ResponseCode: http.StatusOK,
					Body: []byte("<!DOCTYPE html><title>Elsewhere</title>"), ResponseHeaders: []*fetch.HeaderEntry{{Name: "Content-Type", Value: "text/html"}}})
				return err
			}))
		}
	}); err != nil {
		t.Fatal(err)
	}
}

// A sign-in goes from a Butaca through /landing/connect/ to the store, and its
// answer back to that Butaca alone.
func TestConnect(t *testing.T) {
	if _, err := os.Stat(filepath.Join(dir, "landing", "connect", "index.html")); err != nil {
		t.Skip("no site: make site")
	}
	srv := httptest.NewServer(pages(&atomic.Bool{}))
	t.Cleanup(srv.Close)
	// A browser that gets no content stays on the page it was on.
	silent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	t.Cleanup(silent.Close)
	ctx := browser(t)
	standIn(t, ctx)
	start := func(to string) string {
		return srv.URL + "/landing/connect/#" + url.Values{"service": {"itch"}, "to": {to}, "client_id": {"abc"}, "state": {"n.1.m"}, "code_challenge": {"xyz"}}.Encode()
	}
	at := func() *url.URL {
		u, err := url.Parse(eval[string](t, ctx, `location.href`))
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	visible := func(step string) string {
		return `document.readyState === "complete" && [...document.querySelectorAll("main")].filter(m => m.checkVisibility()).map(m => m.dataset.step).join() === "` + step + `"`
	}
	// Each address is opened from another page: one that differs only after
	// its # isn't loaded again.
	leave := func() { run(t, ctx, "leave", chromedp.Navigate("about:blank")) }

	// Left from before: one that ran out, one in another tab, one unreadable.
	run(t, ctx, "the page", chromedp.Navigate(srv.URL+"/landing/connect/"))
	eval[bool](t, ctx, `(() => { for (const [state, age] of [["old", 3600001], ["older", 7200000], ["tab", 0]])
		localStorage.setItem("butaca-connect:" + state, JSON.stringify({service: "itch", to: "https://butaca.example:8443", at: Date.now() - age}));
		localStorage.setItem("butaca-connect:bad", "{"); return true })()`)
	run(t, ctx, "an answer that took too long", chromedp.Navigate(srv.URL+"/landing/connect/?code=c0de&state=old"))
	waitFor(t, ctx, "run out", visible("lost"))
	if left := eval[string](t, ctx, `Object.keys(localStorage).join()`); left != "butaca-connect:tab" {
		t.Errorf("sign-ins left: %q", left)
	}
	leave()

	run(t, ctx, "start", chromedp.Navigate(start("https://butaca.example:8443/ignored?x=1")))
	waitFor(t, ctx, "the question", visible("ask"))
	if host := eval[string](t, ctx, `[...document.querySelectorAll("[data-host]")].map(h => h.textContent).join("")`); host != "butaca.example:8443" {
		t.Errorf("it names %q", host)
	}
	run(t, ctx, "continue", chromedp.Click(chromedp.CSS(".connect:not([hidden]) [data-continue]")))
	waitFor(t, ctx, "itch.io", `location.host === "itch.io"`)
	q := at().Query()
	want := url.Values{"client_id": {"abc"}, "state": {"n.1.m"}, "code_challenge": {"xyz"}, "code_challenge_method": {"S256"},
		"response_type": {"code"}, "scope": {"profile:me profile:owned"}, "redirect_uri": {srv.URL + "/landing/connect/"}}
	if at().Path != "/user/oauth" || q.Encode() != want.Encode() {
		t.Errorf("itch.io is asked %s\nwant %s", at(), want.Encode())
	}

	// Someone else's answer goes nowhere, and doesn't use up this one's.
	run(t, ctx, "another's answer", chromedp.Navigate(srv.URL+"/landing/connect/?code=c0de&state=other"))
	waitFor(t, ctx, "nothing to go back to", visible("lost"))
	run(t, ctx, "the answer", chromedp.Navigate(srv.URL+"/landing/connect/?code=c0de&state=n.1.m&to=https://evil.example"))
	waitFor(t, ctx, "the Butaca it came from", `location.host === "butaca.example:8443"`)
	if got := at().RequestURI(); got != "/settings/stores/itch/callback?code=c0de&state=n.1.m" {
		t.Errorf("it brings %s", got)
	}
	// Declined there, and on a server without HTTPS.
	run(t, ctx, "start", chromedp.Navigate(start("http://plain.example")))
	waitFor(t, ctx, "the question", visible("ask"))
	run(t, ctx, "continue", chromedp.Click(chromedp.CSS(".connect:not([hidden]) [data-continue]")))
	waitFor(t, ctx, "itch.io", `location.host === "itch.io"`)
	run(t, ctx, "declined", chromedp.Navigate(srv.URL+"/landing/connect/?error=access_denied&state=n.1.m"))
	waitFor(t, ctx, "the Butaca told", `location.href === "http://plain.example/settings/stores/itch/callback?error=access_denied&state=n.1.m"`)

	// Until its Butaca answers, the page says where it's going.
	run(t, ctx, "a Butaca that doesn't answer", chromedp.Navigate(srv.URL+"/ca.html"))
	eval[bool](t, ctx, `(() => { localStorage.setItem("butaca-connect:silent", JSON.stringify({service: "itch", to: "`+silent.URL+`", at: Date.now()})); setTimeout(() => { location.href = "/landing/connect/?code=c0de&state=silent" }); return true })()`)
	waitFor(t, ctx, "where it's going", `[...document.querySelectorAll('[data-step="back"] a')].some(a => a.checkVisibility() && a.href === "`+silent.URL+`/settings/stores/itch/callback?code=c0de&state=silent")`)
	if left := eval[string](t, ctx, `Object.keys(localStorage).sort().join()`); left != "butaca-connect:n.1.m,butaca-connect:silent,butaca-connect:tab" {
		t.Errorf("sign-ins left: %q", left)
	}

	// What isn't a Butaca's address, or isn't all there.
	for _, bad := range []string{"javascript:alert(1)", "data:text/html,x", "butaca.example", "ftp://butaca.example", ""} {
		leave()
		run(t, ctx, "start for "+bad, chromedp.Navigate(start(bad)))
		waitFor(t, ctx, "refused "+bad, visible("lost"))
	}
	leave()
	run(t, ctx, "opened by hand", chromedp.Navigate(srv.URL+"/landing/connect/"))
	waitFor(t, ctx, "nothing to do", visible("lost"))

	run(t, ctx, "an answer with a token", chromedp.Navigate(srv.URL+"/landing/connect/#access_token=t0ken&state=n.1.m"))
	waitFor(t, ctx, "the token gone", `!location.href.includes("t0ken") && `+visible("lost"))

	leave()
	run(t, ctx, "a browser in Catalan", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, emulation.SetUserAgentOverride, emulation.SetUserAgentOverrideParams{UserAgent: "test", AcceptLanguage: "ca-ES,en"})
		return err
	}))
	run(t, ctx, "start", chromedp.Navigate(start("https://butaca.example:8443")))
	waitFor(t, ctx, "the question in Catalan", visible("ask")+` && document.documentElement.lang === "ca" && document.querySelector("main:not([hidden])").closest("[lang]").lang === "ca"`)
	eval[bool](t, ctx, `(Storage.prototype.setItem = () => { throw new Error("blocked") }, true)`)
	run(t, ctx, "continue", chromedp.Click(chromedp.CSS(".connect:not([hidden]) [data-continue]")))
	waitFor(t, ctx, "why it can't", visible("blocked"))

	for _, src := range []string{start("https://butaca.example:8443"), "/landing/connect/?code=c0de&state=tab"} {
		run(t, ctx, "a page around "+src, chromedp.Navigate(srv.URL+"/ca.html"))
		eval[bool](t, ctx, `(() => { const f = document.createElement("iframe"); f.id = "around"; f.src = "`+src+`"; document.body.append(f); return true })()`)
		waitFor(t, ctx, "refused in a frame", `!!document.querySelector("#around").contentDocument.querySelector('.connect:not([hidden]) [data-step="lost"]:not([hidden])')`)
	}

	// The demo's worker leaves it to the site.
	run(t, ctx, "the demo's page", chromedp.Navigate(srv.URL+"/ca.html"))
	run(t, ctx, "open the demo", chromedp.Click(chromedp.CSS("[data-open]")))
	waitFor(t, ctx, "the demo", appPage+` && !!navigator.serviceWorker.controller`)
	run(t, ctx, "start", chromedp.Navigate(start("https://butaca.example:8443")))
	waitFor(t, ctx, "the question, past the worker", visible("ask"))
}
