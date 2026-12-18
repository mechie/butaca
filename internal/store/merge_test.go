package store

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
)

// A Fix match onto a work the user has merges the entries: a
// recommender both name is kept once, with the earlier date and both
// notes, and both entries' notes join, even past the limit.
func TestRematchMerges(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	film := func(id int) CatalogWork {
		return CatalogWork{Type: "movie", Title: "Low Tide", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": id}}
	}
	had := must[Added](t)(s.AddFromCatalog(ctx, alex, film(1), false))
	wrong := must[Added](t)(s.AddFromCatalog(ctx, alex, film(2), false))
	check(t, s.AddRecommendation(ctx, alex, had.EntryID, "Sam", "", "at the pub", fuzzy.Date("2021")))
	check(t, s.AddRecommendation(ctx, alex, wrong.EntryID, "Sam", "", "again", fuzzy.Date("2019")))
	check(t, s.AddRecommendation(ctx, alex, wrong.EntryID, "Robin", "a podcast", "", ""))
	setNotes(t, s, had.EntryID, strings.Repeat("a", MaxNotes*2/3))
	setNotes(t, s, wrong.EntryID, strings.Repeat("b", MaxNotes*2/3))
	must[Rematched](t)(s.RematchEntry(ctx, alex, wrong.EntryID, film(1)))
	if e := must[Entry](t)(s.Entry(ctx, alex, had.EntryID)); len(e.Notes) != 2*(MaxNotes*2/3)+2 {
		t.Errorf("%d characters of notes", len(e.Notes))
	}
	recs := must[[]Recommendation](t)(s.Recommendations(ctx, alex, had.EntryID))
	got := map[string]Recommendation{}
	for _, r := range recs {
		got[r.PersonName+r.FreeText] = r
	}
	if len(recs) != 3 || got["Sam"].Date != "2019" || got["Sam"].Note != "at the pub\nagain" || got["a podcast"].ID == 0 || got["Robin"].ID == 0 {
		t.Errorf("recommendations %+v", recs)
	}
}

// A custom show's season with no number (an edited export) doesn't stop
// the show being accepted.
func TestAcceptUnnumberedSeason(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	must[int64](t)(s.AddToMatch(ctx, alex, NewEntry{Type: "show", Title: "Harbour Lights", Seasons: 2}, ImportHints{Key: "show:harbour"}))
	_, err := s.DB.ExecContext(ctx, `UPDATE works SET sort_index = NULL WHERE parent_id IS NOT NULL AND sort_index = 2`)
	check(t, err)
	q := must[[]QueuedMatch](t)(s.PendingMatches(ctx, alex))
	res := must[AcceptResult](t)(s.AcceptMatch(ctx, alex, q[0].ID, CatalogWork{Type: "show", Title: "Harbour Lights", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 6}, Seasons: []CatalogSeason{{Number: 1, Title: "Season 1"}}}, "user", 1))
	untitled(t, s)
	var titles string
	check(t, s.DB.QueryRowContext(ctx, `SELECT group_concat(title, '|') FROM (SELECT title FROM works WHERE parent_id = ? ORDER BY title)`,
		res.WorkID).Scan(&titles))
	if titles != "Harbour Lights|Season 1" {
		t.Errorf("seasons %q", titles)
	}
}

// A season numbered as high as can be (an edited export) leaves no
// number for an unnumbered one: the accept is refused, not wrapped round.
func TestAcceptSeasonNumbersRunOut(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	must[int64](t)(s.AddToMatch(ctx, alex, NewEntry{Type: "show", Title: "Harbour Lights", Seasons: 3}, ImportHints{Key: "show:harbour"}))
	_, err := s.DB.ExecContext(ctx, `UPDATE works SET sort_index = iif(sort_index = 2, 9223372036854775807, NULL)
		WHERE parent_id IS NOT NULL AND sort_index > 1`)
	check(t, err)
	show := CatalogWork{Type: "show", Title: "Harbour Lights", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 6},
		Seasons: []CatalogSeason{{Number: 1, Title: "Season 1"}}}
	must[Added](t)(s.AddFromCatalog(ctx, user(t, s, "robin@example.com"), show, false)) // in the catalog: the seasons merge
	q := must[[]QueuedMatch](t)(s.PendingMatches(ctx, alex))
	if _, err := s.AcceptMatch(ctx, alex, q[0].ID, show, "user", 1); err == nil {
		t.Error("accepted")
	}
	var wrapped int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM works WHERE sort_index < 0`).Scan(&wrapped))
	if wrapped != 0 {
		t.Errorf("%d seasons numbered below zero", wrapped)
	}
}

// A match accepted onto a work that later merges into another points at
// that other work, so its entry is still found (and Fix match finds it).
func TestMergeRepointsMatches(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	must[int64](t)(s.AddToMatch(ctx, alex, NewEntry{Type: "movie", Title: "Low Tide"}, ImportHints{Key: "movie:low-tide"}))
	q := must[[]QueuedMatch](t)(s.PendingMatches(ctx, alex))
	res := must[AcceptResult](t)(s.AcceptMatch(ctx, alex, q[0].ID, CatalogWork{Type: "movie", Title: "Low Tide", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 1}}, "user", 1))
	other := must[Added](t)(s.AddFromCatalog(ctx, user(t, s, "robin@example.com"),
		CatalogWork{Type: "movie", Title: "Low Tide", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 2}}, false))
	tx := must[*sql.Tx](t)(s.DB.BeginTx(ctx, nil))
	check(t, mergeWorks(ctx, tx, other.WorkID, res.WorkID))
	check(t, tx.Commit())
	m := must[Match](t)(s.Match(ctx, alex, q[0].ID))
	if m.IntoWorkID != other.WorkID || m.EntryID != res.EntryID {
		t.Errorf("match into work %d, entry %d; want %d, %d", m.IntoWorkID, m.EntryID, other.WorkID, res.EntryID)
	}
}

// A recommender back from the Trash while the entry lists them again is
// refused, as adding them again is.
func TestRestoreRecommenderTwice(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	entry := must[int64](t)(s.AddEntry(ctx, alex, NewEntry{Type: "movie", Title: "Low Tide"}))
	sam := func() int64 {
		var id int64
		check(t, s.DB.QueryRowContext(ctx, `SELECT max(id) FROM recommendations WHERE entry_id = ? AND deleted_at IS NULL`, entry).Scan(&id))
		return id
	}
	check(t, s.AddRecommendation(ctx, alex, entry, "Sam", "", "", ""))
	first := sam()
	check(t, s.TrashRecommendation(ctx, alex, first))
	check(t, s.AddRecommendation(ctx, alex, entry, "sam", "", "", ""))
	var v *ValidationError
	if err := s.Restore(ctx, alex, "recommendation", first); !errors.As(err, &v) {
		t.Errorf("restore: %v", err)
	}
	if recs := must[[]Recommendation](t)(s.Recommendations(ctx, alex, entry)); len(recs) != 1 {
		t.Errorf("recommendations %+v", recs)
	}
}

// A season an accepted import moved onto a shared show keeps its number
// where the show has none, and becomes the provider's once the provider
// sends it.
func TestMergedSeasonBecomesProviders(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	show := func(numbers ...int) CatalogWork {
		w := CatalogWork{Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201}}
		for _, n := range numbers {
			w.Seasons = append(w.Seasons, CatalogSeason{Number: n, Title: fmt.Sprint("Season ", n),
				ExternalIDs: map[string]any{"tmdb": 2010 + n}})
		}
		return w
	}
	theirs := must[Added](t)(s.AddFromCatalog(ctx, robin, show(1, 3), false))
	entry := must[int64](t)(s.AddToMatch(ctx, alex, NewEntry{Type: "show", Title: "Paper Moons", Seasons: 4}, ImportHints{Key: "show:paper-moons"}))
	passes := map[int]int64{}
	for _, n := range []int{2, 4} {
		var id int64
		check(t, s.DB.QueryRowContext(ctx, `SELECT w.id FROM works w JOIN library_entries e ON e.work_id = w.parent_id
			WHERE e.id = ? AND w.sort_index = ?`, entry, n).Scan(&id))
		passes[n] = must[int64](t)(s.AddPass(ctx, alex, entry, PassInput{SeasonID: id, Status: "done"}))
	}
	q := must[[]QueuedMatch](t)(s.PendingMatches(ctx, alex))
	res := must[AcceptResult](t)(s.AcceptMatch(ctx, alex, q[0].ID, show(1, 3), "user", 1))
	if res.WorkID != theirs.WorkID {
		t.Fatalf("accepted onto %d, want %d", res.WorkID, theirs.WorkID)
	}
	must[Added](t)(s.AddFromCatalog(ctx, robin, show(1, 2, 3, 4), false)) // the provider now sends seasons 2 and 4
	for n, pass := range passes {
		var number int
		var custom bool
		var ids string
		check(t, s.DB.QueryRowContext(ctx, `SELECT w.sort_index, w.is_custom, w.external_ids FROM passes p JOIN works w ON w.id = p.season_work_id
			WHERE p.id = ?`, pass).Scan(&number, &custom, &ids))
		if number != n || custom || ids != fmt.Sprintf(`{"tmdb":%d}`, 2010+n) {
			t.Errorf("alex's pass on season %d is on %d (custom %v, ids %s)", n, number, custom, ids)
		}
	}
	var seasons int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM works WHERE parent_id = ? AND deleted_at IS NULL`, theirs.WorkID).Scan(&seasons))
	if seasons != 4 {
		t.Errorf("%d seasons", seasons)
	}
}

// Moved seasons with no number, or one a season before them took, are
// numbered after the last, in order.
func TestMergeSeasonsUnnumbered(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	show := CatalogWork{Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201},
		Seasons: []CatalogSeason{{Number: 1, Title: "Season 1"}}}
	theirs := must[Added](t)(s.AddFromCatalog(ctx, robin, show, false))
	entry := must[int64](t)(s.AddToMatch(ctx, alex, NewEntry{Type: "show", Title: "Paper Moons", Seasons: 4}, ImportHints{Key: "show:paper-moons"}))
	season := map[int]int64{}
	for n := 2; n <= 4; n++ {
		var id int64
		check(t, s.DB.QueryRowContext(ctx, `SELECT w.id FROM works w JOIN library_entries e ON e.work_id = w.parent_id
			WHERE e.id = ? AND w.sort_index = ?`, entry, n).Scan(&id))
		season[n] = id
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE works SET sort_index = CASE id WHEN ? THEN NULL ELSE 3 END WHERE id IN (?, ?)`,
		season[2], season[2], season[4])
	check(t, err)
	q := must[[]QueuedMatch](t)(s.PendingMatches(ctx, alex))
	must[AcceptResult](t)(s.AcceptMatch(ctx, alex, q[0].ID, show, "user", 1))
	for was, want := range map[int]int{2: 5, 3: 3, 4: 4} { // 2 lost its number, 4 was a second 3
		var got int
		var parent int64
		check(t, s.DB.QueryRowContext(ctx, `SELECT sort_index, parent_id FROM works WHERE id = ?`, season[was]).Scan(&got, &parent))
		if got != want || parent != theirs.WorkID {
			t.Errorf("season %d is number %d on %d, want %d on %d", was, got, parent, want, theirs.WorkID)
		}
	}
}

// Undoing a Fix match is refused, writing nothing, once what it would
// put back no longer holds: the entry merged into another since, a pass
// logged on the new work's season, the old work back in the library as
// another entry, or the old work or its season gone.
func TestUndoRematchRefused(t *testing.T) {
	t.Parallel()
	show := func(id int) CatalogWork {
		return CatalogWork{Type: "show", Title: "Harbour Lights", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": id},
			Seasons: []CatalogSeason{{Number: 1, Title: "Season 1", ExternalIDs: map[string]any{"tmdb": 10 * id}}}}
	}
	for name, tc := range map[string]struct {
		since func(t *testing.T, s *Store, alex int64, old Added, fixed Rematched)
		msg   string
	}{
		"merged away": {func(t *testing.T, s *Store, alex int64, _ Added, fixed Rematched) {
			other := must[Added](t)(s.AddFromCatalog(t.Context(), alex, show(3), false))
			check(t, s.tx(t.Context(), func(tx *sql.Tx) error { return mergeWorks(t.Context(), tx, other.WorkID, fixed.WorkID) }))
		}, "error.undo_changed"},
		"a pass on the new season": {func(t *testing.T, s *Store, alex int64, old Added, fixed Rematched) {
			var season int64
			check(t, s.DB.QueryRowContext(t.Context(), `SELECT id FROM works WHERE parent_id = ?`, fixed.WorkID).Scan(&season))
			must[int64](t)(s.AddPass(t.Context(), alex, old.EntryID, PassInput{SeasonID: season, Status: "done"}))
		}, "error.undo_changed"},
		"the old work held again": {func(t *testing.T, s *Store, alex int64, _ Added, _ Rematched) {
			must[Added](t)(s.AddFromCatalog(t.Context(), alex, show(1), false))
		}, "error.undo_held_again"},
		"the old work merged away": {func(t *testing.T, s *Store, _ int64, old Added, _ Rematched) {
			other := must[Added](t)(s.AddFromCatalog(t.Context(), user(t, s, "robin@example.com"), show(4), false))
			check(t, s.tx(t.Context(), func(tx *sql.Tx) error { return mergeWorks(t.Context(), tx, other.WorkID, old.WorkID) }))
		}, "error.undo_changed"},
		"the old season gone": {func(t *testing.T, s *Store, _ int64, old Added, _ Rematched) {
			_, err := s.DB.ExecContext(t.Context(), `UPDATE works SET deleted_at = '2026-01-01' WHERE id = ?`, old.Seasons[0])
			check(t, err)
		}, "error.undo_changed"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStore(t)
			ctx := t.Context()
			alex := user(t, s, "alex@example.com")
			old := must[Added](t)(s.AddFromCatalog(ctx, alex, show(1), false))
			must[int64](t)(s.AddPass(ctx, alex, old.EntryID, PassInput{SeasonID: old.Seasons[0], Status: "done"}))
			from := must[int64](t)(s.LastChange(ctx, alex, old.EntryID))
			fixed := must[Rematched](t)(s.RematchEntry(ctx, alex, old.EntryID, show(2)))
			to := must[int64](t)(s.LastChange(ctx, alex, old.EntryID))
			tc.since(t, s, alex, old, fixed)
			rows, passes := counts(t, s), passesOf(t, s, alex)
			var v *ValidationError
			if err := s.UndoChanges(ctx, alex, old.EntryID, from+1, to); !errors.As(err, &v) || v.Msg != tc.msg {
				t.Fatalf("undo: %v, want %s", err, tc.msg)
			}
			if counts(t, s) != rows || !slices.Equal(passesOf(t, s, alex), passes) {
				t.Errorf("a refused undo wrote: passes %v, were %v", passesOf(t, s, alex), passes)
			}
		})
	}
}

// Removing a season leaves the passes in the Trash on it, the user's and
// another's, as they are (the other's history too); restored or undone,
// each comes back as a whole-show pass.
func TestRemoveSeasonTrashedPasses(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	show := CatalogWork{Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 3},
		Seasons: []CatalogSeason{{Number: 1, Title: "Season 1", ExternalIDs: map[string]any{"tmdb": 30}}}}
	a := must[Added](t)(s.AddFromCatalog(ctx, alex, show, false))
	check(t, s.AddSeason(ctx, alex, a.EntryID))
	var s2 int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT id FROM works WHERE parent_id = ? AND sort_index = 2`, a.WorkID).Scan(&s2))
	r := must[Added](t)(s.AddFromCatalog(ctx, robin, show, false))
	robins := must[int64](t)(s.AddPass(ctx, robin, r.EntryID, PassInput{SeasonID: s2, Status: "done"}))
	check(t, s.TrashPass(ctx, robin, robins))
	restored := must[int64](t)(s.AddPass(ctx, alex, a.EntryID, PassInput{SeasonID: s2, Status: "dropped"}))
	undone := must[int64](t)(s.AddPass(ctx, alex, a.EntryID, PassInput{SeasonID: s2, Status: "paused"}))
	check(t, s.TrashPass(ctx, alex, restored))
	before := must[int64](t)(s.LastChange(ctx, alex, a.EntryID))
	check(t, s.TrashPass(ctx, alex, undone))
	trashed := must[int64](t)(s.LastChange(ctx, alex, a.EntryID))
	logged := func() (n int) {
		check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM change_log WHERE user_id = ?`, robin).Scan(&n))
		return n
	}
	was := logged()
	check(t, s.RemoveSeason(ctx, alex, a.EntryID, s2))
	if now := logged(); now != was {
		t.Errorf("robin's change log went from %d to %d", was, now)
	}
	check(t, s.Restore(ctx, robin, "pass", robins))
	check(t, s.Restore(ctx, alex, "pass", restored))
	check(t, s.UndoChanges(ctx, alex, a.EntryID, before+1, trashed))
	for _, p := range []int64{robins, restored, undone} {
		var season *int64
		check(t, s.DB.QueryRowContext(ctx, `SELECT season_work_id FROM passes WHERE id = ?`, p).Scan(&season))
		if season != nil {
			t.Errorf("pass %d back on removed season %d", p, *season)
		}
	}
}

// Where an older database has a custom season and the provider's of one
// number, the provider sending it again finds its own, and a Fix match
// puts passes on the provider's.
func TestProvidersSeasonFirst(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	show := func(id int) CatalogWork {
		return CatalogWork{Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": id},
			Seasons: []CatalogSeason{{Number: 1, Title: "Season 1", ExternalIDs: map[string]any{"tmdb": 10 * id}}}}
	}
	theirs := must[Added](t)(s.AddFromCatalog(ctx, user(t, s, "robin@example.com"), show(2), false))
	var custom int64
	check(t, s.DB.QueryRowContext(ctx, `INSERT INTO works (id, type, title, parent_id, sort_index, is_custom)
		VALUES (?, 'show', 'Mine', ?, 1, 1) RETURNING id`, theirs.Seasons[0]-100, theirs.WorkID).Scan(&custom))
	check(t, (&Shared{DB: s.DB}).RefreshWork(ctx, theirs.WorkID, show(2)))
	var still bool
	check(t, s.DB.QueryRowContext(ctx, `SELECT is_custom FROM works WHERE id = ?`, custom).Scan(&still))
	if !still {
		t.Error("the custom season became a second provider season")
	}
	a := must[Added](t)(s.AddFromCatalog(ctx, alex, show(1), false))
	pass := must[int64](t)(s.AddPass(ctx, alex, a.EntryID, PassInput{SeasonID: a.Seasons[0], Status: "done"}))
	must[Rematched](t)(s.RematchEntry(ctx, alex, a.EntryID, show(2)))
	if got := must[Pass](t)(s.Pass(ctx, alex, pass)); got.SeasonID != theirs.Seasons[0] {
		t.Errorf("pass on season %d, want the provider's %d", got.SeasonID, theirs.Seasons[0])
	}
}

// Empty text, which an older import kept, names no recommender: two
// people recommending with it are two, restored or merged.
func TestEmptyRecommenderText(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	film := func(id int) CatalogWork {
		return CatalogWork{Type: "movie", Title: "Low Tide", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": id}}
	}
	kept := must[Added](t)(s.AddFromCatalog(ctx, alex, film(1), false))
	moved := must[Added](t)(s.AddFromCatalog(ctx, alex, film(2), false))
	check(t, s.AddRecommendation(ctx, alex, kept.EntryID, "Sam", "", "", ""))
	check(t, s.AddRecommendation(ctx, alex, kept.EntryID, "Robin", "", "", ""))
	check(t, s.AddRecommendation(ctx, alex, moved.EntryID, "Kim", "", "", ""))
	_, err := s.DB.ExecContext(ctx, `UPDATE recommendations SET free_text = ''`)
	check(t, err)
	var robin int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT max(id) FROM recommendations WHERE entry_id = ?`, kept.EntryID).Scan(&robin))
	check(t, s.TrashRecommendation(ctx, alex, robin))
	if err := s.Restore(ctx, alex, "recommendation", robin); err != nil {
		t.Errorf("restore: %v", err)
	}
	must[Rematched](t)(s.RematchEntry(ctx, alex, moved.EntryID, film(1)))
	var live int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM recommendations WHERE entry_id = ? AND deleted_at IS NULL`, kept.EntryID).Scan(&live))
	if live != 3 {
		t.Errorf("%d recommenders after the merge, want 3", live)
	}
}

// An entry that names a recommender twice (an import can) gives all of
// it to the entry it merges into: every note, and the earliest date.
func TestMergeRecommenderTwice(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	film := func(id int) CatalogWork {
		return CatalogWork{Type: "movie", Title: "Low Tide", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": id}}
	}
	kept := must[Added](t)(s.AddFromCatalog(ctx, alex, film(1), false))
	moved := must[Added](t)(s.AddFromCatalog(ctx, alex, film(2), false))
	check(t, s.AddRecommendation(ctx, alex, kept.EntryID, "Sam", "", "kept", "2020"))
	check(t, s.AddRecommendation(ctx, alex, moved.EntryID, "Sam", "", "first", "2019"))
	_, err := s.DB.ExecContext(ctx, `INSERT INTO recommendations (entry_id, person_id, date, note)
		SELECT entry_id, person_id, '2018', 'second' FROM recommendations WHERE entry_id = ?`, moved.EntryID)
	check(t, err)
	must[Rematched](t)(s.RematchEntry(ctx, alex, moved.EntryID, film(1)))
	var n int
	var date, note string
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*), max(date), max(note) FROM recommendations WHERE entry_id = ? AND deleted_at IS NULL`,
		kept.EntryID).Scan(&n, &date, &note))
	if n != 1 || date != "2018" || note != "kept\nfirst\nsecond" {
		t.Errorf("%d recommenders, dated %s, noted %q", n, date, note)
	}
}
