package e2e

import (
	"strings"
	"testing"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// Quick-rating mode: from home, score one finished item, skip the next,
// and find the score in the library; a game's card also takes its
// completion.
func TestQuickRating(t *testing.T) {
	s := start(t)
	logDone := func(typ, title, year string) string {
		s.addByHand(typ, title, "done", "")
		s.setDate("main", "finished", year, "", "")
		s.tapToLoad(saveForm)
		return s.entryID()
	}
	older := logDone("movie", "Glass Harbor", "2023")
	newer := logDone("movie", "Paper Moons", "2024")
	card := func(id string) string { return `article [data-hook=title][href="/entries/` + id + `"]` }

	s.open("/")
	s.tapToLoad(`main a[href="/rate"]`)
	if s.count(card(newer)) != 1 {
		t.Fatalf("first card isn't the newest finished item (%s)", s.path())
	}
	s.wantContains("main", "2 to go")

	s.tapToLoad(`button[name=score][value="8"]`)
	if s.count(card(older)) != 1 {
		t.Fatalf("after scoring, the next card isn't the older item (%s)", s.path())
	}
	s.wantContains("[data-toast]", "Paper Moons: 8")

	s.tapToLoad(`button[name=skip]`)
	if n := s.count("main article"); n != 0 {
		t.Errorf("%d cards after skipping the last one", n)
	}
	s.wantContains("main", "You skipped 1.")

	s.tapToLoad(`[data-hook=tabs] a[href="/library"]`)
	s.wantText(row(newer)+" [data-hook=score]", "8")
	if s.count(row(older)+" [data-hook=score]") != 0 {
		t.Error("the skipped item has a score")
	}

	// Filters: no books finished, so nothing to rate.
	s.open("/rate")
	s.setToLoad(`form[action="/rate"] select[name=type]`, "book")
	if p := s.path(); !strings.Contains(p, "type=book") {
		t.Errorf("filtered to %s", p)
	}
	if n := s.count("main article"); n != 0 {
		t.Errorf("%d cards for books", n)
	}

	// A game's card asks for its completion, saved with the score.
	game := logDone("game", "Lantern Keep", "2025")
	s.open("/rate?type=game")
	if s.count(card(game)) != 1 {
		t.Fatalf("no card for the game (%s)", s.path())
	}
	s.tap(`label:has(input[name=completion][value=beaten]) span`)
	s.tapToLoad(`button[name=score][value="9"]`)
	s.wantContains("[data-toast]", "Lantern Keep: 9")
	s.open("/entries/" + game)
	s.wantContains("main", "Beaten")
}

// Something the user won't score: said in quick rating, it isn't asked
// for again, and its form takes it back.
func TestNoScore(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Glass Harbor", "done", "")
	s.setDate("main", "finished", "2023", "", "")
	s.tapToLoad(saveForm)
	id := s.entryID()
	mark := "[data-hook=no-score]"

	s.open("/rate")
	s.tapToLoad(`button[name=score][value=none]`)
	s.wantContains("[data-toast]", "No score for Glass Harbor")
	s.open("/")
	if n := s.count(`main a[href="/rate"]`); n != 0 {
		t.Error("home still asks to rate it")
	}
	s.open("/entries/" + id)
	if s.count(mark) != 1 {
		t.Fatal("the pass doesn't show it has no score")
	}

	s.tapToLoad(`[id^=pass-] a[href$="/edit"]`)
	if s.count(`input[name=score][value=none]:checked`) != 1 {
		t.Error("no score isn't picked in the pass's form")
	}
	s.tap(`label:has(input[name=score][value=""]) span`)
	s.tapToLoad(saveForm)
	if s.count(mark) != 0 {
		t.Error("still no score after picking Rate later")
	}
	s.open("/")
	if n := s.count(`main a[href="/rate"]`); n != 1 {
		t.Errorf("%d links to rate it on home, want 1", n)
	}
}

// The done sheet refused for its date keeps the rating tapped, and Enter
// saves it once the date is fixed.
func TestNoScoreKeptByEnter(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Paper Moons", "none", "")
	id := s.entryID()
	s.tapToLoad(`main a[href^="/entries/` + id + `/log"]`)
	s.tap(`label:has(input[name=status][value=in_progress]) span`)
	s.setDate("main", "started", "2025", "6", "")
	s.tapToLoad(saveForm)
	s.open(s.attr(`main a[href^="/passes/"][href*="/finish"]`, "href"))

	date, none := `main input[name=finished]`, `main .score-or-not button[name=score][value=none]`
	s.set(date, "2025-01-10")
	s.tapToLoad(none)
	s.wantRejected()
	if s.attr(none, "aria-pressed") != "true" {
		t.Fatal("the refused sheet doesn't show no score picked")
	}
	s.set(date, "2025-07-10")
	step(s, "Enter in the date", chromedp.WaitEvent(page.LoadEventFired, nil, chromedp.SendKeys(chromedp.CSS(date), kb.Enter, chromedp.NodeVisible)))
	s.checkPage()
	s.open("/entries/" + id)
	if s.count("[data-hook=no-score]") != 1 {
		t.Error("Enter didn't save no score")
	}
}
