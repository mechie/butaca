package store

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// twin is a movie from TMDB, or a show with that many seasons.
func twin(typ string, id, seasons int) CatalogWork {
	w := CatalogWork{Type: typ, Title: "Low Tide", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": id}}
	for n := 1; n <= seasons; n++ {
		w.Seasons = append(w.Seasons, CatalogSeason{Number: n, Title: "Season " + string(rune('0'+n)), ExternalIDs: map[string]any{"tmdb": 100*id + n}})
	}
	return w
}

// seasonOf is the entry's season number n.
func seasonOf(t *testing.T, s *Store, u, entry int64, n int) int64 {
	t.Helper()
	for _, w := range must[Entry](t)(s.Entry(t.Context(), u, entry)).Seasons {
		if w.SortIndex == n {
			return w.ID
		}
	}
	t.Fatalf("entry %d has no season %d", entry, n)
	return 0
}

// A film entered by hand merges into the provider's: the page says what
// moves, and it does; the watch on both, by the user's say, is one, with
// the score picked and all that either said of it.
func TestMergeEntries(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	kept := must[Added](t)(s.AddFromCatalog(ctx, u, twin("movie", 1234567, 0), false)).EntryID
	hand := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Low Tide"}))
	handWork := must[Entry](t)(s.Entry(ctx, u, hand)).Work.ID
	if _, err := shared(s).SetCover(ctx, handWork, "mine.jpg"); err != nil {
		t.Fatal(err)
	}
	ours := must[int64](t)(s.AddPass(ctx, u, kept, PassInput{Status: "done", Finished: "2023-09", Score: 7, Notes: "Again soon.", Companions: []string{"Zoë"}}))
	theirs := must[int64](t)(s.AddPass(ctx, u, hand, PassInput{Status: "done", Started: "2023-09-16", Finished: "2023-09-17", Score: 8, Notes: "Cold.",
		Format: "cinema", Companions: []string{"Sam", "Zoë"}}))
	earlier := must[int64](t)(s.AddPass(ctx, u, hand, PassInput{Status: "done", Finished: "2020"}))
	check(t, s.AddActivity(ctx, u, hand, "2018", "", false))
	check(t, s.AddActivity(ctx, u, hand, "2023", "a clip", false))
	_, err := s.DB.ExecContext(ctx, `UPDATE activity SET pass_id = ? WHERE date = '2023'`, theirs)
	check(t, err)
	check(t, s.AddRecommendation(ctx, u, kept, "Sam", "", "", ""))
	check(t, s.AddRecommendation(ctx, u, hand, "Sam", "", "", ""))
	check(t, s.AddRecommendation(ctx, u, hand, "Robin", "a podcast", "", ""))
	check(t, s.AddRecommendation(ctx, u, hand, "Morgan", "", "", ""))
	_, err = s.DB.ExecContext(ctx, `UPDATE people SET deleted_at = '2024-01-01T00:00:00Z' WHERE name = 'Morgan'`)
	check(t, err)
	check(t, s.AddTag(ctx, u, kept, "sea"))
	check(t, s.AddTag(ctx, u, hand, "sea"))
	check(t, s.AddTag(ctx, u, hand, "ferries"))
	setNotes(t, s, hand, "The lighthouse.")
	_, err = s.DB.ExecContext(ctx, `INSERT INTO collections (id, user_id, kind, name) VALUES (900, ?1, 'custom', 'Rainy days'), (901, ?1, 'custom', 'Both')`, u)
	check(t, err)
	_, err = s.DB.ExecContext(ctx, `INSERT INTO collection_works (collection_id, work_id, position) SELECT 900, ?1, 1 UNION ALL SELECT 901, ?1, 1
			UNION ALL SELECT 901, work_id, 2 FROM library_entries WHERE id = ?2`, handWork, kept)
	check(t, err)
	_, err = s.DB.ExecContext(ctx, `INSERT INTO year_ranks (user_id, year, entry_id, rank) VALUES (?1, 2020, ?2, 'a'), (?1, 2023, ?2, 'a'), (?1, 2023, ?3, 'b'), (?1, 1999, ?2, 'a')`, u, hand, kept)
	check(t, err)
	_, err = s.DB.ExecContext(ctx, `UPDATE library_entries SET in_backlog = 1, backlog_rank = 'm' WHERE id = ?`, hand)
	check(t, err)
	_, err = s.DB.ExecContext(ctx, `INSERT INTO matches (user_id, work_id, status) VALUES (?, ?, 'kept_custom')`, u, handWork)
	check(t, err)

	m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, kept, hand, nil))
	if m.Either || m.Blocked != "" || m.Cover || !m.DropsCover || !m.Backlog || m.Notes != "The lighthouse." || m.Scores || m.Score != 0 {
		t.Errorf("preview %+v", m)
	}
	if !slices.Equal(m.Recommenders, []string{"Robin", "a podcast"}) || !slices.Equal(m.Tags, []string{"ferries"}) ||
		!slices.Equal(m.Collections, []string{"Rainy days"}) || !slices.Equal(m.Ranked, []int{2020}) || !slices.Equal(m.Counted, []int{2018}) || len(m.Owned) != 0 {
		t.Errorf("gains %v %v %v %v %v %v", m.Recommenders, m.Tags, m.Collections, m.Ranked, m.Counted, m.Owned)
	}
	if len(m.Same) != 1 || m.Same[0].Keep.ID != ours || m.Same[0].From.ID != theirs || !m.Same[0].Scores() {
		t.Fatalf("same %+v", m.Same)
	}
	if a, b := m.Same[0].Dated(); a.ID != theirs || b.ID != ours {
		t.Errorf("the finer date first: %d, %d", a.ID, b.ID)
	}

	// What the page didn't offer is refused, writing nothing.
	rows := counts(t, s)
	var v *ValidationError
	for name, in := range map[string]MergeChoices{
		"another pass": {Once: map[int64]int{earlier: 0}}, "no score": {Once: map[int64]int{theirs: 0}}, "another score": {Once: map[int64]int{theirs: 9}},
		"one not asked about": {}, "one too many": {Once: map[int64]int{theirs: 8}, Apart: []int64{earlier}},
		"a score for the entry": {Score: 7, Apart: []int64{theirs}},
	} {
		if _, err := mergeShown(t, s, u, kept, hand, in); !errors.As(err, &v) || v.Msg != "error.merge_changed" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := mergeShown(t, s, u, hand, kept, MergeChoices{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("the provider's into the one by hand: %v", err)
	}
	if counts(t, s) != rows {
		t.Error("a refused merge wrote")
	}

	res := must[EntriesMerged](t)(mergeShown(t, s, u, kept, hand, MergeChoices{Once: map[int64]int{theirs: 8}, Source: "tmdb"}))
	if res.Entry.ID != kept || res.Moved != 1 || res.Once != 1 || res.DroppedCover != "mine.jpg" || res.Entry.Notes != "The lighthouse." || !res.Entry.InBacklog {
		t.Errorf("merged %+v", res)
	}
	ps := must[[]Pass](t)(s.Passes(ctx, u, kept))
	if len(ps) != 2 || ps[0].ID != ours || ps[1].ID != earlier {
		t.Fatalf("passes %+v", ps)
	}
	p := ps[0]
	var with []string
	for _, c := range p.Companions {
		with = append(with, c.Name)
	}
	if p.Started != "2023-09-16" || p.Finished != "2023-09-17" || p.Score != 8 || p.Notes != "Again soon.\n\nCold." || p.Format != "cinema" || !slices.Equal(with, []string{"Sam", "Zoë"}) {
		t.Errorf("the one watch %+v with %v", p, with)
	}
	var clip int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT pass_id FROM activity WHERE date = '2023'`).Scan(&clip))
	if clip != ours {
		t.Errorf("activity on pass %d, want %d", clip, ours)
	}
	var status, source, sourceID string
	check(t, s.DB.QueryRowContext(ctx, `SELECT status, source, source_id FROM matches WHERE work_id = ? AND into_work_id = ?`, handWork, res.Entry.Work.ID).Scan(&status, &source, &sourceID))
	if status != "accepted" || source != "tmdb" || sourceID != "1234567" {
		t.Errorf("match %s %s %s", status, source, sourceID)
	}
	if into := must[int64](t)(s.MergedInto(ctx, u, hand)); into != kept {
		t.Errorf("merged into %d", into)
	}
	if _, err := s.MergedInto(ctx, u, kept); !errors.Is(err, ErrNotFound) {
		t.Errorf("the kept one merged into: %v", err)
	}
	if _, err := s.MergeEntriesPreview(ctx, u, kept, hand, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("merging again: %v", err)
	}
	// The watch that went is in the Trash, and comes back as its own.
	check(t, s.Restore(ctx, u, "pass", theirs))
	if ps := must[[]Pass](t)(s.Passes(ctx, u, kept)); len(ps) != 3 {
		t.Errorf("%d passes once it's back", len(ps))
	}
}

// Unticked, a watch on both is two; one of another user's, or not alike,
// can't be merged.
func TestMergeEntriesApart(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	a := must[Added](t)(s.AddFromCatalog(ctx, u, twin("movie", 1, 0), false)).EntryID
	b := must[Added](t)(s.AddFromCatalog(ctx, u, twin("movie", 2, 0), false)).EntryID
	robins := must[Added](t)(s.AddFromCatalog(ctx, other, twin("movie", 2, 0), false)).EntryID
	elsewhere := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "High Tide"}))
	as := must[int64](t)(s.AddPass(ctx, u, a, PassInput{Status: "done", Finished: "2023-09-17"}))
	must[int64](t)(s.AddPass(ctx, u, b, PassInput{Status: "done", Finished: "2023-09-17"}))
	for name, pair := range map[string][2]int64{"another's": {a, robins}, "not alike": {a, elsewhere}, "itself": {a, a}} {
		if _, err := mergeShown(t, s, u, pair[0], pair[1], MergeChoices{}); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	work := must[Entry](t)(s.Entry(ctx, u, a)).Work.ID
	if _, err := shared(s).SetCover(ctx, work, "poster.jpg"); err != nil {
		t.Fatal(err)
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO collections (id, user_id, kind, name) VALUES (900, ?, 'custom', 'Rainy days')`, u)
	check(t, err)
	_, err = s.DB.ExecContext(ctx, `INSERT INTO collection_works (collection_id, work_id, position) VALUES (900, ?, 1)`, work)
	check(t, err)
	if m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, b, a, nil)); m.Cover || m.DropsCover || m.Backlog || !m.Either || !slices.Equal(m.Collections, []string{"Rainy days"}) {
		t.Errorf("preview %+v", m)
	}
	res := must[EntriesMerged](t)(mergeShown(t, s, u, b, a, MergeChoices{Apart: []int64{as}, Source: "tmdb"}))
	var in int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT work_id FROM collection_works WHERE collection_id = 900`).Scan(&in))
	if in != res.Entry.Work.ID {
		t.Errorf("the collection has work %d, want %d", in, res.Entry.Work.ID)
	}
	if res.Moved != 1 || res.Once != 0 || len(must[[]Pass](t)(s.Passes(ctx, u, b))) != 2 {
		t.Errorf("merged %+v", res)
	}
	// Both works stay in the catalog.
	var live int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM works WHERE deleted_at IS NULL AND is_custom = 0`).Scan(&live))
	if live != 2 {
		t.Errorf("%d works", live)
	}
}

// Two entered by hand merge, the kept one taking what it lacks: cover,
// date, original title and genres. A watch still open takes the entry
// off the backlog.
func TestMergeEntriesByHand(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	a := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: "Low Tide", Backlog: true}))
	b := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: "Low Tide", OriginalTitle: "Marea baixa", ReleaseDate: "2001", Genres: []string{"mystery"}, Backlog: true}))
	work := must[Entry](t)(s.Entry(ctx, u, b)).Work.ID
	if _, err := shared(s).SetCover(ctx, work, "mine.jpg"); err != nil {
		t.Fatal(err)
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO matches (user_id, work_id, status) VALUES (?, ?, 'failed')`, u, work)
	check(t, err)
	open := must[int64](t)(s.AddPass(ctx, u, b, PassInput{Status: "in_progress", Started: "2024"}))
	m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, a, b, nil))
	if !m.Either || !m.Cover || m.DropsCover || m.Backlog {
		t.Errorf("preview %+v", m)
	}
	res := must[EntriesMerged](t)(mergeShown(t, s, u, a, b, MergeChoices{}))
	w := res.Entry.Work
	if res.DroppedCover != "" || w.CoverPath != "mine.jpg" || w.ReleaseDate != "2001" || w.OriginalTitle != "Marea baixa" || !slices.Equal(w.Genres, []string{"mystery"}) || res.Entry.InBacklog {
		t.Errorf("merged %+v", res)
	}
	if ps := must[[]Pass](t)(s.Passes(ctx, u, a)); len(ps) != 1 || ps[0].ID != open {
		t.Errorf("passes %+v", ps)
	}
	var status string
	check(t, s.DB.QueryRowContext(ctx, `SELECT status FROM matches`).Scan(&status))
	if status != "kept_custom" {
		t.Errorf("match %s", status)
	}

	// The kept one's own cover and date win, and the other's cover goes.
	c := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: "Low Tide"}))
	if _, err := shared(s).SetCover(ctx, must[Entry](t)(s.Entry(ctx, u, c)).Work.ID, "other.jpg"); err != nil {
		t.Fatal(err)
	}
	res = must[EntriesMerged](t)(mergeShown(t, s, u, a, c, MergeChoices{}))
	if res.DroppedCover != "other.jpg" || res.Entry.Work.CoverPath != "mine.jpg" || res.Entry.Work.ReleaseDate != "2001" {
		t.Errorf("merged %+v", res)
	}
}

// Board games: each entry's own score, to pick from, and its plays.
func TestMergeEntriesBoardGames(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	game := func(score int) int64 {
		id := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Harbour"}))
		if score > 0 {
			_, err := s.DB.ExecContext(ctx, `UPDATE library_entries SET score = ? WHERE id = ?`, score, id)
			check(t, err)
		}
		must[int64](t)(s.AddPlay(ctx, u, id, PlayInput{Date: "2024-01-02", Outcome: "unfinished"}))
		return id
	}
	a, b, c := game(7), game(9), game(0)
	m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, a, b, nil))
	if !m.Scores || m.Score != 0 || m.KeepPlays != 1 || m.FromPlays != 1 {
		t.Errorf("preview %+v", m)
	}
	var v *ValidationError
	for _, score := range []int{0, 8} {
		if _, err := mergeShown(t, s, u, a, b, MergeChoices{Score: score}); !errors.As(err, &v) {
			t.Errorf("score %d: %v", score, err)
		}
	}
	res := must[EntriesMerged](t)(mergeShown(t, s, u, a, b, MergeChoices{Score: 9}))
	if res.Entry.Score != 9 || res.Moved != 1 {
		t.Errorf("merged %+v", res)
	}
	if m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, c, a, nil)); m.Scores || m.Score != 9 || m.FromPlays != 2 {
		t.Errorf("preview onto one with no score %+v", m)
	}
	if m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, a, c, nil)); m.Scores || m.Score != 0 || m.Cover || m.DropsCover {
		t.Errorf("preview of one with no score %+v", m)
	}
	if res := must[EntriesMerged](t)(mergeShown(t, s, u, a, game(4), MergeChoices{Score: 9})); res.Entry.Score != 9 {
		t.Errorf("keeping its own score %+v", res)
	}
}

// seasonsOf are the entry's seasons, as the merge page offers them.
func seasonsOf(t *testing.T, s *Store, u, entry int64) (ids []int64) {
	t.Helper()
	for _, w := range must[Entry](t)(s.Entry(t.Context(), u, entry)).Seasons {
		ids = append(ids, w.ID)
	}
	return ids
}

// A show's passes go to the kept one's seasons by number. One it lacks is
// for the user to place, and the show that lacks none is the one kept.
func TestMergeEntriesSeasons(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	short := must[Added](t)(s.AddFromCatalog(ctx, u, twin("show", 1, 1), false)).EntryID
	long := must[Added](t)(s.AddFromCatalog(ctx, u, twin("show", 2, 2), false)).EntryID
	one := must[int64](t)(s.AddPass(ctx, u, short, PassInput{SeasonID: seasonOf(t, s, u, short, 1), Status: "done", Finished: "2021"}))
	must[int64](t)(s.AddPass(ctx, u, short, PassInput{Status: "dropped", Finished: "2019"}))
	second := seasonOf(t, s, u, long, 2)
	two := must[int64](t)(s.AddPass(ctx, u, long, PassInput{SeasonID: second, Status: "done", Finished: "2021"}))

	m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, short, long, nil))
	if !m.Ask || len(m.Seasons) != 1 || m.Seasons[0].Work.ID != second || m.Seasons[0].To != 0 || len(m.Seasons[0].Passes) != 1 || len(m.Same) != 0 {
		t.Errorf("preview %+v", m)
	}
	if m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, long, short, nil)); m.Ask || len(m.Seasons) != 1 || m.Seasons[0].To != seasonOf(t, s, u, long, 1) {
		t.Errorf("the other way %+v", m)
	}
	keeps := func() int64 {
		t.Helper()
		list, _, err := s.LikelySameEntries(ctx, u, false, Window{})
		if err != nil || len(list) != 1 {
			t.Fatalf("pairs %v, %v", list, err)
		}
		return list[0].Keeps
	}
	if k := keeps(); k != long { // the short one has more logged, but lacks a season
		t.Errorf("keeps %d, want %d", k, long)
	}
	check(t, s.TrashPass(ctx, u, two))
	if k := keeps(); k != short {
		t.Errorf("with nothing in the way keeps %d, want %d", k, short)
	}
	check(t, s.Restore(ctx, u, "pass", two))

	var v *ValidationError
	for name, in := range map[string]map[int64]int64{"unsaid": nil, "one with nothing on it": {second: 0, seasonOf(t, s, u, long, 1): 0}, "to one of its own": {second: second}} {
		if _, err := mergeShown(t, s, u, short, long, MergeChoices{Seasons: in, KeepSeasons: seasonsOf(t, s, u, short), Source: "tmdb"}); !errors.As(err, &v) || v.Msg != "error.merge_changed" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := mergeShown(t, s, u, long, short, MergeChoices{Seasons: map[int64]int64{seasonOf(t, s, u, short, 1): seasonOf(t, s, u, long, 1)}, Source: "tmdb"}); !errors.As(err, &v) {
		t.Errorf("said where it wasn't asked: %v", err)
	}
	if _, err := mergeShown(t, s, u, short, long, MergeChoices{Seasons: map[int64]int64{second: 0}, Source: "tmdb"}); !errors.As(err, &v) {
		t.Errorf("with other seasons to pick from than it showed: %v", err)
	}
	// One in the Trash, on a season nothing else is logged on, goes along.
	gone := must[int64](t)(s.AddPass(ctx, u, long, PassInput{SeasonID: seasonOf(t, s, u, long, 1), Status: "done", Finished: "2001"}))
	check(t, s.TrashPass(ctx, u, gone))
	// The provider's season stays, for its other users: the kept show gets
	// one by hand.
	e := must[EntriesMerged](t)(mergeShown(t, s, u, short, long, MergeChoices{Seasons: map[int64]int64{second: 0}, KeepSeasons: seasonsOf(t, s, u, short), Source: "tmdb"})).Entry
	if len(e.Seasons) != 2 || !e.Seasons[1].IsCustom || e.Seasons[1].SortIndex != 2 || e.Seasons[1].Title != "Low Tide S2" {
		t.Errorf("seasons %+v", e.Seasons)
	}
	if p := must[Pass](t)(s.Pass(ctx, u, two)); p.EntryID != short || p.SeasonID != e.Seasons[1].ID {
		t.Errorf("the lacking season's pass %+v", p)
	}
	check(t, s.Restore(ctx, u, "pass", gone))
	for _, id := range []int64{one, gone} {
		if p := must[Pass](t)(s.Pass(ctx, u, id)); p.SeasonID != e.Seasons[0].ID {
			t.Errorf("a pass on the season both have %+v", p)
		}
	}
	var live bool
	check(t, s.DB.QueryRowContext(ctx, `SELECT deleted_at IS NULL FROM works WHERE id = ?`, second).Scan(&live))
	if !live {
		t.Error("the provider's season went")
	}
}

// A season the kept show lacks keeps its number, so that a refresh that
// brings it finds it there; one that's taken goes after the others.
func TestMergeEntriesSeasonNumbers(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	kept := twin("show", 1, 4)
	kept.Seasons = slices.Delete(kept.Seasons, 1, 3) // it has 1 and 4
	a := must[Added](t)(s.AddFromCatalog(ctx, u, kept, false)).EntryID
	b := must[Added](t)(s.AddFromCatalog(ctx, u, twin("show", 2, 4), false)).EntryID
	picks, want := map[int64]int64{}, map[int64]int{}
	for n, to := range map[int]int{1: 5, 3: 3} { // the first is said to be none of the kept show's
		id := seasonOf(t, s, u, b, n)
		picks[id] = 0
		want[must[int64](t)(s.AddPass(ctx, u, b, PassInput{SeasonID: id, Status: "done", Finished: fuzzy.Date("201" + string(rune('0'+n)))}))] = to
	}
	must[EntriesMerged](t)(mergeShown(t, s, u, a, b, MergeChoices{Seasons: picks, KeepSeasons: seasonsOf(t, s, u, a), Source: "tmdb"}))
	for id, n := range want {
		if p := must[Pass](t)(s.Pass(ctx, u, id)); p.EntryID != a || p.SeasonIndex != n {
			t.Errorf("on season %d, want %d", p.SeasonIndex, n)
		}
	}
}

// A new season doesn't take the number of another that keeps its own, nor
// a watch in the Trash that of a new one.
func TestMergeEntriesSeasonNumberKept(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	a := must[Added](t)(s.AddFromCatalog(ctx, u, twin("show", 1, 1), false)).EntryID
	b := must[Added](t)(s.AddFromCatalog(ctx, u, twin("show", 2, 4), false)).EntryID
	var ids, picked []int64
	for n := 1; n <= 4; n++ {
		id := seasonOf(t, s, u, b, n)
		ids = append(ids, must[int64](t)(s.AddPass(ctx, u, b, PassInput{SeasonID: id, Status: "done"})))
		picked = append(picked, id)
	}
	check(t, s.TrashPass(ctx, u, ids[2]))
	picks := map[int64]int64{picked[0]: 0, picked[1]: 0, picked[3]: 0} // the first is said to be none of the kept show's
	must[EntriesMerged](t)(mergeShown(t, s, u, a, b, MergeChoices{Seasons: picks, KeepSeasons: seasonsOf(t, s, u, a), Source: "tmdb"}))
	for i, n := range map[int]int{0: 5, 1: 2, 3: 4} {
		if p := must[Pass](t)(s.Pass(ctx, u, ids[i])); p.EntryID != a || p.SeasonIndex != n {
			t.Errorf("season %d's watch is on %d, want %d", i+1, p.SeasonIndex, n)
		}
	}
	var trashed int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT season_work_id FROM passes WHERE id = ?`, ids[2]).Scan(&trashed))
	if trashed != picked[2] {
		t.Errorf("the watch in the Trash went to season work %d", trashed)
	}
}

// A season picked to go to one of the kept show's takes no number there.
func TestMergeEntriesSeasonNumberFree(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	a := must[Added](t)(s.AddFromCatalog(ctx, u, twin("show", 1, 1), false)).EntryID
	b := must[Added](t)(s.AddFromCatalog(ctx, u, twin("show", 2, 3), false)).EntryID
	first, third := seasonOf(t, s, u, b, 1), seasonOf(t, s, u, b, 3)
	one := must[int64](t)(s.AddPass(ctx, u, b, PassInput{SeasonID: first, Status: "done"}))
	must[int64](t)(s.AddPass(ctx, u, b, PassInput{SeasonID: third, Status: "done"}))
	picks := map[int64]int64{first: 0, third: seasonOf(t, s, u, a, 1)}
	must[EntriesMerged](t)(mergeShown(t, s, u, a, b, MergeChoices{Seasons: picks, KeepSeasons: seasonsOf(t, s, u, a), Source: "tmdb"}))
	if p := must[Pass](t)(s.Pass(ctx, u, one)); p.SeasonIndex != 2 {
		t.Errorf("the new season is %d, want 2", p.SeasonIndex)
	}
}

// Numbered goes by the provider's season of that number, else by hand's.
func TestMergeNumbered(t *testing.T) {
	t.Parallel()
	var m EntriesMerge
	m.Keep.Seasons = []Work{{ID: 1, IsCustom: true}, {ID: 2, SortIndex: 2, IsCustom: true}, {ID: 3, SortIndex: 2}, {ID: 4, SortIndex: 2}, {ID: 5, SortIndex: 3, IsCustom: true}, {ID: 6, SortIndex: 3, IsCustom: true}}
	for n, want := range []int64{0, 0, 3, 5, 0} {
		if got := m.Numbered(Work{SortIndex: n}); got != want {
			t.Errorf("season %d is %d, want %d", n, got, want)
		}
	}
}

// What the kept title takes of the other's own details: only by hand onto
// one by hand, and only what it lacks.
func TestMergeDetails(t *testing.T) {
	t.Parallel()
	full := func(date, id string) Work {
		return Work{IsCustom: true, ReleaseDate: fuzzy.Date(date), OriginalTitle: "Mare" + date, Genres: []string{"drama"}, ExternalIDs: map[string]any{"steam": id, "imdb": "tt" + id}}
	}
	var m EntriesMerge
	m.Keep.Work, m.From.Work = Work{IsCustom: true}, full("2001", "1")
	if d := m.details(); d.ReleaseDate != "2001" || d.OriginalTitle != "Mare2001" || len(d.Genres) != 1 || len(d.ExternalIDs) != 1 || d.ExternalIDs["steam"] != "1" {
		t.Errorf("onto a bare one %+v", d)
	}
	m.Keep.Work = full("1999", "2")
	if d := m.details(); d.ReleaseDate != "" || d.OriginalTitle != "" || d.Genres != nil || d.ExternalIDs != nil {
		t.Errorf("onto a full one %+v", d)
	}
	for _, provider := range []*Work{&m.Keep.Work, &m.From.Work} {
		m.Keep.Work, m.From.Work = Work{IsCustom: true}, full("2001", "1")
		provider.IsCustom = false
		if d := m.details(); d.ReleaseDate != "" {
			t.Errorf("with a provider's %+v", d)
		}
	}
}

// The seasons that come along with nothing logged on them.
func TestMergeNewSeasons(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	hand := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Low Tide", Seasons: 5}))
	must[int64](t)(s.AddPass(ctx, u, hand, PassInput{SeasonID: seasonOf(t, s, u, hand, 4), Status: "done"}))
	bare := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Low Tide", Seasons: 5}))
	tmdb := must[Added](t)(s.AddFromCatalog(ctx, u, twin("show", 1, 1), false)).EntryID
	more := must[Added](t)(s.AddFromCatalog(ctx, u, twin("show", 2, 3), false)).EntryID
	al := must[Added](t)(s.AddFromCatalog(ctx, u, twinAnime(2), false)).EntryID
	for name, x := range map[string]struct {
		keep, from int64
		want       int
	}{"a provider's lacks four, one logged": {tmdb, hand, 3}, "with none logged": {tmdb, bare, 4}, "it has them all": {hand, bare, 0},
		"AniList's": {al, hand, 0}, "AniList's, none logged": {al, bare, 0}, "from a provider's": {tmdb, more, 0}} {
		if m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, x.keep, x.from, nil)); m.NewSeasons != x.want {
			t.Errorf("%s: %d, want %d", name, m.NewSeasons, x.want)
		}
	}
}

// By number, from one provider to another, with nothing to ask.
func TestMergeEntriesSeasonsByNumber(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	a := must[Added](t)(s.AddFromCatalog(ctx, u, twin("show", 1, 2), false)).EntryID
	b := must[Added](t)(s.AddFromCatalog(ctx, u, twin("show", 2, 1), false)).EntryID
	one := must[int64](t)(s.AddPass(ctx, u, b, PassInput{SeasonID: seasonOf(t, s, u, b, 1), Status: "done", Finished: "2021"}))
	must[EntriesMerged](t)(mergeShown(t, s, u, a, b, MergeChoices{Source: "tmdb"}))
	if p := must[Pass](t)(s.Pass(ctx, u, one)); p.EntryID != a || p.SeasonID != seasonOf(t, s, u, a, 1) {
		t.Errorf("the season's pass %+v", p)
	}
}

// twinAnime is twin's show, from AniList.
func twinAnime(seasons int) CatalogWork {
	w := twin("show", 5, seasons)
	w.Source, w.ExternalIDs = "anilist", map[string]any{"anilist": 5}
	return w
}

// otherAnime is another of AniList's by the same title.
func otherAnime(seasons int) CatalogWork {
	w := twin("show", 50, seasons)
	w.Source, w.ExternalIDs = "anilist", map[string]any{"anilist": 50}
	return w
}

// A show entered by hand gives its seasons to the provider's by number,
// with nothing to ask.
func TestMergeEntriesShowByHand(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	hand := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Low Tide", Seasons: 2}))
	pass := must[int64](t)(s.AddPass(ctx, u, hand, PassInput{SeasonID: seasonOf(t, s, u, hand, 2), Status: "done"}))
	// With nothing on them they don't go to AniList's, which are every
	// user's.
	a := must[Added](t)(s.AddFromCatalog(ctx, u, twinAnime(2), false)).EntryID
	bare := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Low Tide", Seasons: 4}))
	must[int64](t)(s.AddPass(ctx, u, bare, PassInput{Status: "dropped", Finished: "2020"}))
	if e := must[EntriesMerged](t)(mergeShown(t, s, u, a, bare, MergeChoices{Source: "anilist"})).Entry; len(e.Seasons) != 2 || len(must[[]Pass](t)(s.Passes(ctx, u, a))) != 1 {
		t.Errorf("AniList's show has seasons %+v", e.Seasons)
	}
	kept := must[Added](t)(s.AddFromCatalog(ctx, u, twin("show", 1, 1), false)).EntryID
	if m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, kept, hand, nil)); m.Ask || m.Seasons[0].To != 0 {
		t.Errorf("preview %+v", m)
	}
	must[EntriesMerged](t)(mergeShown(t, s, u, kept, hand, MergeChoices{Source: "tmdb"}))
	if p := must[Pass](t)(s.Pass(ctx, u, pass)); p.EntryID != kept || p.SeasonIndex != 2 {
		t.Errorf("pass %+v", p)
	}
}

// AniList numbers its seasons its own way, so the user says which is which:
// a watch goes along with its season, in the Trash or not, and is weighed
// against those of the one it goes to. One with no counterpart becomes a
// season after the kept show's, and the ones with nothing on them go.
func TestMergeEntriesAnimeSeasons(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	a := must[Added](t)(s.AddFromCatalog(ctx, u, twinAnime(3), false)).EntryID
	ours := must[int64](t)(s.AddPass(ctx, u, a, PassInput{SeasonID: seasonOf(t, s, u, a, 1), Status: "done", Finished: "2021", Score: 9}))
	hand := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Low Tide", Seasons: 6}))
	from := func(n int) int64 { return seasonOf(t, s, u, hand, n) }
	one := must[int64](t)(s.AddPass(ctx, u, hand, PassInput{SeasonID: from(1), Status: "done", Finished: "2021", Score: 9}))
	two := must[int64](t)(s.AddPass(ctx, u, hand, PassInput{SeasonID: from(2), Status: "done", Finished: "2021", Score: 9}))
	gone := must[int64](t)(s.AddPass(ctx, u, hand, PassInput{SeasonID: from(2), Status: "dropped"}))
	check(t, s.TrashPass(ctx, u, gone))
	four := must[int64](t)(s.AddPass(ctx, u, hand, PassInput{SeasonID: from(4), Status: "done"}))
	six := must[int64](t)(s.AddPass(ctx, u, hand, PassInput{SeasonID: from(6), Status: "done"}))
	whole := must[int64](t)(s.AddPass(ctx, u, hand, PassInput{Status: "dropped", Finished: "2010"}))

	to := func(m EntriesMerge) (out []int64) {
		for _, x := range m.Seasons {
			out = append(out, x.To)
		}
		return out
	}
	m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, a, hand, nil))
	if want := []int64{seasonOf(t, s, u, a, 1), seasonOf(t, s, u, a, 2), 0, 0}; !m.Ask || !slices.Equal(to(m), want) || len(m.Same) != 1 || m.Same[0].From.ID != one {
		t.Errorf("by number to %v, want %v; same %+v", to(m), want, m.Same)
	}
	picks := map[int64]int64{from(1): seasonOf(t, s, u, a, 3), from(2): seasonOf(t, s, u, a, 1), from(4): 0, from(6): 0}
	m = must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, a, hand, picks))
	if want := []int64{picks[from(1)], picks[from(2)], 0, 0}; !slices.Equal(to(m), want) || len(m.Same) != 1 || m.Same[0].From.ID != two {
		t.Errorf("as picked to %v, want %v; same %+v", to(m), want, m.Same)
	}
	if m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, a, hand, map[int64]int64{from(1): from(2)})); m.Seasons[0].To != seasonOf(t, s, u, a, 1) {
		t.Errorf("one it doesn't have picked: %v", to(m))
	}
	var v *ValidationError
	if _, err := mergeShown(t, s, u, a, hand, MergeChoices{Seasons: picks, KeepSeasons: seasonsOf(t, s, u, a), Once: map[int64]int{two: 0}, With: map[int64]int64{two: one}, Source: "anilist"}); !errors.As(err, &v) {
		t.Errorf("counted once with another than it was shown with: %v", err)
	}
	res := must[EntriesMerged](t)(mergeShown(t, s, u, a, hand, MergeChoices{Seasons: picks, KeepSeasons: seasonsOf(t, s, u, a), Once: map[int64]int{two: 0}, With: map[int64]int64{two: ours}, Source: "anilist"}))
	if res.Once != 1 || res.Moved != 4 {
		t.Errorf("merged %+v", res)
	}
	if n := len(res.Entry.Seasons); n != 5 || !res.Entry.Seasons[3].IsCustom || res.Entry.Seasons[4].Title != "Low Tide S5" {
		t.Errorf("seasons %+v", res.Entry.Seasons)
	}
	check(t, s.Restore(ctx, u, "pass", gone))
	for id, n := range map[int64]int{ours: 1, one: 3, gone: 1, four: 4, six: 5, whole: 0} {
		if p := must[Pass](t)(s.Pass(ctx, u, id)); p.EntryID != a || p.SeasonIndex != n || n != 0 && p.SeasonID != seasonOf(t, s, u, a, n) {
			t.Errorf("pass %d is on %+v, want season %d", id, p, n)
		}
	}
}

// A watch in the Trash on a season nothing else is logged on isn't asked
// about. Between AniList's show and another provider's its number says
// nothing, so restored later it's of the whole show, with all else it had;
// between others it goes by number.
func TestMergeEntriesTrashedSeason(t *testing.T) {
	t.Parallel()
	for name, x := range map[string]struct {
		keep, from CatalogWork
		season     int // the one it's on once restored
	}{
		"onto AniList's": {twinAnime(2), twin("show", 1, 2), 0},
		"from AniList's": {twin("show", 1, 2), twinAnime(2), 0},
		"by number":      {twin("show", 1, 2), twin("show", 2, 2), 2},
		"both AniList's": {twinAnime(2), otherAnime(2), 2},
	} {
		s, ctx := newStore(t), t.Context()
		u := user(t, s, "alex@example.com")
		a := must[Added](t)(s.AddFromCatalog(ctx, u, x.keep, false)).EntryID
		b := must[Added](t)(s.AddFromCatalog(ctx, u, x.from, false)).EntryID
		gone := must[int64](t)(s.AddPass(ctx, u, b, PassInput{SeasonID: seasonOf(t, s, u, b, 2), Status: "done", Finished: "2021-03-04", Score: 8}))
		check(t, s.TrashPass(ctx, u, gone))
		if m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, a, b, nil)); m.Ask {
			t.Errorf("%s: asked about %+v", name, m.Seasons)
		}
		must[EntriesMerged](t)(mergeShown(t, s, u, a, b, MergeChoices{Source: x.keep.Source}))
		check(t, s.Restore(ctx, u, "pass", gone))
		if p := must[Pass](t)(s.Pass(ctx, u, gone)); p.EntryID != a || p.SeasonIndex != x.season || p.Finished != "2021-03-04" || p.Score != 8 {
			t.Errorf("%s: restored as %+v, want season %d", name, p, x.season)
		}
	}
}

// What the page said would happen has to be so still.
func TestMergeEntriesPlan(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	a, b := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: "Low Tide"})), must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: "Low Tide"}))
	cover := func(entry int64, file string) {
		t.Helper()
		_, err := s.DB.ExecContext(ctx, `UPDATE works SET cover_path = ? WHERE id = (SELECT work_id FROM library_entries WHERE id = ?)`, file, entry)
		check(t, err)
	}
	plan := func() string {
		t.Helper()
		return must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, a, b, nil)).Plan()
	}
	plans := map[string]string{}
	for name, m := range map[string]EntriesMerge{
		"nothing": {}, "a score": {Keep: Entry{Score: 7}}, "the other's": {From: Entry{Score: 7}}, "plays": {KeepPlays: 2}, "the other's plays": {FromPlays: 2},
		"notes to go after": {Keep: Entry{Notes: "Ours"}}, "another work": {Keep: Entry{Work: Work{ID: 3}}}, "the other's work": {From: Entry{Work: Work{ID: 3}}},
		"one by hand": {From: Entry{Work: Work{IsCustom: true}}},
	} {
		if same, ok := plans[m.Plan()]; ok {
			t.Errorf("%s shows as %s", name, same)
		}
		plans[m.Plan()] = name
	}
	cover(b, "theirs.jpg")
	shown := plan()
	if plan() != shown {
		t.Error("another with nothing changed")
	}
	cover(a, "ours.jpg")
	rows := counts(t, s)
	var v *ValidationError
	for _, stale := range []string{shown, ""} {
		if _, err := s.MergeEntries(ctx, u, a, b, MergeChoices{Plan: stale}); !errors.As(err, &v) || v.Msg != "error.merge_changed" {
			t.Errorf("with a cover since, that %q didn't show: %v", stale, err)
		}
	}
	if counts(t, s) != rows {
		t.Error("a refused merge wrote")
	}
	edit := func(pass int64, change func(*PassInput)) func() error {
		return func() error {
			in := must[Pass](t)(s.Pass(ctx, u, pass)).Input()
			change(&in)
			return s.UpdatePass(ctx, u, pass, in)
		}
	}
	ours, theirs := must[int64](t)(s.AddPass(ctx, u, a, PassInput{Status: "done", Finished: "2020"})), must[int64](t)(s.AddPass(ctx, u, b, PassInput{Status: "done", Finished: "2020-05"}))
	before := plan()
	check(t, edit(ours, func(in *PassInput) { in.Notes = "The ferry one" })())
	if plan() != before {
		t.Error("another with notes on a watch, which the page doesn't show")
	}
	for name, change := range map[string]func() error{
		"a score on the kept one's watch": edit(ours, func(in *PassInput) { in.Score = 7 }),
		"a score on the other's":          edit(theirs, func(in *PassInput) { in.Score = 8 }),
		"a day":                           edit(theirs, func(in *PassInput) { in.Finished = "2020-05-04" }),
		"a start":                         edit(ours, func(in *PassInput) { in.Started = "2020-01" }),
		"hours":                           edit(ours, func(in *PassInput) { in.Hours = 9 }),
		"a format":                        edit(theirs, func(in *PassInput) { in.Format = "ebook" }),
		"a page reached":                  edit(theirs, func(in *PassInput) { in.Progress = "p. 210" }),
		"a tag":                           func() error { return s.AddTag(ctx, u, b, "ferries") },
		"a watch":                         func() error { _, err := s.AddPass(ctx, u, b, PassInput{Status: "done", Finished: "2021"}); return err },
		"a recommendation":                func() error { return s.AddRecommendation(ctx, u, b, "Sam", "", "", "") },
	} {
		before := plan()
		check(t, change())
		if plan() == before {
			t.Errorf("the same with %s more", name)
		}
	}
	if res := must[EntriesMerged](t)(s.MergeEntries(ctx, u, a, b, MergeChoices{Plan: plan(), Once: map[int64]int{theirs: 7}, With: map[int64]int64{theirs: ours}})); res.DroppedCover != "theirs.jpg" {
		t.Errorf("dropped %q", res.DroppedCover)
	}
}

// mergeShown merges with the choices made on the page as it is now.
func mergeShown(t *testing.T, s *Store, userID, keep, from int64, in MergeChoices) (EntriesMerged, error) {
	t.Helper()
	if m, err := s.entriesMerge(t.Context(), userID, keep, from, in.Seasons); err == nil {
		in.Plan = m.Plan()
	}
	return s.MergeEntries(t.Context(), userID, keep, from, in)
}

// Between AniList's and another provider's it asks either way round, once
// something is logged on a season, and AniList's is the one kept, however
// little is on it.
func TestMergeEntriesAnimeOrNot(t *testing.T) {
	t.Parallel()
	for _, first := range []bool{true, false} {
		s, ctx := newStore(t), t.Context()
		u := user(t, s, "alex@example.com")
		works := []CatalogWork{twinAnime(2), twin("show", 1, 2)}
		if !first {
			slices.Reverse(works)
		}
		var ids []int64
		for _, w := range works {
			ids = append(ids, must[Added](t)(s.AddFromCatalog(ctx, u, w, false)).EntryID)
		}
		a, b := ids[0], ids[1]
		if !first {
			a, b = b, a
		}
		must[int64](t)(s.AddPass(ctx, u, b, PassInput{Status: "dropped", Finished: "2015"}))
		for _, x := range [][2]int64{{a, b}, {b, a}} {
			if m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, x[0], x[1], nil)); m.Ask {
				t.Errorf("%v with nothing logged on a season: %+v", x, m)
			}
			pass := must[int64](t)(s.AddPass(ctx, u, x[1], PassInput{SeasonID: seasonOf(t, s, u, x[1], 2), Status: "done"}))
			if m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, x[0], x[1], nil)); !m.Ask || m.Blocked != "" || len(m.Seasons) != 1 || m.Seasons[0].To != seasonOf(t, s, u, x[0], 2) {
				t.Errorf("%v: %+v", x, m)
			}
			check(t, s.TrashPass(ctx, u, pass))
		}
		list, _, err := s.LikelySameEntries(ctx, u, false, Window{})
		if err != nil || len(list) != 1 || list[0].Keeps != a {
			t.Errorf("pairs %+v, %v; want %d kept", list, err, a)
		}
	}
}

// Merged, a game is owned wherever either copy was: on Steam, whose app
// follows onto the kept IGDB game, and on what only the playthrough that
// went said.
func TestMergeEntriesOwned(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	game := func(id int) int64 {
		return must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "game", Title: "Low Tide", Source: "igdb", ExternalIDs: map[string]any{"igdb": id}}, false)).EntryID
	}
	a, b := game(10), game(20)
	check(t, s.SetSteamID(ctx, u, "76561190000000001"))
	_, err := s.DB.ExecContext(ctx, `INSERT INTO steam_games (user_id, app_id, name, minutes, counted, igdb_id) VALUES (?1, 620, 'Low Tide', 90, 90, 20), (?1, 621, 'High Tide', 90, 90, 30)`, u)
	check(t, err)
	must[int64](t)(s.AddPass(ctx, u, a, PassInput{Status: "done", Finished: "2020", Service: "gog", Hours: 5}))
	from := must[int64](t)(s.AddPass(ctx, u, b, PassInput{Status: "done", Finished: "2020", Service: "physical", Platform: "Switch", Hours: 60}))
	must[int64](t)(s.AddPass(ctx, u, b, PassInput{Status: "dropped", Finished: "2021", Service: "epic"}))
	on := func(entry int64) (out []string) {
		t.Helper()
		out, err := queryList(ctx, s.DB, scanOne[string], `SELECT service || ' ' || group_concat(DISTINCT via) || ' ' || coalesce(max(platform), '') FROM v_owned WHERE entry_id = ? GROUP BY service ORDER BY service`, entry)
		check(t, err)
		return out
	}
	if m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, a, b, nil)); len(m.Owned) != 3 {
		t.Errorf("owned %v", m.Owned)
	}
	must[EntriesMerged](t)(mergeShown(t, s, u, a, b, MergeChoices{Once: map[int64]int{from: 0}, Source: "igdb"}))
	if got, want := on(a), []string{"epic pass ", "gog pass ", "physical hand Switch", "steam sync "}; !slices.Equal(got, want) {
		t.Errorf("owned on %q, want %q", got, want)
	}
	// Asked again, IGDB has its own idea of the app: the merge's stands,
	// but for one no entry has.
	check(t, s.SetSteamMatches(ctx, u, []int64{620, 621}, map[int64]SteamMatch{620: {Game: 20}, 621: {Game: 40}}, time.Now()))
	var apps string
	check(t, s.DB.QueryRowContext(ctx, `SELECT group_concat(app_id || '=' || igdb_id, ' ') FROM (SELECT * FROM steam_games ORDER BY app_id)`).Scan(&apps))
	if apps != "620=10 621=40" {
		t.Errorf("Steam apps %s", apps)
	}
}

// Two games entered by hand that are each their own at a store stay
// apart; "not owned" on the one doesn't outlive the other being owned.
func TestMergeEntriesTwoGames(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	game := func(ids string) int64 {
		id := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Low Tide"}))
		_, err := s.DB.ExecContext(ctx, `UPDATE works SET external_ids = ? WHERE id = (SELECT work_id FROM library_entries WHERE id = ?)`, ids, id)
		check(t, err)
		return id
	}
	a, b, c := game(`{"steam": 1145350, "gog": "x"}`), game(`{"steam": 2}`), game(`{"steam": "1145350", "epic": "y"}`)
	if m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, a, b, nil)); m.Blocked != "merge.two_games" || m.By != "steam" {
		t.Errorf("two games %+v", m)
	}
	if m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, a, c, nil)); m.Blocked != "" {
		t.Errorf("the same game %+v", m)
	}
	// The store's ID isn't what tells apart one from IGDB.
	igdb := func(id int) int64 {
		return must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "game", Title: "Low Tide", Source: "igdb",
			ExternalIDs: map[string]any{"igdb": id, "steam": 1000 + id}}, false)).EntryID
	}
	x, y := igdb(10), igdb(20)
	for _, pair := range [][2]int64{{x, y}, {x, b}} {
		if m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, pair[0], pair[1], nil)); m.Blocked != "" {
			t.Errorf("onto one from IGDB %+v", m)
		}
	}
	d := game(`{}`)
	check(t, s.SetSteamID(ctx, u, "76561190000000001"))
	_, err := s.DB.ExecContext(ctx, `INSERT INTO steam_games (user_id, app_id, name, counted) VALUES (?, 2, 'Low Tide', 0)`, u)
	check(t, err)
	_, err = s.DB.ExecContext(ctx, `INSERT INTO entry_owned (entry_id, service, state) VALUES (?, 'steam', 'not_owned')`, b)
	check(t, err)
	_, err = s.DB.ExecContext(ctx, `UPDATE works SET external_ids = '{"steam": 2}' WHERE id = (SELECT work_id FROM library_entries WHERE id = ?)`, d)
	check(t, err)
	must[EntriesMerged](t)(mergeShown(t, s, u, d, b, MergeChoices{}))
	var owned int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM v_owned WHERE entry_id = ? AND service = 'steam'`, d).Scan(&owned))
	if owned == 0 {
		t.Error("not owned on Steam any more")
	}
}

// Two passes still open are one, in progress if either is, since the
// earlier start in the year; the store and the console go together.
func TestMergePassOpen(t *testing.T) {
	t.Parallel()
	type pass struct{ status, started, service, platform string }
	stills := map[string]string{"paused here, on there": "2024-07-02", "on here, paused there": "2024-07-01", "on both": "2024-07-02"}
	for name, tc := range map[string]struct{ keep, from, want pass }{
		"paused here, on there":    {pass{"paused", "2024-05", "gog", ""}, pass{"in_progress", "2024-02", "steam", "Deck"}, pass{"in_progress", "2024-02", "gog", ""}},
		"on here, paused there":    {pass{"in_progress", "2022", "", ""}, pass{"paused", "2022-03", "steam", "Deck"}, pass{"in_progress", "2022-03", "steam", "Deck"}},
		"on both":                  {pass{"in_progress", "2024-02", "", ""}, pass{"in_progress", "2024", "", ""}, pass{"in_progress", "2024-02", "", ""}},
		"paused on both":           {pass{"paused", "2024", "", "Deck"}, pass{"paused", "2024-03", "steam", ""}, pass{"paused", "2024-03", "steam", "Deck"}},
		"another console":          {pass{"paused", "2024", "", "Deck"}, pass{"paused", "", "physical", "Switch"}, pass{"paused", "2024", "", "Deck"}},
		"the same store, no games": {pass{"paused", "2024", "steam", ""}, pass{"paused", "2024", "steam", "Deck"}, pass{"paused", "2024", "steam", "Deck"}},
	} {
		s, ctx := newStore(t), t.Context()
		u := user(t, s, "alex@example.com")
		var entry, id [2]int64
		for i, p := range []pass{tc.keep, tc.from} {
			entry[i] = must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Low Tide"}))
			id[i] = must[int64](t)(s.AddPass(ctx, u, entry[i], PassInput{Status: p.status, Started: fuzzy.Date(p.started), Service: p.service, Platform: p.platform}))
		}
		_, err := s.DB.ExecContext(ctx, `UPDATE passes SET stopped_at = '2024-06-01T00:00:00Z' WHERE status = 'paused'`)
		check(t, err)
		_, err = s.DB.ExecContext(ctx, `UPDATE passes SET still_on = '2024-07-0' || iif(id = ?, 1, 2) WHERE status = 'in_progress'`, id[0])
		check(t, err)
		must[EntriesMerged](t)(mergeShown(t, s, u, entry[0], entry[1], MergeChoices{Once: map[int64]int{id[1]: 0}}))
		p := must[Pass](t)(s.Pass(ctx, u, id[0]))
		if p.ScoreDeclined {
			t.Errorf("%s: declined a score nobody did", name)
		}
		if got := (pass{p.Status, string(p.Started), p.Service, p.Platform}); got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
		var stopped, still string
		check(t, s.DB.QueryRowContext(ctx, `SELECT coalesce(stopped_at, ''), coalesce(still_on, '') FROM passes WHERE id = ?`, id[0]).Scan(&stopped, &still))
		if (stopped == "") != (tc.want.status == "in_progress") || still != stills[name] {
			t.Errorf("%s: stopped %q, still on %q", name, stopped, still)
		}
	}
}

// Counted once, two open passes count in the years they did apart.
func TestMergePassYears(t *testing.T) {
	t.Parallel()
	on := func(started fuzzy.Date, ongoing bool) PassInput {
		return PassInput{Status: "in_progress", Started: started, Ongoing: ongoing}
	}
	paused := func(started fuzzy.Date) PassInput { return PassInput{Status: "paused", Started: started} }
	until := func(in PassInput) PassInput { in.Finished = "2021"; return in }
	for i, tc := range [][2]PassInput{
		{on("2020", true), on("", false)}, {on("2020", true), on("2020", false)}, {on("2020", true), on("2020", true)}, {on("2020", true), on("", true)},
		{on("2020", false), on("", true)}, {on("2020", true), paused("2020")}, {on("2020", false), paused("")}, {on("", false), on("", true)}, {paused("2020"), paused("2020")},
		{until(on("2019", true)), until(on("2019", true))}, {until(on("2019", false)), until(paused("2019"))},
	} {
		for _, in := range [][2]PassInput{tc, {tc[1], tc[0]}} {
			s, ctx := newStore(t), t.Context()
			u := user(t, s, "alex@example.com")
			var entry, id [2]int64
			for i := range in {
				entry[i] = must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "podcast", Title: "Low Tide"}))
				id[i] = must[int64](t)(s.AddPass(ctx, u, entry[i], in[i]))
			}
			years := func() string {
				t.Helper()
				var out string
				check(t, s.DB.QueryRowContext(ctx, `SELECT coalesce(group_concat(year), '') FROM (SELECT DISTINCT year FROM v_entry_years ORDER BY year)`).Scan(&out))
				return out
			}
			before := years()
			must[EntriesMerged](t)(mergeShown(t, s, u, entry[0], entry[1], MergeChoices{Once: map[int64]int{id[1]: 0}}))
			if after := years(); after != before {
				t.Errorf("%d: counted in %q, then in %q", i, before, after)
			}
		}
	}
}

// Undoing an earlier change of the kept playthrough leaves the merge as
// it was.
func TestMergePassUndoEarlier(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	a := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Low Tide"}))
	b := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Low Tide"}))
	keep := must[int64](t)(s.AddPass(ctx, u, a, PassInput{Status: "done", Finished: "2020"}))
	from := must[int64](t)(s.AddPass(ctx, u, b, PassInput{Status: "done", Finished: "2020", Hours: 9}))
	_, err := s.DB.ExecContext(ctx, `INSERT INTO steam_playtime (user_id, steam_id, app_id, minutes, since, seen_at, state, added, entry_id, pass_id)
		VALUES (?1, '1', 5, 60, '2020-03-01T00:00:00Z', '2020-03-02T00:00:00Z', 'added', 60, ?2, ?3)`, u, b, from)
	check(t, err)
	in := must[Pass](t)(s.Pass(ctx, u, keep)).Input()
	in.Notes = "A second look."
	check(t, s.UpdatePass(ctx, u, keep, in))
	var change int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT max(id) FROM change_log WHERE table_name = 'passes' AND row_id = ?`, keep).Scan(&change))
	must[EntriesMerged](t)(mergeShown(t, s, u, a, b, MergeChoices{Once: map[int64]int{from: 0}}))
	check(t, s.UndoChange(ctx, u, a, change))
	var on int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT pass_id FROM steam_playtime`).Scan(&on))
	if on != keep {
		t.Errorf("the play is on %d, want %d", on, keep)
	}
}

// Which entry a merge keeps: the provider's, else the one with more
// logged, else the older.
func TestMergeKeeps(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	entry := func(id int64) Entry { return must[Entry](t)(s.Entry(ctx, u, id)) }
	hand := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Low Tide"}))
	a := must[Added](t)(s.AddFromCatalog(ctx, u, twin("movie", 1, 0), false)).EntryID
	b := must[Added](t)(s.AddFromCatalog(ctx, u, twin("movie", 2, 0), false)).EntryID
	keeps := func(name string, x, y, want int64) {
		t.Helper()
		if got := must[int64](t)(s.mergeKeeps(ctx, u, entry(x), entry(y))); got != want {
			t.Errorf("%s: keeps %d, want %d", name, got, want)
		}
	}
	must[int64](t)(s.AddPass(ctx, u, hand, PassInput{Status: "done"}))
	keeps("by hand first", hand, a, a)
	keeps("by hand second", a, hand, a)
	keeps("a tie", b, a, a)
	must[int64](t)(s.AddPass(ctx, u, b, PassInput{Status: "done"}))
	keeps("more logged", a, b, b)
	must[int64](t)(s.AddPass(ctx, u, a, PassInput{Status: "done"}))
	keeps("as much logged", b, a, a)

	// Of two shows, the one that has all the other's seasons, also where the
	// page asks about them.
	for name, x := range map[string][2]CatalogWork{"TMDB": {twin("show", 7, 1), twin("show", 8, 3)}, "AniList": {twinAnime(1), otherAnime(3)}} {
		short, long := must[Added](t)(s.AddFromCatalog(ctx, u, x[0], false)), must[Added](t)(s.AddFromCatalog(ctx, u, x[1], false))
		for range 4 {
			must[int64](t)(s.AddPass(ctx, u, short.EntryID, PassInput{SeasonID: short.Seasons[0], Status: "done"}))
		}
		keeps(name+", nothing on the long one", short.EntryID, long.EntryID, short.EntryID)
		for _, season := range long.Seasons {
			must[int64](t)(s.AddPass(ctx, u, long.EntryID, PassInput{SeasonID: season, Status: "done"}))
		}
		keeps(name+", more logged on the short one", short.EntryID, long.EntryID, long.EntryID)
	}

	played := func(plays int) int64 {
		id := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Harbour"}))
		for range plays {
			must[int64](t)(s.AddPlay(ctx, u, id, PlayInput{Date: "2024-01-02", Outcome: "unfinished"}))
		}
		return id
	}
	two, one, three := played(2), played(1), played(3)
	keeps("fewer plays", two, one, two)
	keeps("more plays", two, three, three)
}

// The page speaks of the backlog only when merging puts the kept one on it.
func TestMergeEntriesBacklog(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	for _, tc := range []struct{ keep, from, open, want bool }{{false, true, false, true}, {true, true, false, false}, {true, false, false, false}, {false, false, false, false}, {false, true, true, false}} {
		a := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Low Tide", Backlog: tc.keep}))
		b := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Low Tide"}))
		if tc.open {
			must[int64](t)(s.AddPass(ctx, u, b, PassInput{Status: "paused"}))
		}
		_, err := s.DB.ExecContext(ctx, `UPDATE library_entries SET in_backlog = ?1, backlog_rank = iif(?1, 'z' || id, NULL) WHERE id = ?2`, tc.from, b)
		check(t, err)
		if m := must[EntriesMerge](t)(s.MergeEntriesPreview(ctx, u, a, b, nil)); m.Backlog != tc.want {
			t.Errorf("%+v: %v", tc, m.Backlog)
		}
		if e := must[EntriesMerged](t)(mergeShown(t, s, u, a, b, MergeChoices{})).Entry; e.InBacklog != (tc.want || tc.keep && !tc.open) {
			t.Errorf("%+v: in the backlog %v", tc, e.InBacklog)
		}
		check(t, s.TrashEntry(ctx, u, a))
	}
}

func TestSamePassSays(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		keep, from int
		want       bool
	}{{0, 0, false}, {7, 0, false}, {0, 7, false}, {7, 7, false}, {7, 8, true}} {
		if got := (SamePass{Pass{Score: tc.keep}, Pass{Score: tc.from}}).Scores(); got != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
	}
	m := EntriesMerge{Same: []SamePass{{Pass{ID: 1, Score: 7}, Pass{ID: 2, Score: 8}}}}
	for score, want := range map[int]bool{7: true, 8: true, 0: false, 9: false} {
		if _, err := m.chosen(MergeChoices{Plan: m.Plan(), Once: map[int64]int{2: score}}); (err == nil) != want {
			t.Errorf("score %d of 7 and 8: %v", score, err)
		}
	}
	if a, b := (SamePass{Pass{ID: 1, Started: "2024"}, Pass{ID: 2, Started: "2024"}}).Dated(); a.ID != 1 || b.ID != 2 {
		t.Errorf("as precise as each other: %d, %d", a.ID, b.ID)
	}
}

// alike pairs what doesn't contradict, the surest first.
func TestSamePasses(t *testing.T) {
	t.Parallel()
	done := func(id int64, day fuzzy.Date) Pass { return Pass{ID: id, Status: "done", Finished: day} }
	season := func(p Pass, id int64, n int) Pass { p.SeasonID, p.SeasonIndex = id, n; return p }
	span := func(id int64, a, b fuzzy.Date) Pass { return Pass{ID: id, Status: "done", Started: a, Finished: b} }
	open := func(id int64, status string, day fuzzy.Date) Pass { return Pass{ID: id, Status: status, Started: day} }
	until := func(id int64, status string, year fuzzy.Date, ongoing bool) Pass {
		return Pass{ID: id, Status: status, Started: "2019", Finished: year, Ongoing: ongoing}
	}
	for name, tc := range map[string]struct {
		keep, from []Pass
		want       [][2]int64
	}{
		"the same day":                 {[]Pass{done(1, "2020-01-02")}, []Pass{done(2, "2020-01-02")}, [][2]int64{{1, 2}}},
		"a day in the year":            {[]Pass{done(1, "2020")}, []Pass{done(2, "2020-01-02")}, [][2]int64{{1, 2}}},
		"another day":                  {[]Pass{done(1, "2020-01-03")}, []Pass{done(2, "2020-01-02")}, nil},
		"no dates":                     {[]Pass{done(1, "")}, []Pass{done(2, "")}, [][2]int64{{1, 2}}},
		"no date on one":               {[]Pass{done(1, "")}, []Pass{done(2, "2020")}, [][2]int64{{1, 2}}},
		"no dates before one":          {[]Pass{done(1, ""), done(3, "")}, []Pass{done(2, "2020"), done(4, "")}, [][2]int64{{1, 4}, {3, 2}}},
		"started the same day":         {[]Pass{span(1, "2020-01-02", "")}, []Pass{span(2, "2020-01-02", "")}, [][2]int64{{1, 2}}},
		"started another year":         {[]Pass{span(1, "2016", "")}, []Pass{span(2, "2024", "")}, nil},
		"other starts, one end":        {[]Pass{span(1, "2019-12", "2020-02")}, []Pass{span(2, "2020-01", "2020-02")}, nil},
		"a start in the span":          {[]Pass{span(1, "2015", "")}, []Pass{span(2, "2015-04", "2017")}, [][2]int64{{1, 2}}},
		"an end in the span":           {[]Pass{span(1, "2015-04", "2017")}, []Pass{span(2, "", "2017-03")}, [][2]int64{{1, 2}}},
		"a start before the span":      {[]Pass{span(1, "2015", "")}, []Pass{span(2, "2022-04", "2022-05")}, nil},
		"a start and an end":           {[]Pass{span(1, "2020-01", "")}, []Pass{span(2, "", "2020-03")}, [][2]int64{{1, 2}}},
		"a start, an end years on":     {[]Pass{span(1, "2010", "")}, []Pass{span(2, "", "2020")}, nil},
		"an end years on, a start":     {[]Pass{span(1, "", "2020")}, []Pass{span(2, "2010", "")}, nil},
		"an end before the start":      {[]Pass{span(1, "2020-06", "")}, []Pass{span(2, "", "2020-05")}, nil},
		"a start and no date":          {[]Pass{span(1, "2020-06", "")}, []Pass{done(2, "")}, [][2]int64{{1, 2}}},
		"the closest start":            {[]Pass{span(1, "2020-01", ""), span(3, "", "2020-03")}, []Pass{span(2, "", "2020-03")}, [][2]int64{{3, 2}}},
		"finished and given up":        {[]Pass{done(1, "2020")}, []Pass{{ID: 2, Status: "dropped", Finished: "2020"}}, nil},
		"given up on both":             {[]Pass{{ID: 1, Status: "dropped", Finished: "2020"}}, []Pass{{ID: 2, Status: "dropped", Finished: "2020"}}, [][2]int64{{1, 2}}},
		"open and paused":              {[]Pass{open(1, "in_progress", "2020-01")}, []Pass{open(2, "paused", "2020-03")}, [][2]int64{{1, 2}}},
		"paused and open":              {[]Pass{open(1, "paused", "2020-01")}, []Pass{open(2, "in_progress", "2020")}, [][2]int64{{1, 2}}},
		"open since years apart":       {[]Pass{open(1, "in_progress", "2020")}, []Pass{open(2, "in_progress", "2021")}, nil},
		"open, only paused dated":      {[]Pass{open(1, "in_progress", "")}, []Pass{open(2, "paused", "2019")}, nil},
		"paused dated, open not":       {[]Pass{open(1, "paused", "2019")}, []Pass{open(2, "in_progress", "")}, nil},
		"open dated, paused not":       {[]Pass{open(1, "paused", "")}, []Pass{open(2, "in_progress", "2019")}, [][2]int64{{1, 2}}},
		"open on both, one dated":      {[]Pass{open(1, "in_progress", "")}, []Pass{open(2, "in_progress", "2019")}, [][2]int64{{1, 2}}},
		"paused on both, one dated":    {[]Pass{open(1, "paused", "2019")}, []Pass{open(2, "paused", "")}, [][2]int64{{1, 2}}},
		"open again, ended before":     {[]Pass{open(1, "in_progress", "2024-05")}, []Pass{{ID: 2, Status: "in_progress", Finished: "2023-01"}}, nil},
		"ended on both, open again":    {[]Pass{{ID: 1, Status: "in_progress", Finished: "2024-02"}}, []Pass{{ID: 2, Status: "in_progress", Finished: "2024"}}, [][2]int64{{1, 2}}},
		"open here, ended there":       {[]Pass{open(1, "in_progress", "2020")}, []Pass{{ID: 2, Status: "paused", Started: "2020", Finished: "2020"}}, nil},
		"caught up, paused over years": {[]Pass{until(1, "in_progress", "2021", true)}, []Pass{until(2, "paused", "2021", false)}, nil},
		"paused over years, caught up": {[]Pass{until(1, "paused", "2021", false)}, []Pass{until(2, "in_progress", "2021", true)}, nil},
		"caught up, paused next year":  {[]Pass{until(1, "in_progress", "2020", true)}, []Pass{until(2, "paused", "2020", false)}, [][2]int64{{1, 2}}},
		"open again that year":         {[]Pass{open(1, "in_progress", "2024-05")}, []Pass{{ID: 2, Status: "in_progress", Finished: "2024-02"}}, nil},
		"open and finished":            {[]Pass{open(1, "in_progress", "2020")}, []Pass{done(2, "2020")}, nil},
		"the surest first":             {[]Pass{done(1, ""), done(3, "2020-01"), done(5, "2020-01-02")}, []Pass{done(2, "2020-01-02"), done(4, "2020-01-05")}, [][2]int64{{5, 2}, {3, 4}}},
		"each once":                    {[]Pass{done(1, "2020")}, []Pass{done(2, "2020"), done(4, "2020")}, [][2]int64{{1, 2}}},
		"the same season":              {[]Pass{season(done(1, "2020"), 10, 2)}, []Pass{season(done(2, "2020"), 10, 2)}, [][2]int64{{1, 2}}},
		"another of that number":       {[]Pass{season(done(1, "2020"), 10, 2)}, []Pass{season(done(2, "2020"), 20, 2)}, nil},
		"a season and the show":        {[]Pass{season(done(1, "2020"), 10, 1)}, []Pass{done(2, "2020")}, nil},
		"seasons with no numbers":      {[]Pass{season(done(1, "2020"), 10, 0)}, []Pass{season(done(2, "2020"), 20, 0)}, nil},
	} {
		var got [][2]int64
		for _, p := range samePasses(tc.keep, tc.from) {
			got = append(got, [2]int64{p.Keep.ID, p.From.ID})
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

// A playthrough on both keeps its own hours, with the play Steam added to
// the other's counted in them; with none, it takes the other's. Its store
// stays, and the console of the other's store stays out.
func TestMergePassHours(t *testing.T) {
	t.Parallel()
	for _, own := range []float64{0, 12} {
		s, ctx := newStore(t), t.Context()
		u := user(t, s, "alex@example.com")
		a := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Low Tide"}))
		b := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Low Tide"}))
		keep := must[int64](t)(s.AddPass(ctx, u, a, PassInput{Status: "done", Started: "2020-03-02", Finished: "2020-03", Hours: own, ScoreDeclined: true, Service: "gog"}))
		from := must[int64](t)(s.AddPass(ctx, u, b, PassInput{Status: "done", Finished: "2020-03-05", Hours: 9, Service: "steam", Platform: "Deck", IsRepeat: true}))
		_, err := s.DB.ExecContext(ctx, `INSERT INTO steam_playtime (user_id, steam_id, app_id, minutes, since, seen_at, state, added, entry_id, pass_id)
			VALUES (?1, '1', 5, 60, '2020-03-01T00:00:00Z', '2020-03-02T00:00:00Z', 'added', 60, ?2, ?3)`, u, b, from)
		check(t, err)
		must[EntriesMerged](t)(mergeShown(t, s, u, a, b, MergeChoices{Once: map[int64]int{from: 0}}))
		p := must[Pass](t)(s.Pass(ctx, u, keep))
		var state string
		var added, on int64
		check(t, s.DB.QueryRowContext(ctx, `SELECT state, added, pass_id FROM steam_playtime`).Scan(&state, &added, &on))
		wantHours, wantState, wantAdded := own, "included", int64(0)
		if own == 0 {
			wantHours, wantState, wantAdded = 9, "added", 60
		}
		if p.Hours != wantHours || state != wantState || added != wantAdded || on != keep {
			t.Errorf("own hours %v: %v hours, play %s %d on %d", own, p.Hours, state, added, on)
		}
		if p.Started != "2020-03-02" || p.Finished != "2020-03-05" || p.Service != "gog" || p.Platform != "" || !p.IsRepeat || !p.ScoreDeclined {
			t.Errorf("own hours %v: %+v", own, p)
		}
	}
}

func TestJoinNotes(t *testing.T) {
	t.Parallel()
	for _, tc := range [][3]string{{"", "", ""}, {"a", "", "a"}, {"", "b", "b"}, {"a", "a", "a"}, {"a", "b", "a\n\nb"}} {
		if got := joinNotes(tc[0], tc[1]); got != tc[2] {
			t.Errorf("%s: %q", strings.Join(tc[:2], "+"), got)
		}
	}
}
