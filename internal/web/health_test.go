package web

import (
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

func TestHealth(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := dbtest.Migrated(t)
	st := &store.Store{DB: d}
	sh := &store.Shared{DB: d}
	u, err := sh.EnsureUser(ctx, alex, "")
	if err != nil {
		t.Fatal(err)
	}
	src := &fakeSource{works: map[string]provider.Work{
		"103": {Candidate: provider.Candidate{Source: "tmdb", ID: "103", Type: "movie", Title: "Northbound", ReleaseDate: "2024-01-01"},
			ExternalIDs: map[string]any{"tmdb": 103}, Raw: []byte(`{"id":103}`)},
	}}
	catalog := func(id string) int64 {
		t.Helper()
		w := fakeWorks[id]
		if x, ok := src.works[id]; ok {
			w = x
		}
		a, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: w.Type, Title: w.Title, ReleaseDate: w.ReleaseDate,
			Source: "tmdb", ExternalIDs: w.ExternalIDs, Metadata: w.Raw}, false)
		if err != nil {
			t.Fatal(err)
		}
		return a.EntryID
	}
	custom := func(typ, title string) int64 {
		t.Helper()
		id, err := st.AddEntry(ctx, u.ID, store.NewEntry{Type: typ, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	northbound, again := catalog("101"), catalog("103") // two provider works alike
	ferry := catalog("102")
	ferryHand := custom("movie", "Northbound Ferry") // the same, entered by hand
	// Seen the year before it came out.
	early, err := st.AddPass(ctx, u.ID, northbound, store.PassInput{Status: "done", Started: "2023-12-30", Finished: "2024-01-02"})
	if err != nil {
		t.Fatal(err)
	}
	books := []int64{custom("book", "Book One"), custom("book", "Book Two"), custom("book", "Book Three")}
	zoe, err := st.AddPerson(ctx, u.ID, "Zoë")
	if err != nil {
		t.Fatal(err)
	}
	zoe2, err := st.AddPerson(ctx, u.ID, "Zoe")
	if err != nil {
		t.Fatal(err)
	}

	c := newApp(t, d, withSources(src), withCovers(t.TempDir()))
	page := c.get("/health")
	contains(t, "health", page,
		`href="/health?show=dates">Dates <span class="n">1</span>`, `href="/health?show=people">People <span class="n">1</span>`,
		`href="/health?show=twice">Twice <span class="n">2</span>`, `href="/health?show=covers">Covers <span class="n">4</span>`,
		`list-count">8 things to look at`,
		// Dates: edited on the pass.
		`href="/passes/`+c.id(early)+`/edit"`, "before it came out (8 Mar 2024)",
		// People: merged, the lower ID kept on a tie.
		`href="/people/`+c.id(zoe)+`/merge?from=`+c.id(zoe2)+`"`, "Zoë and Zoe",
		// Twice: fixed on the later one's match, both being TMDB's, or on
		// the one entered by hand.
		`href="/entries/`+c.id(again)+`/match"`, "TMDB, 2024", `href="/entries/`+c.id(ferryHand)+`/match"`,
		"Entered by hand · <a href=\"/entries/"+c.id(ferry)+`">also TMDB, 2019`,
		// Coverless custom works: the edit form, which takes a cover.
		`href="/entries/`+c.id(books[0])+`/edit">Add cover`,
		// Four coverless (the books and the ferry by hand), three shown.
		`href="/health?show=covers">See all 4`)
	lacks(t, "health, all checks", page, `data-hook="grow"`, `href="/entries/`+c.id(northbound)+`/edit"`)

	// One check, whole, as it's scrolled.
	covers := c.get("/health?show=covers&n=2")
	contains(t, "covers", covers, `aria-current="page" href="/health?show=covers"`, "Book One", "Book Three", `data-hook="grow"`)
	lacks(t, "covers", covers, "Zoë", "Book Two", "things to look at", "See all")
	contains(t, "covers, more", c.get("/health?show=covers&n=4&from=2"), "Book Two", `href="/entries/`+c.id(ferryHand)+`/edit"`)
	contains(t, "people", c.get("/health?show=people"), "Zoë and Zoe")
	lacks(t, "people", c.get("/health?show=people"), "Northbound")
	contains(t, "unknown check", c.get("/health?show=nonsense"), `list-count">8 things to look at`)
	// Without images no cover can be added: no such check.
	lacks(t, "without images", newApp(t, d, withSources(src)).get("/health"), "show=covers", "Add cover")

	contains(t, "menu", c.get("/"), `href="/health"`)
	c.checkCatalan("/health")
	ca := *c
	ca.lang = "ca"
	contains(t, "Catalan", ca.get("/health"), "Salut de la biblioteca")
	robin := c.as(robin).get("/health")
	contains(t, "robin's", robin, "Nothing to fix")
	lacks(t, "robin's", robin, "Northbound", "Zoë")
	if strings.Contains(robin, `class="strip"`) {
		t.Error("robin's empty page has tabs")
	}
}
