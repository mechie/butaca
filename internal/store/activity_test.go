package store

import (
	"strings"
	"testing"
)

func TestActivities(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Paper Moons"}))
	first := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Finished: "2020"}))
	must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "paused", Started: "2022"}))
	// As an import leaves it: a row per sighting, most in a pass's own year.
	for _, year := range []string{"2020", "2022", "2023", "2023"} {
		_, err := s.DB.ExecContext(ctx, `INSERT INTO activity (entry_id, pass_id, date, source_ref) VALUES (?, ?, ?, 'import')`, e, first, year)
		check(t, err)
	}
	if err := s.AddActivity(ctx, u, e, "2022-05", "", false); !isInvalid(err, "date") {
		t.Errorf("a year a pass gives: %v", err)
	}
	check(t, s.AddActivity(ctx, u, e, "2022-05", "The finale", false))
	check(t, s.AddActivity(ctx, u, e, "2020", "", true)) // "still on it" in a year already counted: nothing to add

	shown := func() string {
		var out []string
		for _, a := range must[[]Activity](t)(s.Activities(ctx, u, e)) {
			out = append(out, strings.TrimSpace(string(a.Date)+" "+a.Note))
		}
		return strings.Join(out, ", ")
	}
	if got := shown(); got != "2023, 2022-05 The finale" {
		t.Errorf("activities: %s", got)
	}
	// Removing the year removes both of its rows.
	check(t, s.TrashActivity(ctx, u, must[[]Activity](t)(s.Activities(ctx, u, e))[0].ID))
	if got := shown(); got != "2022-05 The finale" {
		t.Errorf("after removing 2023: %s", got)
	}
	var live int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM activity WHERE deleted_at IS NULL`).Scan(&live))
	if live != 3 {
		t.Errorf("%d live rows, want the two imported pass years and the note", live)
	}
}

func TestAddActivityDedupe(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Paper Moons"}))
	check(t, s.AddActivity(ctx, u, e, "2024-03", "", true))
	check(t, s.AddActivity(ctx, u, e, "2024-03", "", true))
	var n int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM activity WHERE entry_id = ?`, e).Scan(&n))
	if n != 1 {
		t.Errorf("%d rows for one date, want 1", n)
	}
	check(t, s.AddActivity(ctx, u, e, "2024-03", "", false))
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM activity WHERE entry_id = ?`, e).Scan(&n))
	if n != 2 {
		t.Errorf("%d rows after a row without dedupe, want 2", n)
	}
}

func TestAddActivityNeedsADate(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Paper Moons"}))
	if err := s.AddActivity(ctx, u, e, "", "a note", false); !isInvalid(err, "date") {
		t.Errorf("no date: %v", err)
	}
}
