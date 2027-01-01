package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	d := dbtest.Migrated(t)
	return &Store{DB: d, Changes: dbtest.Changes(t, d)}
}

func shared(s *Store) *Shared { return &Shared{DB: s.DB} }

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// trashOf is everything in the user's Trash.
func trashOf(t *testing.T, s *Store, ctx context.Context, userID int64) []TrashItem {
	t.Helper()
	items, n, err := s.Trash(ctx, userID, Window{})
	check(t, err)
	if n != len(items) {
		t.Fatalf("Trash counts %d, lists %d", n, len(items))
	}
	return items
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func rowTitles(rows []Row) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.Title)
	}
	return out
}

func user(t *testing.T, s *Store, login string) int64 {
	return must[User](t)(shared(s).EnsureUser(t.Context(), login, "")).ID
}

func TestEnsureUser(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	a := must[User](t)(shared(s).EnsureUser(ctx, "alex@example.com", ""))
	if a.DisplayName != "alex" {
		t.Errorf("display name %q", a.DisplayName)
	}
	b := must[User](t)(shared(s).EnsureUser(ctx, "ALEX@example.com", "Alex A."))
	if b.ID != a.ID || b.DisplayName != "Alex A." {
		t.Errorf("second sight: %+v", b)
	}
	check(t, s.SetLocale(ctx, a.ID, "ca"))
	if c := must[User](t)(shared(s).EnsureUser(ctx, "alex@example.com", "Alex A.")); c.Locale != "ca" {
		t.Errorf("locale %q", c.Locale)
	}
}

func TestEntriesAndPasses(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	other := user(t, s, "robin@example.com")

	if _, err := s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: " "}); !isInvalid(err, "title") {
		t.Errorf("empty title: %v", err)
	}
	if _, err := s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "X", Seasons: 2}); !isInvalid(err, "seasons") {
		t.Errorf("seasons on a movie: %v", err)
	}
	show := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Paper Moons", Seasons: 2}))
	e := must[Entry](t)(s.Entry(ctx, u, show))
	if len(e.Seasons) != 2 || e.Seasons[1].Title != "Paper Moons S2" || e.Seasons[1].SortIndex != 2 {
		t.Fatalf("seasons %+v", e.Seasons)
	}
	check(t, s.AddSeason(ctx, u, show))
	e = must[Entry](t)(s.Entry(ctx, u, show))
	if len(e.Seasons) != 3 {
		t.Errorf("after AddSeason: %d seasons", len(e.Seasons))
	}

	// Only the last season goes back, and only while nothing's logged on it.
	s3 := e.Seasons[2].ID
	if err := s.RemoveSeason(ctx, u, show, e.Seasons[1].ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("removed a season before the last: %v", err)
	}
	if err := s.RemoveSeason(ctx, other, show, s3); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user removed a season: %v", err)
	}
	logged := must[int64](t)(s.AddPass(ctx, u, show, PassInput{SeasonID: s3, Status: "in_progress"}))
	if err := s.RemoveSeason(ctx, u, show, s3); !errors.Is(err, ErrNotFound) {
		t.Errorf("removed a logged season: %v", err)
	}
	check(t, s.TrashPass(ctx, u, logged))
	check(t, s.RemoveSeason(ctx, u, show, s3))
	if e = must[Entry](t)(s.Entry(ctx, u, show)); len(e.Seasons) != 2 {
		t.Errorf("after RemoveSeason: %d seasons", len(e.Seasons))
	}
	check(t, s.AddSeason(ctx, u, show))
	if e = must[Entry](t)(s.Entry(ctx, u, show)); len(e.Seasons) != 3 || e.Seasons[2].Title != "Paper Moons S3" {
		t.Errorf("season added again: %+v", e.Seasons)
	}

	if dups := must[[]Entry](t)(s.Similar(ctx, u, "show", "paper moons", 3)); len(dups) != 1 {
		t.Errorf("similar %v", dups)
	}
	if dups := must[[]Entry](t)(s.Similar(ctx, other, "show", "paper moons", 3)); len(dups) != 0 {
		t.Errorf("another user's similar %v", dups)
	}

	// Another user can't see or touch this entry.
	if _, err := s.Entry(ctx, other, show); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user read entry: %v", err)
	}
	if _, err := s.AddPass(ctx, other, show, PassInput{Status: "done"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user logged a pass: %v", err)
	}
	if err := s.TrashEntry(ctx, other, show); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user trashed entry: %v", err)
	}

	// A season from another show is refused.
	movie := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Other", Seasons: 1}))
	otherSeason := must[Entry](t)(s.Entry(ctx, u, movie)).Seasons[0].ID
	if _, err := s.AddPass(ctx, u, show, PassInput{Status: "done", SeasonID: otherSeason}); !isInvalid(err, "season") {
		t.Errorf("foreign season: %v", err)
	}

	p1 := must[int64](t)(s.AddPass(ctx, u, show, PassInput{
		SeasonID: e.Seasons[0].ID, Status: "done", Started: "2024-01", Finished: "2024-03", Score: 8,
		Companions: []string{"Sam", "jordan"},
	}))
	if _, err := s.AddPass(ctx, u, show, PassInput{Status: "done", Started: "2024-05", Finished: "2024-03"}); !isInvalid(err, "finished") {
		t.Errorf("finish before start: %v", err)
	}
	p2 := must[int64](t)(s.AddPass(ctx, u, show, PassInput{
		SeasonID: e.Seasons[1].ID, Status: "in_progress", Started: "2024-10", Ongoing: true,
		Companions: []string{"sam"},
	}))
	passes := must[[]Pass](t)(s.Passes(ctx, u, show))
	if len(passes) != 2 || passes[0].ID != p2 || !passes[0].Ongoing || passes[1].Score != 8 {
		t.Fatalf("passes %+v", passes)
	}
	if names := personNames(passes[1].Companions); !slices.Equal(names, []string{"jordan", "Sam"}) {
		t.Errorf("companions %v", names)
	}
	if people := must[[]PersonSummary](t)(s.People(ctx, u)); len(people) != 2 {
		t.Errorf("sam resolved to a new person: %+v", people)
	}

	// Edit: drop jordan, keep Sam.
	in := PassInput{SeasonID: e.Seasons[0].ID, Status: "done", Started: "2024-01", Finished: "2024-03", Score: 9, Companions: []string{"Sam"}}
	check(t, s.UpdatePass(ctx, u, p1, in))
	p := must[Pass](t)(s.Pass(ctx, u, p1))
	if p.Score != 9 || len(p.Companions) != 1 {
		t.Errorf("after edit: %+v", p)
	}

	// The done sheet saves the pass's own fields with what it shows
	// changed: a score; ongoing is cleared.
	fin := must[Pass](t)(s.Pass(ctx, u, p2)).Input()
	fin.Status, fin.Ongoing, fin.Finished, fin.Score = "done", false, "2024-12", 7
	check(t, s.UpdatePass(ctx, u, p2, fin))
	p = must[Pass](t)(s.Pass(ctx, u, p2))
	if p.Status != "done" || p.Finished != "2024-12" || p.Score != 7 || p.Ongoing || p.SeasonID != e.Seasons[1].ID {
		t.Errorf("finished pass %+v", p)
	}
	if names := personNames(p.Companions); !slices.Equal(names, []string{"Sam"}) {
		t.Errorf("finishing changed the companions to %v", names)
	}
	// What it shows is saved as shown: a companion taken off goes, and
	// a cleared score and hours are cleared; what it doesn't show stays.
	p3 := must[int64](t)(s.AddPass(ctx, u, movie, PassInput{Status: "in_progress", Started: "2026-10-20", Score: 6, Hours: 3,
		Platform: "PC", Progress: "half", Venue: "Hall", Companions: []string{"Sam", "jordan"}}))
	fin = must[Pass](t)(s.Pass(ctx, u, p3)).Input()
	fin.Status, fin.Finished, fin.Score, fin.Hours, fin.Companions = "done", "2026-10-30", 0, 0, []string{"jordan"}
	fin.Notes = "  Slow start, great ending "
	check(t, s.UpdatePass(ctx, u, p3, fin))
	p = must[Pass](t)(s.Pass(ctx, u, p3))
	if p.Score != 0 || p.Hours != 0 || p.Notes != "Slow start, great ending" || !slices.Equal(personNames(p.Companions), []string{"jordan"}) {
		t.Errorf("shown fields not saved as shown: %+v", p)
	}
	if p.Started != "2026-10-20" || p.Platform != "PC" || p.Progress != "half" || p.Venue != "Hall" {
		t.Errorf("fields not shown changed: %+v", p)
	}
	// A finish before the start is refused, not moved.
	fin = p.Input()
	fin.Finished = "2026-10-19"
	if err := s.UpdatePass(ctx, u, p3, fin); !isInvalid(err, "finished") {
		t.Errorf("finish before start: %v", err)
	}

	check(t, s.TrashPass(ctx, u, p3))
	if _, err := s.Pass(ctx, u, p3); !errors.Is(err, ErrNotFound) {
		t.Errorf("trashed pass still readable: %v", err)
	}
	check(t, s.Restore(ctx, u, "pass", p3))
	must[Pass](t)(s.Pass(ctx, u, p3))
	if err := s.Restore(ctx, other, "pass", p3); !errors.Is(err, ErrNotFound) {
		t.Errorf("restore of a live pass / other user's pass: %v", err)
	}
}

func personNames(ps []Person) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Name)
	}
	return out
}

func isInvalid(err error, field string) bool {
	var v *ValidationError
	return errors.As(err, &v) && v.Field == field
}

func TestAliasesAndMerge(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	jordan := must[int64](t)(s.AddPerson(ctx, u, "Jordan"))
	riley := must[int64](t)(s.AddPerson(ctx, u, "Riley"))
	check(t, s.UpdatePerson(ctx, u, jordan, "Jordan", "", []string{"crew", "J"}))
	check(t, s.UpdatePerson(ctx, u, riley, "Riley", "", []string{"crew"}))

	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	p := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Companions: SplitNames("Crew + Sam")}))
	if got := personNames(must[Pass](t)(s.Pass(ctx, u, p)).Companions); !slices.Equal(got, []string{"Jordan", "Riley", "Sam"}) {
		t.Errorf("group alias resolved to %v", got)
	}
	check(t, s.AddRecommendation(ctx, u, e, "j", "", "", ""))
	check(t, s.AddRecommendation(ctx, u, e, "", "a podcast episode", "", "2024"))
	// The same recommender again, by name or text in any case, is skipped.
	check(t, s.AddRecommendation(ctx, u, e, "Jordan", "A Podcast Episode", "", ""))
	if recs := must[[]Recommendation](t)(s.Recommendations(ctx, u, e)); len(recs) != 2 {
		t.Errorf("recommendations after adding the same again %+v", recs)
	}

	// Merge a typo'd duplicate into Jordan.
	dup := must[int64](t)(s.AddPerson(ctx, u, "Jordn"))
	e2 := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: "Salt and Static"}))
	check(t, s.AddRecommendation(ctx, u, e2, "Jordn", "", "", ""))
	must[int64](t)(s.AddPass(ctx, u, e2, PassInput{Status: "done", Companions: []string{"Jordn"}}))
	// Both recommended Northbound and played the same game, which only
	// the duplicate won; the duplicate has notes, and its recommendation
	// a note and a date.
	check(t, s.AddRecommendation(ctx, u, e, "Jordn", "", "Said the ending lands.", "2023"))
	game := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Harbor Lights"}))
	play := must[int64](t)(s.AddPlay(ctx, u, game, PlayInput{Outcome: "competitive", Played: true, Others: []string{"Jordan", "Jordn"}, Winners: []string{"Jordn"}}))
	check(t, s.UpdatePerson(ctx, u, dup, "Jordn", "Met at the film club.", nil))
	moves := must[MergeMoves](t)(s.MergePreview(ctx, u, jordan, dup))
	if moves.Passes != 1 || moves.Plays != 1 || moves.Recommendations != 1 || !moves.NameAlias || moves.From.Notes == "" {
		t.Errorf("merge preview %+v", moves)
	}
	if _, err := s.MergePreview(ctx, u, jordan, jordan); !isInvalid(err, "merge") {
		t.Errorf("merge preview into itself: %v", err)
	}
	check(t, s.MergePeople(ctx, u, jordan, dup))
	recs := must[[]Recommendation](t)(s.Recommendations(ctx, u, e))
	if len(recs) != 2 {
		t.Errorf("Northbound's recommendations after merge %+v, want Jordan once and the podcast", recs)
	}
	if i := slices.IndexFunc(recs, func(r Recommendation) bool { return r.PersonID == jordan }); i < 0 ||
		recs[i].Note != "Said the ending lands." || recs[i].Date != "2023" {
		t.Errorf("Jordan's recommendation after merge %+v, want the duplicate's note and date", recs)
	}
	var left, won int
	check(t, s.DB.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM play_players WHERE person_id = ?),
		(SELECT is_winner FROM play_players WHERE play_id = ? AND person_id = ?)`, dup, play, jordan).Scan(&left, &won))
	if left != 0 || won != 1 {
		t.Errorf("after merge the duplicate has %d players' rows and Jordan won = %d", left, won)
	}
	rec, together := must2(t)(s.PersonEntries(ctx, u, jordan))
	if !slices.Equal(rowTitles(rec), []string{"Northbound", "Salt and Static"}) || len(together) != 2 {
		t.Errorf("after merge: recommended %v, together %v", rowTitles(rec), rowTitles(together))
	}
	j := must[Person](t)(s.Person(ctx, u, jordan))
	if !slices.Equal(j.Aliases, []string{"crew", "J", "Jordn"}) || j.Notes != "Met at the film club." {
		t.Errorf("aliases and notes after merge %v %q", j.Aliases, j.Notes)
	}
	if _, err := s.Person(ctx, u, dup); !errors.Is(err, ErrNotFound) {
		t.Error("merged person still live")
	}
	// The old name now resolves to Jordan.
	p3 := must[int64](t)(s.AddPass(ctx, u, e2, PassInput{Status: "done", Companions: []string{"jordn"}}))
	if got := personNames(must[Pass](t)(s.Pass(ctx, u, p3)).Companions); !slices.Equal(got, []string{"Jordan"}) {
		t.Errorf("old name resolved to %v", got)
	}
	trash := trashOf(t, s, ctx, u)
	if len(trash) != 1 || trash[0].Kind != "person" || trash[0].Detail != "Jordan" {
		t.Errorf("trash %+v", trash)
	}
}

func must2(t *testing.T) func(a, b []Row, err error) ([]Row, []Row) {
	return func(a, b []Row, err error) ([]Row, []Row) {
		t.Helper()
		check(t, err)
		return a, b
	}
}

func TestSplitNames(t *testing.T) {
	t.Parallel()
	cases := map[string][]string{
		"Sam":                   {"Sam"},
		"Sam, Jordan and Riley": {"Sam", "Jordan", "Riley"},
		"Sam/Jordan":            {"Sam", "Jordan"},
		"Sam+jordan + sam":      {"Sam", "jordan", "sam"}, // whoever they name comes once
		"  ":                    nil,
		"Mary Ann  Smith":       {"Mary Ann Smith"},
	}
	for in, want := range cases {
		if got := SplitNames(in); !slices.Equal(got, want) {
			t.Errorf("SplitNames(%q) = %q", in, got)
		}
	}
}

// One field names at most MaxPeople people, refused before anyone is
// looked up or written.
func TestTooManyPeople(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	game := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Harbor Lights"}))
	crowd := make([]string, MaxPeople+1)
	for i := range crowd {
		crowd[i] = fmt.Sprintf("Guest %d", i)
	}
	if _, err := s.AddPlay(ctx, u, game, PlayInput{Outcome: "competitive", Others: crowd, Winners: crowd}); !isInvalid(err, "players") {
		t.Errorf("play: %v", err)
	}
	if err := s.AddRecommendation(ctx, u, game, strings.Join(crowd, ", "), "", "a note", ""); !isInvalid(err, "recommender") {
		t.Errorf("recommendation: %v", err)
	}
	if _, err := s.AddPass(ctx, u, game, PassInput{Status: "done", Companions: crowd}); !isInvalid(err, "companions") {
		t.Errorf("pass: %v", err)
	}
	sam := must[int64](t)(s.AddPerson(ctx, u, "Sam"))
	if err := s.UpdatePerson(ctx, u, sam, "Sam", "", crowd); !isInvalid(err, "aliases") {
		t.Errorf("aliases: %v", err)
	}
	if people := must[[]PersonSummary](t)(s.People(ctx, u)); len(people) != 1 {
		t.Errorf("people written: %d", len(people))
	}
	check(t, s.UpdatePerson(ctx, u, sam, "Sam", "", crowd[:MaxPeople]))
	check(t, s.UpdatePerson(ctx, u, sam, "Sam", "", []string{"guest 1", "Sammy"}))
	if p := must[Person](t)(s.Person(ctx, u, sam)); !slices.Equal(p.Aliases, []string{"Guest 1", "Sammy"}) {
		t.Errorf("aliases kept %q", p.Aliases)
	}
}

// The acceptance questions answerable from the UI's filters.
func TestLibraryFilters(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	add := func(n NewEntry) int64 { return must[int64](t)(s.AddEntry(ctx, u, n)) }
	pass := func(e int64, in PassInput) int64 { return must[int64](t)(s.AddPass(ctx, u, e, in)) }

	orbit := add(NewEntry{Type: "book", Title: "The Long Orbit"})
	pass(orbit, PassInput{Status: "done", Started: "2023-04", Finished: "2023-05", Score: 9, Format: "print"})
	check(t, s.AddRecommendation(ctx, u, orbit, "Jordan", "", "", ""))
	salt := add(NewEntry{Type: "book", Title: "Salt and Static"})
	pass(salt, PassInput{Status: "done", Started: "2024", Finished: "2024", Score: 7, Format: "audio"})
	pass(salt, PassInput{Status: "done", Started: "2026-01", Finished: "2026-02", Score: 8, Notes: "better the second time"})
	engine := add(NewEntry{Type: "book", Title: "A Quiet Engine"})
	pass(engine, PassInput{Status: "done", Finished: "2021", Score: 10})
	moons := add(NewEntry{Type: "show", Title: "Paper Moons", Seasons: 2})
	seasons := must[Entry](t)(s.Entry(ctx, u, moons)).Seasons
	pass(moons, PassInput{SeasonID: seasons[0].ID, Status: "done", Started: "2024-01", Finished: "2024-03", Companions: []string{"Sam"}})
	pass(moons, PassInput{SeasonID: seasons[1].ID, Status: "paused", Started: "2024-10", Companions: []string{"Sam"}})
	north := add(NewEntry{Type: "movie", Title: "Northbound"})
	pass(north, PassInput{Status: "done", Started: "2024-06-14", Finished: "2024-06-14", Score: 6, Companions: []string{"Sam"}})
	check(t, s.AddRecommendation(ctx, u, north, "Sam", "", "", ""))
	tide := add(NewEntry{Type: "game", Title: "Tidebreaker"})
	pass(tide, PassInput{Status: "in_progress", Started: "2025", Hours: 12})
	lanterns := add(NewEntry{Type: "game", Title: "Hollow Lanterns"})
	pass(lanterns, PassInput{Status: "done", Started: "2022", Finished: "2023", Hours: 62.5, Completion: "100%", Score: 8})
	garden := add(NewEntry{Type: "comic", Title: "Iron Garden"})
	pass(garden, PassInput{Status: "in_progress", Ongoing: true, Started: "2022"})
	check(t, s.AddActivity(ctx, u, garden, "2025", "", true))
	check(t, s.AddActivity(ctx, u, garden, "2025", "", true)) // deduped
	add(NewEntry{Type: "game", Title: "Quiet Valley", Backlog: true})
	add(NewEntry{Type: "game", Title: "Starfall Tactics", Backlog: true})

	people := must[[]PersonSummary](t)(s.People(ctx, u))
	id := func(name string) int64 {
		for _, p := range people {
			if p.Name == name {
				return p.ID
			}
		}
		t.Fatalf("no person %s", name)
		return 0
	}
	lib := func(f Filter) []string { return rowTitles(must[[]Row](t)(s.Library(ctx, u, f))) }
	cases := []struct {
		name string
		f    Filter
		want []string
	}{
		{"Q1 books finished 2023–2026 by score", Filter{Types: []string{"book"}, FinishedFrom: 2023, FinishedTo: 2026, Desc: true},
			[]string{"The Long Orbit", "Salt and Static"}},
		{"Q2 consumed in 2025", Filter{YearFrom: 2025, YearTo: 2025, Sort: "title"}, []string{"Iron Garden", "Tidebreaker"}},
		{"consumed in 2024", Filter{YearFrom: 2024, YearTo: 2024, Sort: "title"}, []string{"Northbound", "Paper Moons", "Salt and Static"}},
		{"Q3 game backlog", Filter{Types: []string{"game"}, Statuses: []string{"backlog"}, Sort: "title"}, []string{"Quiet Valley", "Starfall Tactics"}},
		{"Q4 in progress", Filter{Statuses: []string{"in_progress"}, Sort: "title"}, []string{"Iron Garden", "Tidebreaker"}},
		{"any of two statuses", Filter{Types: []string{"game"}, Statuses: []string{"in_progress", "backlog"}, Sort: "title"},
			[]string{"Quiet Valley", "Starfall Tactics", "Tidebreaker"}},
		{"by type, best first in each", Filter{Sort: "type"}, []string{"Northbound", "Paper Moons", "A Quiet Engine",
			"The Long Orbit", "Salt and Static", "Iron Garden", "Hollow Lanterns", "Quiet Valley", "Starfall Tactics", "Tidebreaker"}},
		{"Q5 recommended by Sam", Filter{Recommender: id("Sam")}, []string{"Northbound"}},
		{"Q6 with Sam in 2024", Filter{Companion: id("Sam"), YearFrom: 2024, YearTo: 2024, Types: []string{"movie", "show"}, Sort: "title"},
			[]string{"Northbound", "Paper Moons"}},
		{"Q6 with Sam in 2023", Filter{Companion: id("Sam"), YearFrom: 2023, YearTo: 2023}, nil},
		{"Q7 open seasons", Filter{OpenSeasons: true}, []string{"Paper Moons"}},
		{"Q8 repeated", Filter{Repeated: true}, []string{"Salt and Static"}},
		{"format", Filter{Format: "AUDIO"}, []string{"Salt and Static"}},
		{"score range", Filter{ScoreMin: 7, ScoreMax: 9, Sort: "title"}, []string{"Hollow Lanterns", "Salt and Static", "The Long Orbit"}},
		{"has notes", Filter{HasNotes: true}, []string{"Salt and Static"}},
		{"query", Filter{Query: "orbit"}, []string{"The Long Orbit"}},
		{"Q9 over 50 hours", Filter{Types: []string{"game"}, HoursMin: 50}, []string{"Hollow Lanterns"}},
		{"Q9 100%", Filter{Completion: "100%"}, []string{"Hollow Lanterns"}},
		{"query with wildcard", Filter{Query: "%"}, nil},
		{"query in another order", Filter{Query: "static sált"}, []string{"Salt and Static"}},
		{"unscored", Filter{Scores: Unscored, Sort: "title"}, []string{"Iron Garden", "Paper Moons", "Tidebreaker"}},
	}
	for _, c := range cases {
		if got := lib(c.f); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}

	years := must[[]int](t)(s.Years(ctx, u))
	if years[len(years)-1] != 2021 {
		t.Errorf("years %v", years)
	}
	if got := rowTitles(must[[]Row](t)(s.InProgress(ctx, u, ""))); !slices.Equal(got, []string{"Tidebreaker", "Iron Garden"}) {
		t.Errorf("in progress %q", got)
	}
	recent := must[[]RecentPass](t)(s.Recent(ctx, u, "", 2))
	if len(recent) != 2 || recent[0].Title != "Salt and Static" {
		t.Errorf("recent %+v", recent)
	}

	// History covers the entry, its passes and their companions.
	hist := must[[]Change](t)(s.History(ctx, u, moons))
	tables := map[string]int{}
	for _, c := range hist {
		tables[c.Table]++
	}
	if tables["library_entries"] != 1 || tables["passes"] != 2 || tables["pass_people"] != 2 || tables["works"] != 3 {
		t.Errorf("history tables %v", tables)
	}
	other := user(t, s, "robin@example.com")
	if _, err := s.History(ctx, other, moons); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user's history: %v", err)
	}
}

func TestTrashAndRestore(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Finished: "2024"}))
	check(t, s.TrashEntry(ctx, u, e))
	if got := must[[]Row](t)(s.Library(ctx, u, Filter{})); len(got) != 0 {
		t.Errorf("trashed entry listed: %v", rowTitles(got))
	}
	trash := trashOf(t, s, ctx, u)
	if len(trash) != 1 || trash[0].Kind != "entry" || trash[0].Label != "Northbound" {
		t.Fatalf("trash %+v", trash)
	}
	// Adding the same title again is allowed.
	again := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	check(t, s.Restore(ctx, u, "entry", e)) // each custom add is its own work
	check(t, s.TrashEntry(ctx, u, again))
	if got := must[[]Row](t)(s.Library(ctx, u, Filter{})); len(got) != 1 || got[0].PassCount != 1 {
		t.Errorf("after restore: %+v", got)
	}
	if err := s.Restore(ctx, u, "nonsense", e); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown kind: %v", err)
	}
	if err := s.Restore(ctx, u, "entry", e); !errors.Is(err, ErrNotFound) {
		t.Errorf("restoring a live entry: %v", err)
	}
}

func TestTrashOrderWithinASecond(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	first := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	second := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Harbor Lights"}))
	person := must[int64](t)(s.AddPerson(ctx, u, "Sam"))
	view := must[int64](t)(s.SaveView(ctx, u, "Finished", "status=done"))
	type item struct {
		kind, table string
		id          int64
	}
	// Deleted in this order, all in one second.
	deleted := []item{{"view", "saved_views", view}, {"entry", "library_entries", second}, {"person", "people", person}, {"entry", "library_entries", first}}
	for _, d := range deleted {
		_, err := s.DB.ExecContext(ctx, `UPDATE `+d.table+` SET deleted_at = '2026-03-01T10:00:00Z' WHERE id = ?`, d.id)
		check(t, err)
	}
	var got []item
	for _, it := range trashOf(t, s, ctx, u) {
		got = append(got, item{kind: it.Kind, id: it.ID})
	}
	var want []item
	for _, d := range slices.Backward(deleted) {
		want = append(want, item{kind: d.kind, id: d.id})
	}
	if !slices.Equal(got, want) {
		t.Errorf("trash %v, want the last deleted first: %v", got, want)
	}
}

func TestPlays(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	game := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Harbor Lights"}))
	movie := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	if _, err := s.AddPlay(ctx, u, movie, PlayInput{Outcome: "competitive", Played: true}); !isInvalid(err, "play") {
		t.Errorf("play of a movie: %v", err)
	}
	if _, err := s.AddPlay(ctx, u, game, PlayInput{Outcome: "draw"}); !isInvalid(err, "outcome") {
		t.Errorf("bad outcome: %v", err)
	}
	add := func(in PlayInput) int64 { return must[int64](t)(s.AddPlay(ctx, u, game, in)) }
	add(PlayInput{Date: "2026-01-10", Outcome: "competitive", Played: true, IWon: true, MyScore: 82, Others: []string{"Sam"}})
	add(PlayInput{Date: "2026-02-01", Outcome: "competitive", Played: true, Others: []string{"Sam", "Jordan"}, Winners: []string{"sam"}})
	coop := add(PlayInput{Date: "2026-03-01", Outcome: "coop_win", Played: true, IWon: true, Others: []string{"Jordan"}})
	add(PlayInput{Date: "2025-12-01", Outcome: "coop_loss", Played: true})
	// A winner who wasn't listed as a player still played.
	add(PlayInput{Date: "2026-04", Outcome: "competitive", Played: true, Winners: []string{"Riley"}})

	plays := must[[]Play](t)(s.Plays(ctx, u, game))
	if len(plays) != 5 || plays[0].Date != "2026-04" {
		t.Fatalf("plays %+v", plays)
	}
	won := 0
	for _, p := range plays {
		if p.Won() {
			won++
		}
	}
	if won != 2 {
		t.Errorf("won %d, want 2 (one competitive, one co-op)", won)
	}
	if p := plays[0]; len(p.Players) != 2 || !p.Players[0].Self || p.Players[1].Name != "Riley" || !p.Players[1].Winner {
		t.Errorf("unlisted winner: %+v", p.Players)
	}
	if p := plays[3]; p.Players[0].Score != 82 || p.Players[0].Winner != true {
		t.Errorf("first play %+v", p.Players)
	}
	stats := yearGames(t, s, u, 2026)
	if st := stats[game]; st.Plays != 4 || st.Wins != 2 {
		t.Errorf("2026 stats %+v", st)
	}
	// Plays put the game in the year view.
	if got := rowTitles(must[[]Row](t)(s.Library(ctx, u, Filter{YearFrom: 2025, YearTo: 2025}))); !slices.Equal(got, []string{"Harbor Lights"}) {
		t.Errorf("2025: %v", got)
	}
	if _, err := s.TrashPlay(ctx, u, coop); err != nil {
		t.Fatal(err)
	}
	if st := yearGames(t, s, u, 2026)[game]; st.Plays != 3 || st.Wins != 1 {
		t.Errorf("after trashing: %+v", st)
	}
	check(t, s.Restore(ctx, u, "play", coop))
	// An unfinished play counts as a play, but not toward the win rate.
	unfinished := must[int64](t)(s.AddPlay(ctx, u, game, PlayInput{Date: "2026-05-01", Outcome: "unfinished", Played: true, IWon: true}))
	if st := yearGames(t, s, u, 2026)[game]; st.Plays != 5 || st.Decided != 4 || st.Wins != 2 {
		t.Errorf("with an unfinished play: %+v", st)
	}
	if ps := must[[]Play](t)(s.Plays(ctx, u, game)); ps[0].ID != unfinished || ps[0].Won() {
		t.Errorf("unfinished play won: %+v", ps[0])
	}
	other := user(t, s, "robin@example.com")
	if _, err := s.TrashPlay(ctx, other, coop); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user trashed a play: %v", err)
	}
}

func TestLiveEventDetails(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "live_event", Title: "The Glass Opera"}))
	p := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Finished: "2025-05-03", Venue: "Teatro Azul", City: "Lisbon"}))
	got := must[Pass](t)(s.Pass(ctx, u, p))
	if got.Venue != "Teatro Azul" || got.City != "Lisbon" || got.Performers != "" {
		t.Errorf("details %+v", got)
	}
	// An imported key survives an edit; cleared fields go away.
	if _, err := s.DB.Exec(`UPDATE passes SET details = json_set(details, '$.seat', 'B12') WHERE id = ?`, p); err != nil {
		t.Fatal(err)
	}
	check(t, s.UpdatePass(ctx, u, p, PassInput{Status: "done", Finished: "2025-05-03", City: "Lisbon", Performers: "The Quiet Choir"}))
	var details string
	s.DB.QueryRow(`SELECT details FROM passes WHERE id = ?`, p).Scan(&details)
	if details != `{"city":"Lisbon","seat":"B12","performers":"The Quiet Choir"}` {
		t.Errorf("details after edit: %s", details)
	}
	if got := rowTitles(must[[]Row](t)(s.Library(ctx, u, Filter{City: "lisbon"}))); !slices.Equal(got, []string{"The Glass Opera"}) {
		t.Errorf("city filter: %v", got)
	}
	if got := must[[]string](t)(s.Cities(ctx, u)); !slices.Equal(got, []string{"Lisbon"}) {
		t.Errorf("cities %v", got)
	}
	// No details at all stays NULL.
	p2 := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done"}))
	var n int
	s.DB.QueryRow(`SELECT count(*) FROM passes WHERE id = ? AND details IS NULL`, p2).Scan(&n)
	if n != 1 {
		t.Error("empty details stored as an object")
	}
}

// yearGames is each board game's record in a year, by entry.
func yearGames(t *testing.T, s *Store, userID int64, year int) map[int64]WinRate {
	t.Helper()
	out := map[int64]WinRate{}
	for _, g := range must[BoardGames](t)(s.BoardGames(t.Context(), userID, year)).Games {
		out[g.EntryID] = g.WinRate
	}
	return out
}
