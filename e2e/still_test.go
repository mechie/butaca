package e2e

import "testing"

// A game in progress that hasn't been played for months asks once: "Still
// playing" keeps it as it is.
func TestStillPlaying(t *testing.T) {
	s := start(t, seeded, withViewport(320, 640))
	s.open("/settings")
	s.tapToLoad("input[name=locale][value=ca] + span")
	const note = "[data-hook=still-playing]"
	s.open("/library?q=Kettle+Station")
	s.tapToLoad(`main [data-hook=title][href^="/entries/"], main .row a[href^="/entries/"]`)
	game := s.path()
	s.tap(note + " [data-hook=row-menu] > summary")
	s.fullShot("still", "menu")
	s.tapToLoad(note + ` form[action$="/still"] button`)
	if s.path() != game || s.count(note) != 0 {
		t.Error("a game still being played asks again")
	}
}

// A game that has stalled is paused from Stats, which stays there.
func TestPauseStalled(t *testing.T) {
	s := start(t, seeded, withViewport(320, 640))
	const all = "/stats/all?stalled=all"
	s.open(all)
	s.fullShot("still", "stats")
	const pause = "#stalled button[name=status][value=paused]"
	n := s.count(pause)
	s.tapToLoad(pause)
	if got := s.count(pause); got != n-1 {
		t.Errorf("%d stalled are in progress after a pause, want %d", got, n-1)
	}
	if got := s.path(); got != all {
		t.Errorf("pausing went to %s", got)
	}
}
