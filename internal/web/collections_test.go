package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// A shared series says where it comes from, links there, and numbers
// its entries; the user's own collection of it doesn't. The entries the
// user hasn't added open Add's sheet, whose buttons add them from here.
func TestSharedSeries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := dbtest.Migrated(t)
	st := &store.Store{DB: d}
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, alex, "")
	if err != nil {
		t.Fatal(err)
	}
	a, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: "book", Title: "The Long Orbit", Source: "hardcover",
		ExternalIDs: map[string]any{"hardcover": 501, "hardcover_series": 77}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CollectEntry(ctx, u.ID, a.EntryID, "Orbit books", "series"); err != nil {
		t.Fatal(err)
	}
	m := func(id, n, title string) provider.SeriesMember {
		return provider.SeriesMember{Number: n, Candidate: provider.Candidate{Source: "hardcover", ID: id, Type: "book", Title: title}}
	}
	if _, err := (&store.Shared{DB: st.DB}).ApplySeries(ctx, "hardcover", "77", &provider.Series{Name: "Orbit Cycle", Slug: "orbit-cycle",
		Members: []provider.SeriesMember{m("501", "1", "The Long Orbit"), m("514", "1.5", "Between Stations"), m("520", "2", "Far Station")}}); err != nil {
		t.Fatal(err)
	}
	c := newApp(t, d)

	list := c.get("/collections")
	contains(t, "list", list, "Orbit Cycle", "Hardcover · 0 of 3 done", "Orbit books", "Series · 0 of 1 done",
		`href="/collections?show=yours">Yours <span class="n">1</span>`, `href="/collections?show=linked">Linked <span class="n">1</span>`)
	yours := c.get("/collections?show=yours")
	contains(t, "yours", yours, "Orbit books", `<a aria-current="page" href="/collections?show=yours">`, `name="show" value="yours"`)
	lacks(t, "yours", yours, "Orbit Cycle")
	linked := c.get("/collections?show=linked&q=orbit")
	contains(t, "linked", linked, "Orbit Cycle")
	lacks(t, "linked", linked, "Orbit books")
	shared := regexp.MustCompile(`href="(/collections/` + idRE + `)">Orbit Cycle`).FindStringSubmatch(list)[1]
	page := c.get(shared)
	contains(t, "shared page", page, `href="https://hardcover.app/series/orbit-cycle" target="_blank" rel="noreferrer"`,
		"View on Hardcover", "No. 1\n", "No. 1.5 · not in your library")
	own := regexp.MustCompile(`href="(/collections/` + idRE + `)">Orbit books`).FindStringSubmatch(list)[1]
	contains(t, "own page", c.get(own), "Book")
	lacks(t, "own page", c.get(own), "View on", "No. 1", "/track")

	tracks := regexp.MustCompile(`action="(`+shared+`/works/`+idRE+`/track)"`).FindAllStringSubmatch(page, -1)
	if len(tracks) != 2 {
		t.Fatalf("track forms %v", tracks)
	}
	contains(t, "sheet", page, "<h2>Between Stations</h2>", `value="backlog"`, `value="none"`)
	w := c.req(http.MethodPost, tracks[0][1], form("then", "backlog"))
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || loc != shared {
		t.Fatalf("backlog: %d to %s", w.Code, loc)
	}
	if m := toastOf(t, w); m != "toast.backlogged" {
		t.Errorf("toast %q", m)
	}
	start := c.post(tracks[1][1], form("then", "start"))
	if !strings.HasPrefix(start, "/entries/") || !strings.Contains(start, "/start?back="+url.QueryEscape(shared)) {
		t.Fatalf("start went to %s", start)
	}
	sheet := c.get(start)
	contains(t, "start sheet", sheet, `name="back" value="`+shared+`"`, `href="`+shared+`" data-leave`)
	entry, _, _ := strings.Cut(start, "?")
	if loc := c.post(entry, form("back", shared, "started_today", "1")); loc != shared {
		t.Errorf("started, then went to %s", loc)
	}
	contains(t, "after", c.get(shared), "Hardcover · 0 of 3 done")
	lacks(t, "after", c.get(shared), "/track")
}

// A followed series' news: out first, then announced; Backlog adds the
// entry, Skip and Stop following take the series away, its page follows
// it again.
func TestInboxSeries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := dbtest.Migrated(t)
	st := &store.Store{DB: d}
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, alex, "")
	if err != nil {
		t.Fatal(err)
	}
	add := func(id int, title string, series int) int64 {
		a, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: "book", Title: title, Source: "hardcover",
			ExternalIDs: map[string]any{"hardcover": id, "hardcover_series": series}}, false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.AddPass(ctx, u.ID, a.EntryID, store.PassInput{Status: "done", Finished: "2025-01"}); err != nil {
			t.Fatal(err)
		}
		return a.EntryID
	}
	add(501, "The Long Orbit", 77)
	add(601, "Salt Roads", 88)
	m := func(id, n, title, rel string) provider.SeriesMember {
		return provider.SeriesMember{Number: n, Candidate: provider.Candidate{Source: "hardcover", ID: id, Type: "book", Title: title, ReleaseDate: fuzzy.Date(rel)}}
	}
	orbit, err := (&store.Shared{DB: st.DB}).ApplySeries(ctx, "hardcover", "77", &provider.Series{Name: "Orbit Cycle", Members: []provider.SeriesMember{
		m("501", "1", "The Long Orbit", "2024-01-01"), m("511", "1.5", "Between Stations", "2026-02-01"), m("502", "2", "Wide Orbit", "2026-05-01"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	salt, err := (&store.Shared{DB: st.DB}).ApplySeries(ctx, "hardcover", "88", &provider.Series{Name: "Salt Roads", Members: []provider.SeriesMember{
		m("601", "1", "Salt Roads", "2023-01-01"), m("602", "2", "Salt Seas", ""),
	}})
	if err != nil {
		t.Fatal(err)
	}
	c := newApp(t, d)

	page := c.get("/inbox")
	contains(t, "inbox", page, "New in series", "Between Stations", "No. 1.5 · out ", "1 more · Orbit Cycle",
		"Salt Seas", "No. 2 · announced · Salt Roads", `action="/inbox/series/`+c.id(orbit.CollectionID)+`/skip"`)
	if strings.Index(page, "Between Stations") > strings.Index(page, "Salt Seas") {
		t.Error("announced before out")
	}
	next := regexp.MustCompile(`action="(/inbox/series/` + idRE + `/track)"`).FindStringSubmatch(page)[1]
	c.post(next, form("then", "backlog"))
	contains(t, "after backlogging", c.get("/inbox"), "Wide Orbit")
	contains(t, "backlog", c.get("/backlog"), "Between Stations")
	// Finished adds it before its sheet is saved, so that's said if the
	// sheet is closed instead.
	next = regexp.MustCompile(`action="(/inbox/series/` + idRE + `/track)"`).FindStringSubmatch(c.get("/inbox"))[1]
	w := c.req(http.MethodPost, next, form("then", "done"))
	if v := toastValues(t, w); v.Get("m") != "toast.added" || v.Get("t") != "Wide Orbit" || !strings.HasSuffix(w.Header().Get("Location"), "/finish?back=%2Finbox") {
		t.Errorf("finished: on to %q, toast %v", w.Header().Get("Location"), v)
	}

	c.post("/inbox/series/"+c.id(orbit.CollectionID)+"/skip", form())
	c.post("/inbox/series/"+c.id(salt.CollectionID)+"/unfollow", form())
	contains(t, "emptied", c.get("/inbox"), "Nothing new")
	coll := "/collections/" + c.id(salt.CollectionID)
	contains(t, "unfollowed page", c.get(coll), `name="follow" value="0" checked`, "Not following", "Following")
	c.post(coll+"/follow", form("follow", "1"))
	contains(t, "followed again", c.get("/inbox"), "Salt Seas")
	if w := c.req(http.MethodPost, "/inbox/series/"+c.id(salt.CollectionID+100)+"/skip", url.Values{}); w.Code != http.StatusNotFound {
		t.Errorf("a missing series: %d", w.Code)
	}
}

// "+ Collection" says whether the name joined a collection or started
// one; "+ Tag" offers the tags there are.
func TestCollectAndTagSay(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	a := c.post("/add", form("type", "book", "title", "The Long Orbit", "then", "none"))
	b := c.post("/add", form("type", "book", "title", "Far Station", "then", "none"))
	for _, step := range []struct{ entry, name, msg, title string }{
		{a, " Orbit  books", "toast.collection_new", "Orbit books"},
		{b, "À la nit", "toast.collection_new", "À la nit"},
		{b, "orbit BOOKS", "toast.collected", "Orbit books"},
		{b, "à la NIT", "toast.collected_already", "À la nit"},
		{b, "Orbit books", "toast.collected_already", "Orbit books"},
	} {
		w := c.req(http.MethodPost, step.entry+"/collections", form("name", step.name))
		if v := toastValues(t, w); v.Get("m") != step.msg || v.Get("t") != step.title {
			t.Errorf("collect %q: toast %v, want %s", step.name, v, step.msg)
		}
	}
	// Two saved apart whose names differ in such capitals only: it says
	// the one it adds to.
	apart := c.post("/collections", form("name", "By the sea", "kind", "custom"))
	c.post(apart+"/edit", form("name", "à la nit", "kind", "custom"))
	for _, msg := range []string{"toast.collected", "toast.collected_already"} {
		if v := toastValues(t, c.req(http.MethodPost, b+"/collections", form("name", "à la nit"))); v.Get("m") != msg || v.Get("t") != "à la nit" {
			t.Errorf("collecting to the one saved apart: toast %v, want %s", v, msg)
		}
	}
	c.post(a+"/tags", form("tag", "Cosy"))
	c.post(b+"/tags", form("tag", "cosy"))
	contains(t, "tag list", c.get(b), `list="my-tags"`, `<option value="Cosy">`, `href="/library?tag=`)
	lacks(t, "tag list", c.get(b), ">cosy</a>")
}

// Taps that change something leave a toast: removing a
// tag (with Undo), a season added by hand or a collection's title, and
// "Still on it this year", which says when the year already counts.
func TestQuietTapsSay(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := c.post("/add", form("type", "show", "title", "Paper Moons", "seasons", "1", "then", "none"))
	c.post(e+"/tags", form("tag", "cosy"))
	untag := regexp.MustCompile(`action="(` + e + `/tags/` + idRE + `/remove)"`).FindStringSubmatch(c.get(e))[1]
	w := c.req(http.MethodPost, untag, nil)
	if v := toastValues(t, w); v.Get("m") != "toast.untagged" || v.Get("t") != "cosy" || v.Get("e") == "" {
		t.Errorf("untag toast %v, want one with Undo", v)
	}

	c.post(e+"/seasons", form())
	remove := regexp.MustCompile(`action="(` + e + `/seasons/` + idRE + `/remove)"`).FindStringSubmatch(c.get(e))[1]
	if m := toastOf(t, c.req(http.MethodPost, remove, nil)); m != "toast.removed" {
		t.Errorf("season removal toast %q", m)
	}

	c.post(e+"/log", form("status", "in_progress", "ongoing", "1", "started_y", "2025"))
	if v := toastValues(t, c.req(http.MethodPost, e+"/still", nil)); v.Get("m") != "toast.still" || v.Get("s") != "2026" {
		t.Errorf("still toast %v", v)
	}
	if m := toastOf(t, c.req(http.MethodPost, e+"/still", nil)); m != "toast.still_counted" {
		t.Errorf("still again: toast %q", m)
	}

	c.post(e+"/collections", form("name", "Moons"))
	coll := regexp.MustCompile(`href="(/collections/` + idRE + `)"`).FindStringSubmatch(c.get(e))[1]
	out := regexp.MustCompile(`action="(` + coll + `/works/` + idRE + `/remove)"`).FindStringSubmatch(c.get(coll + "?edit=1"))[1]
	if v := toastValues(t, c.req(http.MethodPost, out, nil)); v.Get("m") != "toast.removed" || v.Get("t") != "Paper Moons" {
		t.Errorf("collection removal toast %v", v)
	}
}

// The sheet that fills a collection: it lists the library as a search
// finds it, keeps what's ticked whatever it shows, marks what's in
// already, and adds what's ticked.
func TestFillCollection(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	entry := map[string]string{}
	for title, typ := range map[string]string{"Paper Moons": "movie", "Glass Harbor": "book", "Night Ferry": "movie", "Harbor Lights": "book"} {
		entry[title] = strings.TrimPrefix(c.post("/add", form("type", typ, "title", title, "then", "none")), "/entries/")
	}
	coll := c.post("/collections", form("name", "Rainy day", "kind", "custom"))
	contains(t, "empty collection", c.get(coll), "Nothing in it yet.", `href="`+coll+`/add" data-sheet`)
	c.post("/entries/"+entry["Night Ferry"]+"/collections", form("name", "Rainy day"))
	lacks(t, "edited", c.get(coll+"?edit=1"), coll+"/add")

	tick := func(title string) string { return `name="entry" value="` + entry[title] + `"` }
	all := c.get(coll + "/add")
	contains(t, "sheet", all, "Add to Rainy day", tick("Paper Moons"), tick("Glass Harbor"), "Already in it", ">Add titles</button>")
	lacks(t, "sheet", all, tick("Night Ferry"), " checked", "Ticked too", "Show more")
	// What's ticked stays: in its row, or above when the search hides it.
	// What's in already, or isn't an entry, can't be.
	found := c.get(coll + "/add?q=harbor&entry=" + entry["Harbor Lights"] + "&entry=" + entry["Paper Moons"] + "&entry=" + entry["Paper Moons"] +
		"&entry=" + entry["Night Ferry"] + "&entry=x&entry=" + c.id(999))
	contains(t, "searched", found, tick("Glass Harbor")+` autocomplete`, tick("Harbor Lights")+` checked`, "Ticked too",
		tick("Paper Moons")+` checked autocomplete="off"><span>Paper Moons</span>`, ">Add 2 titles</button>")
	lacks(t, "searched", found, "Night Ferry")
	contains(t, "one ticked", c.get(coll+"/add?entry="+entry["Paper Moons"]), ">Add 1 title</button>")
	contains(t, "nothing found", c.get(coll+"/add?q=zzz"), "Nothing matches.")
	few := c.get(coll + "/add?n=2")
	contains(t, "two rows", few, `name="n" value="52"`, `data-grow="2"`)
	if n := strings.Count(few, `<li class="row"`); n != 2 {
		t.Errorf("%d rows, want 2", n)
	}

	w := c.req(http.MethodPost, coll+"/works", url.Values{"entry": {entry["Paper Moons"], entry["Night Ferry"], entry["Glass Harbor"]}})
	if v := toastValues(t, w); w.Header().Get("Location") != coll || v.Get("m") != "toast.collected" || v.Get("t") != "Rainy day" || v.Get("s") != "2 titles" {
		t.Errorf("filled: to %s, toast %v", w.Header().Get("Location"), v)
	}
	contains(t, "filled", c.get(coll), "0 of 3 done", "Paper Moons", "Glass Harbor")
	if m := toastOf(t, c.req(http.MethodPost, coll+"/works", form("entry", entry["Paper Moons"]))); m != "toast.collected_already" {
		t.Errorf("filled again: toast %q", m)
	}

	none := c.req(http.MethodPost, coll+"/works", form("q", "harbor"))
	if none.Code != http.StatusUnprocessableEntity {
		t.Fatalf("none ticked: %d", none.Code)
	}
	contains(t, "none ticked", none.Body.String(), "Tick at least one title.", `name="q" value="harbor"`, "Harbor Lights")
	for _, bad := range []string{"x", c.id(999)} {
		if w := c.req(http.MethodPost, coll+"/works", form("entry", bad)); w.Code != http.StatusNotFound {
			t.Errorf("entry %q: %d", bad, w.Code)
		}
	}
	for _, path := range []string{"/collections/x", "/collections/" + c.id(999)} {
		if w := c.req(http.MethodGet, path+"/add", nil); w.Code != http.StatusNotFound {
			t.Errorf("%s/add: %d", path, w.Code)
		}
		if w := c.req(http.MethodPost, path+"/works", form("entry", entry["Paper Moons"])); w.Code != http.StatusNotFound {
			t.Errorf("%s/works: %d", path, w.Code)
		}
	}
}

// With an empty library there's nothing to tick, and a shared
// collection isn't the user's to fill.
func TestFillCollectionRefused(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	c := newApp(t, d)
	coll := c.post("/collections", form("name", "Rainy day", "kind", "custom"))
	contains(t, "empty library", c.get(coll+"/add"), "Your library is empty.")

	st := &store.Store{DB: d}
	u, err := (&store.Shared{DB: d}).EnsureUser(t.Context(), alex, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddFromCatalog(t.Context(), u.ID, store.CatalogWork{Type: "book", Title: "The Long Orbit", Source: "hardcover",
		ExternalIDs: map[string]any{"hardcover": 501, "hardcover_series": 77}}, false); err != nil {
		t.Fatal(err)
	}
	orbit, err := (&store.Shared{DB: d}).ApplySeries(t.Context(), "hardcover", "77", &provider.Series{Name: "Orbit Cycle",
		Members: []provider.SeriesMember{{Number: "1", Candidate: provider.Candidate{Source: "hardcover", ID: "501", Type: "book", Title: "The Long Orbit"}}}})
	if err != nil {
		t.Fatal(err)
	}
	shared := "/collections/" + c.id(orbit.CollectionID)
	lacks(t, "shared", c.get(shared), shared+"/add")
	if w := c.req(http.MethodGet, shared+"/add", nil); w.Code != http.StatusNotFound {
		t.Errorf("filling a shared collection: %d", w.Code)
	}
}
