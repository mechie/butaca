package e2e

import (
	"slices"
	"testing"
)

// Stats: the tab opens this year's review; All time leads to each year's
// review, whose people and type bars lead to their titles in the Library.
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
	s.set(form+` input[name=date]`, "2025-05-10")
	s.tap(form + ` label:has(input[value=coop_win]) span`)
	s.typeIn(form+` input[name=players]`, "Jordan")
	s.tapToLoad(form + ` [data-hook=save]`)

	s.open("/")
	s.tapToLoad(`[data-hook=tabs] a[href="/stats"]`)
	if s.count(`[data-hook=year-pick] > summary.on`) != 1 {
		t.Error("Stats doesn't open on a year")
	}
	s.tapToLoad(`[data-hook=stats-switch] a[href="/stats/all"]`)
	s.wantText(`[data-hook=stats-switch] a[aria-current="page"]`, "All time")

	s.tapToLoad(`#years a[href="/stats/2025"]`)
	s.wantText(`[data-hook=year-pick] > summary`, "2025")
	s.wantText("[data-hook=headline] strong", "2")
	if s.count(`#best a[href="/entries/`+movie+`"]`) != 0 {
		t.Error("an unscored movie is among the year's best")
	}
	s.wantContains("#numbers", "Won, 1 of 1")
	people := `#people a[href^="/library?companion="]`
	if got := s.texts(people); !slices.Equal(got, []string{"Jordan", "Sam"}) {
		t.Errorf("people: %q", got)
	}
	if hrefs := s.attrs(people, "href"); len(hrefs) == 2 {
		s.tapToLoad(`#people a[href="` + hrefs[1] + `"]`)
		if s.count(row(movie)) != 1 || s.count(row(game)) != 0 {
			t.Errorf("Sam's titles in 2025 (%s)", s.path())
		}
	}
}
