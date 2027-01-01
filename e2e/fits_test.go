package e2e

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

const (
	backlogTitles = `ol.backlog [data-hook=title]`
	pickedTitle   = `#surprise-pick [data-hook=title]`
	another       = `[data-hook=another]`
)

// A time picked in the backlog's menu lists what fits in it, and Surprise
// me picks from that list, over it: another each time, then its Start.
func TestFitsTonight(t *testing.T) {
	s := start(t, seeded)
	s.open("/backlog")
	all := s.count(backlogTitles)
	s.tap(`[data-hook=fits] > summary`)
	s.tapToLoad(`[data-hook=fits] a[href="/backlog?fits=120"]`)
	fit := s.texts(backlogTitles)
	if len(fit) < 3 || len(fit) >= all {
		t.Fatalf("%d of %d fit in two hours", len(fit), all)
	}
	s.wantContains(`[data-hook=unknown]`, "no known length")

	pick := func() {
		t.Helper()
		s.tap(`[data-hook=surprise]`)
		s.eventually("the pick", func(context.Context) bool { return s.count(`.sheet `+pickedTitle) == 1 })
	}
	pick()
	// The title ends short of the close button, so a tap there shuts it.
	s.tap(`.sheet [data-hook=close]`)
	s.eventually("the sheet to shut", func(context.Context) bool { return s.count(`.sheet`) == 0 })
	if p := s.path(); p != "/backlog?fits=120" {
		t.Errorf("shutting the sheet went to %s", p)
	}
	pick()
	picked := []string{s.text(pickedTitle)}
	next := func() {
		t.Helper()
		was := picked[len(picked)-1]
		s.eventually("another", func(ctx context.Context) bool { return s.textNow(ctx, pickedTitle) != was })
		picked = append(picked, s.text(pickedTitle))
		s.eventually("it to be read out", func(ctx context.Context) bool { return s.textNow(ctx, `.sheet [aria-live]`) == picked[len(picked)-1] })
	}
	s.tap(another)
	next()
	// From the keyboard, the button keeps the focus.
	for len(picked) < len(fit) {
		step(s, "press it again", chromedp.SendKeys(chromedp.CSS(another), kb.Enter))
		next()
		if !step(s, "focus", chromedp.Evaluate[bool](`document.activeElement.matches("`+another+`")`)) {
			t.Error("the button lost the focus")
		}
	}
	slices.Sort(picked)
	slices.Sort(fit)
	if !slices.Equal(picked, fit) {
		t.Errorf("picked %v, want each of %v", picked, fit)
	}
	if p := s.path(); p != "/backlog?fits=120" {
		t.Errorf("the page under the sheet is at %s", p)
	}
	entry := s.attr(pickedTitle, "href")
	s.tapToLoad(`#surprise-start`)
	if p := s.path(); p != entry+"/start" {
		t.Errorf("Start went to %s, want %s/start", p, entry)
	}
}

// More of the backlog loading under a pick's sheet leaves the pick's place
// alone, so none repeats.
func TestSurpriseMeAsListGrows(t *testing.T) {
	s := start(t, seeded, batchOf10)
	release := s.hold(func(r *http.Request) bool { return r.URL.Query().Get("from") != "" })
	s.open("/backlog")
	s.tap(`[data-hook=surprise]`)
	const place = `#surprise-pick input[type=hidden]`
	s.eventually("the pick", func(context.Context) bool { return s.count(`.sheet `+pickedTitle) == 1 })
	before, rows := s.attr(place, "value"), s.count(backlogTitles)
	release()
	s.eventually("more rows", func(context.Context) bool { return s.count(backlogTitles) > rows })
	s.settle()
	if got := s.attr(place, "value"); got != before {
		t.Errorf("the next pick is %s, was %s before more rows came", got, before)
	}
}

// Without JavaScript the pick is a page, and another one the next.
func TestSurpriseMeNoJS(t *testing.T) {
	s := start(t, seeded, withoutJS)
	s.open("/backlog?type=movie")
	s.tap(`[data-hook=fits] > summary`)
	s.tapToLoad(`[data-hook=fits] a[href="/backlog?fits=120&type=movie"]`)
	s.tapToLoad(`[data-hook=surprise]`)
	first, at := s.text(pickedTitle), s.path()
	s.open(at)
	if again := s.text(pickedTitle); again != first {
		t.Errorf("reloaded, the pick is %s, was %s", again, first)
	}
	s.tapToLoad(another)
	if second := s.text(pickedTitle); second == first {
		t.Errorf("another one is %s again", second)
	}
	u, err := url.Parse(s.path())
	if err != nil {
		t.Fatal(err)
	}
	if q := u.Query(); u.Path != "/backlog/surprise" || q.Get("type") != "movie" || q.Get("fits") != "120" {
		t.Errorf("another one is at %s", u)
	}
	s.tapToLoad(`main ~ * a[href^="/backlog?"], header a[href^="/backlog?"]`)
	if p := s.path(); !strings.HasPrefix(p, "/backlog?fits=120") {
		t.Errorf("back to %s", p)
	}
}

// An item opened from a pick's own page links back to the backlog.
func TestSurpriseMePage(t *testing.T) {
	s := start(t, seeded)
	s.open("/backlog?fits=120")
	s.open("/backlog/surprise?fits=120")
	if p := s.path(); !strings.Contains(p, "seed=") {
		t.Errorf("a pick at %s, with no seed", p)
	}
	first := s.text(pickedTitle)
	s.tap(another)
	s.eventually("another", func(ctx context.Context) bool { return s.textNow(ctx, pickedTitle) != first })
	s.eventually("it to be read out", func(ctx context.Context) bool {
		return s.textNow(ctx, `body > [aria-live]`) == s.textNow(ctx, pickedTitle)
	})
	s.tapToLoad(pickedTitle)
	s.wantText(`a[data-back]`, "Backlog")
	if h := s.attr(`a[data-back]`, "href"); h != "/backlog?fits=120" {
		t.Errorf("back to %s", h)
	}
}
