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
	s.tapToLoad(`a.button[href="` + here + `?edit=1"]`)
	s.tapToLoad(`article.pass a[href^="/passes/"][href$="/edit"]`)
	s.tap(scoreChip(5))
	s.tapToLoad(saveForm)
	s.wantText("article.pass .score", "5")

	s.tapToLoad(`a.button[href="` + here + `?edit=1"]`)
	s.tapToLoad(`a.button[href="` + history + `"]`)
	changes := s.count(`ol.history > li`)
	latest := `ol.history > li:first-child`
	s.wantContains(latest+` dl.changes`, "score 8 5")
	s.tapToLoad(latest + ` a.button[href^="` + history + `/"][href$="/undo"]`)
	s.wantContains("main form p", "Changed · pass")
	s.tapToLoad(`main form button.danger`)
	if p := s.path(); p != history {
		t.Errorf("after undoing: %s, want %s", p, history)
	}
	// The undo is a change too.
	if n := s.count(`ol.history > li`); n != changes+1 {
		t.Errorf("history has %d changes after the undo, want %d", n, changes+1)
	}
	s.wantContains(latest+` dl.changes`, "score 5 8")
	s.tapToLoad(`p.lead a[href="` + here + `"]`)
	s.wantText("article.pass .score", "8")

	// Delete the pass (it asks first), then undo the delete.
	s.tapToLoad(`a.button[href="` + here + `?edit=1"]`)
	s.tapToLoad(`article.pass a.danger[href^="/passes/"][href$="/delete"]`)
	s.wantContains("main form p", "Copper Sky")
	s.tapToLoad(`main form button.danger`)
	if n := s.count("article.pass"); n != 0 {
		t.Fatalf("%d passes after deleting the only one", n)
	}
	s.open(history)
	s.tapToLoad(latest + ` a.button[href$="/undo"]`)
	s.tapToLoad(`main form button.danger`)
	s.open(here)
	s.wantText("article.pass .score", "8")
	s.wantText("header.item .meta .status", "Done")
}
