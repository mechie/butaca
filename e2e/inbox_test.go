package e2e

import (
	"testing"

	"github.com/chromedp/chromedp"
)

// A show finished before its new season aired waits in the inbox:
// skipped, it leaves (and Undo brings it back); started, the log sheet
// is on the new season.
func TestInboxNewSeasons(t *testing.T) {
	s := start(t, seeded)
	s.open("/inbox")
	startNext := `a[href*="/start?season="]`
	row := `li:has(` + startNext + `)`
	if s.count(row) != 1 {
		t.Fatalf("%d shows with a new season out, want 1", s.count(row))
	}
	s.wantContains(row+` [data-hook=title]`, "Saltmarsh Radio")
	skip := row + ` form[action$="/skip"] button`
	action := s.attr(row+` form[action$="/skip"]`, "action")

	s.tap(row + ` [data-hook=row-menu] > summary`)
	s.tapToLoad(skip)
	if p := s.path(); p != "/inbox" {
		t.Errorf("after skipping: %s", p)
	}
	if s.count(`form[action="`+action+`"]`) != 0 {
		t.Error("a skipped show is still in the inbox")
	}
	s.tapToLoad(`[data-toast] form[action$="/undo"] button`)
	if s.count(`form[action="`+action+`"]`) != 1 {
		t.Fatal("Undo didn't bring the show back")
	}

	s.tapToLoad(row + ` ` + startNext)
	s.tapToLoad(saveForm)
	s.open("/inbox")
	if s.count(`form[action="`+action+`"]`) != 0 {
		t.Error("a show whose new season was started is still in the inbox")
	}
}

// A new entry in a series the user read waits in the inbox; marked as
// already done, a score saves it and it leaves. Stopping following
// a series takes the rest of it away.
func TestInboxSeries(t *testing.T) {
	s := start(t, seeded)
	s.open("/inbox")
	track := `form[action^="/inbox/series/"][action$="/track"]`
	row := `li:has(` + track + ` button[value="done"])`
	if s.count(row) != 1 {
		t.Fatalf("%d series with an entry out, want 1", s.count(row))
	}
	action := s.attr(row+` `+track, "action")
	s.tap(row + ` button[value="done"]`)
	s.tapToLoad(`[role=dialog] button[name=score][value="8"]`)
	if p := s.path(); p != "/inbox" {
		t.Errorf("after its score: %s, want back in the inbox", p)
	}
	if s.count(`form[action="`+action+`"]`) != 0 {
		t.Error("a series entry logged as done is still in the inbox")
	}

	coming := `li:has(form[action$="/unfollow"])`
	n := s.count(coming)
	if n == 0 {
		t.Fatal("no announced series entries")
	}
	s.tap(coming + ` [data-hook=row-menu] > summary`)
	s.tapToLoad(coming + ` form[action$="/unfollow"] button`)
	if p := s.path(); p != "/inbox" {
		t.Errorf("after unfollowing: %s", p)
	}
	if got := s.count(coming); got != n-1 {
		t.Errorf("%d series after unfollowing one of %d", got, n)
	}
}

// A shared series' entry the user hasn't added opens Add's sheet from its
// row; adding it to the backlog stays on the series, with a toast, and the
// row becomes the entry's.
func TestAddFromCollection(t *testing.T) {
	s := start(t, seeded)
	s.open("/collections")
	links := step(s, "collection links", chromedp.Evaluate[[]string](
		`[...document.querySelectorAll('[data-hook=title][href^="/collections/"]')].map(a => a.getAttribute("href"))`))
	sheet := `details:has([data-hook=overview])`
	for _, l := range links {
		s.open(l)
		if s.count(sheet) > 0 {
			break
		}
	}
	if s.count(sheet) == 0 {
		t.Fatal("no collection with an entry to add that has a description")
	}
	here := s.path()
	n := s.count(`form[action$="/track"]`)
	s.tap(sheet + ` > summary`)
	s.settle()
	s.shot("collection-add-sheet")
	s.wantContains(sheet+`[open] h2`, s.text(sheet+` > summary [data-hook=title]`))
	s.tapToLoad(sheet + ` button[value="backlog"]`)
	if p := s.path(); p != here {
		t.Errorf("after adding to the backlog: %s", p)
	}
	if s.count(`[data-toast]`) != 1 {
		t.Error("no toast after adding")
	}
	if got := s.count(`form[action$="/track"]`); got != n-1 {
		t.Errorf("%d addable entries after adding one of %d", got, n)
	}
}
