package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"testing"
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
	if !res.Created || res.Merged || res.Same || res.EntryID != wrong.EntryID || res.WorkID == wrong.WorkID || !res.NeedsCover {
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
	res = must[Rematched](t)(s.RematchEntry(ctx, alex, wrong.EntryID, book("901")))
	if !res.Merged || res.EntryID != had.EntryID || res.WorkID != had.WorkID || res.Moved != 1 || res.KeptScore != 0 {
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
	res := must[Rematched](t)(s.RematchEntry(ctx, alex, wrong.EntryID, show(302, 3)))
	e := must[Entry](t)(s.Entry(ctx, alex, res.EntryID))
	byNumber := map[int64]int{}
	for _, se := range e.Seasons {
		byNumber[se.ID] = se.SortIndex
	}
	var got []int
	for _, p := range entryPasses(t, s, res.EntryID) {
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
		wantKept      int
		wantDropped   int
	}{
		{"both scored differently", 7, 3, 7, 3},
		{"same score", 5, 5, 0, 0},
		{"only the kept one scored", 6, 0, 0, 0},
		{"only the dropped one scored", 0, 4, 0, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			id := c.name
			wrong := must[Added](t)(s.AddFromCatalog(ctx, alex, game("w-"+id), false))
			had := must[Added](t)(s.AddFromCatalog(ctx, alex, game("h-"+id), false))
			if c.kept > 0 {
				check(t, s.SetEntryScore(ctx, alex, had.EntryID, c.kept))
			}
			if c.dropped > 0 {
				check(t, s.SetEntryScore(ctx, alex, wrong.EntryID, c.dropped))
			}
			res := must[Rematched](t)(s.RematchEntry(ctx, alex, wrong.EntryID, game("h-"+id)))
			if !res.Merged || res.KeptScore != c.wantKept || res.DroppedScore != c.wantDropped {
				t.Errorf("rematched %+v, want kept %d dropped %d", res, c.wantKept, c.wantDropped)
			}
		})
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
	if !res.Created || res.Merged || res.Same || res.EntryID != mine || res.WorkID != own || !res.NeedsCover {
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
	res = must[Rematched](t)(s.RematchEntry(ctx, alex, copyID, book("900")))
	if !res.Merged || res.Created || res.EntryID != mine || res.WorkID != own || res.Moved != 1 || res.DroppedCover != "copy.jpg" {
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
	if res.Merged || res.Created || res.EntryID != other || res.WorkID != theirs.WorkID {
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
	must[Rematched](t)(s.RematchEntry(ctx, alex, again, fetched))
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
