package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// anime adds an AniList show as the add page does: the picked entry is
// its only season.
func anime(t *testing.T, s *Store, userID, picked int64) Added {
	t.Helper()
	return must[Added](t)(s.AddFromCatalog(t.Context(), userID, CatalogWork{
		Type: "show", Title: fmt.Sprintf("Entry %d", picked), Source: "anilist",
		ExternalIDs: map[string]any{"anilist": picked},
		Seasons:     []CatalogSeason{{Number: 1, Title: fmt.Sprintf("Entry %d", picked), ExternalIDs: map[string]any{"anilist": picked}}},
	}, false))
}

func chain(seasons []int64, films ...int64) AnimeChain {
	e := func(id int64, year int) ChainEntry {
		return ChainEntry{AniList: id, Mal: id + 1000, Title: fmt.Sprintf("Title %d", id), ReleaseDate: fuzzy.Date(fmtDate(year))}
	}
	var c AnimeChain
	for i, id := range seasons {
		c.Seasons = append(c.Seasons, e(id, 2010+i*2))
	}
	for i, id := range films {
		c.Films = append(c.Films, e(id, 2011+i*2))
	}
	c.Root = c.Seasons[0]
	c.Snapshot = json.RawMessage(`{"Seasons":[{"id":1,"description":"","duration":null,"genres":[]}]}`)
	return c
}

func setNotes(t *testing.T, s *Store, entryID int64, notes string) {
	t.Helper()
	_, err := s.DB.ExecContext(t.Context(), `UPDATE library_entries SET notes = ? WHERE id = ?`, notes, entryID)
	check(t, err)
}

func fmtDate(year int) string { return fmt.Sprintf("%d-04-01", year) }

type seasonRow struct {
	ID      int64
	Index   int
	AniList int64
	Title   string
}

func showSeasons(t *testing.T, s *Store, showID int64) []seasonRow {
	t.Helper()
	return must[[]seasonRow](t)(queryList(t.Context(), s.DB, func(r scanner) (seasonRow, error) {
		var x seasonRow
		return x, r.Scan(&x.ID, &x.Index, &x.AniList, &x.Title)
	}, `SELECT id, sort_index, coalesce(external_ids ->> '$.anilist', 0), title FROM works
		WHERE parent_id = ? AND deleted_at IS NULL ORDER BY sort_index`, showID))
}

func aniIDs(rows []seasonRow) []int64 {
	var out []int64
	for _, r := range rows {
		out = append(out, r.AniList)
	}
	return out
}

func TestApplyAnimeChain(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	// Picked at the third season, logged at once.
	a := anime(t, s, u, 12)
	if !a.Created || a.Season != a.Seasons[0] {
		t.Fatalf("%+v", a)
	}
	pass := must[int64](t)(s.AddPass(ctx, u, a.EntryID, PassInput{SeasonID: a.Season, Status: "done", Finished: "2024"}))

	res := must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, a.WorkID, chain([]int64{10, 11, 12}, 20)))
	if res.ShowID != a.WorkID || !res.NeedsCover || len(res.Merged) != 0 || res.Unfetched[20] == 0 {
		t.Fatalf("%+v", res)
	}
	seasons := showSeasons(t, s, a.WorkID)
	if got := aniIDs(seasons); !slices.Equal(got, []int64{10, 11, 12}) || seasons[2].ID != a.Season || seasons[2].Title != "Title 12" {
		t.Errorf("seasons %+v", seasons)
	}
	e := must[Entry](t)(s.Entry(ctx, u, a.EntryID))
	if e.Work.Title != "Title 10" || e.Work.ReleaseDate != "2010-04-01" || e.Work.ExternalIDs["anilist"] != 10.0 || e.Work.ExternalIDs["mal"] != 1010.0 {
		t.Errorf("show %+v", e.Work)
	}
	if ps := must[[]Pass](t)(s.Passes(ctx, u, a.EntryID)); len(ps) != 1 || ps[0].ID != pass || ps[0].SeasonIndex != 3 {
		t.Errorf("passes %+v", ps)
	}
	// The film is a movie work, with the show in a shared collection.
	cs := must[[]Collection](t)(s.WorkCollections(ctx, u, a.WorkID))
	if len(cs) != 1 || !cs[0].Shared || cs[0].Name != "Title 10" || cs[0].Total != 2 || cs[0].Source != "anilist" || cs[0].SourceID != "10" {
		t.Fatalf("collections %+v", cs)
	}
	_, items := must2c(t)(s.Collection(ctx, u, cs[0].ID))
	if len(items) != 2 || items[0].WorkID != a.WorkID || items[1].WorkID != res.Unfetched[20] {
		t.Errorf("collection items %+v", items)
	}
	if all := must[[]Collection](t)(s.Collections(ctx, u)); len(all) != 1 || all[0].ID != cs[0].ID {
		t.Errorf("all collections %+v, want the shared one", all)
	}
	// A shared collection shows its works' covers, in the library or not.
	must[string](t)(shared(s).SetCover(ctx, items[0].WorkID, "show.jpg"))
	must[string](t)(shared(s).SetCover(ctx, items[1].WorkID, "film.jpg"))
	if _, items = must2c(t)(s.Collection(ctx, u, cs[0].ID)); items[0].CoverPath != "show.jpg" || items[1].CoverPath != "film.jpg" {
		t.Errorf("collection covers %q, %q", items[0].CoverPath, items[1].CoverPath)
	}
	// Someone with none of its works doesn't see it.
	if all := must[[]Collection](t)(s.Collections(ctx, user(t, s, "robin@example.com"))); len(all) != 0 {
		t.Errorf("shared collection listed for a user without its works: %+v", all)
	}
	if _, _, err := s.Collection(ctx, user(t, s, "robin@example.com"), cs[0].ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("shared collection for a user without its works: %v", err)
	}

	// Picking a season that's already there finds the show.
	again := anime(t, s, user(t, s, "sam@example.com"), 11)
	if again.WorkID != a.WorkID || again.Created || again.Season != seasons[1].ID {
		t.Errorf("by season: %+v", again)
	}
	if id := must[int64](t)(s.CatalogEntry(ctx, u, "show", "anilist", "11")); id != a.EntryID {
		t.Errorf("search result not marked: %d", id)
	}
	// A search's results are looked up together, each in its place.
	got := must[[]int64](t)(s.CatalogEntries(ctx, u, "show", []CatalogRef{
		{"anilist", "999"}, {"anilist", "10"}, {"tmdb", "11"}, {"anilist", "11"}, {"anilist", "10"}}))
	if want := []int64{0, a.EntryID, 0, a.EntryID, a.EntryID}; !slices.Equal(got, want) {
		t.Errorf("search results marked %v, want %v", got, want)
	}

	// A walk again, with a new season and the same film: nothing doubles,
	// and the film is still to fetch until it has a snapshot.
	must[string](t)(shared(s).SetCover(ctx, a.WorkID, "1.jpg"))
	film := res.Unfetched[20]
	res = must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, a.WorkID, chain([]int64{10, 11, 12, 13}, 20)))
	if res.NeedsCover || len(res.Unfetched) != 1 || res.Unfetched[20] != film {
		t.Errorf("second walk %+v", res)
	}
	check(t, shared(s).RefreshWork(ctx, film, CatalogWork{Title: "Title 20", Source: "anilist", ExternalIDs: map[string]any{"anilist": 20}, Metadata: json.RawMessage(`{"Media":{}}`)}))
	if res = must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, a.WorkID, chain([]int64{10, 11, 12, 13}, 20))); len(res.Unfetched) != 0 {
		t.Errorf("fetched film still to fetch: %+v", res)
	}
	if got := aniIDs(showSeasons(t, s, a.WorkID)); !slices.Equal(got, []int64{10, 11, 12, 13}) {
		t.Errorf("seasons after a new one %v", got)
	}
	if _, items := must2c(t)(s.Collection(ctx, u, cs[0].ID)); len(items) != 2 {
		t.Errorf("collection grew: %+v", items)
	}
}

func must2c(t *testing.T) func(Collection, []CollectionItem, error) (Collection, []CollectionItem) {
	return func(c Collection, items []CollectionItem, err error) (Collection, []CollectionItem) {
		t.Helper()
		check(t, err)
		return c, items
	}
}

func TestApplyAnimeChainMerges(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex, sam := user(t, s, "alex@example.com"), user(t, s, "sam@example.com")
	// Alex's show, walked: two seasons, plus one added by hand.
	show := anime(t, s, alex, 10)
	must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, show.WorkID, chain([]int64{10, 11})))
	must[string](t)(shared(s).SetCover(ctx, show.WorkID, "1.jpg"))
	check(t, s.AddSeason(ctx, alex, show.EntryID))
	setNotes(t, s, show.EntryID, "great")

	// A third season appears; Sam picks it, then Alex does too, before any
	// walk: both get the provisional show.
	prov := anime(t, s, sam, 12)
	samPass := must[int64](t)(s.AddPass(ctx, sam, prov.EntryID, PassInput{SeasonID: prov.Season, Status: "in_progress", Started: "2026"}))
	alexProv := anime(t, s, alex, 12)
	if alexProv.WorkID != prov.WorkID || alexProv.Existed {
		t.Fatalf("%+v", alexProv)
	}
	// Kit added it too, then trashed it.
	kit := user(t, s, "kit@example.com")
	kitEntry := anime(t, s, kit, 12).EntryID
	_, err := s.DB.ExecContext(ctx, `UPDATE library_entries SET deleted_at = '2026-01-01T00:00:00Z' WHERE id = ?`, kitEntry)
	check(t, err)
	alexPass := must[int64](t)(s.AddPass(ctx, alex, alexProv.EntryID, PassInput{SeasonID: prov.Season, Status: "done", Finished: "2026"}))
	setNotes(t, s, alexProv.EntryID, "even better")
	// A stray duplicate of season 11 in the provisional show, with a pass.
	var dup int64
	check(t, s.DB.QueryRowContext(ctx, `INSERT INTO works (type, title, parent_id, sort_index, external_ids)
		VALUES ('show', 'dup', ?, 2, '{"anilist": 11}') RETURNING id`, prov.WorkID).Scan(&dup))
	dupPass := must[int64](t)(s.AddPass(ctx, sam, prov.EntryID, PassInput{SeasonID: dup, Status: "done", Finished: "2025"}))

	res := must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, prov.WorkID, chain([]int64{10, 11, 12})))
	if res.ShowID != show.WorkID || !slices.Equal(res.Merged, []int64{prov.WorkID}) || res.NeedsCover {
		t.Fatalf("%+v", res)
	}
	seasons := showSeasons(t, s, show.WorkID)
	if got := aniIDs(seasons); !slices.Equal(got, []int64{10, 11, 12, 0}) || seasons[2].ID != prov.Season {
		t.Errorf("seasons %+v", seasons)
	}
	// Sam's entry moved over whole.
	samEntry := must[Entry](t)(s.Entry(ctx, sam, prov.EntryID))
	if samEntry.Work.ID != show.WorkID {
		t.Errorf("sam's entry on %d", samEntry.Work.ID)
	}
	ps := must[[]Pass](t)(s.Passes(ctx, sam, prov.EntryID))
	byID := map[int64]Pass{}
	for _, p := range ps {
		byID[p.ID] = p
	}
	if len(ps) != 2 || byID[samPass].SeasonIndex != 3 || byID[dupPass].SeasonID != seasons[1].ID {
		t.Errorf("sam's passes %+v", ps)
	}
	// Alex's two entries became one.
	ps = must[[]Pass](t)(s.Passes(ctx, alex, show.EntryID))
	if len(ps) != 1 || ps[0].ID != alexPass || ps[0].SeasonIndex != 3 {
		t.Errorf("alex's passes %+v", ps)
	}
	if e := must[Entry](t)(s.Entry(ctx, alex, show.EntryID)); e.Notes != "great\n\neven better" {
		t.Errorf("notes %q", e.Notes)
	}
	if _, err := s.Entry(ctx, alex, alexProv.EntryID); err == nil {
		t.Error("merged entry still live")
	}
	for _, it := range trashOf(t, s, ctx, alex) {
		t.Errorf("in the Trash: %+v", it)
	}
	var trashedOn int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT work_id FROM library_entries WHERE id = ?`, kitEntry).Scan(&trashedOn))
	if trashedOn != show.WorkID {
		t.Errorf("trashed entry still on %d", trashedOn)
	}
	var merged int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT merged_into FROM works WHERE id = ? AND deleted_at IS NOT NULL`, prov.WorkID).Scan(&merged))
	if merged != show.WorkID {
		t.Errorf("provisional show merged into %d", merged)
	}
}

func TestAnimeShowsToWalk(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	open, closed, fresh := anime(t, s, u, 10), anime(t, s, u, 30), anime(t, s, u, 50)
	c := chain([]int64{10})
	c.Open = true
	must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, open.WorkID, c))
	must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, closed.WorkID, chain([]int64{30})))
	later, earlier := time.Now().Add(time.Hour), time.Now().Add(-time.Hour)
	ids := func(ws []WorkRef) []int64 {
		var out []int64
		for _, w := range ws {
			out = append(out, w.ID)
		}
		return out
	}
	// Open shows are due sooner than the rest; never walked comes first.
	got := must[[]WorkRef](t)(shared(s).AnimeShowsToWalk(ctx, later, earlier))
	if !slices.Equal(ids(got), []int64{fresh.WorkID, open.WorkID}) || got[1].SourceID != "10" {
		t.Errorf("open due: %+v", got)
	}
	if got := ids(must[[]WorkRef](t)(shared(s).AnimeShowsToWalk(ctx, later, later))); !slices.Equal(got, []int64{fresh.WorkID, open.WorkID, closed.WorkID}) {
		t.Errorf("all due: %v", got)
	}
	// Walked just now: only the one never walked is due.
	if got := ids(must[[]WorkRef](t)(shared(s).AnimeShowsToWalk(ctx, earlier, earlier))); !slices.Equal(got, []int64{fresh.WorkID}) {
		t.Errorf("none due: %v", got)
	}
	// A walk that changed nothing still counts as one.
	check(t, shared(s).SetAnimeChainSnapshot(ctx, fresh.WorkID, json.RawMessage(`{"Films":[{"id":50,"description":"About 50.","duration":95,"genres":[]}]}`), false))
	if got := must[[]WorkRef](t)(shared(s).AnimeShowsToWalk(ctx, earlier, earlier)); len(got) != 0 {
		t.Errorf("after a snapshot: %+v", got)
	}
	// Walked before walks fetched descriptions, durations or genres (or
	// accepted from a proposal walked before): due again.
	for _, old := range []string{`{"Seasons":[{"id":50,"duration":24,"genres":[]}]}`, `{"Seasons":[{"id":50,"description":"","genres":[]}]}`,
		`{"Seasons":[{"id":50,"description":"","duration":24}]}`, `{"Seasons":[{"id":50,"description":"","duration":24,"genres":null}]}`} {
		check(t, shared(s).SetAnimeChainSnapshot(ctx, fresh.WorkID, json.RawMessage(old), false))
		if got := ids(must[[]WorkRef](t)(shared(s).AnimeShowsToWalk(ctx, earlier, earlier))); !slices.Equal(got, []int64{fresh.WorkID}) {
			t.Errorf("walked as %s: %v", old, got)
		}
	}
}

// A custom movie that kept an AniList ID stays private: the chain's film
// is a provider work of its own.
func TestApplyAnimeChainSkipsCustomFilms(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	mine := must[int64](t)(s.AddEntry(ctx, user(t, s, "robin@example.com"), NewEntry{
		Type: "movie", Title: "Robin's notes on film 20", ExternalIDs: map[string]any{"anilist": 20}}))
	custom := must[Entry](t)(s.Entry(ctx, user(t, s, "robin@example.com"), mine)).Work.ID
	a := anime(t, s, u, 10)
	res := must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, a.WorkID, chain([]int64{10}, 20)))
	if film := res.Unfetched[20]; film == 0 || film == custom {
		t.Fatalf("film %d, custom movie %d", film, custom)
	}
	cs := must[[]Collection](t)(s.WorkCollections(ctx, u, a.WorkID))
	_, items := must2c(t)(s.Collection(ctx, u, cs[0].ID))
	for _, it := range items {
		if it.WorkID == custom {
			t.Errorf("custom movie in the shared collection: %+v", items)
		}
	}
}

func TestApplyAnimeChainRefusesIncompleteChains(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	a := anime(t, s, user(t, s, "alex@example.com"), 10)
	for name, change := range map[string]func(*AnimeChain){
		"no seasons":    func(c *AnimeChain) { c.Seasons = nil },
		"no root ID":    func(c *AnimeChain) { c.Root.AniList = 0 },
		"no root title": func(c *AnimeChain) { c.Root.Title = "" },
	} {
		c := chain([]int64{10, 11})
		change(&c)
		if _, err := shared(s).ApplyAnimeChain(ctx, a.WorkID, c); err == nil {
			t.Errorf("%s: applied", name)
		}
	}
	res := must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, a.WorkID+1000, chain([]int64{50, 51})))
	if res.ShowID != 0 || len(res.Merged) != 0 {
		t.Errorf("a chain none of whose seasons is in the catalog: %+v", res)
	}
}

// A chain with no date keeps the show's, and one with a date replaces it.
func TestApplyAnimeChainKeepsDate(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	a := anime(t, s, u, 10)
	_, err := s.DB.ExecContext(ctx, `UPDATE works SET release_date = '2023-05' WHERE id = ?`, a.WorkID)
	check(t, err)
	c := chain([]int64{10})
	for _, x := range []struct{ sent, want fuzzy.Date }{{"", "2023-05"}, {"2024-04-01", "2024-04-01"}} {
		c.Root.ReleaseDate = x.sent
		must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, a.WorkID, c))
		if e := must[Entry](t)(s.Entry(ctx, u, a.EntryID)); e.Work.ReleaseDate != x.want {
			t.Errorf("sent %q: released %q, want %q", x.sent, e.Work.ReleaseDate, x.want)
		}
	}

	// A show with no AniList ID yet keeps its own, but one that was a later
	// season's doesn't pass that season's on.
	for _, x := range []struct {
		ids  string
		want fuzzy.Date
	}{{`{}`, "2023-05"}, {`{"anilist": 12}`, ""}} {
		_, err := s.DB.ExecContext(ctx, `UPDATE works SET release_date = '2023-05', external_ids = ? WHERE id = ?`, x.ids, a.WorkID)
		check(t, err)
		c := chain([]int64{10, 12})
		c.Root.ReleaseDate = ""
		must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, a.WorkID, c))
		if e := must[Entry](t)(s.Entry(ctx, u, a.EntryID)); e.Work.ReleaseDate != x.want {
			t.Errorf("known as %s: released %q, want %q", x.ids, e.Work.ReleaseDate, x.want)
		}
	}
}

func TestApplyAnimeChainNeedsCover(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")

	// Keyed by another season than the root, even with a cover.
	picked := anime(t, s, u, 12)
	must[string](t)(shared(s).SetCover(ctx, picked.WorkID, "12.jpg"))
	if res := must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, picked.WorkID, chain([]int64{10, 11, 12}))); !res.NeedsCover {
		t.Error("a show keyed by a later season, with a cover, doesn't need the root's")
	}
	// Keyed by the root with a cover: no.
	if res := must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, picked.WorkID, chain([]int64{10, 11, 12}))); res.NeedsCover {
		t.Error("a show keyed by the root with a cover needs one")
	}
	// Keyed by the root, but without a cover.
	bare := anime(t, s, u, 30)
	must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, bare.WorkID, chain([]int64{30, 31})))
	if res := must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, bare.WorkID, chain([]int64{30, 31}))); !res.NeedsCover {
		t.Error("a show without a cover doesn't need one")
	}
}

func TestApplyAnimeChainCollection(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	positions := func(name string) map[int64]int {
		t.Helper()
		rows := must[[]struct{ work, pos int64 }](t)(queryList(ctx, s.DB, func(r scanner) (struct{ work, pos int64 }, error) {
			var x struct{ work, pos int64 }
			return x, r.Scan(&x.work, &x.pos)
		}, `SELECT cw.work_id, cw.position FROM collection_works cw JOIN collections c ON c.id = cw.collection_id
			WHERE c.name = ? AND c.deleted_at IS NULL`, name))
		out := map[int64]int{}
		for _, r := range rows {
			out[r.work] = int(r.pos)
		}
		return out
	}

	a := anime(t, s, u, 10)
	res := must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, a.WorkID, chain([]int64{10, 11})))
	var n int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM collections WHERE kind = 'series'`).Scan(&n))
	if n != 0 {
		t.Errorf("a chain without films made %d collections", n)
	}
	res = must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, a.WorkID, chain([]int64{10, 11}, 20)))
	film20 := res.Unfetched[20]
	if got, want := positions("Title 10"), map[int64]int{a.WorkID: 1, film20: 2}; !maps.Equal(got, want) {
		t.Fatalf("positions %v, want %v", got, want)
	}

	// Walked again: renamed, with an earlier film, which goes before.
	c := chain([]int64{10, 11}, 20, 21)
	c.Root.Title = "Renamed Show"
	c.Films[1].ReleaseDate = "2005-04-01"
	res = must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, a.WorkID, c))
	film21 := res.Unfetched[21]
	if got, want := positions("Renamed Show"), map[int64]int{a.WorkID: 1, film21: 2, film20: 3}; !maps.Equal(got, want) {
		t.Errorf("positions after a second walk %v, want %v", got, want)
	}
	if got := positions("Title 10"); len(got) != 0 {
		t.Errorf("the old name is still a collection: %v", got)
	}
}

func TestApplyAnimeChainFoldsDuplicatesAndKeepsTheRest(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex, sam := user(t, s, "alex@example.com"), user(t, s, "sam@example.com")
	show := anime(t, s, alex, 10)
	must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, show.WorkID, chain([]int64{10, 11})))
	keeper := must[[]seasonRow](t)(func() ([]seasonRow, error) { return showSeasons(t, s, show.WorkID), nil }())[1].ID

	prov := anime(t, s, sam, 12)
	var dup, hand int64
	check(t, s.DB.QueryRowContext(ctx, `INSERT INTO works (type, title, parent_id, sort_index, external_ids)
		VALUES ('show', 'dup', ?, 2, '{"anilist": 11}') RETURNING id`, prov.WorkID).Scan(&dup))
	check(t, s.DB.QueryRowContext(ctx, `INSERT INTO works (type, title, parent_id, sort_index)
		VALUES ('show', 'Recap special', ?, 3) RETURNING id`, prov.WorkID).Scan(&hand))
	dupPass := must[int64](t)(s.AddPass(ctx, sam, prov.EntryID, PassInput{SeasonID: dup, Status: "done", Finished: "2025"}))
	handPass := must[int64](t)(s.AddPass(ctx, sam, prov.EntryID, PassInput{SeasonID: hand, Status: "done", Finished: "2025"}))

	must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, prov.WorkID, chain([]int64{10, 11, 12})))

	var mergedInto int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT coalesce(merged_into, 0) FROM works WHERE id = ? AND deleted_at IS NOT NULL`, dup).Scan(&mergedInto))
	if mergedInto != keeper {
		t.Errorf("duplicate season merged into %d, want %d", mergedInto, keeper)
	}
	var parent, index int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT parent_id, sort_index FROM works WHERE id = ? AND deleted_at IS NULL`, hand).Scan(&parent, &index))
	if parent != show.WorkID || index != 4 {
		t.Errorf("hand-made season under %d at %d, want %d at 4", parent, index, show.WorkID)
	}
	byID := map[int64]Pass{}
	for _, p := range must[[]Pass](t)(s.Passes(ctx, sam, prov.EntryID)) {
		byID[p.ID] = p
	}
	if byID[dupPass].SeasonID != keeper || byID[handPass].SeasonID != hand {
		t.Errorf("passes %+v", byID)
	}
}

// An anime chain merging two of one user's entries keeps both notes,
// even past the limit.
func TestApplyAnimeChainLongNotes(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	show := anime(t, s, alex, 10)
	must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, show.WorkID, chain([]int64{10, 11})))
	prov := anime(t, s, alex, 12)
	setNotes(t, s, show.EntryID, strings.Repeat("a", MaxNotes*2/3))
	setNotes(t, s, prov.EntryID, strings.Repeat("b", MaxNotes*2/3))
	must[ChainApplied](t)(shared(s).ApplyAnimeChain(ctx, prov.WorkID, chain([]int64{10, 11, 12})))
	if e := must[Entry](t)(s.Entry(ctx, alex, show.EntryID)); len(e.Notes) != 2*(MaxNotes*2/3)+2 {
		t.Errorf("%d characters of notes", len(e.Notes))
	}
}
