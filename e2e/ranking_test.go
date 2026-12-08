package e2e

import (
	"slices"
	"testing"

	"github.com/chromedp/chromedp"
)

// A year ranking: rank three books from the year in review, reorder them
// by drag and by buttons, and find the order after a reload and among the
// year's best.
func TestYearRanking(t *testing.T) {
	s := start(t)
	names := map[string]string{} // entry ID → title
	var ids []string
	for _, b := range []struct {
		title string
		score int
	}{{"Amber Lines", 6}, {"Brass Tide", 9}, {"Cold Lantern", 7}} {
		id := s.logDone("book", b.title, b.score, "")
		names[id] = b.title
		ids = append(ids, id)
	}
	a, b, c := ids[0], ids[1], ids[2]
	titlesOf := func(ids ...string) []string {
		var out []string
		for _, id := range ids {
			out = append(out, names[id])
		}
		return out
	}
	order := func(want ...string) {
		t.Helper()
		if got := s.texts(`ol[data-reorder] [data-hook=title]`); !slices.Equal(got, titlesOf(want...)) {
			t.Errorf("ranking on %s: %q, want %q", s.path(), got, titlesOf(want...))
		}
		var places []string
		for i := range want {
			places = append(places, "#"+string(rune('1'+i)))
		}
		if got := s.texts(`ol[data-reorder] [data-hook=rank]`); !slices.Equal(got, places) {
			t.Errorf("places on %s: %q, want %q", s.path(), got, places)
		}
	}

	s.open("/stats")
	s.tapToLoad(`#best a[href$="/rank/book"]`)
	page := s.path()
	if s.count(`ol[data-reorder] li[data-id]`) != 0 {
		t.Fatal("a new ranking isn't empty")
	}
	// The unranked list is by score; adding puts each at the bottom.
	for _, id := range []string{a, c, b} {
		s.tapToLoad(`form[action="` + page + `/` + id + `/add"] button`)
		if p := s.path(); p != page {
			t.Errorf("after adding: %s, want %s", p, page)
		}
	}
	order(a, c, b)
	if s.count(`[data-hook=unranked] li`) != 0 {
		t.Error("ranked items are still listed as not ranked")
	}

	// Buttons.
	move := func(id, how string) {
		t.Helper()
		s.tap(`ol[data-reorder] ` + row(id) + ` [data-hook=row-menu] > summary`)
		s.tapToLoad(`ol[data-reorder] ` + row(id) + ` button[value=` + how + `]`)
	}
	move(b, "top")
	order(b, a, c)
	move(a, "down")
	order(b, c, a)

	// Drag: the places follow the rows, and the new first row's top and
	// up buttons are disabled once the server has taken the move.
	if n := s.count(`ol[data-reorder] [data-hook=handle]`); n != 3 {
		t.Fatalf("%d drag handles, want 3", n)
	}
	saved := func(first string) {
		t.Helper()
		step(s, "the move to be saved", chromedp.WaitReady(chromedp.CSS(row(first)+` button[value=up][disabled]`)))
	}
	s.dragRow(a, b, 0.25) // to the top
	saved(a)
	order(a, b, c)
	s.dragRow(c, a, 0.25)
	saved(c)
	order(c, a, b)

	s.open(page)
	order(c, a, b)

	// Remove one; it goes back to the unranked list.
	s.tap(row(a) + ` [data-hook=row-menu] > summary`)
	s.tapToLoad(`form[action="` + page + `/` + a + `/remove"] button`)
	order(c, b)
	if s.count(`[data-hook=unranked] `+row(a)) != 1 {
		t.Error("the removed item isn't listed as not ranked")
	}

	// The year's best book is the ranking's first.
	s.tapToLoad(`header a[href$="#best"]`)
	best := `#best li:has(a[href="/entries/` + c + `"]) [data-hook=score]`
	if got, want := s.texts(best), []string{"#1"}; !slices.Equal(got, want) {
		t.Errorf("year's best: %q, want %q", got, want)
	}
}
