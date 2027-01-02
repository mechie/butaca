package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
)

// fixed is what fixMatch did: the entry it's in now, and on a merge (Merged)
// how many passes and plays moved.
type fixed struct {
	Rematched
	EntryID int64
	Merged  bool
	Moved   int
}

// fixMatch matches the entry to w as Fix match does, merging it into one the
// user has: its seasons by number, nothing counted once, the score there kept.
func fixMatch(ctx context.Context, s *Store, u, entry int64, w CatalogWork) (fixed, error) {
	res := fixed{EntryID: entry}
	err := withTx(ctx, s.DB, func(ctx context.Context, _ *sql.Tx) error {
		m, err := s.MatchEntry(ctx, u, entry, w)
		if err != nil {
			return err
		}
		if m.Into == 0 {
			res.Rematched, err = s.RematchEntry(ctx, u, entry, w)
			return err
		}
		p, err := s.MergeMatchedPreview(ctx, u, m.Into, entry, nil)
		if err != nil {
			return err
		}
		in := MergeChoices{Plan: p.Plan(), Source: w.Source, Matched: true, Seasons: map[int64]int64{}}
		for _, x := range p.Same {
			in.Apart = append(in.Apart, x.From.ID)
		}
		if p.Ask {
			for _, x := range p.Seasons {
				in.Seasons[x.Work.ID] = x.To
			}
			for _, k := range p.Keep.Seasons {
				in.KeepSeasons = append(in.KeepSeasons, k.ID)
			}
		}
		if p.Scores {
			in.Score = p.Keep.Score
		}
		merged, err := s.MergeEntries(ctx, u, m.Into, entry, in)
		res.EntryID, res.Merged, res.Moved = m.Into, true, merged.Moved
		res.WorkID, res.NeedsCover, res.DroppedCover = m.WorkID, m.NeedsCover, merged.DroppedCover
		return err
	})
	return res, err
}

// matchShow picks show w for the entry, as Fix match does.
func matchShow(t *testing.T, s *Store, u, entry int64, w CatalogWork) EntryMatch {
	t.Helper()
	return must[EntryMatch](t)(s.MatchEntry(t.Context(), u, entry, w))
}

// A show picked at AniList, whose seasons are its own, takes what's logged
// where the user says, with what's in the Trash, and Undo takes it all back.
func TestRematchSeasons(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	old := must[Added](t)(s.AddFromCatalog(ctx, u, twin("show", 1, 4), false))
	id := old.EntryID
	on := func(n int) int64 {
		return must[int64](t)(s.AddPass(ctx, u, id, PassInput{SeasonID: old.Seasons[n-1], Status: "done", Finished: "2021"}))
	}
	one, two, three := on(1), on(2), on(3)
	again, four := on(2), on(4)
	check(t, s.TrashPass(ctx, u, again))
	check(t, s.TrashPass(ctx, u, four)) // the only one on that season: not asked about
	whole := must[int64](t)(s.AddPass(ctx, u, id, PassInput{Status: "dropped"}))
	check(t, s.CollectEntry(ctx, u, id, "Tides", "series"))

	m := matchShow(t, s, u, id, twinAnime(3))
	if !m.Ask || !m.Asks() || m.Into != 0 || !m.Created || !m.NeedsCover {
		t.Fatalf("picked %+v", m)
	}
	if again := matchShow(t, s, u, id, twinAnime(3)); again.Created || again.WorkID != m.WorkID || !again.Ask {
		t.Errorf("picked again %+v, was %+v", again, m)
	}
	if e := must[Entry](t)(s.Entry(ctx, u, id)); e.Work.ID != old.WorkID {
		t.Fatal("moved before asking")
	}
	p := must[EntriesMerge](t)(s.RematchSeasonsPreview(ctx, u, id, "anilist", "5", nil))
	if p.Keep.ID != 0 || p.Keep.Work.ID != m.WorkID || p.Keep.Work.Title != "Low Tide" || p.Keep.Work.ExternalIDs["anilist"] != float64(5) ||
		len(p.Keep.Seasons) != 3 || len(p.Seasons) != 3 || len(p.Seasons[1].Passes) != 1 {
		t.Fatalf("preview %+v", p)
	}
	var kept []int64
	for _, w := range p.Keep.Seasons {
		kept = append(kept, w.ID)
	}
	picks := map[int64]int64{old.Seasons[0]: kept[0], old.Seasons[1]: kept[2], old.Seasons[2]: 0}

	for name, in := range map[string]MergeChoices{
		"a season unsaid":    {Seasons: map[int64]int64{old.Seasons[0]: kept[0], old.Seasons[1]: kept[2]}, KeepSeasons: kept},
		"one of another":     {Seasons: map[int64]int64{old.Seasons[0]: kept[0], old.Seasons[1]: old.Seasons[1], old.Seasons[2]: 0}, KeepSeasons: kept},
		"one not asked":      {Seasons: map[int64]int64{old.Seasons[0]: kept[0], old.Seasons[1]: kept[2], old.Seasons[2]: 0, old.Seasons[3]: 0}, KeepSeasons: kept},
		"fewer to pick from": {Seasons: picks, KeepSeasons: kept[:2]},
	} {
		var v *ValidationError
		if _, err := s.RematchSeasons(ctx, u, id, "anilist", "5", in); !errors.As(err, &v) || v.Msg != "error.merge_changed" {
			t.Errorf("%s: %v", name, err)
		}
	}
	in := MergeChoices{Seasons: picks, KeepSeasons: kept}
	for _, x := range []struct {
		user, entry  int64
		source, work string
	}{{robin, id, "anilist", "5"}, {u, 999, "anilist", "5"}, {u, id, "anilist", "6"}, {u, id, "tmdb", "5"}, {u, id, "tmdb", "101"}} {
		if _, err := s.RematchSeasons(ctx, x.user, x.entry, x.source, x.work, in); !errors.Is(err, ErrNotFound) {
			t.Errorf("%+v: %v", x, err)
		}
	}

	before, last := passRows(t, s, id), must[int64](t)(s.LastChange(ctx, u, id))
	res := must[Rematched](t)(s.RematchSeasons(ctx, u, id, "anilist", "5", in))
	if res.WorkID != m.WorkID {
		t.Errorf("rematched %+v", res)
	}
	e := must[Entry](t)(s.Entry(ctx, u, id))
	if e.Work.ID != m.WorkID || len(e.Seasons) != 4 || !e.Seasons[3].IsCustom || e.Seasons[3].Title != "Low Tide S4" {
		t.Errorf("entry %+v", e)
	}
	if cs := must[[]Collection](t)(s.WorkCollections(ctx, u, m.WorkID)); len(cs) != 1 {
		t.Errorf("collections %+v", cs)
	}
	after := must[int64](t)(s.LastChange(ctx, u, id))
	check(t, s.Restore(ctx, u, "pass", again))
	check(t, s.Restore(ctx, u, "pass", four))
	for pass, n := range map[int64]int{one: 1, two: 3, again: 3, three: 4, four: 0, whole: 0} {
		if got := must[Pass](t)(s.Pass(ctx, u, pass)); got.SeasonIndex != n || n != 0 && got.SeasonID != e.Seasons[n-1].ID {
			t.Errorf("pass %d on %d, want season %d", pass, got.SeasonIndex, n)
		}
	}
	check(t, s.TrashPass(ctx, u, again))
	check(t, s.TrashPass(ctx, u, four))
	check(t, s.UndoChanges(ctx, u, id, last+1, after))
	undone := passRows(t, s, id)
	// Restored meanwhile, the one on a season left behind is on none.
	if want := slices.Clone(before); len(undone) != len(want) || !slices.Equal(undone[:3], want[:3]) || undone[3] != want[3] || undone[5] != want[5] {
		t.Errorf("after Undo %v, were %v", undone, want)
	}
	if e := must[Entry](t)(s.Entry(ctx, u, id)); e.Work.ID != old.WorkID {
		t.Errorf("after Undo on work %d", e.Work.ID)
	}
}

// Nothing is asked where the numbers tell, or there's nothing on a season;
// another provider's show that lacks a season logged is asked about, and so
// is one the user has already, which merges instead.
func TestMatchShow(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	a := must[Added](t)(s.AddFromCatalog(ctx, u, twin("show", 1, 2), false))
	if m := matchShow(t, s, u, a.EntryID, twinAnime(1)); m.Asks() || !m.Created {
		t.Errorf("nothing logged: %+v", m)
	}
	pass := must[int64](t)(s.AddPass(ctx, u, a.EntryID, PassInput{SeasonID: a.Seasons[1], Status: "done"}))
	if m := matchShow(t, s, u, a.EntryID, twin("show", 2, 2)); m.Asks() {
		t.Errorf("by number: %+v", m)
	}
	if m := matchShow(t, s, u, a.EntryID, twin("show", 3, 1)); !m.Ask || m.Into != 0 {
		t.Errorf("one with a season fewer: %+v", m)
	}
	if m := matchShow(t, s, u, a.EntryID, twin("show", 1, 2)); m.Asks() || m.Created || m.WorkID != a.WorkID {
		t.Errorf("its own: %+v", m)
	}
	if p := must[EntriesMerge](t)(s.RematchSeasonsPreview(ctx, u, a.EntryID, "tmdb", "1", nil)); p.Keep.ID != a.EntryID || p.Ask {
		t.Errorf("its own, previewed: %+v", p)
	}
	// Its numbers say nothing at AniList, so without a word from the user
	// what's logged stays put.
	if _, err := s.RematchEntry(ctx, u, a.EntryID, twinAnime(2)); !errors.Is(err, ErrSeasonMissing) {
		t.Errorf("across AniList, unasked: %v", err)
	}
	if _, err := s.MatchEntry(ctx, u, a.EntryID, CatalogWork{Type: "show", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 9}}); !errors.Is(err, ErrIncomplete) {
		t.Errorf("untitled: %v", err)
	}

	had := must[Added](t)(s.AddFromCatalog(ctx, u, twinAnime(2), false)).EntryID
	if m := matchShow(t, s, u, a.EntryID, twinAnime(2)); m.Into != had || !m.Asks() {
		t.Errorf("one in the library: %+v", m)
	}
	var v *ValidationError
	said := MergeChoices{Seasons: map[int64]int64{a.Seasons[1]: 0}, KeepSeasons: seasonsOf(t, s, u, had)}
	if _, err := s.RematchSeasons(ctx, u, a.EntryID, "anilist", "5", said); !errors.As(err, &v) {
		t.Errorf("one in the library, moved: %v", err)
	}
	// A show entered by hand is put in the catalog by becoming the other.
	hand := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "High Tide", Seasons: 1}))
	if m := matchShow(t, s, u, hand, twin("show", 7, 1)); m.Asks() || m.WorkID != 0 || m.Created {
		t.Errorf("by hand, new: %+v", m)
	}
	if m := matchShow(t, s, u, hand, twin("show", 2, 1)); m.Asks() {
		t.Errorf("by hand, in the catalog: %+v", m)
	}
	if m := matchShow(t, s, u, hand, twin("show", 1, 3)); m.Into != a.EntryID || m.Created || !m.NeedsCover {
		t.Errorf("by hand, in the library: %+v", m)
	}
	// With the seasons it has had since, for the merge to go by.
	if got := seasonsOf(t, s, u, a.EntryID); len(got) != 3 {
		t.Errorf("by hand, in the library: seasons %v", got)
	}
	if _, err := s.RematchSeasonsPreview(ctx, u, hand, "tmdb", "2", nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("by hand, its seasons: %v", err)
	}
	film := must[Added](t)(s.AddFromCatalog(ctx, u, twin("movie", 1, 0), false)).EntryID
	if _, err := s.RematchSeasonsPreview(ctx, u, film, "tmdb", "2", nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("a film's seasons: %v", err)
	}

	// Merging what Fix match picked needs no likeness, but two shows of the
	// user's, the kept one a provider's.
	for name, x := range map[string][2]int64{"itself": {had, had}, "a film": {had, film}, "onto a film": {film, had}, "onto one by hand": {hand, had}, "nothing": {had, 999}} {
		if _, err := s.MergeMatchedPreview(ctx, u, x[0], x[1], nil); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.MergeEntriesPreview(ctx, u, had, hand, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("unlike, not from Fix match: %v", err)
	}
	p := must[EntriesMerge](t)(s.MergeMatchedPreview(ctx, u, had, hand, nil))
	must[EntriesMerged](t)(s.MergeEntries(ctx, u, had, hand, MergeChoices{Plan: p.Plan(), Source: "anilist", Matched: true}))
	p = must[EntriesMerge](t)(s.MergeMatchedPreview(ctx, u, had, a.EntryID, nil))
	if p.Either || !p.Ask || p.Seasons[0].To != seasonOf(t, s, u, had, 2) {
		t.Errorf("merging %+v", p)
	}
	res := must[EntriesMerged](t)(s.MergeEntries(ctx, u, had, a.EntryID, MergeChoices{Plan: p.Plan(), Source: "anilist", Matched: true,
		Seasons: map[int64]int64{a.Seasons[1]: p.Seasons[0].To}, KeepSeasons: seasonsOf(t, s, u, had)}))
	if got := must[Pass](t)(s.Pass(ctx, u, pass)); res.Entry.ID != had || got.EntryID != had || got.SeasonIndex != 2 {
		t.Errorf("merged %+v, %+v", res, got)
	}
}

// A show picked that's in the library goes into the entry there, as its
// result says, also where the ID picked is a later season's, or where the
// one there is linked to it; and that one gets what it lacks.
func TestMatchShowInLibrary(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	had := must[Added](t)(s.AddFromCatalog(ctx, u, twinAnime(1), false))
	check(t, shared(s).SetLinks(ctx, had.WorkID, Links{"tmdb": {"7"}}))
	_, err := s.DB.ExecContext(ctx, `UPDATE works SET external_ids = '{"anilist":6}' WHERE id = ?`, had.Seasons[0])
	check(t, err)
	hand := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "High Tide"}))
	other := must[Added](t)(s.AddFromCatalog(ctx, u, twin("show", 1, 1), false)).EntryID
	rows := counts(t, s)
	for name, entry := range map[string]int64{"by hand": hand, "a provider's": other} {
		if m := matchShow(t, s, u, entry, twin("show", 7, 3)); m != (EntryMatch{WorkID: had.WorkID, Into: had.EntryID}) {
			t.Errorf("%s, linked: %+v", name, m)
		}
	}
	if counts(t, s) != rows || len(seasonsOf(t, s, u, had.EntryID)) != 1 {
		t.Error("one linked was added, or its seasons")
	}
	if p := must[EntriesMerge](t)(s.RematchSeasonsPreview(ctx, u, other, "tmdb", "7", nil)); p.Keep.ID != had.EntryID || p.Ask {
		t.Errorf("its seasons, linked: %+v", p)
	}
	// Its own, by the link, can still move to the other source's.
	if m := matchShow(t, s, u, had.EntryID, twin("show", 7, 1)); m.Into != 0 || !m.Created {
		t.Errorf("itself, linked: %+v", m)
	}
	later := twinAnime(0)
	later.ExternalIDs, later.Metadata, later.Titles = map[string]any{"anilist": 6}, []byte(`{"id":6}`), map[string]string{"ca": "Marea baixa"}
	if m := matchShow(t, s, u, hand, later); m.Into != had.EntryID || m.WorkID != had.WorkID || m.Created || !m.NeedsCover {
		t.Errorf("by hand, by a later season: %+v", m)
	}
	var filled bool
	check(t, s.DB.QueryRowContext(ctx, `SELECT metadata IS NOT NULL AND titles IS NOT NULL FROM works WHERE id = ?`, had.WorkID).Scan(&filled))
	if !filled {
		t.Error("its metadata and titles are still missing")
	}
	// One entered by hand that keeps the ID isn't a provider's.
	_, err = s.DB.ExecContext(ctx, `UPDATE works SET external_ids = '{"tmdb":9}' WHERE id = (SELECT work_id FROM library_entries WHERE id = ?)`, hand)
	check(t, err)
	if m := matchShow(t, s, u, other, twin("show", 9, 1)); m.Into != 0 || !m.Created {
		t.Errorf("one by hand with the ID: %+v", m)
	}
}

// Between two of AniList's a season left as it is keeps its number, if
// that's free.
func TestRematchSeasonsNewOfAniLists(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	a := must[Added](t)(s.AddFromCatalog(ctx, u, otherAnime(5), false))
	pass := must[int64](t)(s.AddPass(ctx, u, a.EntryID, PassInput{SeasonID: a.Seasons[4], Status: "done"}))
	if m := matchShow(t, s, u, a.EntryID, twinAnime(2)); !m.Ask {
		t.Fatalf("picked %+v", m)
	}
	p := must[EntriesMerge](t)(s.RematchSeasonsPreview(ctx, u, a.EntryID, "anilist", "5", nil))
	in := MergeChoices{Seasons: map[int64]int64{a.Seasons[4]: 0}, KeepSeasons: []int64{p.Keep.Seasons[0].ID, p.Keep.Seasons[1].ID}}
	must[Rematched](t)(s.RematchSeasons(ctx, u, a.EntryID, "anilist", "5", in))
	if got := must[Pass](t)(s.Pass(ctx, u, pass)).SeasonIndex; got != 5 {
		t.Errorf("on season %d, want 5", got)
	}
}

// A merge page left open says which shows it joins: with either fixed onto
// another since, what it sends is refused.
func TestMergeMatchedMoved(t *testing.T) {
	t.Parallel()
	for name, keep := range map[string]bool{"the kept one": true, "the other": false} {
		s, ctx := newStore(t), t.Context()
		u := user(t, s, "alex@example.com")
		had := must[Added](t)(s.AddFromCatalog(ctx, u, twin("show", 1, 1), false)).EntryID
		hand := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "High Tide"}))
		pass := must[int64](t)(s.AddPass(ctx, u, hand, PassInput{Status: "done", Finished: "2021"}))
		in := MergeChoices{Plan: must[EntriesMerge](t)(s.MergeMatchedPreview(ctx, u, had, hand, nil)).Plan(), Matched: true}
		moved := hand
		if keep {
			moved = had
		}
		must[Rematched](t)(s.RematchEntry(ctx, u, moved, twin("show", 2, 1)))
		var v *ValidationError
		if _, err := s.MergeEntries(ctx, u, had, hand, in); !errors.As(err, &v) || v.Msg != "error.merge_changed" {
			t.Errorf("%s moved: %v", name, err)
		}
		if got := must[Pass](t)(s.Pass(ctx, u, pass)).EntryID; got != hand {
			t.Errorf("%s moved: the watch is on entry %d", name, got)
		}
	}
}

// Picked by a later season's ID, AniList's show is the one that has it.
func TestRematchSeasonsByLaterSeason(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u := user(t, s, "alex@example.com")
	a := must[Added](t)(s.AddFromCatalog(ctx, u, twin("show", 1, 1), false))
	must[int64](t)(s.AddPass(ctx, u, a.EntryID, PassInput{SeasonID: a.Seasons[0], Status: "done"}))
	w := twinAnime(0)
	for n := range 2 {
		w.Seasons = append(w.Seasons, CatalogSeason{Number: n + 1, Title: "Low Tide", ExternalIDs: map[string]any{"anilist": 5 + n}})
	}
	m := matchShow(t, s, u, a.EntryID, w)
	p := must[EntriesMerge](t)(s.RematchSeasonsPreview(ctx, u, a.EntryID, "anilist", "6", nil))
	if p.Keep.Work.ID != m.WorkID || !p.Ask {
		t.Errorf("%+v, want work %d", p, m.WorkID)
	}
}
