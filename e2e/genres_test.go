package e2e

import (
	"strings"
	"testing"
)

// shown reports how many elements match sel and are laid out (not
// display: none).
func (s *session) shown(sel string) int {
	s.t.Helper()
	n := s.numbers(`[...document.querySelectorAll(` + "`" + sel + "`" + `)].filter(e => e.getClientRects().length > 0).map(() => 1)`)
	return len(n)

}

// A custom work's genres are picked on its edit form, where the list
// peeks out; the entry links each to the library filtered by it.
func TestGenres(t *testing.T) {
	s := start(t)
	film := s.logDone("movie", "Paper Moons", 0, "")
	book := s.logDone("book", "Salt Roads", 0, "")

	s.open("/entries/" + film + "/edit")
	drama := `label:has(input[name=genre][value=drama])`
	more := `label:has([data-hook=more-genres])`
	if n := s.shown(`label:has(input[name=genre])`); n != 0 {
		t.Errorf("%d genres show before the list is opened, want none", n)
	}
	s.tap(more + ` > span`)
	s.tap(drama + ` > span`)
	s.tap(`label:has(input[name=genre][value=music]) > span`)
	// Shut again, the picked ones stay.
	s.tap(more + ` > span`)
	if n := s.shown(`label:has(input[name=genre])`); n != 2 {
		t.Errorf("%d genres show once shut again, want the 2 picked", n)
	}
	s.tapToLoad(saveForm)

	link := `a[href="/library?genre=drama&type=movie"]`
	s.wantText(link, "Drama")
	s.open("/entries/" + film + "/edit")
	if s.shown(drama+`:has(input:checked)`) != 1 {
		t.Error("a picked genre doesn't show checked on the edit form")
	}
	s.open("/entries/" + film)
	s.tapToLoad(link)
	if s.count(row(film)) != 1 || s.count(row(book)) != 0 {
		t.Fatalf("library by genre: film %d, book %d rows", s.count(row(film)), s.count(row(book)))
	}
	s.tap(`form[action="/library"] details summary`)
	if got := s.texts(`form[action="/library"] .genres label:has(input:checked)`); strings.Join(got, "|") != "Drama" {
		t.Errorf("genres picked in the filter: %q", got)
	}
}
