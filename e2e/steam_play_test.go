package e2e

import (
	"strings"
	"testing"
)

const playOffer = `[data-hook=play-offer]`

// Steam play of a paused game goes where the inbox is told, and its Undo
// brings the question back; one that could go to several asks which.
func TestSteamPlay(t *testing.T) {
	s := start(t, seeded)
	s.open("/inbox?show=played")
	offers := s.count(`button[name=resume]`)
	row := `li:has(button[name=resume])`
	entry := s.attr(row+` [data-hook=title]`, "href")
	s.tapToLoad(row + ` button[name=resume]`)
	if n := s.count(`button[name=resume]`); n != offers-1 {
		t.Errorf("%d paused games wait, want %d", n, offers-1)
	}
	s.tapToLoad(`[data-toast] form[action="` + entry + `/undo"] button`)
	if n := s.count(`button[name=resume]`); n != offers {
		t.Errorf("%d paused games wait after Undo, want %d", n, offers)
	}

	s.tapToLoad(row + ` [data-hook=title]`)
	s.tapToLoad(playOffer + ` button[name=to][value]:not([value=skip], [value=new])`)
	if s.count(playOffer) != 0 {
		t.Error("the game's page still asks")
	}

	s.open("/inbox")
	s.tapToLoad(`a[href*="/play?show="]`)
	s.tap(`label:has(input[name=to][value=new])`)
	s.tapToLoad(`main form button.primary`)
	if got := s.path(); !strings.HasPrefix(got, "/inbox") {
		t.Errorf("answered on to %s", got)
	}
	if n := s.count(`a[href*="/play?show="]`); n != 0 {
		t.Errorf("%d games still ask which", n)
	}
}
