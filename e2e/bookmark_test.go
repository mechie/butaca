package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// battlenetSite stands in for account.battle.net in the tab, under the
// real one's Content-Security-Policy, and for any other site, and answers
// alerts. It returns the
// status its lists answer with, whether its games lack a field, and the last
// alert.
func battlenetSite(s *session) (status *atomic.Int64, changed *atomic.Bool, alert *atomic.Value) {
	s.t.Helper()
	status, changed, alert = &atomic.Int64{}, &atomic.Bool{}, &atomic.Value{}
	status.Store(http.StatusOK)
	alert.Store("")
	bodies := map[string]string{
		"/": "<!DOCTYPE html><title>Battle.net</title><p>Your account",
		"/api/games-and-subs": `{"gameAccounts":[{"titleId":17459,"localizedGameName":"Diablo® III","gameAccountName":"Private#1234",
			"gameAccountRegion":"EU","gameAccountStatus":"Good","lastPlayedDateMillis":1700000000000}]}`,
		"/api/classic-games": `{"classicGames":[{"localizedGameName":"Diablo® II","regionalGameFranchiseIconFilename":"diablo-ii.svg","cdKeys":["SECRETKEY"]}]}`,
	}
	step(s, "stand in for Battle.net", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, fetch.Enable, fetch.EnableParams{Patterns: []*fetch.RequestPattern{{URLPattern: "https://account.battle.net/*"}, {URLPattern: "https://elsewhere.example/*"}}})
		return err
	}))
	answer := func(call func(ctx context.Context, tg *chromedp.Target) error) {
		go chromedp.Run(s.ctx, chromedp.Func(call))
	}
	if err := chromedp.Listen(s.ctx, func(ev any) {
		switch ev := ev.(type) {
		case *fetch.EventRequestPaused:
			u, _ := url.Parse(ev.Request.URL)
			code, kind := int64(http.StatusOK), "text/html;charset=UTF-8"
			if strings.HasPrefix(u.Path, "/api/") {
				code, kind = status.Load(), "application/json"
			}
			body := bodies[u.Path]
			if changed.Load() {
				body = strings.ReplaceAll(body, "gameAccountStatus", "status")
			}
			answer(func(ctx context.Context, tg *chromedp.Target) error {
				_, err := cdp.Call(ctx, tg, fetch.FulfillRequest, fetch.FulfillRequestParams{RequestID: ev.RequestID, ResponseCode: code, Body: []byte(body), ResponseHeaders: []*fetch.HeaderEntry{
					{Name: "Content-Type", Value: kind},
					{Name: "Content-Security-Policy", Value: "default-src 'self' 'unsafe-inline' 'unsafe-eval' data: *.battle.net"},
					{Name: "Cross-Origin-Opener-Policy", Value: "same-origin"},
				}})
				return err
			})
		case *page.EventJavascriptDialogOpening:
			alert.Store(ev.Message)
			answer(func(ctx context.Context, tg *chromedp.Target) error {
				_, err := cdp.Call(ctx, tg, page.HandleJavaScriptDialog, page.HandleJavaScriptDialogParams{Accept: true})
				return err
			})
		}
	}); err != nil {
		s.t.Fatal(err)
	}
	return status, changed, alert
}

// The bookmark, dragged or copied from Battle.net's page here, reads the
// games on Battle.net's site and brings them back in one tap.
func TestStoreBookmark(t *testing.T) {
	s := start(t, seeded)
	status, changed, alert := battlenetSite(s)
	const store, link = "/settings/stores/battlenet", "[data-bookmark] a[href^='javascript:']"
	onBattlenet := func() {
		t.Helper()
		step(s, "Battle.net", chromedp.Navigate("https://account.battle.net/"))
	}
	run := func(bookmark string) {
		t.Helper()
		step(s, "tap the bookmark", chromedp.Evaluate[bool](`(setTimeout(() => { location.href = `+quoted(bookmark)+` }, 0), true)`))
	}
	at := func(prefix string) func(context.Context) bool {
		return func(ctx context.Context) bool {
			loc, err := chromedp.Run(ctx, chromedp.Location())
			return err == nil && strings.HasPrefix(loc, prefix)
		}
	}

	s.open(store)
	s.tapToLoad(`form[action="` + store + `/disconnect"] button`)
	s.open(store)
	step(s, "a clipboard", chromedp.Evaluate[bool](`(navigator.clipboard.writeText = t => { window.copied = t; return Promise.resolve() }, true)`))
	if got := s.attr("[data-bookmark] a[target=_blank]", "href"); got != "https://account.battle.net/" {
		t.Errorf("the account's page is at %q", got)
	}
	s.shot("bookmark")
	s.tap(link)
	s.eventually("copied", func(context.Context) bool { return s.count("[data-hook=toast]") == 1 })
	bookmark := step(s, "what was copied", chromedp.Evaluate[string](`window.copied`))
	key := s.bookmarkKey(bookmark)
	if !strings.HasPrefix(bookmark, "javascript:") || bookmark != s.attr(link, "href") {
		t.Fatalf("copied %.80q", bookmark)
	}

	onBattlenet()
	status.Store(http.StatusUnauthorized)
	run(bookmark)
	s.eventually("told to sign in", func(context.Context) bool { return strings.HasPrefix(alert.Load().(string), "Sign in to Battle.net") })
	status.Store(http.StatusInternalServerError)
	run(bookmark)
	s.eventually("told it failed", func(context.Context) bool { return strings.Contains(alert.Load().(string), "didn't give its games") })
	s.takeProblems() // those answers, logged as errors

	// Nor does it bring games without all it needs to tell them apart.
	status.Store(http.StatusOK)
	changed.Store(true)
	alert.Store("")
	run(bookmark)
	s.eventually("told they've changed", func(context.Context) bool { return strings.Contains(alert.Load().(string), "didn't give its games") })
	changed.Store(false)

	// With another key, as from a link on any site, nothing is sent.
	run(strings.Replace(bookmark, key, strings.Repeat("a", len(key)), 1))
	s.eventually("back in Butaca", at(s.base+store))
	s.settle()
	var got any
	if err := json.Unmarshal([]byte(s.value("textarea[name=input]")), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"gameAccounts": []any{map[string]any{"titleId": 17459.0, "localizedGameName": "Diablo® III", "gameAccountStatus": "Good", "gameAccountRegion": "EU", "lastPlayedDateMillis": 1700000000000.0}},
		"classicGames": []any{map[string]any{"localizedGameName": "Diablo® II", "regionalGameFranchiseIconFilename": "diablo-ii.svg"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("brought %v\nwant %v", got, want)
	}
	if s.count("[data-hook=paste][open]") != 1 || s.count(`form[action="`+store+`/disconnect"]`) != 0 {
		t.Error("games with another key were imported, or aren't shown")
	}
	if loc := step(s, "address", chromedp.Location()); strings.Contains(loc, "#") {
		t.Errorf("the games stay in the address: %.80s", loc)
	}

	// In a browser new to Butaca, whose first page is drawn again in its
	// time zone, they're sent once all the same.
	step(s, "a new browser", chromedp.Evaluate[bool](`(document.cookie = "tz=; Path=/; Max-Age=0", true)`))
	step(s, "elsewhere in the world", chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		_, err := cdp.Call(ctx, tg, emulation.SetTimezoneOverride, emulation.SetTimezoneOverrideParams{TimezoneID: "Pacific/Auckland"})
		return err
	}))
	var sent atomic.Int64
	if err := chromedp.Listen(s.ctx, func(ev any) {
		if ev, ok := ev.(*network.EventRequestWillBeSent); ok && ev.Request.Method == http.MethodPost {
			sent.Add(1)
		}
	}); err != nil {
		t.Fatal(err)
	}
	onBattlenet()
	run(bookmark)
	s.eventually("imported", func(ctx context.Context) bool {
		return at(s.base+store)(ctx) && s.count(`form[action="`+store+`/disconnect"]`) == 1
	})

	if n := sent.Load(); n != 1 {
		t.Errorf("sent %d times", n)
	}

	// Tapped anywhere else, it goes to the account's page and calls nothing
	// there, or that site could read the key.
	step(s, "another site", chromedp.Navigate("https://elsewhere.example/"))
	alert.Store("")
	run(bookmark)
	s.eventually("Battle.net", at("https://account.battle.net/"))
	if said := alert.Load().(string); said != "" {
		t.Errorf("said %q on another site", said)
	}
	s.takeProblems()
}

func quoted(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// bookmarkKey is the key in a bookmark's address.
func (s *session) bookmarkKey(bookmark string) string {
	s.t.Helper()
	key := s.attr("[data-bookmark]", "data-bookmark")
	if key == "" || !strings.Contains(bookmark, key) {
		s.t.Fatal("the bookmark lacks its key")
	}
	return key
}
