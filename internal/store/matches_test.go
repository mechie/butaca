package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"
)

// importExample adds the example imported history (testdata/imported.json)
// to a user's library.
func importExample(t *testing.T, s *Store, userID int64) {
	t.Helper()
	b := must[[]byte](t)(os.ReadFile("testdata/imported.json"))
	var works []ImportedWork
	if err := json.Unmarshal(b, &works); err != nil {
		t.Fatal(err)
	}
	for _, w := range works {
		must[int64](t)(s.AddImported(t.Context(), userID, w))
	}
}

// importedMatches imports the example history for a user, queues its
// matches and returns them by title.
func importedMatches(t *testing.T, s *Store, userID int64) map[string]Match {
	t.Helper()
	ctx := t.Context()
	importExample(t, s, userID)
	ids := must[[]QueuedMatch](t)(s.QueueImportMatches(ctx, userID))
	out := map[string]Match{}
	for _, q := range ids {
		m := must[Match](t)(s.Match(ctx, userID, q.ID))
		out[m.Title] = m
	}
	return out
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

func TestQueueImportMatches(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	importExample(t, s, robin)
	if n := must[int](t)(s.UnqueuedImports(ctx, robin)); n != 6 {
		t.Errorf("robin's unqueued imports: %d", n)
	}
	ms := importedMatches(t, s, alex)
	if n := must[int](t)(s.UnqueuedImports(ctx, alex)); n != 0 {
		t.Errorf("unqueued after queueing: %d", n)
	}
	var got []string
	for title := range ms {
		got = append(got, title)
	}
	slices.Sort(got)
	if want := []string{"Harbor Lights", "Iron Garden", "Northbound", "Paper Moons", "Salt and Static", "The Long Orbit"}; !slices.Equal(got, want) {
		t.Errorf("queued %v", got)
	}
	pm := ms["Paper Moons"]
	if pm.Status != MatchPending || pm.Hints.Key != "show:paper-moons" || pm.EntryID == 0 || pm.Type != "show" {
		t.Errorf("Paper Moons %+v", pm)
	}
	if nb := ms["Northbound"]; nb.FirstSeen != 2024 {
		t.Errorf("Northbound first seen %d", nb.FirstSeen)
	}
	// Queueing again adds nothing; another user sees none of it.
	if ids := must[[]QueuedMatch](t)(s.QueueImportMatches(ctx, alex)); len(ids) != 6 {
		t.Errorf("queued again: %v", ids)
	}
	if n := must[int](t)(s.UnqueuedImports(ctx, robin)); n != 6 {
		t.Errorf("robin's unqueued imports after alex queued: %d", n)
	}
	if _, err := s.Match(ctx, robin, pm.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("robin read alex's match: %v", err)
	}
	if err := s.KeepCustom(ctx, robin, pm.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("robin kept alex's match: %v", err)
	}
	if _, err := s.AcceptMatch(ctx, robin, pm.ID, CatalogWork{Type: "show", Title: "X", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 1}}, "user", 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("robin accepted alex's match: %v", err)
	}

	// Review, keep custom, fail and retry.
	cands := []MatchCandidate{{Source: "tmdb", ID: "7", Title: "Paper Moons", Score: 0.95}}
	check(t, s.SetMatchReview(ctx, alex, pm.ID, cands, ""))
	if m := must[Match](t)(s.Match(ctx, alex, pm.ID)); m.Status != MatchReview || m.Score != 0.95 || len(m.Candidates) != 1 {
		t.Errorf("in review %+v", m)
	}
	check(t, s.KeepCustom(ctx, alex, pm.ID))
	if err := s.KeepCustom(ctx, alex, pm.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("kept custom twice: %v", err)
	}
	check(t, s.FailMatch(ctx, alex, ms["Northbound"].ID, "gone"))
	counts := must[map[string]int](t)(s.MatchCounts(ctx, alex))
	if counts[MatchPending] != 4 || counts[MatchKeptCustom] != 1 || counts[MatchFailed] != 1 {
		t.Errorf("counts %v", counts)
	}
	// Queueing again retries the failed one; the kept one stays.
	if ids := must[[]QueuedMatch](t)(s.QueueImportMatches(ctx, alex)); len(ids) != 5 || slices.Contains(ids, QueuedMatch{ID: pm.ID}) {
		t.Errorf("requeued %v", ids)
	}
}

func TestAcceptMatchInPlace(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	ms := importedMatches(t, s, alex)

	nb := ms["Northbound"]
	before := entryPasses(t, s, nb.EntryID)
	res := must[AcceptResult](t)(s.AcceptMatch(ctx, alex, nb.ID, CatalogWork{
		Type: "movie", Title: "Northbound", OriginalTitle: "Cap al Nord", ReleaseDate: "2024-03-08", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 101, "imdb": "tt0000101"}, Metadata: []byte(`{"id":101}`),
	}, "auto", 1.1))
	if res.WorkID != nb.WorkID || res.Merged || !res.NeedsCover || res.EntryID != nb.EntryID {
		t.Errorf("result %+v", res)
	}
	e := must[Entry](t)(s.Entry(ctx, alex, nb.EntryID))
	if e.Work.IsCustom || e.Work.Title != "Northbound" || e.Work.OriginalTitle != "Cap al Nord" || e.Work.ReleaseDate != "2024-03-08" ||
		e.Work.ExternalIDs["imdb"] != "tt0000101" {
		t.Errorf("work %+v", e.Work)
	}
	if after := entryPasses(t, s, nb.EntryID); !slices.Equal(before, after) {
		t.Errorf("passes changed: %v → %v", before, after)
	}
	m := must[Match](t)(s.Match(ctx, alex, nb.ID))
	if m.Status != MatchAccepted || m.Source != "tmdb" || m.SourceID != "101" || m.DecidedBy != "auto" || m.IntoWorkID != nb.WorkID ||
		m.Hints.Key != "movie:northbound" {
		t.Errorf("match %+v", m)
	}
	// It's an ordinary provider work now: adding it again finds it.
	if a := must[Added](t)(s.AddFromCatalog(ctx, user(t, s, "robin@example.com"), CatalogWork{Type: "movie", Title: "Northbound",
		Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 101}}, false)); a.WorkID != nb.WorkID {
		t.Errorf("shared work %d, want %d", a.WorkID, nb.WorkID)
	}
	// Accepting twice fails.
	if _, err := s.AcceptMatch(ctx, alex, nb.ID, CatalogWork{Type: "movie", Title: "N", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 101}}, "user", 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("accepted twice: %v", err)
	}

	// A show: its seasons take the provider's by number, the missing
	// ones are added, and passes stay on their seasons.
	pm := ms["Paper Moons"]
	check(t, s.SetMatchReview(ctx, alex, pm.ID, nil, ""))
	if _, err := s.AcceptMatch(ctx, alex, pm.ID, CatalogWork{Type: "show", Title: "X", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 201}}, "auto", 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("the job accepted a match in review: %v", err)
	}
	oldSeasons := must[Entry](t)(s.Entry(ctx, alex, pm.EntryID)).Seasons
	passes := entryPasses(t, s, pm.EntryID)
	must[AcceptResult](t)(s.AcceptMatch(ctx, alex, pm.ID, CatalogWork{
		Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201},
		Seasons: []CatalogSeason{
			{Number: 1, Title: "Season 1", ExternalIDs: map[string]any{"tmdb": 3001}},
			{Number: 2, Title: "Season 2", ExternalIDs: map[string]any{"tmdb": 3002}},
			{Number: 3, Title: "Season 3", ExternalIDs: map[string]any{"tmdb": 3003}},
		},
	}, "user", 0.97))
	seasons := must[Entry](t)(s.Entry(ctx, alex, pm.EntryID)).Seasons
	if len(seasons) != 3 || seasons[0].ID != oldSeasons[0].ID || seasons[1].ID != oldSeasons[1].ID ||
		seasons[0].Title != "Season 1" || seasons[2].Title != "Season 3" {
		t.Errorf("seasons %+v", seasons)
	}
	var tmdb2 int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT external_ids ->> '$.tmdb' FROM works WHERE id = ?`, seasons[1].ID).Scan(&tmdb2))
	if tmdb2 != 3002 {
		t.Errorf("season 2's TMDB ID %d", tmdb2)
	}
	if got := entryPasses(t, s, pm.EntryID); !slices.Equal(got, passes) {
		t.Errorf("passes %v → %v", passes, got)
	}
}

func TestAcceptMatchMerges(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	// Robin and alex already have the provider show; alex has a pass on
	// its season 2 and some notes.
	show := CatalogWork{Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201},
		Seasons: []CatalogSeason{
			{Number: 1, Title: "Season 1", ExternalIDs: map[string]any{"tmdb": 3001}},
			{Number: 2, Title: "Season 2", ExternalIDs: map[string]any{"tmdb": 3002}},
		}}
	theirs := must[Added](t)(s.AddFromCatalog(ctx, robin, show, false))
	mine := must[Added](t)(s.AddFromCatalog(ctx, alex, show, false))
	setNotes(t, s, mine.EntryID, "from the add page")
	_, err := s.DB.ExecContext(ctx, `INSERT INTO passes (entry_id, season_work_id, status, started) VALUES (?, ?, 'in_progress', '2026')`,
		mine.EntryID, mine.Seasons[1])
	check(t, err)

	ms := importedMatches(t, s, alex)
	pm := ms["Paper Moons"]
	custom := must[Entry](t)(s.Entry(ctx, alex, pm.EntryID))
	// The import's custom show also has a season 5 no provider knows of.
	check(t, s.tx(ctx, func(tx *sql.Tx) error { return insertSeason(ctx, tx, pm.WorkID, 5, "Paper Moons") }))
	customPasses := entryPasses(t, s, pm.EntryID)
	var s5 int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT id FROM works WHERE parent_id = ? AND sort_index = 5`, pm.WorkID).Scan(&s5))
	_, err = s.DB.ExecContext(ctx, `INSERT INTO passes (entry_id, season_work_id, status, finished) VALUES (?, ?, 'done', '2025')`,
		pm.EntryID, s5)
	check(t, err)

	res := must[AcceptResult](t)(s.AcceptMatch(ctx, alex, pm.ID, show, "auto", 1))
	if !res.Merged || res.WorkID != theirs.WorkID || res.EntryID != mine.EntryID {
		t.Errorf("result %+v (shared work %d, alex's entry %d)", res, theirs.WorkID, mine.EntryID)
	}
	// Alex has one entry, with every pass: the import's season 1 pass on
	// the provider's season 1, and season 5's on a season 3 after the
	// provider's.
	e := must[Entry](t)(s.Entry(ctx, alex, mine.EntryID))
	if len(e.Seasons) != 3 || e.Seasons[2].ID != s5 || e.Notes != "from the add page" {
		t.Errorf("entry %+v", e)
	}
	passes := entryPasses(t, s, mine.EntryID)
	if len(passes) != len(customPasses)+2 {
		t.Fatalf("passes %+v", passes)
	}
	for _, p := range customPasses {
		i := slices.IndexFunc(passes, func(q passRow) bool { return q.ID == p.ID })
		if i < 0 || passes[i].Season != mine.Seasons[0] || passes[i].Status != p.Status || passes[i].Notes != p.Notes {
			t.Errorf("imported pass %+v became %+v", p, passes)
		}
	}
	if _, err := s.Entry(ctx, alex, custom.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("the imported entry is still live: %v", err)
	}
	var mergedEntry, mergedWork int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT (SELECT merged_into FROM library_entries WHERE id = ?), (SELECT merged_into FROM works WHERE id = ?)`,
		custom.ID, pm.WorkID).Scan(&mergedEntry, &mergedWork))
	if mergedEntry != mine.EntryID || mergedWork != theirs.WorkID {
		t.Errorf("merged_into: entry %d, work %d", mergedEntry, mergedWork)
	}
	// Robin's entry and seasons are untouched; the hints are kept.
	if r := must[Entry](t)(s.Entry(ctx, robin, theirs.EntryID)); len(r.Seasons) != 3 || len(entryPasses(t, s, r.ID)) != 0 {
		t.Errorf("robin's entry %+v", r)
	}
	if m := must[Match](t)(s.Match(ctx, alex, pm.ID)); m.Status != MatchAccepted || m.IntoWorkID != theirs.WorkID ||
		m.Hints.Key != "show:paper-moons" || m.EntryID != mine.EntryID {
		t.Errorf("match %+v", m)
	}
}

func TestChangeWorkType(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	imported := importedMatches(t, s, alex)
	retype := func(entry int64, typ string) (*QueuedMatch, error) {
		return s.UpdateEntry(ctx, alex, entry, EntryEdit{Title: "Renamed", Type: typ})
	}
	refused := func(t *testing.T, entry int64, typ, msg string) {
		t.Helper()
		var v *ValidationError
		if _, err := retype(entry, typ); !errors.As(err, &v) || v.Field != "type" || v.Msg != msg {
			t.Errorf("to %s: %v, want %s", typ, err, msg)
		}
	}
	typeOf := func(entry int64) string {
		return must[Entry](t)(s.Entry(ctx, alex, entry)).Work.Type
	}

	t.Run("a match in review is searched again", func(t *testing.T) {
		m := imported["Iron Garden"]
		check(t, s.SetMatchReview(ctx, alex, m.ID, []MatchCandidate{{Source: "tmdb", ID: "1", Title: "Iron Garden", Score: 0.8}}, ""))
		to := "comic"
		q := must[*QueuedMatch](t)(retype(m.EntryID, to))
		if q == nil || q.ID != m.ID {
			t.Fatalf("requeued %+v, want match %d", q, m.ID)
		}
		got := must[Match](t)(s.Match(ctx, alex, m.ID))
		if got.Status != MatchPending || len(got.Candidates) != 0 || got.Type != to {
			t.Errorf("after the change: %+v", got)
		}
	})

	t.Run("a match kept custom stays kept", func(t *testing.T) {
		m := imported["Northbound"]
		check(t, s.KeepCustom(ctx, alex, m.ID))
		if q := must[*QueuedMatch](t)(retype(m.EntryID, "other")); q != nil {
			t.Errorf("requeued %+v", q)
		}
		if got := must[Match](t)(s.Match(ctx, alex, m.ID)); got.Status != MatchKeptCustom {
			t.Errorf("status %s", got.Status)
		}
	})

	t.Run("a provider work keeps its type", func(t *testing.T) {
		added := must[Added](t)(s.AddFromCatalog(ctx, alex, CatalogWork{Type: "movie", Title: "Shared", Source: "tmdb",
			ExternalIDs: map[string]any{"tmdb": 99}}, false))
		must[*QueuedMatch](t)(retype(added.EntryID, "show"))
		if got := typeOf(added.EntryID); got != "movie" {
			t.Errorf("type %s", got)
		}
	})

	t.Run("backlog and rankings", func(t *testing.T) {
		ranked := must[int64](t)(s.AddEntry(ctx, alex, NewEntry{Type: "movie", Title: "Ranked"}))
		must[int64](t)(s.AddPass(ctx, alex, ranked, PassInput{Status: "done", Finished: "2024"}))
		check(t, s.AddToRanking(ctx, alex, 2024, "movie", ranked))
		must[*QueuedMatch](t)(retype(ranked, "show"))
		var ranks int
		check(t, s.DB.QueryRow(`SELECT count(*) FROM year_ranks WHERE entry_id = ?`, ranked).Scan(&ranks))
		if ranks != 0 {
			t.Errorf("still ranked")
		}

		first := must[int64](t)(s.AddEntry(ctx, alex, NewEntry{Type: "movie", Title: "First", Backlog: true}))
		must[int64](t)(s.AddEntry(ctx, alex, NewEntry{Type: "show", Title: "Later", Backlog: true}))
		must[*QueuedMatch](t)(retype(first, "show"))
		var last int64
		check(t, s.DB.QueryRow(`SELECT id FROM library_entries WHERE user_id = ? AND in_backlog = 1 AND deleted_at IS NULL
			ORDER BY backlog_rank DESC LIMIT 1`, alex).Scan(&last))
		if last != first {
			t.Errorf("not at the bottom of the backlog")
		}
	})

	t.Run("refused when the new type would hide data", func(t *testing.T) {
		show := must[int64](t)(s.AddEntry(ctx, alex, NewEntry{Type: "show", Title: "Seasons", Seasons: 2}))
		seasons := must[Entry](t)(s.Entry(ctx, alex, show)).Seasons
		pass := must[int64](t)(s.AddPass(ctx, alex, show, PassInput{Status: "done", SeasonID: seasons[0].ID}))
		refused(t, show, "movie", "error.type_seasons")
		check(t, s.TrashPass(ctx, alex, pass))
		must[*QueuedMatch](t)(retype(show, "movie"))
		if got := must[Entry](t)(s.Entry(ctx, alex, show)); got.Work.Type != "movie" || len(got.Seasons) != 0 {
			t.Errorf("empty seasons stayed: %+v", got)
		}

		game := must[int64](t)(s.AddEntry(ctx, alex, NewEntry{Type: "game", Title: "Hours"}))
		must[int64](t)(s.AddPass(ctx, alex, game, PassInput{Status: "done", Hours: 12}))
		refused(t, game, "book", "error.type_passes")

		board := must[int64](t)(s.AddEntry(ctx, alex, NewEntry{Type: "board_game", Title: "Plays"}))
		must[int64](t)(s.AddPlay(ctx, alex, board, PlayInput{Outcome: "coop_win"}))
		refused(t, board, "game", "error.type_plays")

		film := must[int64](t)(s.AddEntry(ctx, alex, NewEntry{Type: "movie", Title: "Pass"}))
		must[int64](t)(s.AddPass(ctx, alex, film, PassInput{Status: "done", Format: "cinema"}))
		refused(t, film, "board_game", "error.type_passes")
		refused(t, film, "game", "error.type_passes")
		must[*QueuedMatch](t)(retype(film, "show"))
		if got := typeOf(film); got != "show" {
			t.Errorf("movie to show: %s", got)
		}
	})
}
