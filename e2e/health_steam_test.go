package e2e

import (
	"strings"
	"testing"
)

// What Steam knows of the games logged fixes them from Library health:
// all the missing hours in one tap, with one Undo, then a game's dates,
// and a playthrough with a long break as two.
func TestHealthSteam(t *testing.T) {
	s := start(t, seeded)
	const fill = `form[action="/health/hours"] button`
	s.open("/health?show=playtime")
	games := s.count(`ul.health > li`)
	s.tapToLoad(fill)
	if s.count(fill) != 0 || s.count(`ul.health > li`) >= games {
		t.Errorf("%d of %d games listed after filling them in", s.count(`ul.health > li`), games)
	}
	s.tapToLoad(`[data-toast] form[action="/undo"] button`)
	if s.count(fill) != 1 || s.count(`ul.health > li`) != games {
		t.Errorf("%d games listed after Undo, want %d", s.count(`ul.health > li`), games)
	}

	s.open("/health?show=steam_dates")
	dated := s.count(`form[action$="/steam-dates"]`)
	s.tapToLoad(`form[action$="/steam-dates"] button`)
	if n := s.count(`form[action$="/steam-dates"]`); n != dated-1 {
		t.Errorf("%d games lack dates, want %d", n, dated-1)
	}

	s.open("/health?show=split")
	s.tapToLoad(`ul.health a[href$="/split"]`)
	s.tapToLoad(`main form button.primary`)
	if got := s.path(); !strings.HasPrefix(got, "/entries/") || strings.HasSuffix(got, "/split") {
		t.Errorf("split on to %s", got)
	}
	if n := s.count(`[id^="pass-"]`); n != 2 {
		t.Errorf("%d playthroughs, want 2", n)
	}
}
