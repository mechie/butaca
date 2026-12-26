package e2e

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/chromedp/chromedp"
)

// playHistories are the demo's games with a history of each kind: the
// charts it has, and how many lines are listed when nothing is opened.
var playHistories = []struct {
	title              string
	days, months, rest bool
	rows               int
}{
	{title: "Paper Submarine", rows: 1},
	{title: "Moth Courier", rows: 2},
	{title: "Tin Orchard", rows: 1},
	{title: "Lantern Market", days: true},
	{title: "Midnight Freight", days: true, months: true},
	{title: "Copper Canyon Line", months: true, rows: 1},
	{title: "Static Kingdom", months: true},
	{title: "Salt Road", months: true, rest: true},
}

// Every kind of play history fits the narrowest phone, and opens to its
// numbers, with JavaScript or without, in Catalan too.
func TestPlayHistory(t *testing.T) {
	playHistoriesIn(t, "ca", withViewport(320, 640))
}

func TestPlayHistoryWithoutJS(t *testing.T) {
	playHistoriesIn(t, "no-js", withViewport(320, 640), withoutJS)
}

func playHistoriesIn(t *testing.T, name string, opts ...option) {
	s := start(t, append(opts, seeded)...)
	if !s.c.noJS {
		s.open("/settings")
		s.tapToLoad("input[name=locale][value=ca] + span")
	}
	const card = "[data-hook=play-history]"
	for _, h := range playHistories {
		s.open("/library?q=" + url.QueryEscape(h.title))
		s.tapToLoad(`main [data-hook=title][href^="/entries/"], main .row a[href^="/entries/"]`)
		for sel, want := range map[string]bool{"[data-hook=play-days]": h.days, "[data-hook=most-month]": h.months, "[data-hook=play-rest]": h.rest} {
			if got := s.count(card+" "+sel) > 0; got != want {
				t.Errorf("%s: %s: %v, want %v", h.title, sel, got, want)
			}
		}
		if n := s.count(card + " .ph-card > section > .ph-list > li"); n != h.rows {
			t.Errorf("%s: %d lines, want %d", h.title, n, h.rows)
		}
		s.fullShot(name, h.title)
		if h.months {
			year := card + " [data-hook=play-year]:last-of-type"
			s.tap(year + " > summary")
			if s.count(year+"[open] [data-hook=play-row]") == 0 {
				t.Errorf("%s: a year opened shows no months", h.title)
			}
		}
		if h.days {
			days := card + " [data-hook=play-days]"
			if s.count(days+"[open]") == 0 {
				s.tap(days + " > summary")
			}
			s.tap(days + "[open] [data-hook=more-days] > summary")
			if n := s.count(days + " [data-hook=more-days][open] [data-hook=play-row]"); n == 0 {
				t.Errorf("%s: no more days to show", h.title)
			}
		}
		if h.months || h.days {
			s.fullShot(name, h.title+" open")
		}
		if over := step(s, "width", chromedp.Evaluate[int64](`document.documentElement.scrollWidth - innerWidth`)); over > 0 {
			t.Errorf("%s: scrolls sideways by %dpx", h.title, over)
		}
	}
}

// fullShot saves a picture of the whole page when BUTACA_QA_SHOTS asks.
func (s *session) fullShot(dir, name string) {
	s.t.Helper()
	shots := os.Getenv("BUTACA_QA_SHOTS")
	if shots == "" {
		return
	}
	png := step(s, "screenshot", chromedp.FullScreenshot(100))
	dir = filepath.Join(shots, "play-history-"+dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".png"), png, 0o644); err != nil {
		s.t.Fatal(err)
	}
}
