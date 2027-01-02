package store

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
)

func TestRematchEntry(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	book := func(id string) CatalogWork {
		return CatalogWork{Type: "book", Title: "The Long Orbit", Source: "hardcover", ExternalIDs: map[string]any{"hardcover": id}}
	}
	wrong := must[Added](t)(s.AddFromCatalog(ctx, alex, book("900"), false))
	theirs := must[Added](t)(s.AddFromCatalog(ctx, robin, book("900"), false))
	must[int64](t)(s.AddPass(ctx, alex, wrong.EntryID, PassInput{Status: "done", Score: 8}))
	check(t, s.AddTag(ctx, alex, wrong.EntryID, "space"))
	check(t, s.CollectEntry(ctx, alex, wrong.EntryID, "Orbit books", "series"))
	check(t, s.CollectEntry(ctx, robin, theirs.EntryID, "To lend", "custom"))
	passes := entryPasses(t, s, wrong.EntryID)

	if _, err := s.RematchEntry(ctx, robin, wrong.EntryID, book("901")); !errors.Is(err, ErrNotFound) {
		t.Errorf("another user's entry: %v", err)
	}
	if _, err := s.RematchEntry(ctx, alex, wrong.EntryID, CatalogWork{Type: "movie", Title: "The Long Orbit", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 5}}); err == nil {
		t.Error("a book became a movie")
	}
	before := must[int64](t)(s.LastChange(ctx, alex, wrong.EntryID))
	res := must[Rematched](t)(s.RematchEntry(ctx, alex, wrong.EntryID, book("901")))
	if !res.Created || res.Same || res.WorkID == wrong.WorkID || !res.NeedsCover {
		t.Fatalf("rematched %+v", res)
	}
	e := must[Entry](t)(s.Entry(ctx, alex, wrong.EntryID))
	if e.Work.ID != res.WorkID || e.Work.ExternalIDs["hardcover"] != "901" {
		t.Errorf("work %+v", e.Work)
	}
	if got := entryPasses(t, s, wrong.EntryID); !slices.Equal(got, passes) {
		t.Errorf("passes %v → %v", passes, got)
	}
	if tags := must[[]Tag](t)(s.EntryTags(ctx, alex, wrong.EntryID)); len(tags) != 1 || tags[0].Name != "space" {
		t.Errorf("tags %v", tags)
	}
	if cs := must[[]Collection](t)(s.WorkCollections(ctx, alex, res.WorkID)); len(cs) != 1 || cs[0].Name != "Orbit books" {
		t.Errorf("alex's collections on the new work %+v", cs)
	}
	// Robin keeps the old work, with their collection on it.
	if e := must[Entry](t)(s.Entry(ctx, robin, theirs.EntryID)); e.Work.ID != wrong.WorkID {
		t.Errorf("robin's entry moved to %d", e.Work.ID)
	}
	if cs := must[[]Collection](t)(s.WorkCollections(ctx, robin, wrong.WorkID)); len(cs) != 1 || cs[0].Name != "To lend" {
		t.Errorf("robin's collections %+v", cs)
	}
	if again := must[Rematched](t)(s.RematchEntry(ctx, alex, wrong.EntryID, book("901"))); !again.Same || again.Created || !again.NeedsCover {
		t.Errorf("rematched to the same work %+v", again)
	}
	must[string](t)(shared(s).SetCover(ctx, res.WorkID, "cover.jpg"))
	if again := must[Rematched](t)(s.RematchEntry(ctx, alex, wrong.EntryID, book("901"))); !again.Same || again.NeedsCover {
		t.Errorf("rematched to the same work, which has a cover %+v", again)
	}

	// Undo puts it back.
	after := must[int64](t)(s.LastChange(ctx, alex, wrong.EntryID))
	check(t, s.UndoChanges(ctx, alex, wrong.EntryID, before+1, after))
	if e := must[Entry](t)(s.Entry(ctx, alex, wrong.EntryID)); e.Work.ID != wrong.WorkID {
		t.Errorf("after undo: work %d, want %d", e.Work.ID, wrong.WorkID)
	}

	// Onto a work the user already has: the entries merge.
	had := must[Added](t)(s.AddFromCatalog(ctx, alex, book("901"), true))
	if _, err := s.RematchEntry(ctx, alex, wrong.EntryID, book("901")); !errors.Is(err, errInLibrary) {
		t.Errorf("onto a work in the library, unasked: %v", err)
	}
	if got := entryPasses(t, s, had.EntryID); len(got) != 0 {
		t.Errorf("refused, yet passes %v", got)
	}
	if res := must[fixed](t)(fixMatch(ctx, s, alex, wrong.EntryID, book("901"))); !res.Merged || res.EntryID != had.EntryID || res.WorkID != had.WorkID || res.Moved != 1 {
		t.Errorf("merged %+v", res)
	}
	if got := entryPasses(t, s, had.EntryID); len(got) != 1 || got[0].Status != "done" {
		t.Errorf("merged passes %v", got)
	}
	if _, err := s.Entry(ctx, alex, wrong.EntryID); !errors.Is(err, ErrNotFound) {
		t.Errorf("merged entry still live: %v", err)
	}
}

func TestRematchShow(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	show := func(id int, seasons int) CatalogWork {
		w := CatalogWork{Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": id}}
		for n := 1; n <= seasons; n++ {
			w.Seasons = append(w.Seasons, CatalogSeason{Number: n, Title: "Season"})
		}
		return w
	}
	wrong := must[Added](t)(s.AddFromCatalog(ctx, alex, show(300, 3), false))
	must[int64](t)(s.AddPass(ctx, alex, wrong.EntryID, PassInput{SeasonID: wrong.Seasons[0], Status: "done"}))
	must[int64](t)(s.AddPass(ctx, alex, wrong.EntryID, PassInput{SeasonID: wrong.Seasons[2], Status: "in_progress"}))

	if _, err := s.RematchEntry(ctx, alex, wrong.EntryID, show(301, 2)); !errors.Is(err, ErrSeasonMissing) {
		t.Fatalf("onto a show without season 3: %v", err)
	}
	if e := must[Entry](t)(s.Entry(ctx, alex, wrong.EntryID)); e.Work.ID != wrong.WorkID {
		t.Errorf("a refused rematch moved the entry")
	}
	must[Rematched](t)(s.RematchEntry(ctx, alex, wrong.EntryID, show(302, 3)))
	e := must[Entry](t)(s.Entry(ctx, alex, wrong.EntryID))
	byNumber := map[int64]int{}
	for _, se := range e.Seasons {
		byNumber[se.ID] = se.SortIndex
	}
	var got []int
	for _, p := range entryPasses(t, s, wrong.EntryID) {
		got = append(got, byNumber[p.Season])
	}
	if !slices.Equal(got, []int{1, 3}) {
		t.Errorf("passes on seasons %v of the new show", got)
	}
}

type passRow struct {
	ID, Entry, Season int64
	Status, Notes     string
}

func entryPasses(t *testing.T, s *Store, entryID int64) []passRow {
	t.Helper()
	return must[[]passRow](t)(queryList(t.Context(), s.DB, func(r scanner) (passRow, error) {
		var p passRow
		return p, r.Scan(&p.ID, &p.Entry, &p.Season, &p.Status, &p.Notes)
	}, `SELECT id, entry_id, coalesce(season_work_id, 0), status, coalesce(notes, '') FROM passes
		WHERE entry_id = ? AND deleted_at IS NULL ORDER BY id`, entryID))
}

func TestRematchMergeScores(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	game := func(id string) CatalogWork {
		return CatalogWork{Type: "board_game", Title: "Harbour Masters", Source: "bgg", ExternalIDs: map[string]any{"bgg": id}}
	}
	for _, c := range []struct {
		name          string
		kept, dropped int
	}{
		{"both scored differently", 7, 3},
		{"same score", 5, 5},
		{"only the kept one scored", 6, 0},
		{"only the dropped one scored", 0, 4},
	} {
		t.Run(c.name, func(t *testing.T) {
			id := c.name
			wrong := must[Added](t)(s.AddFromCatalog(ctx, alex, game("w-"+id), false))
			had := must[Added](t)(s.AddFromCatalog(ctx, alex, game("h-"+id), false))
			if c.kept > 0 {
				check(t, s.RateEntry(ctx, alex, had.EntryID, Rating{Score: c.kept}))
			}
			if c.dropped > 0 {
				check(t, s.RateEntry(ctx, alex, wrong.EntryID, Rating{Score: c.dropped}))
			}
			res := must[fixed](t)(fixMatch(ctx, s, alex, wrong.EntryID, game("h-"+id)))
			if e := must[Entry](t)(s.Entry(ctx, alex, res.EntryID)); e.Score != cmp.Or(c.kept, c.dropped) {
				t.Errorf("merged score %d", e.Score)
			}
			if !res.Merged {
				t.Errorf("rematched %+v", res)
			}
		})
	}
}

// Merging two entries keeps a score over the other's "no score", and "no
// score" over nothing said yet.
func TestRematchMergeDeclined(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	declined := Rating{Declined: true}
	for i, c := range []struct{ into, from, want Rating }{
		{declined, Rating{}, declined},
		{Rating{}, declined, declined},
		{declined, Rating{Score: 4}, Rating{Score: 4}},
		{Rating{Score: 6}, declined, Rating{Score: 6}},
		{Rating{}, Rating{}, Rating{}},
	} {
		game := func(id string) CatalogWork {
			return CatalogWork{Type: "board_game", Title: "Harbour Masters", Source: "bgg", ExternalIDs: map[string]any{"bgg": id + strconv.Itoa(i)}}
		}
		from := must[Added](t)(s.AddFromCatalog(ctx, alex, game("from"), false))
		into := must[Added](t)(s.AddFromCatalog(ctx, alex, game("into"), false))
		check(t, s.RateEntry(ctx, alex, from.EntryID, c.from))
		check(t, s.RateEntry(ctx, alex, into.EntryID, c.into))
		must[fixed](t)(fixMatch(ctx, s, alex, from.EntryID, game("into")))
		e := must[Entry](t)(s.Entry(ctx, alex, into.EntryID))
		if got := (Rating{e.Score, e.ScoreDeclined}); got != c.want {
			t.Errorf("%+v merged with %+v: %+v, want %+v", c.into, c.from, got, c.want)
		}
	}
}

func TestRematchCustom(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	book := func(id string) CatalogWork {
		return CatalogWork{Type: "book", Title: "The Long Orbit", Source: "hardcover", ExternalIDs: map[string]any{"hardcover": id}}
	}
	custom := func(title string) int64 {
		t.Helper()
		return must[int64](t)(s.AddEntry(ctx, alex, NewEntry{Type: "book", Title: title}))
	}
	workOf := func(userID, entryID int64) Work {
		t.Helper()
		return must[Entry](t)(s.Entry(ctx, userID, entryID)).Work
	}

	// Not in the catalog yet: the work entered by hand becomes it, and an
	// import's match records the pick.
	mine := custom("long orbit")
	own := workOf(alex, mine).ID
	// A cover uploaded for it is alex's alone: the shared work drops it.
	must[string](t)(s.SetCustomCover(ctx, alex, mine, "upload.jpg"))
	must[int64](t)(s.AddPass(ctx, alex, mine, PassInput{Status: "done", Score: 8}))
	check(t, s.AddTag(ctx, alex, mine, "space"))
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO matches (user_id, work_id, status) VALUES (?, ?, 'review')`, alex, own); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RematchEntry(ctx, robin, mine, book("900")); !errors.Is(err, ErrNotFound) {
		t.Errorf("another user's entry: %v", err)
	}
	res := must[Rematched](t)(s.RematchEntry(ctx, alex, mine, book("900")))
	if !res.Created || res.Same || res.WorkID != own || !res.NeedsCover {
		t.Fatalf("rematched %+v", res)
	}
	if w := workOf(alex, mine); w.IsCustom || w.Title != "The Long Orbit" || w.ExternalIDs["hardcover"] != "900" || w.CoverPath != "" {
		t.Errorf("work %+v", w)
	}
	if res.DroppedCover != "upload.jpg" {
		t.Errorf("dropped cover %q", res.DroppedCover)
	}
	must[Added](t)(s.AddFromCatalog(ctx, robin, book("900"), false))
	if ok := must[bool](t)(s.CoverVisible(ctx, robin, "upload.jpg")); ok {
		t.Error("robin sees the cover alex uploaded")
	}
	if got := entryPasses(t, s, mine); len(got) != 1 {
		t.Errorf("passes %v", got)
	}
	var status, by string
	var into int64
	if err := s.DB.QueryRowContext(ctx, `SELECT status, decided_by, into_work_id FROM matches WHERE work_id = ?`, own).Scan(&status, &by, &into); err != nil ||
		status != MatchAccepted || by != "user" || into != own {
		t.Errorf("match %s by %s into %d, %v", status, by, into, err)
	}

	// In the catalog, and the user has it: the entries merge.
	copyID := custom("Orbit (my copy)")
	copyWork := workOf(alex, copyID).ID
	must[string](t)(s.SetCustomCover(ctx, alex, copyID, "copy.jpg"))
	must[int64](t)(s.AddPass(ctx, alex, copyID, PassInput{Status: "done"}))
	if _, err := s.RematchEntry(ctx, alex, copyID, book("900")); !errors.Is(err, errInLibrary) {
		t.Errorf("onto a work in the library, unasked: %v", err)
	}
	if res := must[fixed](t)(fixMatch(ctx, s, alex, copyID, book("900"))); !res.Merged || res.Created || res.EntryID != mine || res.WorkID != own || res.Moved != 1 || res.DroppedCover != "copy.jpg" {
		t.Errorf("merged %+v", res)
	}
	if got := entryPasses(t, s, mine); len(got) != 2 {
		t.Errorf("merged passes %v", got)
	}
	var merged sql.NullInt64
	if err := s.DB.QueryRowContext(ctx, `SELECT merged_into FROM works WHERE id = ? AND deleted_at IS NOT NULL`, copyWork).Scan(&merged); err != nil || merged.Int64 != own {
		t.Errorf("the custom work merged into %v, %v", merged, err)
	}

	// In the catalog, someone else's, never fetched: the entry moves onto
	// it, and it keeps the details fetched for the pick.
	theirs := must[Added](t)(s.AddFromCatalog(ctx, robin, book("901"), false))
	other := custom("Orbit, the sequel")
	fetched := book("901")
	fetched.Metadata = json.RawMessage(`{"description":"A second orbit."}`)
	res = must[Rematched](t)(s.RematchEntry(ctx, alex, other, fetched))
	if res.Created || res.WorkID != theirs.WorkID {
		t.Errorf("moved %+v", res)
	}
	var meta, metaAt sql.NullString
	check(t, s.DB.QueryRowContext(ctx, `SELECT metadata ->> 'description', metadata_at FROM works WHERE id = ?`, theirs.WorkID).Scan(&meta, &metaAt))
	if meta.String != "A second orbit." || !metaAt.Valid {
		t.Errorf("metadata %v at %v", meta, metaAt)
	}
	// A snapshot it has stays.
	fetched.Metadata = json.RawMessage(`{"description":"Newer."}`)
	again := custom("Orbit 2")
	must[fixed](t)(fixMatch(ctx, s, alex, again, fetched))
	check(t, s.DB.QueryRowContext(ctx, `SELECT metadata ->> 'description' FROM works WHERE id = ?`, theirs.WorkID).Scan(&meta))
	if meta.String != "A second orbit." {
		t.Errorf("metadata replaced: %v", meta)
	}
	if w := workOf(alex, other); w.ID != theirs.WorkID {
		t.Errorf("work %d, want %d", w.ID, theirs.WorkID)
	}

	// Only the user who entered it can.
	notMine := custom("Not Mine")
	if _, err := s.DB.ExecContext(ctx, `UPDATE works SET created_by = ? WHERE id = ?`, robin, workOf(alex, notMine).ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RematchEntry(ctx, alex, notMine, book("902")); !errors.Is(err, ErrNotFound) {
		t.Errorf("a work someone else entered: %v", err)
	}
}

func TestAcceptMatchDropsCover(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	id := must[int64](t)(s.AddToMatch(ctx, alex, NewEntry{Type: "movie", Title: "Saltmarsh"}, ImportHints{}))
	must[string](t)(s.SetCustomCover(ctx, alex, id, "upload.jpg"))
	var matchID int64
	if err := s.DB.QueryRowContext(ctx, `SELECT id FROM matches WHERE user_id = ?`, alex).Scan(&matchID); err != nil {
		t.Fatal(err)
	}
	film := CatalogWork{Type: "movie", Title: "Saltmarsh", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 7}}
	res := must[AcceptResult](t)(s.AcceptMatch(ctx, alex, matchID, film, "user", 1))
	if res.DroppedCover != "upload.jpg" || !res.NeedsCover {
		t.Errorf("accepted %+v", res)
	}
	must[Added](t)(s.AddFromCatalog(ctx, robin, film, false))
	if ok := must[bool](t)(s.CoverVisible(ctx, robin, "upload.jpg")); ok {
		t.Error("robin sees the cover alex uploaded")
	}
}

// Fixed onto a work the user has, an entry's place in a year's ranking
// goes with it, unless the entry it merges into has its own.
func TestRematchMergeRanks(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	film := func(id int) CatalogWork {
		return CatalogWork{Type: "movie", Title: "Low Tide", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": id}}
	}
	// The kept entry's rank is: none, shown, or hidden (it ranked first,
	// then left the year): only a rank shown wins over the merged one's.
	for i, had := range []string{"none", "shown", "hidden"} {
		year, base := 2004+i, 400+100*i
		pass := func(e int64, y int) int64 {
			return must[int64](t)(s.AddPass(ctx, alex, e, PassInput{Status: "done", Finished: fuzzy.Date(fmt.Sprint(y))}))
		}
		other := must[Added](t)(s.AddFromCatalog(ctx, alex, film(base), false))
		wrong := must[Added](t)(s.AddFromCatalog(ctx, alex, film(base+1), false))
		kept := must[Added](t)(s.AddFromCatalog(ctx, alex, film(base+2), false))
		left := pass(kept.EntryID, year)
		pass(other.EntryID, year)
		pass(wrong.EntryID, year)
		if had != "none" {
			check(t, s.AddToRanking(ctx, alex, year, "movie", kept.EntryID))
		}
		check(t, s.AddToRanking(ctx, alex, year, "movie", other.EntryID))
		if had == "hidden" {
			check(t, s.TrashPass(ctx, alex, left))
			pass(kept.EntryID, year+10)
		}
		check(t, s.AddToRanking(ctx, alex, year, "movie", wrong.EntryID))
		must[fixed](t)(fixMatch(ctx, s, alex, wrong.EntryID, film(base+2)))
		ranks := must[map[int64]int](t)(s.YearRanks(ctx, alex, year))
		want := map[int64]int{other.EntryID: 1, kept.EntryID: 2}
		if had == "shown" {
			want = map[int64]int{kept.EntryID: 1, other.EntryID: 2}
		}
		if !maps.Equal(ranks, want) {
			t.Errorf("kept entry's rank %s: ranks %v, want %v", had, ranks, want)
		}
		var rows int
		check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM year_ranks WHERE entry_id = ?`, wrong.EntryID).Scan(&rows))
		if rows != 0 {
			t.Errorf("kept entry's rank %s: %d ranks left on the merged entry", had, rows)
		}
	}
}

// An anime film on its way off TMDB is moved by hand before its match
// runs: the user's pick decides it, so the match neither fails as if
// the entry were trashed nor waits in review for a work the entry left.
func TestRematchDecidesOpenMatch(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	film := func(id int, anime bool) CatalogWork {
		meta := `{"genres": [{"id": 18}]}`
		if anime {
			meta = `{"genres": [{"id": 16}], "original_language": "ja"}`
		}
		return CatalogWork{Type: "movie", Title: "Paper Sky", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": id},
			Metadata: []byte(meta)}
	}
	mine := must[Added](t)(s.AddFromCatalog(ctx, alex, film(7001, true), false))
	must[Added](t)(s.AddFromCatalog(ctx, robin, film(7001, true), false))
	moves := must[[]AnimeMove](t)((&Shared{DB: s.DB}).QueueAnimeMoves(ctx, 10))
	if len(moves) != 1 || len(moves[0].Matches) != 2 {
		t.Fatalf("moves %+v", moves)
	}
	ids := map[int64]int64{}
	for _, um := range moves[0].Matches {
		ids[um.UserID] = um.MatchID
	}
	res := must[Rematched](t)(s.RematchEntry(ctx, alex, mine.EntryID, film(7002, false)))
	m := must[Match](t)(s.Match(ctx, alex, ids[alex]))
	if m.Status != MatchAccepted || m.DecidedBy != "user" || m.IntoWorkID != res.WorkID || m.EntryID != mine.EntryID {
		t.Errorf("alex's match %+v", m)
	}
	if m := must[Match](t)(s.Match(ctx, robin, ids[robin])); m.Status != MatchPending {
		t.Errorf("robin's match %s", m.Status)
	}

	// Undone, the entry is back on the anime, which is moved again.
	alone := must[Added](t)(s.AddFromCatalog(ctx, alex, film(7101, true), false))
	moves = must[[]AnimeMove](t)((&Shared{DB: s.DB}).QueueAnimeMoves(ctx, 10))
	if len(moves) != 1 || moves[0].WorkID != alone.WorkID {
		t.Fatalf("moves %+v", moves)
	}
	before := must[int64](t)(s.LastChange(ctx, alex, alone.EntryID))
	must[Rematched](t)(s.RematchEntry(ctx, alex, alone.EntryID, film(7102, false)))
	check(t, s.UndoChanges(ctx, alex, alone.EntryID, before+1, must[int64](t)(s.LastChange(ctx, alex, alone.EntryID))))
	moves = must[[]AnimeMove](t)((&Shared{DB: s.DB}).QueueAnimeMoves(ctx, 10))
	if len(moves) != 1 || moves[0].WorkID != alone.WorkID || len(moves[0].Matches) != 1 {
		t.Fatalf("after Undo, moves %+v", moves)
	}
	if m := must[Match](t)(s.Match(ctx, alex, moves[0].Matches[0].MatchID)); m.Status != MatchPending || m.IntoWorkID != 0 || m.EntryID != alone.EntryID {
		t.Errorf("after Undo, match %+v", m)
	}
	if moves := must[[]AnimeMove](t)((&Shared{DB: s.DB}).QueueAnimeMoves(ctx, 10)); len(moves) != 0 {
		t.Errorf("queued again: %+v", moves)
	}

	// Another user's pick settles nothing for those still on the work,
	// nor for one who adds it later.
	gone := must[Added](t)(s.AddFromCatalog(ctx, robin, film(7201, true), false))
	carol := user(t, s, "carol@example.com")
	moves = must[[]AnimeMove](t)((&Shared{DB: s.DB}).QueueAnimeMoves(ctx, 10))
	if len(moves) != 1 || moves[0].WorkID != gone.WorkID {
		t.Fatalf("moves %+v", moves)
	}
	must[Rematched](t)(s.RematchEntry(ctx, robin, gone.EntryID, film(7202, false)))
	later := must[Added](t)(s.AddFromCatalog(ctx, carol, film(7201, true), false))
	moves = must[[]AnimeMove](t)((&Shared{DB: s.DB}).QueueAnimeMoves(ctx, 10))
	if len(moves) != 1 || moves[0].WorkID != later.WorkID || len(moves[0].Matches) != 1 || moves[0].Matches[0].UserID != carol {
		t.Errorf("after robin left, moves %+v", moves)
	}
	var status string
	check(t, s.DB.QueryRowContext(ctx, `SELECT status FROM matches WHERE user_id = ? AND work_id = ?`, robin, gone.WorkID).Scan(&status))
	if status != MatchAccepted {
		t.Errorf("robin's match %s", status)
	}
}

// Passes in the Trash on a season the new show lacks, or on one removed
// since, neither block a Fix match nor follow it onto a season of that
// number: the fix can be undone and made again, and restored, they're
// passes on the whole show.
func TestRematchTrashedSeasonPasses(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	show := func(id int, numbers ...int) CatalogWork {
		w := CatalogWork{Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": id}}
		for _, n := range numbers {
			w.Seasons = append(w.Seasons, CatalogSeason{Number: n, Title: "Season", ExternalIDs: map[string]any{"tmdb": 10*id + n}})
		}
		return w
	}
	old := must[Added](t)(s.AddFromCatalog(ctx, alex, show(1, 1, 2), false))
	check(t, s.AddSeason(ctx, alex, old.EntryID))
	var s3 int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT id FROM works WHERE parent_id = ? AND sort_index = 3`, old.WorkID).Scan(&s3))
	must[int64](t)(s.AddPass(ctx, alex, old.EntryID, PassInput{SeasonID: old.Seasons[0], Status: "done"}))
	var trashed []int64
	for _, season := range []int64{old.Seasons[1], s3} {
		p := must[int64](t)(s.AddPass(ctx, alex, old.EntryID, PassInput{SeasonID: season, Status: "dropped"}))
		check(t, s.TrashPass(ctx, alex, p))
		trashed = append(trashed, p)
	}
	check(t, s.RemoveSeason(ctx, alex, old.EntryID, s3))
	before := passRows(t, s, old.EntryID)
	from := must[int64](t)(s.LastChange(ctx, alex, old.EntryID))
	must[Rematched](t)(s.RematchEntry(ctx, alex, old.EntryID, show(2, 1, 3)))
	check(t, s.UndoChanges(ctx, alex, old.EntryID, from+1, must[int64](t)(s.LastChange(ctx, alex, old.EntryID))))
	if got := passRows(t, s, old.EntryID); !slices.Equal(got, before) {
		t.Fatalf("after Undo, passes %v, were %v", got, before)
	}
	must[Rematched](t)(s.RematchEntry(ctx, alex, old.EntryID, show(2, 1, 3)))
	for _, p := range trashed {
		check(t, s.Restore(ctx, alex, "pass", p))
		if got := must[Pass](t)(s.Pass(ctx, alex, p)); got.SeasonID != 0 {
			t.Errorf("pass %d back on season %d", p, got.SeasonID)
		}
	}
}

// A title picked that's in the library goes into the entry there once the
// user says so, whatever its type: the one for that very work, or for
// another source's that is linked to it. One entered by hand that keeps the
// ID isn't one, nor in the way of one that is.
func TestMatchEntryInLibrary(t *testing.T) {
	t.Parallel()
	s, ctx := newStore(t), t.Context()
	u, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	other := func(entry int64, w CatalogWork) int64 {
		t.Helper()
		return must[int64](t)(s.OtherEntry(ctx, u, entry, w.Type, w.Source, w.sourceID()))
	}
	film := func(source string, id int) CatalogWork {
		return CatalogWork{Type: "movie", Title: "Low Tide", Source: source, ExternalIDs: map[string]any{source: id}, Metadata: []byte(`{"id":1}`)}
	}
	wrong := must[Added](t)(s.AddFromCatalog(ctx, u, film("tmdb", 1), false)).EntryID
	hand := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Tide"}))
	anime := must[Added](t)(s.AddFromCatalog(ctx, u, film("anilist", 5), false))
	check(t, shared(s).SetLinks(ctx, anime.WorkID, Links{"tmdb": {"2"}}))
	must[Added](t)(s.AddFromCatalog(ctx, robin, film("tmdb", 3), false))
	rows := counts(t, s)
	for name, entry := range map[string]int64{"a provider's": wrong, "by hand": hand} {
		if m := must[EntryMatch](t)(s.MatchEntry(ctx, u, entry, film("tmdb", 2))); m != (EntryMatch{WorkID: anime.WorkID, Into: anime.EntryID}) {
			t.Errorf("%s, linked: %+v", name, m)
		}
		if m := must[EntryMatch](t)(s.MatchEntry(ctx, u, entry, film("anilist", 5))); m != (EntryMatch{WorkID: anime.WorkID, Into: anime.EntryID, NeedsCover: true}) {
			t.Errorf("%s, in the library: %+v", name, m)
		}
		// What no entry of the user's is for asks nothing, and adds nothing yet.
		for _, id := range []int{3, 4} {
			if m := must[EntryMatch](t)(s.MatchEntry(ctx, u, entry, film("tmdb", id))); m != (EntryMatch{}) {
				t.Errorf("%s, film %d: %+v", name, id, m)
			}
		}
	}
	// Its own, by the link, can still move to the other source's.
	if m := must[EntryMatch](t)(s.MatchEntry(ctx, u, anime.EntryID, film("tmdb", 2))); m != (EntryMatch{}) {
		t.Errorf("itself, linked: %+v", m)
	}
	if counts(t, s) != rows {
		t.Error("something was added")
	}
	// With TMDB's there too, it's that one.
	direct := must[Added](t)(s.AddFromCatalog(ctx, u, film("tmdb", 2), false)).EntryID
	for name, entry := range map[string]int64{"another": wrong, "the linked one": anime.EntryID} {
		if got := other(entry, film("tmdb", 2)); got != direct {
			t.Errorf("%s: goes into entry %d, want %d", name, got, direct)
		}
	}
	if got := other(direct, film("tmdb", 2)); got != 0 {
		t.Errorf("itself: goes into entry %d", got)
	}
	if _, err := s.MatchEntry(ctx, u, wrong, twin("show", 9, 1)); err == nil {
		t.Error("a film matched to a show")
	}
	if _, err := s.MatchEntry(ctx, robin, wrong, film("tmdb", 2)); !errors.Is(err, ErrNotFound) {
		t.Errorf("another user's entry: %v", err)
	}

	game := func(id int) CatalogWork {
		return CatalogWork{Type: "board_game", Title: "Harbour Masters", Source: "bgg", ExternalIDs: map[string]any{"bgg": id}}
	}
	link := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Harbour", ExternalIDs: map[string]any{"bgg": 2}}))
	moved := must[Added](t)(s.AddFromCatalog(ctx, u, game(1), false)).EntryID
	if got := other(moved, game(2)); got != 0 {
		t.Errorf("onto one by hand: %d", got)
	}
	had := must[Added](t)(s.AddFromCatalog(ctx, u, game(2), false)).EntryID
	for name, entry := range map[string]int64{"another": moved, "the one by hand itself": link} {
		if got := other(entry, game(2)); got != had {
			t.Errorf("%s: goes into entry %d, want %d", name, got, had)
		}
	}
}
