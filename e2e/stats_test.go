package e2e

import (
	"slices"
	"testing"
)

// Stats: open them from the More menu, narrow the companions to board
// games, and open a year in review, which links back to the year page.
func TestStats(t *testing.T) {
	s := start(t)
	s.addByHand("movie", "Amber Coast", "done", "")
	s.setDate("main", "finished", "2025", "6", "")
	s.typeIn(`input[name=companions]`, "Sam")
	s.tapToLoad(saveForm)
	movie := s.entryID()

	s.addByHand("board_game", "Lighthouse Keepers", "none", "")
	game := s.entryID()
	form := `form[action="/entries/` + game + `/plays"]`
	s.tap(`details:has(` + form + `) summary`)
	s.setDate(form, "date", "2025", "5", "10")
	s.tap(form + ` label.chip:has(input[value=coop_win]) span`)
	s.typeIn(form+` input[name=players]`, "Jordan")
	s.tapToLoad(form + ` button.primary`)

	s.open("/")
	s.tap(`details.menu summary`)
	s.tapToLoad(`details.menu a[href="/stats"]`)
	companions := `#companions ul.bars a[href^="/people/"]`
	if got := s.texts(companions); !slices.Equal(got, []string{"Jordan", "Sam"}) {
		t.Errorf("companions: %q", got)
	}

	s.tapToLoad(`#companions nav.strip a[href="/stats?with=board_game#companions"]`)
	if p := s.path(); p != "/stats?with=board_game" {
		t.Errorf("filter went to %s", p)
	}
	if got := s.texts(companions); !slices.Equal(got, []string{"Jordan"}) {
		t.Errorf("board game companions: %q", got)
	}
	s.wantText(`#companions nav.strip a[aria-current="page"]`, "Board games 1")

	s.tapToLoad(`#years a[href="/stats/2025"]`)
	s.wantText("main h1", "2025 in review")
	s.wantText(`nav.strip a[aria-current="page"]`, "2025")
	if s.count(`#top a.title[href="/entries/`+movie+`"]`) != 0 {
		t.Error("an unscored movie is among the year's best")
	}
	s.wantContains("#board-games", "co-op wins (1 of 1)")
	s.tapToLoad(`main a[href="/year/2025"]`)
	if s.count(row(movie)) != 1 || s.count(row(game)) != 1 {
		t.Errorf("year page lacks the review's items (%s)", s.path())
	}
	s.tapToLoad(`main a[href="/stats/2025"]`)
	s.wantText("main h1", "2025 in review")
}
