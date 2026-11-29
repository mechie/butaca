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

// A new entry in a series the user read waits in the inbox; marked as
// already done, the log sheet saves it and it leaves. Stopping following
// a series takes the rest of it away.
func TestInboxSeries(t *testing.T) {
	s := start(t, seeded)
	s.open("/inbox")
	track := `form[action^="/inbox/series/"][action$="/track"]`
	row := `li.row:has(` + track + ` button[value="done"])`
	if s.count(row) != 1 {
		t.Fatalf("%d series with an entry out, want 1", s.count(row))
	}
	action := s.attr(row+` `+track, "action")
	s.tapToLoad(row + ` button[value="done"]`)
	s.tapToLoad(saveForm)
	s.open("/inbox")
	if s.count(`form[action="`+action+`"]`) != 0 {
		t.Error("a series entry logged as done is still in the inbox")
	}

	coming := `li.row:has(form[action$="/unfollow"])`
	n := s.count(coming)
	if n == 0 {
		t.Fatal("no announced series entries")
	}
	s.tapToLoad(coming + ` form[action$="/unfollow"] button`)
	if p := s.path(); p != "/inbox" {
		t.Errorf("after unfollowing: %s", p)
	}
	if got := s.count(coming); got != n-1 {
		t.Errorf("%d series after unfollowing one of %d", got, n)
	}
}
