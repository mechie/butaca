package store_test

import (
	"database/sql"
	"errors"
	"slices"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/store/storetest"
)

// These tests seed imported history with storetest, which imports store,
// so they live outside the package.

func newStore(t *testing.T) *store.Store {
	t.Helper()
	d := dbtest.Migrated(t)
	return &store.Store{DB: d, Changes: dbtest.Changes(t, d)}
}

func shared(s *store.Store) *store.Shared { return &store.Shared{DB: s.DB} }

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func user(t *testing.T, s *store.Store, login string) int64 {
	return must[store.User](t)(shared(s).EnsureUser(t.Context(), login, "")).ID
}

// importedMatches imports the example history for a user, queues its
// matches and returns them by title.
func importedMatches(t *testing.T, s *store.Store, userID int64) map[string]store.Match {
	t.Helper()
	ctx := t.Context()
	check(t, storetest.AddExample(ctx, s, userID))
	ids := must[[]store.QueuedMatch](t)(s.QueueImportMatches(ctx, userID))
	out := map[string]store.Match{}
	for _, q := range ids {
		m := must[store.Match](t)(s.Match(ctx, userID, q.ID))
		out[m.Title] = m
	}
	return out
}

type passRow struct {
	ID, Entry, Season int64
	Status, Notes     string
}

func entryPasses(t *testing.T, s *store.Store, entryID int64) []passRow {
	t.Helper()
	rows, err := s.DB.QueryContext(t.Context(), `SELECT id, entry_id, coalesce(season_work_id, 0), status, coalesce(notes, '') FROM passes
		WHERE entry_id = ? AND deleted_at IS NULL ORDER BY id`, entryID)
	check(t, err)
	defer rows.Close()
	var out []passRow
	for rows.Next() {
		var p passRow
		check(t, rows.Scan(&p.ID, &p.Entry, &p.Season, &p.Status, &p.Notes))
		out = append(out, p)
	}
	check(t, rows.Err())
	return out
}

func setNotes(t *testing.T, s *store.Store, entryID int64, notes string) {
	t.Helper()
	_, err := s.DB.ExecContext(t.Context(), `UPDATE library_entries SET notes = ? WHERE id = ?`, notes, entryID)
	check(t, err)
}

func workTitles(t *testing.T, s *store.Store, workID int64) sql.NullString {
	t.Helper()
	var v sql.NullString
	check(t, s.DB.QueryRowContext(t.Context(), `SELECT titles FROM works WHERE id = ?`, workID).Scan(&v))
	return v
}

func TestQueueImportMatches(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	check(t, storetest.AddExample(ctx, s, robin))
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
	if pm.Status != store.MatchPending || pm.Hints.Key != "show:paper-moons" || pm.EntryID == 0 || pm.Type != "show" {
		t.Errorf("Paper Moons %+v", pm)
	}
	if nb := ms["Northbound"]; nb.FirstSeen != 2024 {
		t.Errorf("Northbound first seen %d", nb.FirstSeen)
	}
	// Queueing again adds nothing; another user sees none of it.
	if ids := must[[]store.QueuedMatch](t)(s.QueueImportMatches(ctx, alex)); len(ids) != 6 {
		t.Errorf("queued again: %v", ids)
	}
	if n := must[int](t)(s.UnqueuedImports(ctx, robin)); n != 6 {
		t.Errorf("robin's unqueued imports after alex queued: %d", n)
	}
	if _, err := s.Match(ctx, robin, pm.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("robin read alex's match: %v", err)
	}
	if err := s.KeepCustom(ctx, robin, pm.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("robin kept alex's match: %v", err)
	}
	if _, err := s.AcceptMatch(ctx, robin, pm.ID, store.CatalogWork{Type: "show", Title: "X", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 1}}, "user", 1); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("robin accepted alex's match: %v", err)
	}

	// Review, keep custom, fail and retry.
	cands := []store.MatchCandidate{{Source: "tmdb", ID: "7", Title: "Paper Moons", Score: 0.95}}
	check(t, s.SetMatchReview(ctx, alex, pm.ID, cands, ""))
	if m := must[store.Match](t)(s.Match(ctx, alex, pm.ID)); m.Status != store.MatchReview || m.Score != 0.95 || len(m.Candidates) != 1 {
		t.Errorf("in review %+v", m)
	}
	check(t, s.KeepCustom(ctx, alex, pm.ID))
	if err := s.KeepCustom(ctx, alex, pm.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("kept custom twice: %v", err)
	}
	check(t, s.FailMatch(ctx, alex, ms["Northbound"].ID, "gone"))
	counts := must[map[string]int](t)(s.MatchCounts(ctx, alex))
	if counts[store.MatchPending] != 4 || counts[store.MatchKeptCustom] != 1 || counts[store.MatchFailed] != 1 {
		t.Errorf("counts %v", counts)
	}
	// Queueing again retries the failed one; the kept one stays.
	if ids := must[[]store.QueuedMatch](t)(s.QueueImportMatches(ctx, alex)); len(ids) != 5 || slices.Contains(ids, store.QueuedMatch{ID: pm.ID}) {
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
	if _, err := s.DB.ExecContext(ctx, `UPDATE works SET custom_genres = '["drama"]' WHERE id = ?`, nb.WorkID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcceptMatch(ctx, alex, nb.ID, store.CatalogWork{Type: "book", Title: "Northbound", Source: "hardcover",
		ExternalIDs: map[string]any{"hardcover": 5}}, "auto", 1); err == nil || errors.Is(err, store.ErrNotFound) {
		t.Errorf("a movie accepted as a book: %v", err)
	}
	res := must[store.AcceptResult](t)(s.AcceptMatch(ctx, alex, nb.ID, store.CatalogWork{
		Type: "movie", Title: "Northbound", OriginalTitle: "Cap al Nord", ReleaseDate: "2024-03-08", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 101, "imdb": "tt0000101"}, Metadata: []byte(`{"id":101}`),
	}, "auto", 1.1))
	if res.WorkID != nb.WorkID || res.Merged || !res.NeedsCover || res.EntryID != nb.EntryID {
		t.Errorf("result %+v", res)
	}
	e := must[store.Entry](t)(s.Entry(ctx, alex, nb.EntryID))
	if e.Work.IsCustom || e.Work.Title != "Northbound" || e.Work.OriginalTitle != "Cap al Nord" || e.Work.ReleaseDate != "2024-03-08" ||
		e.Work.ExternalIDs["imdb"] != "tt0000101" {
		t.Errorf("work %+v", e.Work)
	}
	var custom sql.NullString
	check(t, s.DB.QueryRowContext(ctx, `SELECT custom_genres FROM works WHERE id = ?`, nb.WorkID).Scan(&custom))
	if custom.Valid {
		t.Errorf("custom genres %s kept on a shared work", custom.String)
	}
	if after := entryPasses(t, s, nb.EntryID); !slices.Equal(before, after) {
		t.Errorf("passes changed: %v → %v", before, after)
	}
	m := must[store.Match](t)(s.Match(ctx, alex, nb.ID))
	if m.Status != store.MatchAccepted || m.Source != "tmdb" || m.SourceID != "101" || m.DecidedBy != "auto" || m.IntoWorkID != nb.WorkID ||
		m.Hints.Key != "movie:northbound" {
		t.Errorf("match %+v", m)
	}
	// It's an ordinary provider work now: adding it again finds it.
	if a := must[store.Added](t)(s.AddFromCatalog(ctx, user(t, s, "robin@example.com"), store.CatalogWork{Type: "movie", Title: "Northbound",
		Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 101}}, false)); a.WorkID != nb.WorkID {
		t.Errorf("shared work %d, want %d", a.WorkID, nb.WorkID)
	}
	// Accepting twice fails.
	if _, err := s.AcceptMatch(ctx, alex, nb.ID, store.CatalogWork{Type: "movie", Title: "N", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 101}}, "user", 1); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("accepted twice: %v", err)
	}

	// A show: its seasons take the provider's by number, the missing
	// ones are added, and passes stay on their seasons.
	pm := ms["Paper Moons"]
	check(t, s.SetMatchReview(ctx, alex, pm.ID, nil, ""))
	if _, err := s.AcceptMatch(ctx, alex, pm.ID, store.CatalogWork{Type: "show", Title: "X", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 201}}, "auto", 1); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the job accepted a match in review: %v", err)
	}
	oldSeasons := must[store.Entry](t)(s.Entry(ctx, alex, pm.EntryID)).Seasons
	passes := entryPasses(t, s, pm.EntryID)
	must[store.AcceptResult](t)(s.AcceptMatch(ctx, alex, pm.ID, store.CatalogWork{
		Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201},
		Seasons: []store.CatalogSeason{
			{Number: 1, Title: "Season 1", ExternalIDs: map[string]any{"tmdb": 3001}},
			{Number: 2, Title: "Season 2", ExternalIDs: map[string]any{"tmdb": 3002}},
			{Number: 3, Title: "Season 3", ExternalIDs: map[string]any{"tmdb": 3003}},
			{Number: 4, Title: "Season 4", ExternalIDs: map[string]any{"tmdb": 3004}},
		},
	}, "user", 0.97))
	seasons := must[store.Entry](t)(s.Entry(ctx, alex, pm.EntryID)).Seasons
	if len(seasons) != 4 || seasons[3].Title != "Season 4" || seasons[0].ID != oldSeasons[0].ID || seasons[1].ID != oldSeasons[1].ID ||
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

// A match with no date keeps the one the custom work had.
func TestAcceptMatchKeepsDate(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	nb := importedMatches(t, s, alex)["Northbound"]
	_, err := s.DB.ExecContext(ctx, `UPDATE works SET release_date = '2023-05' WHERE id = ?`, nb.WorkID)
	check(t, err)
	must[store.AcceptResult](t)(s.AcceptMatch(ctx, alex, nb.ID, store.CatalogWork{Type: "movie", Title: "Northbound", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 101}}, "auto", 1.1))
	if e := must[store.Entry](t)(s.Entry(ctx, alex, nb.EntryID)); e.Work.IsCustom || e.Work.ReleaseDate != "2023-05" {
		t.Errorf("work %+v", e.Work)
	}
}

func TestAcceptMatchMerges(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	// Robin and alex already have the provider show; alex has a pass on
	// its season 2 and some notes.
	show := store.CatalogWork{Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201},
		Seasons: []store.CatalogSeason{
			{Number: 1, Title: "Season 1", ExternalIDs: map[string]any{"tmdb": 3001}},
			{Number: 2, Title: "Season 2", ExternalIDs: map[string]any{"tmdb": 3002}},
		}}
	theirs := must[store.Added](t)(s.AddFromCatalog(ctx, robin, show, false))
	mine := must[store.Added](t)(s.AddFromCatalog(ctx, alex, show, false))
	setNotes(t, s, mine.EntryID, "from the add page")
	_, err := s.DB.ExecContext(ctx, `INSERT INTO passes (entry_id, season_work_id, status, started) VALUES (?, ?, 'in_progress', '2026')`,
		mine.EntryID, mine.Seasons[1])
	check(t, err)

	ms := importedMatches(t, s, alex)
	pm := ms["Paper Moons"]
	custom := must[store.Entry](t)(s.Entry(ctx, alex, pm.EntryID))
	// The import's custom show also has a season 5 no provider knows of.
	_, err = s.DB.ExecContext(ctx, `INSERT INTO works (type, title, parent_id, sort_index, is_custom, created_by)
		VALUES ('show', 'Paper Moons, with Alex''s notes', ?, 5, 1, ?)`, pm.WorkID, alex)
	check(t, err)
	_, err = s.DB.ExecContext(ctx, `INSERT INTO works (type, title, parent_id, sort_index, is_custom, created_by)
		VALUES ('show', 'Paper Moons, special', ?, 6, 1, ?)`, pm.WorkID, alex)
	check(t, err)
	customPasses := entryPasses(t, s, pm.EntryID)
	var s5 int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT id FROM works WHERE parent_id = ? AND sort_index = 5`, pm.WorkID).Scan(&s5))
	_, err = s.DB.ExecContext(ctx, `INSERT INTO passes (entry_id, season_work_id, status, finished) VALUES (?, ?, 'done', '2025')`,
		pm.EntryID, s5)
	check(t, err)

	res := must[store.AcceptResult](t)(s.AcceptMatch(ctx, alex, pm.ID, show, "auto", 1))
	if !res.Merged || res.WorkID != theirs.WorkID || res.EntryID != mine.EntryID {
		t.Errorf("result %+v (shared work %d, alex's entry %d)", res, theirs.WorkID, mine.EntryID)
	}
	// Alex has one entry, with every pass: the import's season 1 pass on
	// the provider's season 1, and season 5's on the season 5 moved in,
	// which keeps its number (for the provider's season 5 to become).
	e := must[store.Entry](t)(s.Entry(ctx, alex, mine.EntryID))
	if len(e.Seasons) != 4 || e.Seasons[2].ID != s5 || e.Seasons[2].SortIndex != 5 || e.Seasons[3].Title != "Paper Moons S6" ||
		e.Notes != "from the add page" {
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
	if _, err := s.Entry(ctx, alex, custom.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the imported entry is still live: %v", err)
	}
	var mergedEntry, mergedWork int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT (SELECT merged_into FROM library_entries WHERE id = ?), (SELECT merged_into FROM works WHERE id = ?)`,
		custom.ID, pm.WorkID).Scan(&mergedEntry, &mergedWork))
	if mergedEntry != mine.EntryID || mergedWork != theirs.WorkID {
		t.Errorf("merged_into: entry %d, work %d", mergedEntry, mergedWork)
	}
	// Robin's entry and seasons are untouched, but for the moved season,
	// named after the shared show; the hints are kept.
	if r := must[store.Entry](t)(s.Entry(ctx, robin, theirs.EntryID)); len(r.Seasons) != 4 || len(entryPasses(t, s, r.ID)) != 0 ||
		r.Seasons[2].Title != "Paper Moons S5" {
		t.Errorf("robin's entry %+v", r)
	}
	if m := must[store.Match](t)(s.Match(ctx, alex, pm.ID)); m.Status != store.MatchAccepted || m.IntoWorkID != theirs.WorkID ||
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
	retype := func(entry int64, typ string) (*store.QueuedMatch, error) {
		return s.UpdateEntry(ctx, alex, entry, store.EntryEdit{Title: "Renamed", Type: typ})
	}
	refused := func(t *testing.T, entry int64, typ, msg string) {
		t.Helper()
		var v *store.ValidationError
		if _, err := retype(entry, typ); !errors.As(err, &v) || v.Field != "type" || v.Msg != msg {
			t.Errorf("to %s: %v, want %s", typ, err, msg)
		}
	}
	typeOf := func(entry int64) string {
		return must[store.Entry](t)(s.Entry(ctx, alex, entry)).Work.Type
	}

	t.Run("a match in review is searched again", func(t *testing.T) {
		m := imported["Iron Garden"]
		check(t, s.SetMatchReview(ctx, alex, m.ID, []store.MatchCandidate{{Source: "tmdb", ID: "1", Title: "Iron Garden", Score: 0.8}}, ""))
		to := "comic"
		q := must[*store.QueuedMatch](t)(retype(m.EntryID, to))
		if q == nil || q.ID != m.ID {
			t.Fatalf("requeued %+v, want match %d", q, m.ID)
		}
		got := must[store.Match](t)(s.Match(ctx, alex, m.ID))
		if got.Status != store.MatchPending || len(got.Candidates) != 0 || got.Type != to {
			t.Errorf("after the change: %+v", got)
		}
	})

	t.Run("a match kept custom stays kept", func(t *testing.T) {
		m := imported["Northbound"]
		check(t, s.KeepCustom(ctx, alex, m.ID))
		if q := must[*store.QueuedMatch](t)(retype(m.EntryID, "other")); q != nil {
			t.Errorf("requeued %+v", q)
		}
		if got := must[store.Match](t)(s.Match(ctx, alex, m.ID)); got.Status != store.MatchKeptCustom {
			t.Errorf("status %s", got.Status)
		}
	})

	t.Run("a provider work keeps its type", func(t *testing.T) {
		added := must[store.Added](t)(s.AddFromCatalog(ctx, alex, store.CatalogWork{Type: "movie", Title: "Shared", Source: "tmdb",
			ExternalIDs: map[string]any{"tmdb": 99}}, false))
		must[*store.QueuedMatch](t)(retype(added.EntryID, "show"))
		if got := typeOf(added.EntryID); got != "movie" {
			t.Errorf("type %s", got)
		}
	})

	t.Run("backlog and rankings", func(t *testing.T) {
		ranked := must[int64](t)(s.AddEntry(ctx, alex, store.NewEntry{Type: "movie", Title: "Ranked"}))
		must[int64](t)(s.AddPass(ctx, alex, ranked, store.PassInput{Status: "done", Finished: "2024"}))
		check(t, s.AddToRanking(ctx, alex, 2024, "movie", ranked))
		must[*store.QueuedMatch](t)(retype(ranked, "show"))
		var ranks int
		check(t, s.DB.QueryRow(`SELECT count(*) FROM year_ranks WHERE entry_id = ?`, ranked).Scan(&ranks))
		if ranks != 0 {
			t.Errorf("still ranked")
		}

		first := must[int64](t)(s.AddEntry(ctx, alex, store.NewEntry{Type: "movie", Title: "First", Backlog: true}))
		must[int64](t)(s.AddEntry(ctx, alex, store.NewEntry{Type: "show", Title: "Later", Backlog: true}))
		must[*store.QueuedMatch](t)(retype(first, "show"))
		var last int64
		check(t, s.DB.QueryRow(`SELECT id FROM library_entries WHERE user_id = ? AND in_backlog = 1 AND deleted_at IS NULL
			ORDER BY backlog_rank DESC LIMIT 1`, alex).Scan(&last))
		if last != first {
			t.Errorf("not at the bottom of the backlog")
		}
	})

	t.Run("only a game is owned on stores", func(t *testing.T) {
		game := must[int64](t)(s.AddEntry(ctx, alex, store.NewEntry{Type: "game", Title: "Owned"}))
		check(t, s.SetOwned(ctx, alex, game, store.OwnedEdit{Add: []string{"gog"}}))
		must[*store.QueuedMatch](t)(retype(game, "game"))
		if got := must[[]store.Owned](t)(s.OwnedOn(ctx, alex, game)); len(got) != 1 {
			t.Errorf("still a game, owned %+v", got)
		}
		must[*store.QueuedMatch](t)(retype(game, "book"))
		if got := must[[]store.Owned](t)(s.OwnedOn(ctx, alex, game)); len(got) != 0 {
			t.Errorf("a book, owned %+v", got)
		}
		must[*store.QueuedMatch](t)(retype(game, "game"))
	})

	t.Run("refused when the new type would hide data", func(t *testing.T) {
		show := must[int64](t)(s.AddEntry(ctx, alex, store.NewEntry{Type: "show", Title: "Seasons", Seasons: 2}))
		seasons := must[store.Entry](t)(s.Entry(ctx, alex, show)).Seasons
		pass := must[int64](t)(s.AddPass(ctx, alex, show, store.PassInput{Status: "done", SeasonID: seasons[0].ID}))
		refused(t, show, "movie", "error.type_seasons")
		check(t, s.TrashPass(ctx, alex, pass))
		must[*store.QueuedMatch](t)(retype(show, "movie"))
		if got := must[store.Entry](t)(s.Entry(ctx, alex, show)); got.Work.Type != "movie" || len(got.Seasons) != 0 {
			t.Errorf("empty seasons stayed: %+v", got)
		}

		game := must[int64](t)(s.AddEntry(ctx, alex, store.NewEntry{Type: "game", Title: "Hours"}))
		must[int64](t)(s.AddPass(ctx, alex, game, store.PassInput{Status: "done", Hours: 12}))
		refused(t, game, "book", "error.type_passes")

		board := must[int64](t)(s.AddEntry(ctx, alex, store.NewEntry{Type: "board_game", Title: "Plays"}))
		must[int64](t)(s.AddPlay(ctx, alex, board, store.PlayInput{Outcome: "coop_win"}))
		refused(t, board, "game", "error.type_plays")

		film := must[int64](t)(s.AddEntry(ctx, alex, store.NewEntry{Type: "movie", Title: "Pass"}))
		must[int64](t)(s.AddPass(ctx, alex, film, store.PassInput{Status: "done", Format: "cinema"}))
		refused(t, film, "board_game", "error.type_passes")
		refused(t, film, "game", "error.type_passes")
		must[*store.QueuedMatch](t)(retype(film, "show"))
		if got := typeOf(film); got != "show" {
			t.Errorf("movie to show: %s", got)
		}
	})
}

func TestAcceptMatchTitles(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	ms := importedMatches(t, s, alex)

	// In place.
	nb := ms["Northbound"]
	must[store.AcceptResult](t)(s.AcceptMatch(ctx, alex, nb.ID, store.CatalogWork{
		Type: "movie", Title: "Northbound", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 101},
		Metadata: []byte(`{"id":101}`), Titles: map[string]string{"ca": "Rumb al Nord"},
	}, "auto", 1))
	if v := workTitles(t, s, nb.WorkID); v.String != `{"ca":"Rumb al Nord"}` {
		t.Errorf("converted work's titles %v", v)
	}
	if e := must[store.Entry](t)(s.Entry(i18n.WithLang(ctx, "ca"), alex, nb.EntryID)); e.Work.Shown() != "Rumb al Nord" {
		t.Errorf("Catalan title %q", e.Work.Shown())
	}

	// Merged into a work another user added before titles were fetched.
	robin := user(t, s, "robin@example.com")
	existing := must[store.Added](t)(s.AddFromCatalog(ctx, robin, store.CatalogWork{
		Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201},
	}, false))
	pm := ms["Paper Moons"]
	res := must[store.AcceptResult](t)(s.AcceptMatch(ctx, alex, pm.ID, store.CatalogWork{
		Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201},
		Titles: map[string]string{"ca": "Llunes de Paper"},
	}, "user", 1))
	if !res.Merged || res.WorkID != existing.WorkID {
		t.Fatalf("not merged: %+v", res)
	}
	if v := workTitles(t, s, existing.WorkID); v.String != `{"ca":"Llunes de Paper"}` {
		t.Errorf("merged work's titles %v", v)
	}
}

// worksChanges returns the works rows in a user's history of an entry, as
// "op title-before→title-after".
func worksChanges(t *testing.T, s *store.Store, userID, entryID int64) []string {
	t.Helper()
	var out []string
	for _, c := range must[[]store.Change](t)(s.History(t.Context(), userID, entryID)) {
		if c.Table != "works" {
			continue
		}
		d := c.Op
		for _, f := range c.Fields {
			if f.Field == "title" {
				d += " " + f.Before + "→" + f.After
			}
		}
		out = append(out, d)
	}
	return out
}

func TestHistoryOfSharedWork(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex := user(t, s, "alex@example.com")
	robin := user(t, s, "robin@example.com")

	// Alex's imported custom work, renamed, then matched in place: it is
	// now the catalog's TMDB 101.
	nb := importedMatches(t, s, alex)["Northbound"]
	must[*store.QueuedMatch](t)(s.UpdateEntry(ctx, alex, nb.EntryID, store.EntryEdit{Title: "Northbound, watched with Sam"}))
	must[store.AcceptResult](t)(s.AcceptMatch(ctx, alex, nb.ID, store.CatalogWork{
		Type: "movie", Title: "Northbound", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 101},
	}, "auto", 1))
	r := must[store.Added](t)(s.AddFromCatalog(ctx, robin, store.CatalogWork{
		Type: "movie", Title: "Northbound", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 101},
	}, false))
	if r.WorkID != nb.WorkID {
		t.Fatalf("robin's work %d, alex's %d", r.WorkID, nb.WorkID)
	}
	if got := worksChanges(t, s, robin, r.EntryID); len(got) > 0 {
		t.Errorf("robin sees alex's changes to the work: %q", got)
	}
	if got := worksChanges(t, s, alex, nb.EntryID); !slices.Contains(got, "update Northbound→Northbound, watched with Sam") {
		t.Errorf("alex's own history of the work: %q", got)
	}

	// A provider work: its changes show from when the entry got it.
	pm := must[store.Added](t)(s.AddFromCatalog(ctx, robin, store.CatalogWork{
		Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201},
	}, false))
	refresh := func(title string) {
		t.Helper()
		check(t, shared(s).RefreshWork(ctx, pm.WorkID, store.CatalogWork{Type: "show", Title: title, Source: "tmdb",
			ExternalIDs: map[string]any{"tmdb": 201}}))
	}
	refresh("Paper Moons (US)")
	a := must[store.Added](t)(s.AddFromCatalog(ctx, alex, store.CatalogWork{
		Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201},
	}, false))
	refresh("Paper Moons")
	if got, want := worksChanges(t, s, alex, a.EntryID), []string{"update Paper Moons (US)→Paper Moons"}; !slices.Equal(got, want) {
		t.Errorf("alex sees %q, want %q", got, want)
	}
	if got := worksChanges(t, s, robin, pm.EntryID); len(got) != 2 {
		t.Errorf("robin sees %q, want both refreshes", got)
	}
}

func TestKeepApartGoesToReview(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	alex, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	lowTide := store.CatalogWork{Type: "movie", Title: "Low Tide", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 301}}
	sea := store.CatalogWork{Type: "movie", Title: "Open Sea", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 302}}
	must[store.Added](t)(s.AddFromCatalog(ctx, alex, lowTide, false))
	must[store.Added](t)(s.AddFromCatalog(ctx, robin, sea, false))
	for _, title := range []string{"Low Tide (2020)", "Open Sea (2021)"} {
		must[int64](t)(s.AddToMatch(ctx, alex, store.NewEntry{Type: "movie", Title: title}, store.ImportHints{KeepApart: true}))
	}
	q := must[[]store.QueuedMatch](t)(s.PendingMatches(ctx, alex))
	if len(q) != 2 {
		t.Fatalf("pending %+v", q)
	}

	// Into a work only another user has: no entry of Alex's merges, so taken.
	if res, err := s.AcceptMatch(ctx, alex, q[1].ID, sea, "auto", 1); err != nil || !res.Merged {
		t.Errorf("accept into another's work: %+v, %v", res, err)
	}
	// Into Alex's own entry: not automatically; the user may.
	if _, err := s.AcceptMatch(ctx, alex, q[0].ID, lowTide, "auto", 1); !errors.Is(err, store.ErrWouldMerge) {
		t.Errorf("auto accept merging an entry: %v", err)
	}
	if res, err := s.AcceptMatch(ctx, alex, q[0].ID, lowTide, "user", 1); err != nil || !res.Merged {
		t.Errorf("user's accept: %+v, %v", res, err)
	}
}
