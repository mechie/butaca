package e2e

import "testing"

const servicePick = `details:has(input[name=service])`

// The service dropdown shows what's picked, and the playthrough and the
// library's filter have it.
func TestService(t *testing.T) {
	s := start(t, seeded)
	s.open("/library?type=game&platform=Switch")
	s.tapToLoad(`main a[href^="/entries/"]`)
	s.tapToLoad(`a[href^="/passes/"][href$="/edit"]`)
	s.wantText(servicePick+` > summary`, "Physical copy")
	s.tap(servicePick + ` > summary`)
	s.tap(`label:has(input[name=service][value=nintendo])`)
	if s.count(servicePick+`[open]`) != 0 {
		t.Error("still open after a tap")
	}
	s.wantText(servicePick+` > summary`, "Nintendo eShop")
	s.tapToLoad(`[data-hook=save]`)
	if got := s.attr(`[data-hook=facts] [title]`, "title"); got != "Nintendo eShop" {
		t.Errorf("tagged %q", got)
	}

	s.open("/library?type=game&service=nintendo")
	if n := s.count(`main li a[href^="/entries/"]`); n != 1 {
		t.Errorf("%d games on it, want 1", n)
	}
}

// Without JavaScript the choice is made in the open list.
func TestServiceWithoutJS(t *testing.T) {
	s := start(t, seeded, withoutJS)
	s.open("/library?type=game&platform=Switch")
	s.tapToLoad(`main a[href^="/entries/"]`)
	s.tapToLoad(`a[href^="/passes/"][href$="/edit"]`)
	s.tap(servicePick + ` > summary`)
	s.tap(`label:has(input[name=service][value=pico])`)
	s.tapToLoad(`[data-hook=save]`)
	if got := s.attr(`[data-hook=facts] [title]`, "title"); got != "PICO" {
		t.Errorf("tagged %q", got)
	}
}
