package e2e

import (
	"slices"
	"testing"
)

// Stats: the tab opens this year's review; All time and the year picker
// lead to each year's review, whose people and type bars lead to their
// titles in the Library.
func TestStats(t *testing.T) {
	s := start(t)
	finished := func(typ, title, y, m, with string) string {
		t.Helper()
		s.addByHand(typ, title, "done", "")
		s.setDate("main", "finished", y, m, "")
		if with != "" {
			s.typeIn(`input[name=companions]`, with)
		}
		s.tapToLoad(saveForm)
		return s.entryID()
	}
	movie := finished("movie", "Amber Coast", "2025", "6", "Sam")
	book := finished("book", "The Hollow Bell", "2024", "2", "")
	game := finished("game", "Starlit Forge", "2024", "11", "")

	s.addByHand("board_game", "Lighthouse Keepers", "none", "")
	boardGame := s.entryID()
	form := `form[action="/entries/` + boardGame + `/plays"]`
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
	// Month by month: the movie, finished in June, is the only finish.
	if s.count(`#months svg.months[role=img]`) != 1 {
		t.Error("no month chart")
	}
	s.wantContains("#months [data-hook=busiest]", "June, with 1 title finished")
	people := `#people a[href^="/library?companion="]`
	if got := s.texts(people); !slices.Equal(got, []string{"Jordan", "Sam"}) {
		t.Errorf("people: %q", got)
	}
	if hrefs := s.attrs(people, "href"); len(hrefs) == 2 {
		s.tapToLoad(`#people a[href="` + hrefs[1] + `"]`)
		if s.count(row(movie)) != 1 || s.count(row(boardGame)) != 0 {
			t.Errorf("Sam's titles in 2025 (%s)", s.path())
		}
	}

	// The year picker leads to the other years; everything from a year
	// goes to the Library by type, and a type's bar to its titles.
	s.open("/stats/2025")
	s.tap(`[data-hook=year-pick] > summary`)
	s.tapToLoad(`[data-hook=year-pick] a[href="/stats/2024"]`)
	s.wantText(`[data-hook=year-pick] > summary`, "2024")
	s.tapToLoad(`#by-type a[href^="/library?year_from="]`)
	if p := s.path(); p != "/library?year_from=2024&year_to=2024&sort=type" {
		t.Errorf("everything from 2024 went to %s", p)
	}
	if got := s.texts("[data-hook=group]"); !slices.Equal(got, []string{"Books · 1", "Games · 1"}) {
		t.Errorf("2024's groups: %q", got)
	}
	for _, id := range []string{book, game} {
		if s.count(row(id)) != 1 {
			t.Errorf("entry %s missing from 2024", id)
		}
	}
	if s.count(row(movie)) != 0 {
		t.Error("the 2025 movie shows in 2024")
	}
	s.open("/stats/2025")
	s.tapToLoad(`#by-type a[href^="/library?type=movie"]`)
	if s.count(row(movie)) != 1 || s.count(row(book)) != 0 || s.count(row(boardGame)) != 0 {
		t.Errorf("2025's movies on %s", s.path())
	}
}
