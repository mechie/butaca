package match

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
	al "github.com/mechie/butaca/internal/provider/anilist/anilisttest"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/store/storetest"
)

// An imported anime show or film, against any AniList chain: its match
// ends accepted or in review, no email address is searched for, and
// whatever is accepted, the user's passes are all still there, with the
// statuses they had, each on a season of the chain.
func FuzzMatchAnime(f *testing.F) {
	f.Add(true, "Star Garden", "|", "Star Garden/Hoshi no Niwa|Star Garden Season 2/Hoshi no Niwa 2", []byte{0, 0})
	f.Add(false, "Paper Sky", "", "Paper Sky/Kami no Sora", []byte{1})
	f.Add(true, "Star Garden", "Season 1|Season 2|Final Season", "Star Garden/Hoshi no Niwa|Star Garden Season 2/|/Hoshi no Niwa 3", []byte{0, 0, 1, 0})
	f.Add(false, "Paper Sky (for a@b.co)", "", "Paper Sky/Kami no Sora|Paper Sky 2/", []byte{1, 1})
	f.Add(true, "", "||||", "|||", []byte{2, 2, 2})
	f.Add(true, "Moon Tales", "Moon Tales|Moon Tales", "Moon Tales/|Moon Tales/|Moon Tales/", []byte{0, 3, 0})
	// English titles of spaces alone, then no title at all.
	f.Add(true, "Hoshi no Umi", "", " /Hoshi no Umi", []byte{0})
	f.Add(true, "Hoshi no Umi 2", "", " / |Hoshi no Umi 2/", []byte{0, 0})
	f.Add(true, "Star Garden", "", "Star Garden/Hoshi no Niwa|/", []byte{0, 1})
	f.Fuzz(func(t *testing.T, show bool, title, seasons, chain string, formats []byte) {
		typ := "movie"
		if show {
			typ = "show"
		}
		w := storetest.ImportedWork{NewEntry: store.NewEntry{Type: typ, Title: title},
			Hints: store.ImportHints{Key: typ + ":fuzz", Anime: true, SeasonTitles: map[int]string{}}}
		if show {
			for i, st := range strings.Split(seasons, "|") {
				if i >= 5 {
					break
				}
				if st != "" {
					w.Hints.SeasonTitles[i+1] = st
				}
				w.Passes = append(w.Passes, pass(i+1, []string{"done", "paused", "dropped"}[i%3], fmt.Sprint(2015+i)))
				w.Seasons = i + 1
			}
		} else {
			w.Passes = []storetest.ImportedPass{pass(0, "done", "2021")}
		}
		if strings.TrimSpace(title) == "" {
			return // an import never makes a work with no title
		}
		s := newAnimeSetup(t, w)
		// A chain: each entry the next one's prequel.
		var entries []anilist.Entry
		names := strings.Split(chain, "|")
		for i, n := range names {
			if i >= 6 {
				break
			}
			en, ro, _ := strings.Cut(n, "/")
			format := []string{"TV", "MOVIE", "ONA", "SPECIAL"}[0]
			if i < len(formats) {
				format = []string{"TV", "MOVIE", "ONA", "SPECIAL"}[formats[i]%4]
			}
			var edges []anilist.Edge
			if i > 0 {
				edges = append(edges, al.Prequel(int64(9000+i-1)))
			}
			if i+1 < min(len(names), 6) {
				edges = append(edges, al.Sequel(int64(9000+i+1)))
			}
			entries = append(entries, al.Entry(int64(9000+i), format, en, ro, fmt.Sprintf("%d-04-01", 2015+i), edges...))
		}
		s.al = al.New(entries...)
		s.m.Sources = []provider.Source{s.tmdb, s.al}
		before := livePasses(t, s.store, s.user)
		if _, err := s.m.QueueAll(t.Context(), s.user); err != nil {
			t.Fatal(err)
		}
		s.runAll(t)
		for _, b := range s.al.Batches {
			for _, q := range b {
				if provider.HasEmail(q.Text) {
					t.Fatalf("searched for %q", q.Text)
				}
			}
		}
		mt, ok := s.byTitle(t)[typ+":fuzz"]
		if !ok || mt.Status != store.MatchAccepted && mt.Status != store.MatchReview {
			t.Fatalf("match %+v", mt)
		}
		if mt.Status == store.MatchAccepted && show {
			// Every pass is on a live season of the chain.
			var off int
			if err := s.store.DB.QueryRowContext(t.Context(), `SELECT count(*) FROM passes p
				JOIN library_entries e ON e.id = p.entry_id AND e.work_id = ?
				LEFT JOIN works sw ON sw.id = p.season_work_id AND sw.parent_id = e.work_id AND sw.deleted_at IS NULL
				WHERE e.user_id = ? AND e.deleted_at IS NULL AND p.deleted_at IS NULL
				AND coalesce(sw.external_ids ->> '$.anilist', 0) = 0`, mt.WorkID, s.user).Scan(&off); err != nil || off > 0 {
				_, passes := s.seasonsOf(t, mt.WorkID)
				t.Fatalf("%d passes off the chain's seasons (%v): %v", off, err, passes)
			}
		}
		if after := livePasses(t, s.store, s.user); !slices.Equal(before, after) {
			t.Fatalf("passes %v, then %v (match %+v)", before, after, mt)
		}
	})
}
