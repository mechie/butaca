package e2e

import (
	"context"
	"testing"
)

// Selectors for an item page's top actions (the div after the header).
const (
	topActions = `[data-hook=main-actions]`
	startLink  = topActions + ` a[href$="/start"]`
	doneSheet  = topActions + ` a[href^="/entries/"][href$="/finish"]`
	logDone    = topActions + ` a[href$="/log?status=done"]`
	logPast    = `#watches a[href$="/log?status=done"]`
	topDone    = topActions + ` a[href^="/passes/"][href*="/finish?back="]`
	repeatBox  = `input[type=checkbox][name=is_repeat]`
	previous   = `[data-hook=previous-pass]`
)

// The item page offers what fits where the item stands, and a second
// time through names the first instead of asking whether it's a repeat.
func TestActionsFollowStateAndRepeats(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Velvet Tide", "none", "2015")
	id := s.entryID()
	here := "/entries/" + id

	// Never started: start it, or log it as already finished.
	if s.count(startLink) != 1 || s.count(doneSheet) != 1 || s.count(topDone) != 0 {
		t.Errorf("not started: start %d, already finished %d, done %d; want 1, 1, 0", s.count(startLink), s.count(doneSheet), s.count(topDone))
	}
	// The first time can be marked as seen before (not logged here).
	s.allDetails(doneSheet)
	if s.count(repeatBox) != 1 || s.count(previous) != 0 {
		t.Errorf("first log: repeat box %d, previous %d; want 1, 0", s.count(repeatBox), s.count(previous))
	}
	s.tapToLoad(saveForm)
	if p := s.path(); p != here {
		t.Fatalf("after logging: %s, want %s", p, here)
	}

	// Finished: start again or log another; the sheet names the last time.
	if s.count(startLink) != 1 || s.count(logDone) != 1 || s.count(logPast) != 0 {
		t.Errorf("finished: start %d, log another %d, in history %d; want 1, 1, 0", s.count(startLink), s.count(logDone), s.count(logPast))
	}
	s.tapToLoad(startLink)
	if s.count(repeatBox) != 0 || s.count(previous) != 1 {
		t.Errorf("second log: repeat box %d, previous %d; want 0, 1", s.count(repeatBox), s.count(previous))
	}
	// Starting asks for no finish or score, and its date is today until
	// Today is turned off; turned back on, the picker shows today again.
	if n := s.count(`main input[name=finished_y], main input[name=score]`); n != 0 {
		t.Errorf("the start sheet asks for a finish or score (%d)", n)
	}
	today := s.date("main", "started")
	if s.count(`main fieldset[inert]`) != 1 {
		t.Error("with Today on, the picker can still be reached")
	}
	s.setDate("main", "started", "2020", "3", "")
	if s.count(`main fieldset[inert]`) != 0 {
		t.Error("with Today off, the picker can't be reached")
	}
	s.tap(`main label:has(input[role=switch])`)
	s.eventually("Today back on", func(context.Context) bool { return s.count(`main fieldset[inert]`) == 1 })
	if got := s.date("main", "started"); got != today {
		t.Errorf("Today back on: picker shows %v, want %v", got, today)
	}
	s.tapToLoad(saveForm)

	// In progress: finish (or pause) the current pass; nothing to start
	// and no backlog. Logging a past time moves to the history.
	if s.count(topDone) != 1 || s.count(startLink) != 0 || s.count(logDone) != 0 || s.count(logPast) != 1 {
		t.Errorf("in progress: done %d, start %d, log %d, in history %d; want 1, 0, 0, 1",
			s.count(topDone), s.count(startLink), s.count(logDone), s.count(logPast))
	}
	if n := s.count(topActions + ` form[action$="/backlog"]`); n != 0 {
		t.Errorf("in progress, still offers the backlog (%d)", n)
	}
	if n := s.count(`article[id^=pass-] a[href*="/finish"]`); n != 0 {
		t.Errorf("history repeats the top Done (%d)", n)
	}
	s.tap(topDone)
	s.tapToLoad(`[role=dialog] button[name=score][value="8"]`)
	if p := s.path(); p != here {
		t.Errorf("after finishing: %s, want %s", p, here)
	}
	if n := s.count(`article[id^=pass-]`); n != 2 {
		t.Errorf("%d passes, want 2", n)
	}
}

// Every score picker fits a small phone: no sideways scrolling, and the
// ten buttons are the same width.
func TestScoreGridFitsSmallScreens(t *testing.T) {
	s := start(t, withViewport(320, 640))
	s.addByHand("board_game", "Harbour Masters", "none", "")
	s.tap(`[data-hook=change-score] > summary`)
	widths := s.numbers(`Array.from(document.querySelectorAll('button[name=score]:not([value="0"], [value=none])')).map(b => b.getBoundingClientRect().width)`)
	if len(widths) != 10 {
		t.Fatalf("%d score buttons, want 10", len(widths))
	}
	for _, w := range widths[1:] {
		if d := w - widths[0]; d > 0.5 || d < -0.5 {
			t.Errorf("uneven score buttons: %v", widths)
			break
		}
	}
	if o := s.numbers(`[document.documentElement.scrollWidth - document.documentElement.clientWidth]`); o[0] > 0 {
		t.Errorf("page scrolls sideways by %vpx", o[0])
	}
}
