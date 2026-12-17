package store

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/provider/tmdb"
)

// Any TMDB collection that reads fills a shared series, once or twice
// alike, with only its titled works in it, in its order.
func FuzzSeries(f *testing.F) {
	f.Add([]byte(`{"name":"The Long Orbit Collection","parts":[{"id":103,"title":"The Long Orbit II","release_date":"2024-02-01"},
		{"id":104,"title":"The Long Orbit III","release_date":""},{"id":105,"title":"  "},{"id":101,"title":"The Long Orbit","release_date":"2021-09-15"}]}`))
	f.Add([]byte(`{"name":"Twice","parts":[{"id":7,"title":"A","release_date":"2020"},{"id":7,"title":"A again","release_date":"2021-13-40"},{"id":0,"title":"B"}]}`))
	f.Add([]byte(`{"name":" ","parts":[]}`))
	f.Add([]byte(`{"name":"Odd","parts":[{"id":-1,"title":"Minus"},{"id":9007199254740993,"title":"Big","release_date":"0999-01-01"}]}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		sr, err := tmdb.CollectionFrom(json.RawMessage(raw))
		if err != nil {
			return
		}
		for i, m := range sr.Members {
			if m.ID == "" || m.ID == "0" {
				t.Fatalf("member %d: %+v", i, m)
			}
			if i > 0 && sr.Members[i-1].ReleaseDate == "" && m.ReleaseDate != "" {
				t.Fatalf("undated before dated: %+v", sr.Members)
			}
		}
		s := &Store{DB: dbtest.Migrated(t)}
		ctx := t.Context()
		res, err := shared(s).ApplySeries(ctx, "tmdb", "920", sr)
		if strings.TrimSpace(sr.Name) == "" {
			if !errors.Is(err, ErrIncomplete) {
				t.Fatal("applied a series with no name")
			}
			return
		}
		if err != nil {
			t.Fatalf("apply %+v: %v", sr, err)
		}
		links := seriesLinks(t, s, res.CollectionID)
		if len(links) > len(sr.Members) {
			t.Fatalf("%d links for %d members", len(links), len(sr.Members))
		}
		// In the members' order, a member TMDB repeats where it last is.
		var want []string
		for _, m := range sr.Members {
			if strings.TrimSpace(m.Title) == "" {
				continue // left out
			}
			want = slices.DeleteFunc(want, func(id string) bool { return id == m.ID })
			want = append(want, m.ID)
		}
		var got []string
		for _, l := range links {
			var id string
			check(t, s.DB.QueryRowContext(ctx, `SELECT CAST(external_ids ->> '$.tmdb' AS TEXT) FROM works WHERE id = ?`, l.Work).Scan(&id))
			got = append(got, id)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("series %v, members %v", got, want)
		}
		for _, l := range links {
			var title string
			check(t, s.DB.QueryRowContext(ctx, `SELECT title FROM works WHERE id = ?`, l.Work).Scan(&title))
			if strings.TrimSpace(title) == "" {
				t.Fatalf("untitled work in the series: %+v", links)
			}
		}
		again := must[SeriesApplied](t)(shared(s).ApplySeries(ctx, "tmdb", "920", sr))
		if again.CollectionID != res.CollectionID || !slices.Equal(seriesLinks(t, s, res.CollectionID), links) {
			t.Fatalf("applied again: %+v, then %+v", links, seriesLinks(t, s, res.CollectionID))
		}
	})
}
