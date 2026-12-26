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
	// Picked while it's still opening, it shuts and stays shut.
	s.numbers(`[[document.querySelector("` + servicePick + ` > summary"), document.querySelector("input[name=service][value=gog]"),
		document.querySelector("input[name=service][value=nintendo]")].filter(e =>
		e.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, detail: 1 }))).length]`)
	s.settle()
	if s.count(servicePick+`[open]`) != 0 {
		t.Error("open after a tap while it was opening")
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

// None, next to Any, finds the games with no service.
func TestServiceNone(t *testing.T) {
	s := start(t, seeded)
	s.open("/library?type=game&service=none")
	want := s.count(`main li a[href^="/entries/"]`)
	if want == 0 {
		t.Fatal("no game without a service")
	}
	const pick = `details[data-pick]`
	s.open("/library?type=game&service=gog")
	s.tap(`.filters-sheet > summary`)
	s.tap(pick + ` > summary`)
	s.tap(`label:has(input[name=service][value=none])`)
	s.wantText(pick+` > summary`, "None")
	s.tapToLoad(`button[data-count]`)
	if n := s.count(`main li a[href^="/entries/"]`); n != want {
		t.Errorf("%d games, want %d", n, want)
	}
	if n := s.count(`a.removable`); n != 2 {
		t.Errorf("%d chips, want one for games and one for no service", n)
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
