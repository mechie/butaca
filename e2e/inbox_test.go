package e2e

import "testing"

// A show finished before its new season aired waits in the inbox:
// skipped, it leaves (and Undo brings it back); started, the log sheet
// is on the new season.
func TestInboxNewSeasons(t *testing.T) {
	s := start(t, seeded)
	s.open("/inbox")
	row := `li.row:has(a.button.primary[href*="/log?status=in_progress&season="])`
	if s.count(row) != 1 {
		t.Fatalf("%d shows with a new season out, want 1", s.count(row))
	}
	s.wantContains(row+` a.title`, "Saltmarsh Radio")
	skip := row + ` form[action$="/skip"] button`
	action := s.attr(row+` form[action$="/skip"]`, "action")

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

	s.tapToLoad(row + ` a.button.primary`)
	s.tapToLoad(saveForm)
	s.open("/inbox")
	if s.count(`form[action="`+action+`"]`) != 0 {
		t.Error("a show whose new season was started is still in the inbox")
	}
}
