package e2e

import "testing"

// People fields become chips: who'd be new shows before saving, an alias
// for a group becomes a chip for each, and the empty field offers who
// usually comes along.
func TestPeopleChips(t *testing.T) {
	s := start(t)
	const field, chips, fresh = `input[name=companions]`, `[data-hook$=person-chip]`, `[data-hook=new-person-chip]`
	usual := `[role=listbox] [role=option]`

	s.addByHand("movie", "Harbor Lights", "done", "")
	s.typeIn(field, "Riley")
	if s.count(`[data-hook=make][data-value="Riley"]`) != 1 {
		t.Error("no offer to add Riley as someone new")
	}
	s.typeIn(field, ",Morgan\r")
	if n := s.count(fresh); n != 2 {
		t.Errorf("%d chips marked new, want Riley and Morgan", n)
	}
	s.tapToLoad(saveForm)
	s.wantText("article[id^=pass-] [data-hook=people]", "With Morgan Riley")

	// Both become "the twins".
	twins := []string{s.attr(`article[id^=pass-] [data-hook=people] a`, "href"), s.attr(`article[id^=pass-] [data-hook=people] a:nth-of-type(2)`, "href")}
	for _, p := range twins {
		s.open(p + "?edit=1")
		s.typeIn(`input[name=aliases]`, "the twins")
		s.tapToLoad(`form[action="` + p + `/edit"] [data-hook=save]`)
	}

	s.addByHand("movie", "Night Ferry", "done", "")
	s.tap(field)
	if n := s.count(usual); n != 2 {
		t.Errorf("the empty field offers %d people, want Morgan and Riley", n)
	}
	s.typeIn(field, "the tw")
	s.wantContains(`[role=listbox] [data-value="the twins"]`, "Morgan + Riley")
	s.typeIn(field, "\r")
	if n, m := s.count(chips), s.count(fresh); n != 2 || m != 0 {
		t.Errorf("the alias made %d chips (%d new), want two people already known", n, m)
	}
	// Someone new, then Backspace takes them off again.
	s.typeIn(field, "Casey\r")
	if n := s.count(fresh); n != 1 {
		t.Errorf("%d chips marked new after Casey", n)
	}
	s.typeIn(field, "\b")
	if n := s.count(chips); n != 2 {
		t.Errorf("%d chips after Backspace, want 2", n)
	}
	s.tapToLoad(saveForm)
	s.wantText("article[id^=pass-] [data-hook=people]", "With Morgan Riley")

	// Together twice now, the twins are the usual pick: one tap for both.
	s.addByHand("movie", "Glass Orchard", "done", "")
	s.tap(field)
	if got := s.attr(usual, "data-value"); got != "the twins" {
		t.Errorf("first usual pick %q, want the twins", got)
	}
	s.tap(usual + `[data-value="the twins"]`)
	if n := s.count(chips); n != 2 {
		t.Errorf("%d chips from the usual pick, want 2", n)
	}
	s.tapToLoad(saveForm)
	s.wantText("article[id^=pass-] [data-hook=people]", "With Morgan Riley")
}
