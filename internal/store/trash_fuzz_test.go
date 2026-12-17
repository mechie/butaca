package store

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
)

// FuzzSeasonsTrashUndo runs a sequence of taps on one user's custom
// show (passes and recommenders added, trashed and restored, seasons
// added and removed, toasts and history rows undone, the show trashed
// and restored, Fix match onto provider shows, some undone and made
// again on the spot) next to another user's copy of the provider show.
// Each tap succeeds or is refused, a refusal writing nothing; after each
// the library holds (checkLibrary), no season the provider sent is still
// custom, and the other user's passes and history are as they were.
//
// seasons: the show's seasons (mod 4), 4 a provider show. Each byte of
// ops is a tap: its low 3 bits pick it, the rest its argument.
func FuzzSeasonsTrashUndo(f *testing.F) {
	// Passes and a recommender added, trashed and restored on a custom
	// show, a season removed, a Fix match and toasts undone.
	f.Add(byte(1), []byte{0 | 1<<3, 3, 0 | 2<<3, 1 | 1<<3, 7 | 1<<3, 2 | 1<<3, 5, 3 | 2<<3, 3 | 4<<3, 3 | 10<<3, 3 | 6<<3, 6})
	// A trashed pass on a season removed, then a Fix match onto a show
	// with that season, undone and made again on the spot.
	f.Add(byte(4+1), []byte{3, 0 | 2<<3, 1, 4, 7 | 8<<3, 2})
	// A season Alex added to a provider show, then sent by the provider.
	f.Add(byte(4+1), []byte{3, 0 | 2<<3, 3 | 8<<3})
	// A custom show fixed onto a provider one, which has no Undo.
	f.Add(byte(0), []byte{7 | 6<<3, 0, 0})
	f.Fuzz(func(t *testing.T, seasons byte, ops []byte) {
		if len(ops) > 24 {
			ops = ops[:24]
		}
		ctx := t.Context()
		s := newStore(t)
		alex, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
		// Show n, as the provider sends it with m seasons.
		showOf := func(n, m int) CatalogWork {
			w := CatalogWork{Type: "show", Title: fmt.Sprint("Harbour Lights ", n), Source: "tmdb", ExternalIDs: map[string]any{"tmdb": n},
				Metadata: []byte(fmt.Sprintf(`{"genres": [{"id": %d}]}`, 16+2*(n%2)))}
			for i := range m {
				w.Seasons = append(w.Seasons, CatalogSeason{Number: i + 1, Title: fmt.Sprint("Season ", i+1),
					ExternalIDs: map[string]any{"tmdb": 10*n + i}})
			}
			return w
		}
		sent := map[int]int{} // the seasons the provider sent of each show
		send := func(n, m int) CatalogWork {
			sent[n] = max(sent[n], m)
			return showOf(n, m)
		}
		show := func(n int) CatalogWork { return send(n, n) }
		// Robin has the two-season provider show, a pass on each season.
		rob := must[Added](t)(s.AddFromCatalog(ctx, robin, show(2), false))
		for i, id := range rob.Seasons {
			must[int64](t)(s.AddPass(ctx, robin, rob.EntryID, PassInput{SeasonID: id, Status: "done", Started: fuzzy.Date(fmt.Sprint(2001 + i))}))
		}
		// Alex's show (below) may be Robin's: then Robin also has a pass
		// in the Trash on a season Alex adds, which Alex may remove.
		robins := passesOf(t, s, robin)
		robinsLog := func() (n int) {
			check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM change_log WHERE user_id = ?`, robin).Scan(&n))
			return n
		}

		// Alex's show: a custom one, or a provider one (0-3 seasons; 2:
		// Robin's).
		var entry int64
		if seasons&4 != 0 {
			entry = must[Added](t)(s.AddFromCatalog(ctx, alex, show(int(seasons%4)), false)).EntryID
			if seasons%4 == 2 {
				check(t, s.AddSeason(ctx, alex, entry))
				var s3 int64
				check(t, s.DB.QueryRowContext(ctx, `SELECT id FROM works WHERE parent_id = ? AND sort_index = 3`, rob.WorkID).Scan(&s3))
				p := must[int64](t)(s.AddPass(ctx, robin, rob.EntryID, PassInput{SeasonID: s3, Status: "dropped"}))
				check(t, s.TrashPass(ctx, robin, p))
			}
		} else {
			entry = must[int64](t)(s.AddEntry(ctx, alex, NewEntry{Type: "show", Title: "Harbour Lights", Seasons: int(seasons % 4)}))
		}
		type toast struct{ entry, from, to int64 }
		var toasts []toast
		last := func(e int64) int64 { return must[int64](t)(s.LastChange(ctx, alex, e)) }
		ids := func(q string, args ...any) []int64 {
			rows, err := s.DB.QueryContext(ctx, q, args...)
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
		pick := func(xs []int64, arg int) int64 {
			if len(xs) == 0 {
				return 0
			}
			return xs[arg%len(xs)]
		}
		robinLogged := robinsLog()
		for step, op := range ops {
			arg := int(op >> 3)
			seasonIDs := ids(`SELECT w.id FROM works w JOIN library_entries e ON e.work_id = w.parent_id
				WHERE e.id = ? AND w.deleted_at IS NULL ORDER BY w.sort_index`, entry)
			passes := func(trashed bool) []int64 {
				return ids(`SELECT id FROM passes WHERE entry_id = ? AND (deleted_at IS NOT NULL) = ? ORDER BY id`, entry, trashed)
			}
			before := last(entry)
			var err error
			what := ""
			written := counts(t, s)
			sentBefore := maps.Clone(sent)
			single := op&7 != 3 || arg&1 == 0 // a refused tap writes nothing
			custom := false

			switch op & 7 {
			case 0:
				in := PassInput{Status: "done", Started: fuzzy.Date(fmt.Sprint(2010 + step))}
				if arg > 0 && len(seasonIDs) > 0 {
					in.SeasonID = seasonIDs[(arg-1)%len(seasonIDs)]
				}
				what = fmt.Sprintf("add pass on season %d", in.SeasonID)
				_, err = s.AddPass(ctx, alex, entry, in)
			case 1:
				p := pick(passes(false), arg)
				what = fmt.Sprintf("trash pass %d", p)
				err = s.TrashPass(ctx, alex, p)
			case 2:
				p := pick(passes(true), arg)
				what = fmt.Sprintf("restore pass %d", p)
				err = s.Restore(ctx, alex, "pass", p)
			case 3:
				recs := func(trashed bool) []int64 {
					return ids(`SELECT id FROM recommendations WHERE entry_id = ? AND (deleted_at IS NOT NULL) = ? ORDER BY id`, entry, trashed)
				}
				switch {
				case arg&1 != 0:
					// Another show, recommended by Sam, for a Fix match
					// to merge into.
					what = fmt.Sprintf("add show of %d seasons", arg>>1%4)
					var a Added
					if a, err = s.AddFromCatalog(ctx, alex, show(arg>>1%4), false); err == nil {
						err = s.AddRecommendation(ctx, alex, a.EntryID, "Sam", "", "the other", fuzzy.Date("2005"))
					}
				case arg>>1%4 == 1:
					// Sam, or a podcast, in either case.
					name, text := []string{"Sam", "sam", "", ""}[arg>>3%4], []string{"", "", "A podcast", "a PODCAST"}[arg>>3%4]
					what = "recommended by " + name + text
					err = s.AddRecommendation(ctx, alex, entry, name, text, fmt.Sprint(step), fuzzy.Date(fmt.Sprint(2000+step)))
				case arg>>1%4 == 2:
					r := pick(recs(false), arg>>3)
					what = fmt.Sprintf("trash recommendation %d", r)
					err = s.TrashRecommendation(ctx, alex, r)
				case arg>>1%4 == 3:
					r := pick(recs(true), arg>>3)
					what = fmt.Sprintf("restore recommendation %d", r)
					err = s.Restore(ctx, alex, "recommendation", r)
				case arg>>3&1 != 0:
					// The provider sends Alex's show again, with a season
					// or two more: one Alex added by hand becomes its.
					var work int64
					var k sql.NullInt64
					check(t, s.DB.QueryRowContext(ctx, `SELECT w.id, w.external_ids ->> '$.tmdb' FROM library_entries e
						JOIN works w ON w.id = e.work_id WHERE e.id = ?`, entry).Scan(&work, &k))
					if !k.Valid {
						continue
					}
					m := sent[int(k.Int64)] + 1 + arg>>4&1
					what = fmt.Sprintf("refresh show %d with %d seasons", k.Int64, m)
					err = (&Shared{DB: s.DB}).RefreshWork(ctx, work, send(int(k.Int64), m))
				default:
					what = "add season"
					err = s.AddSeason(ctx, alex, entry)
				}
			case 4:
				what = "remove last season"
				err = s.RemoveSeason(ctx, alex, entry, pick(seasonIDs, len(seasonIDs)-1))
			case 5:
				if len(toasts) == 0 {
					continue
				}
				x := toasts[len(toasts)-1-arg%len(toasts)]
				what = fmt.Sprintf("undo toast %+v", x)
				err = s.UndoChanges(ctx, alex, x.entry, x.from, x.to)
				if x.entry != entry && err == nil {
					t.Fatalf("step %d (%s): undone on an entry merged away", step, what)
				}
			case 6:
				h := must[[]Change](t)(s.History(ctx, alex, entry))
				var undoable []int64
				for _, c := range h {
					if c.Undoable {
						undoable = append(undoable, c.ID)
					}
				}
				c := pick(undoable, arg)
				what = fmt.Sprintf("undo change %d", c)
				err = s.UndoChange(ctx, alex, entry, c)
			case 7:
				// Fix match onto a provider show of 0-3 seasons (2:
				// Robin's), or the show out of the Trash and back.
				if arg%5 == 4 {
					single = false
					what = "trash and restore the show"
					if err = s.TrashEntry(ctx, alex, entry); err == nil {
						err = s.Restore(ctx, alex, "entry", entry)
					}
					break
				}
				what = fmt.Sprintf("fix match onto %d seasons", arg%5)
				was, passesBefore := entriesOn(t, s, alex), passRows(t, s, entry)
				// A custom show becomes the pick, with no toast to undo.
				check(t, s.DB.QueryRowContext(ctx, `SELECT w.is_custom FROM library_entries e JOIN works w ON w.id = e.work_id
					WHERE e.id = ?`, entry).Scan(&custom))
				var r Rematched
				r, err = s.RematchEntry(ctx, alex, entry, show(arg%5))
				switch {
				case err == nil && r.Merged:
					// The show lives on as the entry it merged into; its
					// toasts stay, to be refused.
					entry = r.EntryID
				case err == nil && !r.Same && !custom && arg/5%2 == 1:
					// Its toast's Undo works straight away, putting every
					// pass back, and the fix made again does the same.
					fixed := passRows(t, s, entry)
					if err := s.UndoChanges(ctx, alex, entry, before+1, last(entry)); err != nil {
						t.Fatalf("step %d (%s): undo: %v", step, what, err)
					}
					if got := entriesOn(t, s, alex); !slices.Equal(got, was) || !slices.Equal(passRows(t, s, entry), passesBefore) {
						t.Fatalf("step %d (%s): undone onto %v, was %v; passes %v, were %v", step, what, got, was,
							passRows(t, s, entry), passesBefore)
					}
					before = last(entry)
					again, err := s.RematchEntry(ctx, alex, entry, show(arg%5))
					if err != nil || again.Same || again.Merged || !slices.Equal(passRows(t, s, entry), fixed) {
						t.Fatalf("step %d (%s): again: %v %+v; passes %v, first %v", step, what, err, again, passRows(t, s, entry), fixed)
					}
				}
			}
			var v *ValidationError
			if err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrSeasonMissing) && !errors.As(err, &v) {
				t.Fatalf("step %d (%s): %v", step, what, err)
			}
			if err != nil {
				sent = sentBefore
			}
			if now := counts(t, s); err != nil && single && now != written {
				t.Fatalf("step %d (%s) refused (%v), yet rows went from %v to %v", step, what, err, written, now)
			}
			if after := last(entry); err == nil && after > before && !custom {
				toasts = append(toasts, toast{entry, before + 1, after})
			}

			checkLibrary(t, s, fmt.Sprintf("step %d (%s)", step, what))
			for k, m := range sent {
				var custom int
				check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM works w JOIN works p ON p.id = w.parent_id
					WHERE w.deleted_at IS NULL AND w.is_custom = 1 AND p.external_ids ->> '$.tmdb' = ? AND w.sort_index <= ?`, k, m).Scan(&custom))
				if custom != 0 {
					t.Fatalf("step %d (%s): %d seasons of show %d the provider sent are custom", step, what, custom, k)
				}
			}
			if got := passesOf(t, s, robin); fmt.Sprint(got) != fmt.Sprint(robins) {
				t.Fatalf("step %d (%s): robin's passes %v, then %v", step, what, robins, got)
			}
			if n := robinsLog(); n != robinLogged {
				t.Fatalf("step %d (%s): robin's history went from %d changes to %d", step, what, robinLogged, n)
			}
		}
	})
}

// libraryChecks are what no change may leave behind, each counted.
var libraryChecks = []struct{ what, query string }{
	{"live passes off their work's live seasons", `SELECT count(*) FROM passes p JOIN library_entries e ON e.id = p.entry_id
		WHERE p.deleted_at IS NULL AND e.merged_into IS NULL AND p.season_work_id IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM works sw WHERE sw.id = p.season_work_id AND sw.parent_id = e.work_id AND sw.deleted_at IS NULL)`},
	{"works a user holds twice", `SELECT count(*) FROM (SELECT 1 FROM library_entries WHERE deleted_at IS NULL
		GROUP BY user_id, work_id HAVING count(*) > 1)`},
	{"passes on entries merged away", `SELECT count(*) FROM passes p JOIN library_entries e ON e.id = p.entry_id WHERE e.merged_into IS NOT NULL`},
	{"ranks on entries merged away", `SELECT count(*) FROM year_ranks r JOIN library_entries e ON e.id = r.entry_id WHERE e.merged_into IS NOT NULL`},
	{"recommenders listed twice", `SELECT count(*) FROM recommendations r JOIN recommendations o ON o.entry_id = r.entry_id
		AND o.id < r.id AND o.deleted_at IS NULL AND (o.person_id = r.person_id OR o.free_text = r.free_text COLLATE NOCASE)
		JOIN library_entries e ON e.id = r.entry_id WHERE r.deleted_at IS NULL AND e.deleted_at IS NULL`},
	{"season numbers held twice", `SELECT count(*) FROM (SELECT 1 FROM works WHERE parent_id IS NOT NULL AND deleted_at IS NULL
		AND sort_index IS NOT NULL GROUP BY parent_id, sort_index HAVING count(*) > 1)`},
	{"matches accepted onto a work merged away", `SELECT count(*) FROM matches m JOIN works w ON w.id = m.into_work_id
		WHERE w.deleted_at IS NOT NULL`},
	{"genre counts out of step", `WITH kept AS (SELECT user_id, type, genre, entries FROM genre_counts WHERE entries > 0),
		fresh AS (SELECT e.user_id, w.type, g.value AS genre, count(DISTINCT e.id) AS entries
			FROM library_entries e JOIN works w ON w.id = e.work_id, json_each(w.genres) g
			WHERE e.deleted_at IS NULL AND g.type = 'text' GROUP BY 1, 2, 3)
		SELECT (SELECT count(*) FROM (SELECT * FROM kept EXCEPT SELECT * FROM fresh))
			+ (SELECT count(*) FROM (SELECT * FROM fresh EXCEPT SELECT * FROM kept))`},
}

// checkLibrary fails, saying when, on an untitled work or anything
// libraryChecks counts.
func checkLibrary(t *testing.T, s *Store, when string) {
	t.Helper()
	untitled(t, s)
	for _, c := range libraryChecks {
		var n int
		check(t, s.DB.QueryRowContext(t.Context(), c.query).Scan(&n))
		if n != 0 {
			t.Fatalf("%s: %d %s", when, n, c.what)
		}
	}
}

// passRows is an entry's passes, the Trash's too: id, season, live.
func passRows(t *testing.T, s *Store, entryID int64) []string {
	t.Helper()
	rows, err := s.DB.QueryContext(t.Context(), `SELECT id || ' ' || coalesce(season_work_id, 0) || ' ' || (deleted_at IS NULL)
		FROM passes WHERE entry_id = ? ORDER BY id`, entryID)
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
