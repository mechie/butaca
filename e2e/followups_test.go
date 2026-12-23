package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// passes counts the history entries on an item page.
const passes = `article[id^=pass-]`

// wantRejected takes the problems a rejected form leaves: its 422.
func (s *session) wantRejected() {
	s.t.Helper()
	s.wantStatus(http.StatusUnprocessableEntity)
}

// wantStatus takes the problems an answer with an error status leaves, as
// the network and the console report it, and fails on any other, or none.
func (s *session) wantStatus(status int64) {
	s.t.Helper()
	answered := false
	for _, p := range s.takeProblems() {
		switch {
		case strings.Contains(p, fmt.Sprintf("HTTP %d", status)):
			answered = true
		case !strings.Contains(p, fmt.Sprintf("status of %d", status)):
			s.t.Errorf("besides the %d: %s", status, p)
		}
	}
	if !answered {
		s.t.Errorf("no HTTP %d", status)
	}
}

// history goes back or forward and waits to be on path (query aside).
//
// It moves through the browser's own history (the Page domain), not by
// evaluating history.back() in the page: a page restored from the
// back/forward cache can replace the current one before Runtime.evaluate
// answers, and the evaluation then fails with "Inspected target navigated
// or closed". chromedp.NavigateBack would wait for a load event that a
// restored page never fires, hence polling the location instead.
func (s *session) history(dir, path string) {
	s.t.Helper()
	by := map[string]int64{"back": -1, "forward": 1}[dir]
	if by == 0 {
		s.t.Fatalf("history %q: want back or forward", dir)
	}
	step(s, dir, chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		h, err := cdp.Call(ctx, tg, page.GetNavigationHistory, cdp.Empty{})
		if err != nil {
			return err
		}
		i := h.CurrentIndex + by
		if i < 0 || i >= int64(len(h.Entries)) {
			return fmt.Errorf("no history entry to go %s to", dir)
		}
		_, err = cdp.Call(ctx, tg, page.NavigateToHistoryEntry, page.NavigateToHistoryEntryParams{EntryID: h.Entries[i].ID})
		return err
	}))
	s.eventually(dir+" to "+path, func(ctx context.Context) bool {
		loc, err := chromedp.Run(ctx, chromedp.Location())
		u, perr := url.Parse(loc)
		return err == nil && perr == nil && u.Path == path
	})
}

// A rewatch shows up in the year in review: the second logged time is a
// revisit, and so is a first time marked as seen before (not logged).
// The second log names the first instead of asking.
func TestRewatchCountedOnStats(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Velvet Tide", "done", "2015")
	s.setDate("main", "finished", "2025", "6", "")
	s.tapToLoad(saveForm)
	id := s.entryID()
	const revisited = `#numbers li strong`

	s.tapToLoad(logDone)
	if s.count(previous) != 1 || s.count(repeatBox) != 0 {
		t.Errorf("second log: previous %d, repeat box %d; want 1, 0", s.count(previous), s.count(repeatBox))
	}
	s.setDate("main", "finished", "2026", "1", "")
	s.tapToLoad(saveForm)
	s.open("/stats/2026")
	s.wantText(revisited, "1")
	s.open("/stats/2025")
	if s.count(revisited) != 0 {
		t.Error("the first time counts as a revisit")
	}

	// Mark the first time as seen before.
	// History lists the newest first, each pass with its Edit.
	s.open("/entries/" + id)
	s.open(s.attr(`article[id^=pass-]:last-of-type a[href^="/passes/"][href$="/edit"]`, "href"))
	if s.count(repeatBox) != 1 {
		t.Fatal("the first pass offers no repeat box")
	}
	s.tap(`label:has(` + repeatBox + `)`)
	s.tapToLoad(saveForm)
	s.open("/stats/2025")
	s.wantText(revisited, "1")
}

// What's typed in Catalan is read as Catalan: hours with a decimal comma,
// and the pages answer in Catalan, errors included.
func TestCatalanInput(t *testing.T) {
	s := start(t)
	s.open("/settings")
	s.tapToLoad(`form[action="/settings"] input[name=locale][value=ca] + span`)

	s.addByHand("game", "Tidebound", "done", "2024")
	s.extra("hours")
	s.typeIn(`input[name=hours]`, "12,5")
	s.setDate("main", "started", "2025", "3", "")
	s.setDate("main", "finished", "2025", "2", "")
	s.tapToLoad(saveForm)
	// Finished before it started: the error is in Catalan, the hours kept.
	s.wantRejected()
	s.wantContains("main", "No es pot acabar abans de començar.")
	if v := s.value(`input[name=hours]`); v != "12,5" {
		t.Errorf("hours after the error: %q, want 12,5", v)
	}
	s.setDate("main", "finished", "2025", "4", "")
	s.tapToLoad(saveForm)
	s.wantContains(passes+" [data-hook=facts]", "13h")
	s.wantContains("[data-hook=status]", "Acabat")
}

// The core flows, with JavaScript off: from the backlog through pausing,
// resuming and finishing on the item page, a tag, and quick rating.
func TestCoreFlowsWithoutJavaScript(t *testing.T) {
	s := start(t, withoutJS)
	s.addByHand("book", "Ninety Lanterns", "backlog", "")
	id := s.entryID()
	here := "/entries/" + id

	s.open("/backlog")
	s.tapToLoad(row(id) + ` a[href$="/start"]`)
	s.tapToLoad(saveForm)
	s.wantText("[data-hook=status]", "In progress")

	s.tapToLoad(topActions + ` form[action$="/status"]:has(input[value=paused]) button`)
	if p := s.path(); p != here {
		t.Errorf("after pausing: %s, want %s", p, here)
	}
	s.wantText("[data-hook=status]", "Paused")
	s.tapToLoad(topActions + ` form[action$="/status"]:has(input[value=in_progress]) button`)
	s.wantText("[data-hook=status]", "In progress")

	// Without scripts a cover is a link to its page.
	s.open("/")
	s.tapToLoad(`li[data-hook=tile] ` + entryLink(id))
	s.wantText("[data-hook=status]", "In progress")
	s.tapToLoad(topDone)
	s.tapToLoad(`button[name=score][value="0"]:not([hidden])`)
	s.wantText("[data-hook=status]", "Done")

	s.tap(`details:has(form[action="` + here + `/tags"]) > summary`)
	s.typeIn(`form[action="`+here+`/tags"] input[name=tag]`, "cosy")
	s.tapToLoad(`form[action="` + here + `/tags"] button`)
	s.wantContains("[data-hook=tags]", "cosy")

	// It finished without a score, so quick rating asks for one.
	s.open("/rate")
	s.tapToLoad(`button[name=score][value="7"]`)
	s.open(here)
	s.wantText(passes+" [data-hook=score]", "7")

	if v, ok := s.cookie("tz"); ok {
		t.Errorf("tz cookie %q is set, so scripts ran", v)
	}
}

// A rejected form comes back as typed, with what the sheet showed: the
// score, the companions, the notes, and the previous time.
func TestLogSheetErrorKeepsInput(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Paper Moons", "done", "")
	s.tapToLoad(saveForm)

	s.tapToLoad(logDone)
	s.setDate("main", "started", "2025", "5", "")
	s.setDate("main", "finished", "2025", "4", "")
	s.tap(scoreChip(8))
	s.typeIn(`input[name=companions]`, "Alex")
	s.typeIn(`textarea[name=notes]`, "Better the second time.")
	s.tapToLoad(saveForm)

	s.wantRejected()
	s.wantContains("main", "It can't finish before it started.")
	if s.count(`fieldset.date.invalid`) != 1 {
		t.Error("the date isn't marked invalid")
	}
	if s.count(`input[name=score][value="8"]:checked`) != 1 {
		t.Error("the score was lost")
	}
	// Alex comes back as a chip, still someone new.
	if n := s.count(`label:has(input[name=companions]) [data-hook=new-person-chip]`); n != 1 {
		t.Errorf("%d new companions after the error, want Alex", n)
	}
	if v := s.value(`textarea[name=notes]`); v != "Better the second time." {
		t.Errorf("notes %q", v)
	}
	if s.count(previous) != 1 || s.count(repeatBox) != 0 {
		t.Errorf("after the error: previous %d, repeat box %d; want 1, 0", s.count(previous), s.count(repeatBox))
	}
}

// A field that can't be right says so before anything is sent, as soon
// as it's been typed in.
func TestFieldsCheckBeforeSending(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Paper Moons", "done", "")
	s.setDate("main", "finished", "", "", "")
	s.typeIn(`main input[name=finished_y]`, "20x4")
	s.tap(saveForm)
	if p := s.path(); !strings.HasSuffix(p, "/log?status=done") {
		t.Fatalf("a bad year was sent: on %s", p)
	}
	if s.count(`input[name=finished_y]:user-invalid`) != 1 {
		t.Error("the year isn't marked")
	}
	s.set(`main input[name=finished_y]`, "2024")
	s.tapToLoad(saveForm)

	// A recommendation needs someone or something; the message goes once
	// either is given.
	form := `form[action="/entries/` + s.entryID() + `/recommendations"]`
	s.tap(`details:has(` + form + `) summary`)
	s.tap(form + ` button`)
	if got := s.validity(form + ` input[name=people]`); got != "Say who or what recommended it." {
		t.Errorf("empty recommendation says %q", got)
	}
	s.typeIn(form+` input[name=free_text]`, "a podcast")
	if got := s.validity(form + ` input[name=people]`); got != "" {
		t.Errorf("after typing, still %q", got)
	}
	s.tapToLoad(form + ` button`)
	s.wantContains("main", "a podcast")
}

// validity is the message a field would show if its form were sent.
func (s *session) validity(sel string) string {
	s.t.Helper()
	arg, _ := json.Marshal(sel)
	return step(s, "validity of "+sel, chromedp.Evaluate[string](`document.querySelector(`+string(arg)+`).validationMessage`))
}

// Going back and forward, or reloading, never sends a saved form again:
// the forms that led to the page aren't there to go back to.
func TestBackAfterSavingDoesNotResubmit(t *testing.T) {
	s := start(t)
	s.open("/library")
	s.addByHand("movie", "Midnight Tram", "done", "")
	s.tapToLoad(saveForm)
	id := s.entryID()
	if n := s.count(passes); n != 1 {
		t.Fatalf("%d passes after saving, want 1", n)
	}
	// history.back(), not NavigateBack: a page restored from the
	// back/forward cache fires no load event to wait for.
	s.history("back", "/library")
	s.history("forward", "/entries/"+id)
	step(s, "reload", chromedp.Reload())
	if n := s.count(passes); n != 1 {
		t.Errorf("%d passes after back, forward and reload, want 1", n)
	}
	s.open("/entries/" + id)
	if n := s.count(passes); n != 1 {
		t.Errorf("%d passes on a fresh load, want 1", n)
	}
}
