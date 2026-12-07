package e2e

import (
	"testing"
)

func TestUndoFromHistory(t *testing.T) {
	s := start(t)
	id := s.logDone("movie", "Copper Sky", 8, "")
	here := "/entries/" + id
	history := here + "/history"
	s.wantText("article.pass .score", "8")

	// Change the pass's score, then undo that from the history.
	s.tapToLoad(`article.pass a[href^="/passes/"][href$="/edit"]`)
	s.tap(scoreChip(5))
	s.tapToLoad(saveForm)
	s.wantText("article.pass .score", "5")

	s.tap(`[data-hook=item-menu] > summary`)
	s.tapToLoad(`[data-hook=item-menu] a[href="` + history + `"]`)
	changes := s.count(`.history-line`)
	latest := `ol.history:first-of-type > li:first-child > .history-line:first-of-type`
	s.wantContains(latest, "Score: 8 → 5")
	s.tapToLoad(latest + ` a[href^="` + history + `/"][href$="/undo"]`)
	s.wantContains("main form p", "Changed a pass")
	s.tapToLoad(`[data-hook=confirm]`)
	if p := s.path(); p != history {
		t.Errorf("after undoing: %s, want %s", p, history)
	}
	// The undo is a change too.
	if n := s.count(`.history-line`); n != changes+1 {
		t.Errorf("history has %d changes after the undo, want %d", n, changes+1)
	}
	s.wantContains(latest, "Score: 5 → 8")
	s.tapToLoad(`header a[href="` + here + `"]`)
	s.wantText("article.pass .score", "8")

	// Delete the pass (it asks first), then undo the delete.
	s.tapToLoad(`article.pass a[href^="/passes/"][href$="/edit"]`)
	s.tapToLoad(`a[href^="/passes/"][href$="/delete"]`)
	s.wantContains("main form p", "Copper Sky")
	s.tapToLoad(`[data-hook=confirm]`)
	if n := s.count("article.pass"); n != 0 {
		t.Fatalf("%d passes after deleting the only one", n)
	}
	s.open(history)
	s.tapToLoad(latest + ` a[href$="/undo"]`)
	s.tapToLoad(`[data-hook=confirm]`)
	s.open(here)
	s.wantText("article.pass .score", "8")
	s.wantText("header.item .tags-row .status", "Done")
}
