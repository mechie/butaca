package e2e

import (
	"fmt"
	"strings"
	"testing"
)

const (
	ownedLine = `[data-hook=owned]`
	owned     = ownedLine + ` > summary [title]`
	storeTick = `label:has(input[name=store][value=`
)

// Where a game is owned is ticked in its sheet, taken back with Undo,
// filtered by in the library, and picked first when it's started.
func TestOwned(t *testing.T) {
	s := start(t, seeded)
	s.open("/library?type=game&owned=none")
	s.tapToLoad(`main li a[href^="/entries/"]`)
	entry := s.path()

	s.tap(ownedLine + ` > summary`)
	s.tap(storeTick + `itch])`)
	s.tapToLoad(`[data-hook=save-owned]`)
	if got := s.attrs(owned, "title"); len(got) != 1 || got[0] != "itch.io" {
		t.Fatalf("owned on %q", got)
	}
	s.tapToLoad(`[data-toast] form[action$="/undo"] button`)
	if n := s.count(owned); n != 0 {
		t.Errorf("owned on %d after Undo", n)
	}

	// A physical copy asks for its console, and only then.
	s.tap(ownedLine + ` > summary`)
	if s.numbers(`[document.querySelector(".owned-pick input[name=platform]").checkVisibility() ? 1 : 0]`)[0] != 0 {
		t.Error("asks for a console with no physical copy")
	}
	s.tap(storeTick + `physical])`)
	s.typeIn(`.owned-pick input[name=platform]`, "Switch")
	s.tapToLoad(`[data-hook=save-owned]`)

	s.open("/library?type=game&owned=physical&owned=gog")
	if n := s.count(`main li a[href="` + entry + `"]`); n == 0 {
		t.Error("not among those owned on either")
	}
	s.open(entry + "/start")
	if got := s.value(`input[name=service]:checked`); got != "physical" {
		t.Errorf("started on %q", got)
	}
	if got := s.value(`input[name=platform]`); got != "Switch" {
		t.Errorf("started on the platform %q", got)
	}
}

// On a short screen the sheet's stores scroll, and Save stays in reach.
func TestOwnedShortScreens(t *testing.T) {
	for _, size := range [][2]int64{{320, 568}, {360, 640}, {844, 390}, {1366, 650}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			s := start(t, seeded, withViewport(size[0], size[1]))
			s.open("/library?type=game&owned=none")
			s.tapToLoad(`main li a[href^="/entries/"]`)
			s.tap(ownedLine + ` > summary`)
			s.tap(storeTick + `physical])`)
			s.settle()
			if below := s.numbers(`[document.querySelector("[data-hook=save-owned]").getBoundingClientRect().bottom - innerHeight]`)[0]; below > 0 {
				t.Errorf("Save is %v px below the screen", below)
			}
			s.typeIn(`.owned-pick input[name=platform]`, "Switch")
			s.tapToLoad(`[data-hook=save-owned]`)
			if got := s.attrs(owned, "title"); len(got) != 1 {
				t.Errorf("owned on %q", got)
			}
		})
	}
}

// Playthroughs with no store take the one the game is owned on, all with
// one tap and one Undo.
func TestHealthNoStore(t *testing.T) {
	s := start(t, seeded)
	const fill, one = `form[action="/health/stores"] button`, `form[action^="/passes/"][action$="/service"] button`
	s.open("/health?show=no_store")
	n := s.count(one)
	s.tapToLoad(fill)
	if s.count(fill)+s.count(one) != 0 {
		t.Error("still some to fill in")
	}
	s.tapToLoad(`[data-toast] form[action="/undo"] button`)
	if got := s.count(one); got != n {
		t.Errorf("%d after Undo, want %d", got, n)
	}
	s.tapToLoad(one)
	if got := s.count(one); got != n-1 {
		t.Errorf("%d after filling one in, want %d", got, n-1)
	}
	if got := s.path(); !strings.HasPrefix(got, "/health") {
		t.Errorf("left for %s", got)
	}
}

// Without JavaScript the sheet still opens, and saves.
func TestOwnedWithoutJS(t *testing.T) {
	s := start(t, seeded, withoutJS)
	s.open("/library?type=game&owned=none")
	s.tapToLoad(`main li a[href^="/entries/"]`)
	s.tap(ownedLine + ` > summary`)
	s.tap(storeTick + `gog])`)
	s.tapToLoad(`[data-hook=save-owned]`)
	if got := s.attrs(owned, "title"); len(got) != 1 || got[0] != "GOG" {
		t.Errorf("owned on %q", got)
	}
}
