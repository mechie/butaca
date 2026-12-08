package e2e

import (
	"strings"
	"testing"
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
