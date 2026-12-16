package refresh

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/wikidata"
	"github.com/mechie/butaca/internal/store"
)

// fakeWikidata knows AniList 1 (a season: its series has TMDB TV 5001)
// and 2 (a film, TMDB movie 7002); not 3.
func fakeWikidata(t *testing.T) (*wikidata.Linker, *[]string) {
	t.Helper()
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.FormValue("query")
		queries = append(queries, q)
		var rows []string
		if strings.Contains(q, `"1"`) {
			rows = append(rows, `{"al": {"type": "literal", "value": "1"}, "item": {"type": "uri", "value": "http://www.wikidata.org/entity/Q11"},
				"uptv": {"type": "literal", "value": "5001"}, "upimdb": {"type": "literal", "value": "tt0005001"}}`)
		}
		if strings.Contains(q, `"2"`) {
			rows = append(rows, `{"al": {"type": "literal", "value": "2"}, "item": {"type": "uri", "value": "http://www.wikidata.org/entity/Q12"},
				"movie": {"type": "literal", "value": "7002"}}`)
		}
		w.Write([]byte(`{"results": {"bindings": [` + strings.Join(rows, ",") + `]}}`))
	}))
	t.Cleanup(srv.Close)
	l := wikidata.New(provider.NewClient("wikidata", "test", provider.Limits{}, nil, slog.New(slog.DiscardHandler)))
	l.Endpoint = srv.URL
	return l, &queries
}

func TestLinks(t *testing.T) {
	t.Parallel()
	r, st, d, now := setup(t, nil)
	linker, queries := fakeWikidata(t)
	r.Wikidata = linker
	ctx := t.Context()
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	add := func(w store.CatalogWork) int64 {
		t.Helper()
		a, err := st.AddFromCatalog(ctx, u.ID, w, false)
		if err != nil {
			t.Fatal(err)
		}
		return a.WorkID
	}
	show := add(store.CatalogWork{Type: "show", Title: "Hoshi", Source: "anilist", ExternalIDs: map[string]any{"anilist": 1},
		Seasons: []store.CatalogSeason{
			{Number: 1, Title: "Hoshi", ExternalIDs: map[string]any{"anilist": 1}},
			{Number: 2, Title: "Hoshi 2", ExternalIDs: map[string]any{"anilist": 3}},
		}})
	film := add(store.CatalogWork{Type: "movie", Title: "Hoshi: The Film", Source: "anilist", ExternalIDs: map[string]any{"anilist": 2}})
	unknown := add(store.CatalogWork{Type: "movie", Title: "Tsuki", Source: "anilist", ExternalIDs: map[string]any{"anilist": 4}})
	other := add(store.CatalogWork{Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 201}})

	links := func(id int64) (string, bool) {
		t.Helper()
		var l *string
		var at *string
		if err := d.QueryRow(`SELECT links, links_at FROM works WHERE id = ?`, id).Scan(&l, &at); err != nil {
			t.Fatal(err)
		}
		if l == nil {
			return "", at != nil
		}
		return *l, at != nil
	}

	if err := r.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	runJobs(t, r)
	if len(*queries) != 1 || !strings.Contains((*queries)[0], `VALUES ?al { "1" "2" "3" "4" }`) {
		t.Fatalf("queries: %q", *queries)
	}
	for _, c := range []struct {
		id    int64
		links string
		asked bool
	}{
		{show, `{"imdb":["tt0005001"],"tmdb":[5001],"wikidata":["Q11"]}`, true},
		{film, `{"tmdb":[7002],"wikidata":["Q12"]}`, true},
		{unknown, ``, true},
		{other, ``, false}, // not AniList's
	} {
		if l, asked := links(c.id); l != c.links || asked != c.asked {
			t.Errorf("work %d: links %s (asked %v), want %s (asked %v)", c.id, l, asked, c.links, c.asked)
		}
	}

	// A TMDB search hit or share link for the linked show finds it in the
	// library, though it stays AniList's.
	entry, err := st.CatalogEntry(ctx, u.ID, "show", "tmdb", "5001")
	if err != nil || entry == 0 {
		t.Errorf("by linked TMDB ID: entry %d, %v", entry, err)
	}
	if entry, _ := st.CatalogEntry(ctx, u.ID, "movie", "tmdb", "5001"); entry != 0 {
		t.Error("a show's TMDB TV ID matched a film")
	}
	if w, err := (&store.Shared{DB: st.DB}).Work(ctx, show, "tmdb"); err != nil || w.SourceID != "" {
		t.Errorf("the linked show looks like TMDB's: %+v, %v", w, err)
	}

	// Asked again only after linksEvery.
	if err := r.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	runJobs(t, r)
	if len(*queries) != 1 {
		t.Errorf("asked again too soon: %d queries", len(*queries))
	}
	*now = now.Add(linksEvery + time.Hour)
	if err := r.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	runJobs(t, r)
	if len(*queries) != 2 {
		t.Errorf("not asked again after %v: %d queries", linksEvery, len(*queries))
	}
}

// Adding an anime from AniList queues a linking run; other adds don't.
// A TMDB show or film is checked for being anime instead.
func TestLinksAfterAdd(t *testing.T) {
	t.Parallel()
	r, _, _, now := setup(t, nil)
	linker, _ := fakeWikidata(t)
	r.Wikidata = linker
	ctx := t.Context()
	pending := func() bool {
		t.Helper()
		p, err := r.Queue.Pending(ctx, KindLinks, linksKey)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	var moves []time.Time
	r.AnimeMoves = func(_ context.Context, at time.Time) error {
		moves = append(moves, at)
		return nil
	}
	if err := r.AfterAdd(ctx, "tmdb", "show", 1); err != nil || pending() {
		t.Fatalf("TMDB add queued links (%v)", err)
	}
	if want := now.Add(movesAfterAdd); len(moves) != 1 || !moves[0].Equal(want) {
		t.Errorf("TMDB add's anime check: %v, want %v", moves, want)
	}
	if err := r.AfterAdd(ctx, "anilist", "comic", 1); err != nil || pending() {
		t.Fatalf("manga add queued links (%v)", err)
	}
	if err := r.AfterAdd(ctx, "anilist", "movie", 1); err != nil || !pending() {
		t.Fatalf("anime film add didn't queue links (%v)", err)
	}
	var at string
	if err := r.Queue.DB.QueryRow(`SELECT run_after FROM jobs WHERE kind = ?`, KindLinks).Scan(&at); err != nil {
		t.Fatal(err)
	}
	if want := now.Add(linksAfterAdd).Format("2006-01-02T15:04:05Z"); at != want {
		t.Errorf("runs at %s, want %s", at, want)
	}
	if now := now.UTC().Format(tsFormat); at <= now {
		t.Errorf("runs at %s, not after the add at %s", at, now)
	}
}
