package store

import (
	"slices"
	"testing"
)

// None finds the entries with a pass that lacks the field, of the types
// that have it: one pass without it is enough, and with none logged
// nothing is missing.
func TestLibraryNone(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	add := func(typ, title string, passes ...PassInput) (id int64) {
		t.Helper()
		id = must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: typ, Title: title, Backlog: len(passes) == 0}))
		for _, p := range passes {
			must[int64](t)(s.AddPass(ctx, u, id, p))
		}
		return id
	}
	full := PassInput{Status: "done", Finished: "2024", Service: "gog", Platform: "PC", Completion: "beaten", Hours: 9}
	with := func(change func(*PassInput)) PassInput {
		p := full
		change(&p)
		return p
	}
	add("game", "Full", full)
	add("game", "Waiting")
	add("game", "No service", full, with(func(p *PassInput) { p.Service = "" }))
	add("game", "No platform", with(func(p *PassInput) { p.Platform = "" }), full)
	add("game", "No completion", with(func(p *PassInput) { p.Completion = "" }))
	add("game", "No hours", with(func(p *PassInput) { p.Hours = 0 }))
	add("game", "Playing", with(func(p *PassInput) { p.Status, p.Finished, p.Completion, p.Hours = "in_progress", "", "", 0 }))
	add("game", "Given up", with(func(p *PassInput) { p.Status, p.Finished, p.Completion, p.Hours = "dropped", "", "", 0 }))
	add("game", "Perfect", full, with(func(p *PassInput) { p.Completion = "" }), with(func(p *PassInput) { p.Completion = "100%" }))
	add("movie", "Film", PassInput{Status: "done", Finished: "2024", Format: "cinema"})
	add("movie", "Film, no format", PassInput{Status: "done"})
	add("live_event", "Concert", PassInput{Status: "done", Finished: "2024", Format: "concert", City: "Lisbon"})
	add("live_event", "Concert, no city", PassInput{Status: "done", Finished: "2024", Format: "concert", Venue: "The Barn"})
	add("live_event", "Concert, typed none", PassInput{Status: "done", Finished: "2024", Format: "None", City: "NONE"})
	add("game", "Typed none", with(func(p *PassInput) { p.Platform = "none" }))
	// Start and Done can give a board game a pass, which no page shows.
	add("board_game", "Tiles", PassInput{Status: "done"})
	add("show", "Two seasons", PassInput{Status: "done", Finished: "2010"}, PassInput{Status: "done", Finished: "2024", Format: "tv"})

	// An import keeps a blank as it was.
	for id, set := range map[int64]string{
		add("live_event", "Blank concert", PassInput{Status: "done", Finished: "2024"}): `format = '', details = '{"city": ""}'`,
		add("game", "Blank game", full): `platform = ''`,
	} {
		if _, err := s.DB.ExecContext(ctx, `UPDATE passes SET `+set+` WHERE entry_id = ?`, id); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		name string
		f    Filter
		want []string
	}{
		{"service", Filter{Service: None}, []string{"No service"}},
		{"platform", Filter{Platform: None}, []string{"Blank game", "No platform", "Typed none"}},
		{"completion", Filter{Completion: None}, []string{"No completion"}},
		{"format", Filter{Format: None}, []string{"Blank concert", "Concert, typed none", "Film, no format", "Two seasons"}},
		{"city", Filter{City: None}, []string{"Blank concert", "Concert, no city", "Concert, typed none"}},
		{"finish", Filter{NoFinish: true}, []string{"Film, no format", "Given up"}},
		{"hours", Filter{NoHours: true}, []string{"Given up", "No hours"}},
		{"both", Filter{Service: None, Platform: None}, nil},
		// Any pass, not the one the year is of.
		{"format, with a year", Filter{Format: None, FinishedFrom: 2024, Types: []string{"show"}}, []string{"Two seasons"}},
	} {
		tc.f.Sort = "title"
		if got := rowTitles(must[[]Row](t)(s.Library(ctx, u, tc.f))); !slices.Equal(got, tc.want) {
			t.Errorf("no %s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
