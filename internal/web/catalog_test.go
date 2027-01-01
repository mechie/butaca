package web

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// fakeSource is a provider with two shows and a movie. Like TMDB, it
// searches in the language provider.WithLang asks for, and a fetch
// carries the work's Catalan title.
type fakeSource struct {
	err   error
	langs []string                 // each search's language
	works map[string]provider.Work // fetched instead of fakeWorks'
}

func (f *fakeSource) ID() string              { return "tmdb" }
func (f *fakeSource) Types() []string         { return []string{"movie", "show"} }
func (f *fakeSource) Status() provider.Status { return provider.Status{} }

func (f *fakeSource) SearchesIn(lang string) bool { return lang == "ca" }

var fakeWorks = map[string]provider.Work{
	"201": {Candidate: provider.Candidate{Source: "tmdb", ID: "201", Type: "show", Title: "Paper Moons",
		OriginalTitle: "Lunas de Papel", ReleaseDate: "2022-04-01", Overview: "Two sisters run a lighthouse."},
		ExternalIDs: map[string]any{"tmdb": 201},
		Seasons: []provider.Season{
			{Number: 1, Title: "Season 1", ReleaseDate: "2022-04-01", ExternalIDs: map[string]any{"tmdb": 3001}},
			{Number: 2, Title: "Season 2", ReleaseDate: "2024-05-10", ExternalIDs: map[string]any{"tmdb": 3002}},
		},
		Raw: []byte(`{"id":201,"overview":"Two sisters run a lighthouse."}`), Titles: map[string]string{"ca": "Llunes de Paper"}},
	"102": {Candidate: provider.Candidate{Source: "tmdb", ID: "102", Type: "movie", Title: "Northbound Ferry", ReleaseDate: "2019-06-01"},
		ExternalIDs: map[string]any{"tmdb": 102}, Raw: []byte(`{"id":102}`)},
	"101": {Candidate: provider.Candidate{Source: "tmdb", ID: "101", Type: "movie", Title: "Northbound", ReleaseDate: "2024-03-08"},
		ExternalIDs: map[string]any{"tmdb": 101}, Raw: []byte(`{"id":101,"overview":"A ferry crew heads north.\n\nOn the way they meet a stowaway, a storm and an old rival.\n\nhttps://example.com/a-very-long-link-with-no-breaks-at-all-from-start-to-finish"}`), Titles: map[string]string{"ca": "Rumb al Nord"}},
}

func (f *fakeSource) Search(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	if f.err != nil {
		return nil, f.err
	}
	lang := provider.LangFrom(ctx)
	f.langs = append(f.langs, lang)
	var out []provider.Candidate
	for _, w := range fakeWorks {
		c := w.Candidate
		c.Title = w.TitleIn(lang)
		if w.Type == typ && strings.Contains(strings.ToLower(c.Title), strings.ToLower(query)) {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *fakeSource) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	if f.err != nil {
		return nil, f.err
	}
	w, ok := f.works[id]
	if !ok {
		w, ok = fakeWorks[id]
	}
	if !ok || w.Type != typ {
		return nil, provider.ErrNotFound
	}
	return &w, nil
}

func newCatalogClient(t *testing.T, src *fakeSource) (*client, *client, *sql.DB) {
	d := dbtest.Migrated(t)
	a := newApp(t, d, withSources(src))
	return a, a.as(robin), d
}

func TestSearchAndAdd(t *testing.T) {
	t.Parallel()
	src := &fakeSource{}
	alexC, robin, d := newCatalogClient(t, src)

	page := alexC.get("/add?type=show&q=paper")
	contains(t, "results", page, "Paper Moons", "Lunas de Papel", `<span class="muted">2022</span>`, "Two sisters", `action="/add/catalog"`)
	contains(t, "books have no source yet", alexC.get("/add?type=book&q=orbit"), "Add by hand")
	contains(t, "no results", alexC.get("/add?type=movie&q=zzz"), "No results on")

	loc := alexC.post("/add/catalog", form("source", "tmdb", "id", "201", "type", "show", "then", "start"))
	if !strings.HasSuffix(loc, "/start") {
		t.Fatalf("after add: %s", loc)
	}
	entry := strings.TrimSuffix(loc, "/start")
	item := alexC.get(entry)
	contains(t, "item", item, "Paper Moons", "Lunas de Papel", "Season 1", "Season 2", "1 Apr 2022",
		`href="https://www.themoviedb.org/tv/201"`, "View on TMDB", `<p class="description">Two sisters run a lighthouse.</p>`)
	settings := alexC.get("/settings")
	contains(t, "credits", settings, `src="/static/brands/tmdb.svg"`, `href="https://www.themoviedb.org/"`,
		"This product uses the TMDB API but is not endorsed or certified by TMDB.")
	if w := alexC.req(http.MethodGet, "/static/brands/tmdb.svg", nil); w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "image/svg+xml") {
		t.Errorf("TMDB logo: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	lacks(t, "item", item, "Specials")
	searched := alexC.get("/add?type=show&q=paper")
	contains(t, "search again", searched, "In your library", entry)
	lacks(t, "search again", searched, `data-key="tmdb:201"`)

	// Adding it again says it's there, and still does what was asked of
	// the existing entry: its start sheet, or the backlog.
	w := alexC.req(http.MethodPost, "/add/catalog", form("source", "tmdb", "id", "201", "type", "show", "then", "start"))
	if again := w.Header().Get("Location"); !strings.HasPrefix(again, entry+"/start") || toastOf(t, w) != "toast.already_have" {
		t.Errorf("second add went to %s, toast %s", again, toastOf(t, w))
	}
	// Its done sheet, fetched over the page, says so itself.
	w = alexC.req(http.MethodPost, "/add/catalog", form("source", "tmdb", "id", "201", "type", "show", "then", "done"))
	sheet := w.Header().Get("Location")
	if sheet != entry+"/finish?have=1" || toastOf(t, w) != "toast.already_have" {
		t.Errorf("finished again went to %s, toast %s", sheet, toastOf(t, w))
	}
	if n := w.Result().Cookies()[0].MaxAge; n != 3600 {
		t.Errorf("its toast waits %d s for the sheet to be closed", n)
	}
	lacks(t, "a page of its own", alexC.get(sheet), "Already in your library")
	fetching := *alexC
	fetching.mode = "cors"
	contains(t, "the sheet", fetching.get(sheet), "Already in your library")
	w = alexC.req(http.MethodPost, "/add/catalog", form("source", "tmdb", "id", "201", "type", "show", "then", "backlog"))
	if v := toastValues(t, w); w.Header().Get("Location") != entry || v.Get("s") != "added to the backlog" {
		t.Errorf("second add to the backlog went to %s, toast %v", w.Header().Get("Location"), v)
	}
	contains(t, "backlogged again", alexC.get(entry), `class="pill">Backlog`)
	// Another user gets their own entry for the same shared work.
	theirs, onSheet := strings.CutSuffix(robin.post("/add/catalog", form("source", "tmdb", "id", "201", "type", "show", "then", "done")), "/finish")
	if theirs == entry || !onSheet {
		t.Errorf("robin's went to %s, sheet %v: their own entry, new, want its done sheet", theirs, onSheet)
	}
	contains(t, "robin's item", robin.get(theirs), "Season 2")
	var shows, seasons int
	d.QueryRow(`SELECT count(*) FILTER (WHERE parent_id IS NULL), count(*) FILTER (WHERE parent_id IS NOT NULL) FROM works`).Scan(&shows, &seasons)
	if shows != 1 || seasons != 2 {
		t.Errorf("%d shows and %d seasons in the catalog, want 1 and 2", shows, seasons)
	}
	contains(t, "edit shared work", alexC.get(entry+"/edit"), "Details come from a provider")

	// Provider errors leave adding by hand open.
	src.err = provider.ErrUnavailable
	contains(t, "provider down", alexC.get("/add?type=movie&q=north"), "isn&#39;t answering", `<details id="by-hand" open>`)
	w = alexC.req(http.MethodPost, "/add/catalog", form("source", "tmdb", "id", "101", "type", "movie", "then", "start"))
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "isn&#39;t answering") {
		t.Errorf("fetch failure: %d", w.Code)
	}
	// A work fetched without a title isn't added.
	src.err = nil
	src.works = map[string]provider.Work{"109": {Candidate: provider.Candidate{Source: "tmdb", ID: "109", Type: "movie", Title: "  "},
		ExternalIDs: map[string]any{"tmdb": 109}}}
	w = alexC.req(http.MethodPost, "/add/catalog", form("source", "tmdb", "id", "109", "type", "movie", "then", "start"))
	if w.Code != http.StatusBadGateway {
		t.Errorf("untitled work: %d", w.Code)
	}
	// Unknown sources and mismatched types are refused.
	for _, f := range [][]string{
		{"source", "nope", "id", "101", "type", "movie"},
		{"source", "tmdb", "id", "101", "type", "book"},
		{"source", "tmdb", "id", "", "type", "movie"},
	} {
		if w := alexC.req(http.MethodPost, "/add/catalog", form(f...)); w.Code != http.StatusNotFound {
			t.Errorf("%v: %d", f, w.Code)
		}
	}
}

// TestCatalanTitles: a viewer whose UI is in Catalan searches in Catalan
// on the add page and sees TMDB's Catalan title everywhere but in edit
// forms; one in English sees the canonical title.
func TestCatalanTitles(t *testing.T) {
	t.Parallel()
	src := &fakeSource{}
	alexC, _, _ := newCatalogClient(t, src)
	ca := *alexC
	ca.lang = "ca"
	en := *alexC
	en.lang = "en"

	contains(t, "Catalan search", ca.get("/add?type=movie&q=rumb"), "Rumb al Nord")
	contains(t, "English search", en.get("/add?type=movie&q=north"), "Northbound")
	if want := []string{"ca", "en"}; strings.Join(src.langs, ",") != strings.Join(want, ",") {
		t.Errorf("searched in %v, want %v", src.langs, want)
	}

	entry := strings.TrimSuffix(ca.post("/add/catalog", form("source", "tmdb", "id", "101", "type", "movie", "then", "start")), "/start")
	item := ca.get(entry)
	contains(t, "Catalan item", item, "<h1>Rumb al Nord</h1>", `<p class="other-titles" data-hook="other-titles">Northbound</p>`)
	contains(t, "English item", en.get(entry), "<h1>Northbound</h1>")
	lacks(t, "English item", en.get(entry), "Rumb al Nord")
	contains(t, "Catalan library", ca.get("/library"), "Rumb al Nord")
	lib := en.get("/library?q=rumb") // found by its Catalan title too
	contains(t, "English library", lib, "Northbound")
	lacks(t, "English library", lib, "Rumb al Nord")
	ca.post(entry+"/log", form("status", "done", "finished_y", "2024", "score", "6"))
	contains(t, "Catalan home", ca.get("/"), "Rumb al Nord")
	contains(t, "Catalan year", ca.get("/stats/2024"), "Rumb al Nord")
	// A provider work's title is read-only in the edit form, so it is in
	// the viewer's language too; saving leaves the canonical one alone.
	contains(t, "Catalan edit", ca.get(entry+"/edit"), `name="title" value="Rumb al Nord"`)
	contains(t, "English edit", en.get(entry+"/edit"), `name="title" value="Northbound"`)
	ca.post(entry+"/edit", form("title", "Rumb al Nord", "notes", "seen twice"))
	contains(t, "after a Catalan save", en.get(entry), "<h1>Northbound</h1>", "seen twice")
}

// TestReviewSearchInCatalan: the review page searches in English, since
// its scores compare against the import's titles, then shows the results
// with their Catalan titles to a viewer in Catalan.
func TestReviewSearchInCatalan(t *testing.T) {
	t.Parallel()
	alexC, _, st, alexID := reviewSetup(t)
	ca, en := *alexC, *alexC
	ca.lang, en.lang = "ca", "en"
	ig := "/review/" + alexC.id(matchID(t, st, alexID, "show:iron-garden"))
	lacks(t, "searched by its Catalan title", ca.get(ig+"?q=llunes"), `name="work" value="201"`)
	page := ca.get(ig + "?q=paper")
	contains(t, "Catalan review search", page, `name="work" value="201"`, `<span class="title">Llunes de Paper`,
		`<span class="meta">Paper Moons · Lunas de Papel`)
	page = en.get(ig + "?q=paper")
	contains(t, "English review search", page, `<span class="title">Paper Moons`)
	lacks(t, "English review search", page, "Llunes")
}

// listSource is a provider that finds the same candidates for any query,
// or fails with err; searches counts its searches.
type listSource struct {
	id       string
	types    []string
	cands    []provider.Candidate
	err      error
	panics   bool
	searches int
}

func (l *listSource) ID() string              { return l.id }
func (l *listSource) Types() []string         { return l.types }
func (l *listSource) Status() provider.Status { return provider.Status{} }
func (l *listSource) Search(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	l.searches++
	if l.panics {
		panic("an odd response")
	}
	return l.cands, l.err
}
func (l *listSource) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	return nil, provider.ErrNotFound
}

// TestSearchSources: a type more than one provider covers searches the
// main one unless others are ticked; several at once take turns in the
// results, and one failing leaves the rest's. Each result links to its
// page at its provider.
func TestSearchSources(t *testing.T) {
	t.Parallel()
	tmdb := &listSource{id: "tmdb", types: []string{"movie"}, cands: []provider.Candidate{
		{Source: "tmdb", ID: "101", Type: "movie", Title: "Northbound"},
		{Source: "tmdb", ID: "102", Type: "movie", Title: "Northbound Again"},
	}}
	ani := &listSource{id: "anilist", types: []string{"movie"}, cands: []provider.Candidate{
		{Source: "anilist", ID: "9001", Type: "movie", Title: "Northbound: The Movie"},
	}}
	d := dbtest.Migrated(t)
	c := newApp(t, d, withSources(tmdb, ani))

	tmdbLink := `<a href="https://www.themoviedb.org/movie/101" target="_blank" rel="noreferrer" aria-label="View on TMDB">TMDB</a>`
	page := c.get("/add?type=movie")
	contains(t, "unsearched", page, `type="checkbox" name="src" value="tmdb" checked`, `type="checkbox" name="src" value="anilist">`)
	page = c.get("/add?type=movie&q=north")
	contains(t, "main only", page, "Northbound Again", tmdbLink, `value="anilist">`)
	lacks(t, "main only", page, "The Movie")
	if ani.searches != 0 {
		t.Errorf("AniList searched %d times unasked", ani.searches)
	}

	page = c.get("/add?type=movie&q=north&src=tmdb&src=anilist")
	contains(t, "both", page, `value="tmdb" checked`, `value="anilist" checked`, tmdbLink,
		`<a href="https://anilist.co/anime/9001" target="_blank" rel="noreferrer" aria-label="View on AniList">AniList</a>`)
	first, second, third := strings.Index(page, ">Northbound<"), strings.Index(page, "The Movie"), strings.Index(page, "Northbound Again")
	if first < 0 || !(first < second && second < third) {
		t.Errorf("results not in turns: %d %d %d", first, second, third)
	}

	ani.err = provider.ErrRateLimited
	page = c.get("/add?type=movie&q=north&src=anilist&src=tmdb")
	contains(t, "one failed", page, "Northbound Again", "AniList couldn&#39;t be searched just now")
	page = c.get("/add?type=movie&q=north&src=anilist")
	contains(t, "only one, failed", page, `value="anilist" checked`, `<details id="by-hand" open>`)
	lacks(t, "only one, failed", page, "couldn&#39;t be searched", "Northbound")

	ani.panics, ani.err = true, nil
	page = c.get("/add?type=movie&q=north&src=anilist&src=tmdb")
	contains(t, "one panicked", page, "Northbound Again", "AniList couldn&#39;t be searched just now")
}

func TestLikelyEntry(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	ani := &listSource{id: "anilist", types: []string{"movie"}, cands: []provider.Candidate{
		{Source: "anilist", ID: "1", Type: "movie", Title: "Paper Moons", ReleaseDate: "2022"},
		{Source: "anilist", ID: "2", Type: "movie", Title: "Paper Moons", ReleaseDate: "1990"},
		{Source: "anilist", ID: "3", Type: "movie", Title: "Paper Moons: The Return", ReleaseDate: "2022"},
		{Source: "anilist", ID: "4", Type: "movie", Title: "Harbor", ReleaseDate: "2020"},
	}}
	c := newApp(t, d, withSources(ani))
	moons := c.post("/add", form("type", "movie", "title", "Paper Moons", "release_y", "2021", "then", "none"))

	st := &store.Store{DB: d}
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(t.Context(), alex, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddFromCatalog(t.Context(), u.ID, store.CatalogWork{Type: "movie", Title: "Harbor", ReleaseDate: "2020", Source: "anilist",
		ExternalIDs: map[string]any{"anilist": 99}}, false); err != nil {
		t.Fatal(err)
	}

	page := c.get("/add?type=movie&q=paper")
	if n := strings.Count(page, `<a href="`+moons+`">You may`); n != 1 {
		t.Errorf("%d results point at the entry, want the one close in year with the same title", n)
	}
	contains(t, "the hint", page, "You may already have this: Paper Moons")
	if strings.Count(page, "You may already have this") != 1 {
		t.Error("another work at the same provider, a remake or a sequel is hinted too")
	}
}

type slowSource struct {
	listSource
	release chan struct{}
}

func (l *slowSource) Search(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	l.searches++
	select {
	case <-l.release:
		return l.cands, l.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestSlowProviderDoesNotHoldUpOthers(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		fast := &listSource{id: "tmdb", types: []string{"movie"}, cands: []provider.Candidate{
			{Source: "tmdb", ID: "101", Type: "movie", Title: "Northbound"}}}
		slow := &slowSource{release: make(chan struct{}), listSource: listSource{id: "anilist", types: []string{"movie"}, cands: []provider.Candidate{
			{Source: "anilist", ID: "9001", Type: "movie", Title: "Northbound: The Movie"}}}}
		c := newApp(t, dbtest.Migrated(t), withSources(fast, slow))
		// One language: each is its own search, and get would fetch both.
		c.lang = "en"

		page := "/add?type=movie&q=north&src=tmdb&src=anilist"
		began := time.Now()
		body := c.get(page)
		if took := time.Since(began); took != searchGrace {
			t.Errorf("waited %s for the slow provider", took)
		}
		contains(t, "while it searches", body, "Northbound", "AniList is still searching", `data-poll="search-status search-results"`, "Check again", "src=anilist")
		lacks(t, "while it searches", body, "The Movie", "couldn&#39;t be searched")

		close(slow.release)
		synctest.Wait()
		body = c.get(page)
		contains(t, "once answered", body, "Northbound", "The Movie")
		lacks(t, "once answered", body, "still searching", `data-poll="search-status search-results"`)
		if slow.searches != 1 {
			t.Errorf("searched %d times, want the page's fetches to join the one search", slow.searches)
		}
	})
}

// fallbackSource stands in for a source other than a type's main one.
type fallbackSource struct{ *fakeSource }

func (fallbackSource) ID() string { return "anilist" }

// TestMainSourceMissing: without its type's main source, Add says so once,
// even when the source it falls back on fails; with no source at all, it
// says only the library is searched.
func TestMainSourceMissing(t *testing.T) {
	t.Parallel()
	a := newApp(t, dbtest.Migrated(t), withSources(fallbackSource{&fakeSource{err: provider.ErrUnavailable}}))
	page := a.get("/add?type=movie&q=north")
	contains(t, "missing", page, "TMDB isn&#39;t set up on this server, so this search can&#39;t find everything.")
	lacks(t, "fallback failed", page, "isn&#39;t answering", "didn&#39;t work")
	contains(t, "nothing searches games", page, "IGDB isn&#39;t set up on this server: only your library is searched.")
}
