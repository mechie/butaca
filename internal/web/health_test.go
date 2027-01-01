package web

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// A row with a wrong date says which, a line each, the season on the
// first, and why.
func TestHealthDates(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := dbtest.Migrated(t)
	st := &store.Store{DB: d}
	u, err := (&store.Shared{DB: d}).EnsureUser(ctx, alex, "")
	if err != nil {
		t.Fatal(err)
	}
	pass := func(entry store.NewEntry, in store.PassInput) {
		t.Helper()
		id, err := st.AddEntry(ctx, u.ID, entry)
		if err != nil {
			t.Fatal(err)
		}
		if entry.Seasons > 0 {
			if err := d.QueryRowContext(ctx, `SELECT max(s.id) FROM works s JOIN library_entries e ON e.work_id = s.parent_id
				WHERE e.id = ?`, id).Scan(&in.SeasonID); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := st.AddPass(ctx, u.ID, id, in); err != nil {
			t.Fatal(err)
		}
	}
	pass(store.NewEntry{Type: "movie", Title: "Ahead"}, store.PassInput{Status: "done", Started: "2020-01-02", Finished: "2998-03-04"})
	pass(store.NewEntry{Type: "show", Title: "Two Seasons", ReleaseDate: "2015", Seasons: 2},
		store.PassInput{Status: "done", Started: "2013-05-06", Finished: "2014-07-08"})

	// Each date with what's wrong with it: the start is early, the finish
	// still to come.
	pass(store.NewEntry{Type: "book", Title: "Two Wrongs", ReleaseDate: "2020"}, store.PassInput{Status: "done", Started: "2019-02", Finished: "2998"})

	c := newApp(t, d)
	c.lang = "en"
	_, page, _ := strings.Cut(c.get("/health?show=dates"), `id="health-rows"`)
	var lines []string
	for _, m := range regexp.MustCompile(`<span class="meta">(.*?)</span>`).FindAllStringSubmatch(page, -1) {
		lines = append(lines, m[1])
	}
	want := []string{"Finished 4 Mar 2998", "S2 · Started 6 May 2013", "Finished 8 Jul 2014", "before it came out (2015)",
		"Started Feb 2019", "before it came out (2020)", "Finished 2998"}
	if !slices.Equal(lines, want) {
		t.Errorf("the rows say %q, want %q", lines, want)
	}
}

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
		`href="/passes/`+c.id(early)+`/edit"`, "Started 30 Dec 2023", "before it came out (8 Mar 2024)",
		// People: merged, the lower ID kept on a tie.
		`href="/people/`+c.id(zoe)+`/merge?from=`+c.id(zoe2)+`"`, "Zoë and Zoe",
		// Twice: merged, the one with more logged kept, or the provider's of
		// one entered by hand.
		`href="/entries/`+c.id(northbound)+`/merge?from=`+c.id(again)+`"`, "TMDB, 2024", `href="/entries/`+c.id(ferry)+`/merge?from=`+c.id(ferryHand)+`"`,
		`<span class="meta">TMDB, 2019</span>`, `<span class="meta">Entered by hand</span>`,
		// Coverless custom works: the edit form, which takes a cover.
		`href="/entries/`+c.id(books[0])+`/edit" aria-describedby="health-covers-`+c.id(books[0])+`">Add cover`,
		`id="health-covers-`+c.id(books[0])+`" href="/entries/`+c.id(books[0])+`"`,
		// Each says what it isn't, from its ⋯.
		`action="/health/dismiss"`, `name="check" value="covers"`, "Not a problem",
		// Four coverless (the books and the ferry by hand), three shown.
		`href="/health?show=covers">See all 4`)
	// Finished once it was out: that date isn't the wrong one.
	lacks(t, "health, all checks", page, `data-hook="grow"`, `href="/entries/`+c.id(northbound)+`/edit"`, "Finished 2 Jan 2024")

	// One check, whole, as it's scrolled.
	covers := c.get("/health?show=covers&n=2")
	contains(t, "covers", covers, `aria-current="page" href="/health?show=covers"`, "Book One", "Book Three", `data-hook="grow"`)
	lacks(t, "covers", covers, "Zoë", "Book Two", "things to look at", "See all")
	more := c.get("/health?show=covers&n=4&from=2")
	contains(t, "covers, more", more, "Book Two", `href="/entries/`+c.id(ferryHand)+`/edit"`)
	// The rows the next batch joins hold its list only, not the heading again.
	if _, rows, _ := strings.Cut(more, `id="health-rows"`); strings.Contains(rows, "<h2>") {
		t.Error("the next batch's rows repeat the check's heading")
	}
	contains(t, "covers, more", more, "<h2>No cover</h2>")
	contains(t, "people", c.get("/health?show=people"), "Zoë and Zoe")
	lacks(t, "people", c.get("/health?show=people"), "Northbound")
	contains(t, "unknown check", c.get("/health?show=nonsense"), `list-count">8 things to look at`)
	// Without images no cover can be added: no such check.
	lacks(t, "without images", newApp(t, d, withSources(src)).get("/health"), "show=covers", "Add cover")

	lacks(t, "nothing dismissed", page, "dismissed=1")

	// Not a problem: the row leaves for Dismissed, the others stay.
	w := c.req(http.MethodPost, "/health/dismiss", form("check", "covers", "a", c.id(books[0]), "show", "covers"))
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || loc != "/health?show=covers" {
		t.Fatalf("dismiss: %d %s", w.Code, loc)
	}
	if v := toastValues(t, w); v.Get("m") != "toast.health_dismissed" || v.Get("t") != "Book One" || v.Get("e") != "" {
		t.Errorf("dismiss toast %v", v)
	}
	// A long list stays as long as it had grown.
	contains(t, "grown", c.get("/health?show=covers&n=60"), `name="n" value="60"`)
	w = c.req(http.MethodPost, "/health/dismiss", form("check", "covers", "a", c.id(books[1]), "show", "covers", "n", "60"))
	if loc := w.Header().Get("Location"); loc != "/health?n=60&show=covers" {
		t.Errorf("dismissing from a grown list: %s", loc)
	}
	c.post("/health/restore", form("check", "covers", "a", c.id(books[1])))
	// A pair, named either way round.
	w = c.req(http.MethodPost, "/health/dismiss", form("check", "people", "a", c.id(zoe2), "b", c.id(zoe)))
	if v := toastValues(t, w); w.Header().Get("Location") != "/health" || v.Get("t") != "Zoë and Zoe" {
		t.Errorf("dismiss people: %s %v", w.Header().Get("Location"), v)
	}
	page = c.get("/health")
	contains(t, "after dismissing", page, `href="/health?dismissed=1">Dismissed <span class="n">2</span>`,
		`list-count">6 things to look at`, "Book Two")
	lacks(t, "after dismissing", page, `href="/entries/`+c.id(books[0])+`/edit"`, "show=people", "Zoë")
	gone := c.get("/health?dismissed=1")
	contains(t, "dismissed", gone, `aria-current="page" href="/health?dismissed=1"`, "You said these", "Book One", "Zoë and Zoe",
		`action="/health/restore"`, `name="dismissed" value="1"`, "Show again")
	lacks(t, "dismissed", gone, "Book Two", "Northbound", "things to look at")
	contains(t, "dismissed, one check", c.get("/health?show=covers&dismissed=1"), "Book One")
	lacks(t, "dismissed, one check", c.get("/health?show=covers&dismissed=1"), "Zoë")

	// Not found: another user's, no such problem, the wrong shape.
	for _, f := range []url.Values{
		form("check", "covers", "a", c.id(northbound)), form("check", "expired", "a", c.id(books[1])),
		form("check", "people", "a", c.id(zoe)), form("check", "covers"),
	} {
		if w := c.req(http.MethodPost, "/health/dismiss", f); w.Code != http.StatusNotFound {
			t.Errorf("dismiss %v: %d", f, w.Code)
		}
	}
	if w := c.as(robin).req(http.MethodPost, "/health/dismiss", form("check", "covers", "a", c.id(books[1]))); w.Code != http.StatusNotFound {
		t.Errorf("robin dismissing alex's: %d", w.Code)
	}
	// Nothing of robin's to show again: back to the page, alex's untouched.
	if w := c.as(robin).req(http.MethodPost, "/health/restore", form("check", "covers", "a", c.id(books[0]))); w.Code != http.StatusSeeOther {
		t.Errorf("robin showing alex's: %d", w.Code)
	}
	contains(t, "robin showing alex's", c.get("/health"), `Dismissed <span class="n">2</span>`)

	// Shown again.
	w = c.req(http.MethodPost, "/health/restore", form("check", "covers", "a", c.id(books[0]), "dismissed", "1"))
	if v := toastValues(t, w); w.Header().Get("Location") != "/health?dismissed=1" || v.Get("m") != "toast.health_restored" || v.Get("t") != "Book One" {
		t.Errorf("restore: %s %v", w.Header().Get("Location"), v)
	}
	// Pressed twice, or from another tab: the page, with nothing to say.
	w = c.req(http.MethodPost, "/health/restore", form("check", "covers", "a", c.id(books[0]), "dismissed", "1"))
	if v := toastValues(t, w); w.Header().Get("Location") != "/health?dismissed=1" || v.Get("m") != "" {
		t.Errorf("restoring twice: %d %s %v", w.Code, w.Header().Get("Location"), v)
	}
	contains(t, "shown again", c.get("/health"), `href="/entries/`+c.id(books[0])+`/edit"`, `Dismissed <span class="n">1</span>`)
	// Shown again once it's no longer a problem: back, with nothing to say.
	c.post("/health/dismiss", form("check", "covers", "a", c.id(books[1])))
	if _, err := d.ExecContext(t.Context(), `UPDATE works SET cover_path = ? WHERE id = (SELECT work_id FROM library_entries WHERE id = ?)`,
		strings.Repeat("c", 26)+".jpg", books[1]); err != nil {
		t.Fatal(err)
	}
	w = c.req(http.MethodPost, "/health/restore", form("check", "covers", "a", c.id(books[1])))
	if v := toastValues(t, w); w.Code != http.StatusSeeOther || v.Get("m") != "" {
		t.Errorf("restoring what's fixed: %d, toast %v", w.Code, v)
	}
	c.post("/health/restore", form("check", "people", "a", c.id(zoe), "b", c.id(zoe2)))
	contains(t, "none dismissed", c.get("/health?dismissed=1"), "Nothing dismissed.")

	// The last of a check dismissed from its own list: all checks, as they are.
	if loc := c.req(http.MethodPost, "/health/dismiss", form("check", "dates", "a", c.id(early), "show", "dates")).Header().Get("Location"); loc != "/health?show=dates" {
		t.Errorf("dismissing the last date: %s", loc)
	}
	contains(t, "a check with none left", c.get("/health?show=dates"), `aria-current="page" href="/health"`, `things to look at`, "Book One")
	contains(t, "dismissed, a check with none", c.get("/health?show=covers&dismissed=1"), `aria-current="page" href="/health?dismissed=1"`, "Northbound")
	// A batch asked for after the last went (from another tab): the check's rows, empty.
	batch := c.get("/health?show=dates&n=60&from=1")
	if _, rows, ok := strings.Cut(batch, `id="health-rows"`); !ok || strings.Contains(rows, "Book One") || strings.Contains(rows, "<li") {
		t.Errorf("a batch of a check with none left: %v, %q", ok, rows)
	}
	c.post("/health/restore", form("check", "dates", "a", c.id(early)))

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
