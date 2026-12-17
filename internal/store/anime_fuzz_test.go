package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider/anilist"
)

// Any AniList chain around a picked show applies to it, or is refused as
// incomplete, leaving no untitled work; applied again it changes nothing.
func FuzzApplyChain(f *testing.F) {
	f.Add("Umi|Umi 2|Umi: The Movie|Umi 3", "Hoshi|||", []byte{0, 0, 1, 0}, []byte{1, 1, 1, 0}, []byte{0, 4, 8, 12})
	f.Add(" | |", "||", []byte{0, 1, 0}, []byte{1, 1, 0}, []byte{9, 9, 9})
	f.Add("A|B|C|D|E", "", []byte{2, 3, 5, 0, 4}, []byte{3, 2, 7, 1, 0}, []byte{})
	f.Fuzz(func(t *testing.T, english, romaji string, formats, edges, years []byte) {
		ens, ros := strings.Split(english, "|"), strings.Split(romaji, "|")
		n := min(len(ens), 8)
		entries := map[int64]*anilist.Entry{}
		for i := range n {
			e := &anilist.Entry{ID: int64(i + 1), English: ens[i]}
			if i < len(ros) {
				e.Romaji = ros[i]
			}
			if i < len(formats) {
				e.Format = []string{"TV", "MOVIE", "ONA", "OVA", "SPECIAL", "TV_SHORT", ""}[int(formats[i])%7]
			} else {
				e.Format = "TV"
			}
			if i < len(years) {
				e.Start = fuzzy.Date(fmt.Sprint(2000 + int(years[i])%30))
			}
			entries[e.ID] = e
		}
		// Edge bits: 1 sequel to the next, 2 prequel to the one before, 4
		// sequel back to the first.
		for i := range n {
			var b byte = 1
			if i < len(edges) {
				b = edges[i]
			}
			e := entries[int64(i+1)]
			if b&1 != 0 && i+1 < n {
				e.Edges = append(e.Edges, anilist.Edge{Rel: "SEQUEL", ID: int64(i + 2)})
			}
			if b&2 != 0 && i > 0 {
				e.Edges = append(e.Edges, anilist.Edge{Rel: "PREQUEL", ID: int64(i)})
			}
			if b&4 != 0 {
				e.Edges = append(e.Edges, anilist.Edge{Rel: "SEQUEL", ID: 1})
			}
		}
		ch := anilist.Build(entries, 1, false)
		if !slices.ContainsFunc(ch.Seasons, func(e anilist.Entry) bool { return e.ID == 1 }) {
			return // picked a film: the walk keeps the show as it is
		}
		ac, err := AnimeChainFrom(ch)
		if err != nil {
			if !errors.Is(err, ErrIncomplete) {
				t.Fatal(err)
			}
			return
		}
		s := newStore(t)
		u := user(t, s, "alex@example.com")
		show := anime(t, s, u, 1)
		res, err := shared(s).ApplyAnimeChain(t.Context(), show.WorkID, ac)
		if err != nil {
			t.Fatalf("apply %+v: %v", ac, err)
		}
		untitled(t, s)
		before := showSeasons(t, s, res.ShowID)
		if len(before) != len(ac.Seasons) {
			t.Fatalf("%d seasons for a chain of %d", len(before), len(ac.Seasons))
		}
		again, err := shared(s).ApplyAnimeChain(t.Context(), res.ShowID, ac)
		if err != nil || again.ShowID != res.ShowID || len(again.Merged) != 0 {
			t.Fatalf("applied again: %+v, %v", again, err)
		}
		if after := showSeasons(t, s, res.ShowID); !slices.Equal(before, after) {
			t.Fatalf("seasons %+v, then %+v", before, after)
		}

		// The next walk renames the last season: the show keeps its seasons.
		next := ac
		next.Seasons = slices.Clone(ac.Seasons)
		next.Seasons[len(next.Seasons)-1].Title += " (renamed)"
		renamed, err := shared(s).ApplyAnimeChain(t.Context(), res.ShowID, next)
		if err != nil || renamed.ShowID != res.ShowID || len(renamed.Merged) != 0 {
			t.Fatalf("renamed: %+v, %v", renamed, err)
		}
		untitled(t, s)
		if after := showSeasons(t, s, res.ShowID); len(after) != len(before) {
			t.Fatalf("seasons %+v, then %+v", before, after)
		}
	})
}

// untitled fails on a live work whose title is only white space.
func untitled(t *testing.T, s *Store) {
	t.Helper()
	rows, err := s.DB.QueryContext(t.Context(), `SELECT id, title FROM works WHERE deleted_at IS NULL`)
	check(t, err)
	defer rows.Close()
	for rows.Next() {
		var id int64
		var title string
		check(t, rows.Scan(&id, &title))
		if strings.TrimSpace(title) == "" {
			t.Fatalf("work %d is titled %q", id, title)
		}
	}
	check(t, rows.Err())
}

// counts is the number of rows in the tables a chain writes.
func counts(t *testing.T, s *Store) [4]int {
	t.Helper()
	var c [4]int
	for i, table := range []string{"works", "collections", "collection_works", "change_log"} {
		check(t, s.DB.QueryRowContext(t.Context(), `SELECT count(*) FROM `+table).Scan(&c[i])) // #nosec G202 -- table names are constants
	}
	return c
}
