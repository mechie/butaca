package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
)

// FuzzAcceptMerge accepts an imported custom work onto a provider work
// that the user, another user, both or no one has already, with passes
// on any seasons, ranks, recommenders, tags and entries in the Trash: a
// refusal writes nothing; otherwise each user's passes are all still
// there (by season number), the user has a live entry on the work, a
// rank shown before is shown after, the library holds (checkLibrary),
// and the provider sending the show again leaves no season custom.
//
// flags: 1 alex has the target, 2 robin has it, 4 passes on seasons,
// 8 ranks, 16 tags, 32 alex's entry on the target is in the Trash,
// 64 robin's is, 128 the import's last pass is in the Trash. imported:
// its seasons (mod 4), 4 every entry is recommended by Sam (16: the
// import on another date, with another note), 8 its last season has no
// number.
func FuzzAcceptMerge(f *testing.F) {
	f.Add(true, byte(2), "", " ", byte(0b1))
	f.Add(false, byte(4+16), "", "Low Tide", byte(0b0011011))
	f.Add(true, byte(3+4+8+64), "One", "Harbour Lights", byte(0b10001111))
	f.Fuzz(func(t *testing.T, show bool, imported byte, targetSeasons, title string, flags byte) {
		ctx := t.Context()
		s := newStore(t)
		alex, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
		typ := "movie"
		if show {
			typ = "show"
		}
		// Trimmed, as CatalogFrom trims what a provider sends.
		target := CatalogWork{Type: typ, Title: strings.TrimSpace(title), Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 7},
			Metadata: []byte(`{"genres": [{"id": 16}]}`)}
		if show && targetSeasons != "" {
			for i, name := range strings.Split(targetSeasons, ";") {
				if i < 5 {
					target.Seasons = append(target.Seasons, CatalogSeason{Number: i + 1, Title: strings.TrimSpace(name), ExternalIDs: map[string]any{"tmdb": 70 + i}})
				}
			}
		}
		addPasses := func(u, entryID int64, seasonIDs []int64, status string, trashLast bool) {
			var last int64
			for i := range max(len(seasonIDs), 1) {
				in := PassInput{Status: status, Started: fuzzy.Date(fmt.Sprint(2010 + i))}
				if len(seasonIDs) > 0 && flags&4 != 0 {
					in.SeasonID = seasonIDs[i]
				}
				last = must[int64](t)(s.AddPass(ctx, u, entryID, in))
			}
			if flags&8 != 0 {
				check(t, s.AddToRanking(ctx, u, 2010, typ, entryID))
			}
			if trashLast {
				check(t, s.TrashPass(ctx, u, last)) // the rank may then hide
			}
			if flags&16 != 0 {
				check(t, s.AddTag(ctx, u, entryID, "harbour"))
			}
			if imported&4 != 0 {
				// The import's with another date and note if 16.
				date, note := "2009", status
				if status == "done" && imported&16 != 0 {
					date, note = "2008-05", "at the pub"
				}
				check(t, s.AddRecommendation(ctx, u, entryID, "Sam", "", note, fuzzy.Date(date)))
			}
		}
		// The provider work, as each user has it (if titled: one sent
		// untitled can't be added, so the accept is what refuses it).
		has := map[int64]bool{alex: flags&1 != 0, robin: flags&2 != 0}
		trashed := map[int64]bool{alex: flags&32 != 0, robin: flags&64 != 0}
		for _, u := range []int64{alex, robin} {
			if !has[u] || strings.TrimSpace(title) == "" {
				continue
			}
			a := must[Added](t)(s.AddFromCatalog(ctx, u, target, false))
			addPasses(u, a.EntryID, a.Seasons, "paused", false)
			if trashed[u] {
				check(t, s.TrashEntry(ctx, u, a.EntryID))
			}
		}
		n := 0
		if show {
			n = int(imported % 4)
		}
		entryID := must[int64](t)(s.AddToMatch(ctx, alex, NewEntry{Type: typ, Title: "Imported", Seasons: n}, ImportHints{Key: "k"}))
		var seasonIDs []int64
		rows, err := s.DB.QueryContext(ctx, `SELECT w.id FROM works w JOIN library_entries e ON e.work_id = w.parent_id
			WHERE e.id = ? ORDER BY w.sort_index`, entryID)
		check(t, err)
		for rows.Next() {
			var id int64
			check(t, rows.Scan(&id))
			seasonIDs = append(seasonIDs, id)
		}
		check(t, rows.Err())
		rows.Close()
		if imported&8 != 0 && len(seasonIDs) > 0 {
			// A season with no number, as an edited export can leave.
			_, err := s.DB.ExecContext(ctx, `UPDATE works SET sort_index = NULL WHERE id = ?`, seasonIDs[len(seasonIDs)-1])
			check(t, err)
		}
		addPasses(alex, entryID, seasonIDs, "done", flags&128 != 0)
		q := must[[]QueuedMatch](t)(s.PendingMatches(ctx, alex))
		if len(q) != 1 {
			t.Fatalf("queued %+v", q)
		}

		before := map[int64][]string{alex: passesOf(t, s, alex), robin: passesOf(t, s, robin)}
		ranked := len(must[map[int64]int](t)(s.YearRanks(ctx, alex, 2010)))
		rowsBefore := counts(t, s)

		res, err := s.AcceptMatch(ctx, alex, q[0].ID, target, "user", 1)
		if err != nil {
			if !errors.Is(err, ErrIncomplete) && !errors.Is(err, ErrSeasonMissing) {
				t.Fatalf("accept onto %+v: %v", target, err)
			}
			if after := counts(t, s); after != rowsBefore {
				t.Fatalf("refused (%v), yet rows went from %v to %v", err, rowsBefore, after)
			}
			return
		}
		checkLibrary(t, s, fmt.Sprintf("accept onto %+v", res))
		for _, u := range []int64{alex, robin} {
			after := passesOf(t, s, u)
			if u == alex && imported&8 != 0 {
				// The season with no number takes the next one free.
				before[u], after = unseasoned(before[u]), unseasoned(after)
			}
			if !slices.Equal(before[u], after) {
				t.Fatalf("user %d's passes %v, then %v (%+v)", u, before[u], after, res)
			}
		}
		if e := must[Entry](t)(s.Entry(ctx, alex, res.EntryID)); e.Work.ID != res.WorkID {
			t.Fatalf("alex's entry is on work %d: %+v", e.Work.ID, res)
		}
		if after := len(must[map[int64]int](t)(s.YearRanks(ctx, alex, 2010))); after < min(ranked, 1) {
			t.Fatalf("%d ranked, then %d: %+v", ranked, after, res)
		}
		if show && imported&64 != 0 {
			// The provider sends the show again with every season the
			// import had and one more: none of them stays custom, and
			// every pass stays where it was.
			sent := target
			sent.Seasons = nil
			for i := range max(len(target.Seasons), n) + 1 {
				sent.Seasons = append(sent.Seasons, CatalogSeason{Number: i + 1, Title: fmt.Sprint("Season ", i+1), ExternalIDs: map[string]any{"tmdb": 70 + i}})
			}
			was := map[int64][]string{alex: passesOf(t, s, alex), robin: passesOf(t, s, robin)}
			check(t, (&Shared{DB: s.DB}).RefreshWork(ctx, res.WorkID, sent))
			for _, u := range []int64{alex, robin} {
				if after := passesOf(t, s, u); !slices.Equal(was[u], after) {
					t.Fatalf("refreshed: user %d's passes %v, then %v", u, was[u], after)
				}
			}
			var custom int
			check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM works WHERE parent_id = ? AND deleted_at IS NULL
				AND is_custom = 1 AND sort_index <= ?`, res.WorkID, len(sent.Seasons)).Scan(&custom))
			if custom != 0 {
				t.Fatalf("refreshed: %d seasons still custom", custom)
			}
			checkLibrary(t, s, "refreshed")
		}
	})
}

// unseasoned is passes without their season numbers, sorted.
func unseasoned(passes []string) []string {
	out := make([]string, len(passes))
	for i, p := range passes {
		out[i] = p[:strings.LastIndex(p, " S")]
	}
	slices.Sort(out)
	return out
}
