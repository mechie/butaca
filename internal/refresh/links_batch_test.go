package refresh

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider/wikidata"
	"github.com/mechie/butaca/internal/store"
)

var queriedIDs = regexp.MustCompile(`(?s)VALUES \?al \{(.*?)\}`)

// idsAsked counts the AniList IDs in each query.
func idsAsked(queries []string) []int {
	var out []int
	for _, q := range queries {
		out = append(out, strings.Count(queriedIDs.FindStringSubmatch(q)[1], `"`)/2)
	}
	return out
}

// addAnimeWorks adds n anime works, each with seasons of its own: n×(1+seasons)
// AniList IDs, none of which Wikidata knows.
func addAnimeWorks(t *testing.T, st *store.Store, n, seasons int, typ string) {
	t.Helper()
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(t.Context(), "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	id := 10000
	for i := range n {
		w := store.CatalogWork{Type: typ, Title: "Hoshi " + strconv.Itoa(i), Source: "anilist", ExternalIDs: map[string]any{"anilist": id}}
		id++
		for s := range seasons {
			w.Seasons = append(w.Seasons, store.CatalogSeason{Number: s + 1, Title: "Season " + strconv.Itoa(s+1), ExternalIDs: map[string]any{"anilist": id}})
			id++
		}
		if _, err := st.AddFromCatalog(t.Context(), u.ID, w, false); err != nil {
			t.Fatal(err)
		}
	}
}

// Works are asked after in queries of up to MaxBatch IDs and linksWorks
// works, each work's IDs in one query; all end up asked after.
func TestLinksBatches(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		works   int
		seasons int
		typ     string
		want    []int // IDs in each query
		partial bool  // the run may stop with works left for the next
	}{
		{"as many IDs as fit", wikidata.MaxBatch / 2, 1, "show", []int{wikidata.MaxBatch}, false},
		{"more IDs than fit", 60, 3, "show", []int{wikidata.MaxBatch}, true},
		{"as many works as fit", linksWorks + 1, 0, "movie", []int{linksWorks, 1}, false},
		{"a work with more IDs than fit", 1, wikidata.MaxBatch + 10, "show", []int{wikidata.MaxBatch}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r, st, d, _ := setup(t, nil)
			linker, queries := fakeWikidata(t)
			r.Wikidata = linker
			addAnimeWorks(t, st, c.works, c.seasons, c.typ)
			if err := r.links(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
			got := idsAsked(*queries)
			if c.partial {
				got = got[:1]
			}
			if !equalInts(got, c.want) {
				t.Errorf("IDs per query %v, want %v", got, c.want)
			}
			var unasked int
			if err := d.QueryRow(`SELECT count(*) FROM works WHERE parent_id IS NULL AND links_at IS NULL`).Scan(&unasked); err != nil || (unasked != 0 && !c.partial) {
				t.Errorf("%d works not asked after (%v)", unasked, err)
			}
		})
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A work's links are asked after again in a few months, not in two.
func TestLinksAskedAgainAfterLinksEvery(t *testing.T) {
	t.Parallel()
	r, st, _, now := setup(t, nil)
	linker, queries := fakeWikidata(t)
	r.Wikidata = linker
	addAnimeWorks(t, st, 1, 0, "movie")
	for _, step := range []struct {
		after time.Duration
		asked int
	}{
		{0, 1},
		{60 * day, 1},
		{70 * day, 2},
	} {
		*now = now.Add(step.after)
		if err := r.Schedule(t.Context()); err != nil {
			t.Fatal(err)
		}
		runJobs(t, r)
		if len(*queries) != step.asked {
			t.Fatalf("%v on: %d queries, want %d", step.after, len(*queries), step.asked)
		}
	}
}
