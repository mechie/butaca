package store

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
)

// fitDay is the day before the last film on fitBacklog with a date is out.
const fitDay = fuzzy.Date("2026-12-30")

// fitBacklog is a backlog of works of every kind of length, in order.
func fitBacklog(t *testing.T, s *Store, u int64) map[string]int64 {
	t.Helper()
	ctx, ids := t.Context(), map[string]int64{}
	add := func(w CatalogWork) Added {
		a := must[Added](t)(s.AddFromCatalog(ctx, u, w, true))
		ids[w.Title] = a.EntryID
		return a
	}
	film := func(id int, title, released string, minutes int) {
		add(CatalogWork{Type: "movie", Title: title, ReleaseDate: fuzzy.Date(released), Source: "tmdb",
			ExternalIDs: map[string]any{"tmdb": id}, Metadata: json.RawMessage(fmt.Sprintf(`{"runtime":%d}`, minutes))})
	}
	film(1, "Long", "2020-02-02", 181)
	ids["Book"] = must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: "Book", Backlog: true}))
	film(2, "Short", "2021", 88)
	// Six hours in all, of episodes about 50 minutes long: the one out
	// with no runtime, and the one still to come, don't count.
	show := add(CatalogWork{Type: "show", Title: "Show", ReleaseDate: "2022-04-01", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 3}, Metadata: json.RawMessage(`{}`),
		Seasons: []CatalogSeason{{Number: 1, Title: "Season 1", ExternalIDs: map[string]any{"tmdb": 31}}, {Number: 2, Title: "Season 2", ExternalIDs: map[string]any{"tmdb": 32}}}})
	check(t, shared(s).SetSeasonEpisodes(ctx, show.Seasons[0], json.RawMessage(`{"episodes":[
		{"episode_number":1,"air_date":"2022-04-01","runtime":59},{"episode_number":2,"air_date":"2022-04-08","runtime":47},
		{"episode_number":3,"air_date":"2022-04-15"},{"episode_number":4,"air_date":"2099-04-15","runtime":10}]}`)))
	check(t, shared(s).SetSeasonEpisodes(ctx, show.Seasons[1], json.RawMessage(`{"episodes":[{"episode_number":1,"air_date":"2023-04-01","runtime":45}]}`)))
	film(4, "Unknown", "2021-05", 0)
	add(CatalogWork{Type: "board_game", Title: "Board", Source: "bgg", ExternalIDs: map[string]any{"bgg": 5}, Metadata: json.RawMessage(`{"playingtime":"75"}`)})
	add(CatalogWork{Type: "board_game", Title: "Untimed", Source: "bgg", ExternalIDs: map[string]any{"bgg": 6}, Metadata: json.RawMessage(`{"playingtime":"0"}`)})
	film(7, "Tomorrow", "2026-12-31", 88)
	// With no date, a provider's isn't out; one typed in just lacks it.
	film(8, "Someday", "", 95)
	add(CatalogWork{Type: "show", Title: "Announced", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 9}, Metadata: json.RawMessage(`{}`)})
	add(CatalogWork{Type: "game", Title: "Teaser", Source: "igdb", ExternalIDs: map[string]any{"igdb": 10}, Metadata: json.RawMessage(`{}`)})
	ids["Typed"] = must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Typed", Backlog: true}))
	ids["Event"] = must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "live_event", Title: "Event", ReleaseDate: "2020", Backlog: true}))
	return ids
}

func TestBacklogFits(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx, u := t.Context(), user(t, s, "alex@example.com")
	other := user(t, s, "sam@example.com")
	ids := fitBacklog(t, s, u)
	must[int64](t)(s.AddEntry(ctx, other, NewEntry{Type: "book", Title: "Theirs", Backlog: true}))

	sittings := map[string]int{}
	for _, r := range must[[]BacklogRow](t)(s.Backlog(ctx, u, BacklogFilter{}, Window{})) {
		sittings[r.Title] = r.Sitting
	}
	for title, want := range map[string]int{"Long": 181, "Book": 0, "Short": 88, "Show": 50, "Unknown": 0, "Board": 75, "Untimed": 0, "Someday": 95, "Typed": 0, "Event": 0} {
		if got, ok := sittings[title]; !ok || got != want {
			t.Errorf("a sitting of %s is %d minutes, want %d", title, got, want)
		}
	}
	for _, c := range []struct {
		f    BacklogFilter
		want []string
	}{
		{BacklogFilter{Today: "2020-01-01"}, []string{"Long", "Book", "Short", "Show", "Unknown", "Board", "Untimed", "Tomorrow", "Someday", "Announced", "Teaser", "Typed", "Event"}},
		{BacklogFilter{Fits: 49}, nil},
		{BacklogFilter{Fits: 50}, []string{"Show"}},
		{BacklogFilter{Fits: 88}, []string{"Short", "Show", "Board"}},
		{BacklogFilter{Fits: 95, Today: "2026-12-31"}, []string{"Short", "Show", "Board", "Tomorrow"}},
		{BacklogFilter{Type: "movie", Fits: 88}, []string{"Short"}},
	} {
		if c.f.Today == "" {
			c.f.Today = fitDay
		}
		if got := backlogTitles(must[[]BacklogRow](t)(s.Backlog(ctx, u, c.f, Window{}))); !slices.Equal(got, c.want) {
			t.Errorf("%+v: %v, want %v", c.f, got, c.want)
		}
		n := 0
		for _, tc := range must[[]TypeCount](t)(s.BacklogCounts(ctx, u, c.f)) {
			n += tc.Count
		}
		if n != len(c.want) {
			t.Errorf("%+v counts %d, want %d", c.f, n, len(c.want))
		}
	}
	for typ, want := range map[string]int{"": 7, "movie": 2, "board_game": 1, "show": 1, "podcast": 0} {
		if n := must[int](t)(s.BacklogNoLength(ctx, u, typ)); n != want {
			t.Errorf("%d of type %q have no known length, want %d", n, typ, want)
		}
	}
	// Up and down step over the rows a filter hides.
	f := BacklogFilter{Fits: 88, Today: fitDay}
	check(t, s.MoveBacklog(ctx, u, ids["Board"], f, MoveUp))
	check(t, s.MoveBacklog(ctx, u, ids["Short"], f, MoveDown))
	want := []string{"Long", "Book", "Board", "Short", "Show", "Unknown", "Untimed", "Tomorrow", "Someday", "Announced", "Teaser", "Typed", "Event"}
	if got := backlogTitles(must[[]BacklogRow](t)(s.Backlog(ctx, u, BacklogFilter{}, Window{}))); !slices.Equal(got, want) {
		t.Errorf("moved among those that fit: %v, want %v", got, want)
	}
}

// A provider's film or game known by its year or month alone is out once
// that's over; a book's, or one typed in, as it starts.
func TestBacklogOut(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx, u := t.Context(), user(t, s, "alex@example.com")
	for i, w := range []CatalogWork{
		{Type: "movie", Title: "Film of a year", ReleaseDate: "2027", Source: "tmdb"},
		{Type: "movie", Title: "Film of a month", ReleaseDate: "2027-01", Source: "tmdb"},
		{Type: "movie", Title: "Film of a day", ReleaseDate: "2027-01-31", Source: "tmdb"},
		{Type: "game", Title: "Game", ReleaseDate: "2027", Source: "igdb"},
		{Type: "book", Title: "Book", ReleaseDate: "2027", Source: "openlibrary"},
	} {
		w.ExternalIDs, w.Metadata = map[string]any{w.Source: i + 1}, json.RawMessage(`{"runtime":90}`)
		must[Added](t)(s.AddFromCatalog(ctx, u, w, true))
	}
	must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Typed", ReleaseDate: "2027", Backlog: true}))
	for _, c := range []struct {
		day         fuzzy.Date
		fits, picks []string
	}{
		{"2026-12-31", nil, nil},
		{"2027-01-01", nil, []string{"Book", "Typed"}},
		{"2027-01-31", []string{"Film of a day"}, []string{"Book", "Film of a day", "Typed"}},
		{"2027-02-01", []string{"Film of a month", "Film of a day"}, []string{"Book", "Film of a day", "Film of a month", "Typed"}},
		{"2027-12-31", []string{"Film of a month", "Film of a day"}, []string{"Book", "Film of a day", "Film of a month", "Typed"}},
		{"2028-01-01", []string{"Film of a year", "Film of a month", "Film of a day"}, []string{"Book", "Film of a day", "Film of a month", "Film of a year", "Game", "Typed"}},
	} {
		if got := backlogTitles(must[[]BacklogRow](t)(s.Backlog(ctx, u, BacklogFilter{Fits: 90, Today: c.day}, Window{}))); !slices.Equal(got, c.fits) {
			t.Errorf("on %s %v fit, want %v", c.day, got, c.fits)
		}
		var picks []string
		for i, of := 0, 1; i < of; i++ {
			var p BacklogRow
			var err error
			p, of, err = s.PickBacklog(ctx, u, BacklogFilter{Today: c.day}, 7, i)
			if check(t, err); of > 0 {
				picks = append(picks, p.Title)
			}
		}
		if slices.Sort(picks); !slices.Equal(picks, c.picks) {
			t.Errorf("on %s the picks are %v, want %v", c.day, picks, c.picks)
		}
	}
}

// A show's sitting is its usual episode among those that count.
func TestShowSitting(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx, u, sh := t.Context(), user(t, s, "alex@example.com"), shared(s)
	want := func(what string, minutes int) {
		t.Helper()
		if rows := must[[]BacklogRow](t)(s.Backlog(ctx, u, BacklogFilter{}, Window{})); len(rows) != 1 || rows[0].Sitting != minutes {
			t.Errorf("%s: %+v, want a sitting of %d", what, rows, minutes)
		}
	}
	show := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 1}, Metadata: json.RawMessage(`{}`),
		Seasons: []CatalogSeason{{Number: 1, Title: "Season 1", ExternalIDs: map[string]any{"tmdb": 11}}, {Number: 2, Title: "Season 2", ExternalIDs: map[string]any{"tmdb": 12}}}}, true))
	want("before its episodes", 0)
	check(t, sh.SetSeasonEpisodes(ctx, show.Seasons[0], json.RawMessage(`{"episodes":[
		{"episode_number":1,"air_date":"2026-01-01","runtime":60},{"episode_number":2,"air_date":"2026-01-08","runtime":20}]}`)))
	// One out since it was fetched adds no minutes, so it doesn't count.
	check(t, mustAffect(s.DB.ExecContext(ctx, `UPDATE works SET metadata_at = '2026-01-05T00:00:00Z' WHERE id = ?`, show.Seasons[0])))
	want("fetched between two episodes", 60)
	check(t, sh.SetSeasonEpisodes(ctx, show.Seasons[1], json.RawMessage(`{"episodes":[{"episode_number":1,"air_date":"2025-01-01","runtime":30}]}`)))
	want("two seasons", 45)
	check(t, mustAffect(s.DB.ExecContext(ctx, `UPDATE works SET deleted_at = '2026-01-01T00:00:00Z' WHERE id = ?`, show.Seasons[1])))
	want("a season taken away", 60)
	check(t, s.SetBacklog(ctx, u, show.EntryID, false))

	// AniList: seasons of 24 and 27 minutes an episode, one out whose
	// length isn't known and one still to come.
	an := anime(t, s, u, 10)
	c := chain([]int64{10, 11, 12, 13})
	c.Snapshot = json.RawMessage(`{"Seasons":[{"id":10,"episodes":12,"aired":2,"duration":24},{"id":11,"episodes":9,"aired":1,"duration":27},
		{"id":12,"episodes":5,"aired":5},{"id":13,"episodes":10,"duration":60}]}`)
	must[ChainApplied](t)(sh.ApplyAnimeChain(ctx, an.WorkID, c))
	check(t, s.SetBacklog(ctx, u, an.EntryID, true))
	want("an anime", 25)
}

func TestPickBacklog(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx, u := t.Context(), user(t, s, "alex@example.com")
	other := user(t, s, "sam@example.com")
	if _, of, err := s.PickBacklog(ctx, u, BacklogFilter{Today: fitDay}, 1, 0); of != 0 || err != nil {
		t.Fatalf("a pick from nothing: of %d, %v", of, err)
	}
	ids := fitBacklog(t, s, u)
	must[int64](t)(s.AddEntry(ctx, other, NewEntry{Type: "book", Title: "Theirs", Backlog: true}))
	check(t, s.TrashEntry(ctx, u, must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: "Trashed", Backlog: true}))))

	round := func(f BacklogFilter, seed uint64, from, n int) []string {
		t.Helper()
		var out []string
		for i := range n {
			f.Today = fitDay
			p, _, err := s.PickBacklog(ctx, u, f, seed, from+i)
			check(t, err)
			out = append(out, p.Title)
		}
		return out
	}
	sorted := func(l []string) []string { return slices.Sorted(slices.Values(l)) }
	// All that can be started, once each, then the same again.
	all := []string{"Board", "Book", "Long", "Short", "Show", "Typed", "Unknown", "Untimed"}
	first := round(BacklogFilter{}, 7, 0, len(all))
	if !slices.Equal(sorted(first), all) {
		t.Errorf("a round of picks: %v, want each of %v", first, all)
	}
	if again := round(BacklogFilter{}, 7, len(all), len(all)); !slices.Equal(again, first) {
		t.Errorf("the next round: %v, want %v", again, first)
	}
	if fit := round(BacklogFilter{Fits: 88}, 7, 0, 3); !slices.Equal(sorted(fit), []string{"Board", "Short", "Show"}) {
		t.Errorf("picks that fit: %v", fit)
	}
	p, of, err := s.PickBacklog(ctx, u, BacklogFilter{Type: "board_game", Fits: 80, Today: fitDay}, 7, 3)
	if check(t, err); of != 1 || p.EntryID != ids["Board"] || p.Sitting != 75 {
		t.Errorf("the one that fits: %+v of %d", p, of)
	}
	// Out on its day.
	if _, of, err := s.PickBacklog(ctx, u, BacklogFilter{Type: "movie", Fits: 88, Today: "2026-12-31"}, 7, 0); of != 2 || err != nil {
		t.Errorf("picks the day it's out: %d, %v", of, err)
	}
	// One that leaves takes only its own place in the order.
	check(t, s.SetBacklog(ctx, u, ids[first[2]], false))
	if left := round(BacklogFilter{}, 7, 0, len(all)-1); !slices.Equal(left, slices.Delete(slices.Clone(first), 2, 3)) {
		t.Errorf("after %s left: %v, was %v", first[2], left, first)
	}
	// Every title comes first about as often.
	n := map[string]int{}
	for seed := range uint64(600) {
		n[round(BacklogFilter{}, seed, 0, 1)[0]]++
	}
	for title, k := range n {
		if k < 50 || k > 125 || len(n) != len(all)-1 {
			t.Errorf("%s came first %d times in 600 (%d titles did)", title, k, len(n))
		}
	}
}
