package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
)

// Fixing the match of any entry, show or film, onto any work: the fix
// is refused and writes nothing, or the user's passes all move with the
// entry, the library holds (checkLibrary), the user's open matches for
// the old work are decided, and another user's entry and matches on
// the old work stay as they were.
func FuzzRematch(f *testing.F) {
	f.Add(false, byte(0), "", " \t", byte(0), byte(0))
	// Undone, with a trashed pass on a season the new work lacks.
	f.Add(true, byte(3), "One;Two", "Harbour Lights", byte(8), byte(0b10100))
	// Onto a show the user has: ranks and open matches.
	f.Add(true, byte(3), "One;Two", "Harbour Lights", byte(2), byte(0b111101))
	f.Fuzz(func(t *testing.T, show bool, oldSeasons byte, newSeasons, title string, target, flags byte) {
		ctx := t.Context()
		s := newStore(t)
		alex, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
		typ := "movie"
		if show {
			typ = "show"
		}
		seasons := func(names ...string) []CatalogSeason {
			var out []CatalogSeason
			for i, n := range names {
				if i < 5 {
					out = append(out, CatalogSeason{Number: i + 1, Title: strings.TrimSpace(n), ExternalIDs: map[string]any{"tmdb": 100*(i+1) + len(names)}})
				}
			}
			return out
		}
		old := CatalogWork{Type: typ, Title: "Old", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 1}, Metadata: []byte(`{"genres": [{"id": 18}]}`)}
		if show {
			for i := range int(oldSeasons % 5) {
				old.Seasons = append(old.Seasons, CatalogSeason{Number: i + 1, Title: fmt.Sprint("Old ", i+1),
					ExternalIDs: map[string]any{"tmdb": 10 + i}})
			}
		}
		// The work to move onto: a new one, the old one again, or one
		// the user already has.
		// Trimmed, as CatalogFrom trims what a provider sends.
		w := CatalogWork{Type: typ, Title: strings.TrimSpace(title), Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 2},
			Metadata: []byte(`{"genres": [{"id": 16}, {"id": 18}]}`)}
		if show && newSeasons != "" {
			w.Seasons = seasons(strings.Split(newSeasons, ";")...)
		}
		switch target % 3 {
		case 1:
			w.ExternalIDs = map[string]any{"tmdb": 1}
		case 2:
			w.ExternalIDs = map[string]any{"tmdb": 3}
		}
		a := must[Added](t)(s.AddFromCatalog(ctx, alex, old, false))
		addPasses := func(u, entryID int64, seasonIDs []int64, status string) {
			var last int64
			for i := range max(len(seasonIDs), 1) {
				in := PassInput{Status: status, Started: fuzzy.Date(fmt.Sprint(2010 + i))}
				if len(seasonIDs) > 0 && flags&4 != 0 {
					in.SeasonID = seasonIDs[i]
				}
				last = must[int64](t)(s.AddPass(ctx, u, entryID, in))
			}
			if flags&16 != 0 {
				check(t, s.TrashPass(ctx, u, last)) // on the last season, which the new work may lack
			}
			if flags&8 != 0 {
				_, err := s.DB.ExecContext(ctx, `INSERT INTO year_ranks (user_id, year, entry_id, rank) VALUES (?, 2010, ?, 'm')`, u, entryID)
				check(t, err)
			}
		}
		addPasses(alex, a.EntryID, a.Seasons, "done")
		if flags&1 != 0 {
			// Alex has the work to move onto already.
			has := w
			has.Title, has.Seasons = "Has", seasons("A", "B", "C")
			if has.Type == "movie" {
				has.Seasons = nil
			}
			if target%3 != 1 {
				h := must[Added](t)(s.AddFromCatalog(ctx, alex, has, false))
				addPasses(alex, h.EntryID, h.Seasons, "paused")
			}
		}
		if flags&2 != 0 {
			r := must[Added](t)(s.AddFromCatalog(ctx, robin, old, false))
			addPasses(robin, r.EntryID, r.Seasons, "dropped")
		}
		if flags&32 != 0 {
			// Open matches on the old work, as an anime moving off TMDB
			// leaves them.
			for i, u := range []int64{alex, robin} {
				_, err := s.DB.ExecContext(ctx, `INSERT INTO matches (user_id, work_id, hints, status) VALUES (?, ?, '{"from_tmdb": true}', ?)`,
					u, a.WorkID, []string{MatchPending, MatchReview, MatchFailed, MatchAccepted}[(int(flags>>6)+i)%4])
				check(t, err)
			}
		}
		alexBefore, robinBefore := passesOf(t, s, alex), passesOf(t, s, robin)
		robinMatches := matchesOf(t, s, robin)
		robinOn := entriesOn(t, s, robin)
		rows := counts(t, s)
		exact := exactPasses(t, s, alex)
		last := must[int64](t)(s.LastChange(ctx, alex, a.EntryID))

		res, err := s.RematchEntry(ctx, alex, a.EntryID, w)
		if err != nil {
			if !errors.Is(err, ErrSeasonMissing) && !errors.Is(err, ErrIncomplete) {
				t.Fatalf("rematch onto %+v: %v", w, err)
			}
			if after := counts(t, s); after != rows {
				t.Fatalf("refused (%v), yet rows went from %v to %v", err, rows, after)
			}
			return
		}
		checkLibrary(t, s, fmt.Sprintf("rematch onto %+v", res))
		if after := passesOf(t, s, alex); !slices.Equal(alexBefore, after) {
			t.Fatalf("alex's passes %v, then %v (%+v)", alexBefore, after, res)
		}
		if after := passesOf(t, s, robin); !slices.Equal(robinBefore, after) || !slices.Equal(robinOn, entriesOn(t, s, robin)) {
			t.Fatalf("robin's passes %v, then %v", robinBefore, after)
		}
		if e := must[Entry](t)(s.Entry(ctx, alex, res.EntryID)); e.Work.ID != res.WorkID {
			t.Fatalf("alex's entry is on work %d: %+v", e.Work.ID, res)
		}
		// Alex's pick decided their open match; robin's stays.
		var open int
		check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM matches m WHERE m.user_id = ? AND m.status IN ('pending', 'review', 'failed')
			AND NOT EXISTS (SELECT 1 FROM library_entries e WHERE e.user_id = m.user_id AND e.work_id = m.work_id AND e.deleted_at IS NULL)`,
			alex).Scan(&open))
		if open != 0 || !slices.Equal(robinMatches, matchesOf(t, s, robin)) {
			t.Fatalf("%d open matches for a work alex left; robin's %v, then %v", open, robinMatches, matchesOf(t, s, robin))
		}
		// A rank on an entry merged away moved with it, or gave way to
		// the one the entry it merged into had.
		if flags&8 != 0 && len(must[map[int64]int](t)(s.YearRanks(ctx, alex, 2010))) == 0 && len(passesOf(t, s, alex)) > 0 {
			t.Fatalf("alex's ranks are gone: %+v", res)
		}
		// Undone (a move, not a merge), every pass is back where it was,
		// trashed ones too, and the entry on its old work.
		if target&8 != 0 && !res.Merged && !res.Same {
			check(t, s.UndoChanges(ctx, alex, a.EntryID, last+1, must[int64](t)(s.LastChange(ctx, alex, a.EntryID))))
			if got := exactPasses(t, s, alex); !slices.Equal(got, exact) {
				t.Fatalf("after Undo, passes %v, were %v", got, exact)
			}
			if e := must[Entry](t)(s.Entry(ctx, alex, a.EntryID)); e.Work.ID != a.WorkID {
				t.Fatalf("after Undo, the entry is on work %d, not %d", e.Work.ID, a.WorkID)
			}
		}
	})
}

// exactPasses is a user's passes, trashed ones too, by ID, entry and
// season work.
func exactPasses(t *testing.T, s *Store, userID int64) []string {
	t.Helper()
	return must[[]string](t)(queryList(t.Context(), s.DB, func(r scanner) (string, error) {
		var p string
		return p, r.Scan(&p)
	}, `SELECT p.id || ' ' || p.entry_id || ' ' || coalesce(p.season_work_id, '-') || ' ' || (p.deleted_at IS NULL)
		FROM passes p JOIN library_entries e ON e.id = p.entry_id WHERE e.user_id = ? ORDER BY p.id`, userID))
}

// matchesOf is a user's matches, by work, status and target.
func matchesOf(t *testing.T, s *Store, userID int64) []string {
	t.Helper()
	return must[[]string](t)(queryList(t.Context(), s.DB, func(r scanner) (string, error) {
		var m string
		return m, r.Scan(&m)
	}, `SELECT work_id || ' ' || status || ' ' || coalesce(into_work_id, '') FROM matches WHERE user_id = ? ORDER BY id`, userID))
}

// passesOf is a user's live passes, by status, start and season number,
// sorted.
func passesOf(t *testing.T, s *Store, userID int64) []string {
	t.Helper()
	rows, err := s.DB.QueryContext(t.Context(), `SELECT p.status || ' ' || coalesce(p.started, '') || ' S' || coalesce(sw.sort_index, 0)
		FROM passes p JOIN library_entries e ON e.id = p.entry_id LEFT JOIN works sw ON sw.id = p.season_work_id
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND p.deleted_at IS NULL ORDER BY 1`, userID)
	check(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		check(t, rows.Scan(&p))
		out = append(out, p)
	}
	check(t, rows.Err())
	return out
}

// entriesOn is the works a user's live entries are on, sorted.
func entriesOn(t *testing.T, s *Store, userID int64) []int64 {
	t.Helper()
	rows, err := s.DB.QueryContext(t.Context(), `SELECT work_id FROM library_entries WHERE user_id = ? AND deleted_at IS NULL ORDER BY 1`, userID)
	check(t, err)
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		check(t, rows.Scan(&id))
		out = append(out, id)
	}
	check(t, rows.Err())
	return out
}
