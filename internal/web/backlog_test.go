package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/store"
)

// fitsClient is alex's app with a backlog of films of 88 (recommended by
// Sam), 100, 118 and 181 minutes, a show of 47-minute episodes, a book,
// and a film of 90 minutes that comes out tomorrow.
func fitsClient(t *testing.T) *client {
	t.Helper()
	d := dbtest.Migrated(t)
	c := newApp(t, d)
	st := &store.Store{DB: d}
	ctx := t.Context()
	u, err := (&store.Shared{DB: d}).EnsureUser(ctx, alex, "")
	if err != nil {
		t.Fatal(err)
	}
	film := func(id int, title, released string, minutes int) int64 {
		t.Helper()
		a, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: "movie", Title: title, ReleaseDate: fuzzy.Date(released), Source: "tmdb",
			ExternalIDs: map[string]any{"tmdb": id}, Metadata: json.RawMessage(fmt.Sprintf(`{"runtime":%d,"overview":"About %s."}`, minutes, title))}, true)
		if err != nil {
			t.Fatal(err)
		}
		return a.EntryID
	}
	ferry := film(1, "Ferryman", "2022", 88)
	if err := st.AddRecommendation(ctx, u.ID, ferry, "Sam", "", "", "2026"); err != nil {
		t.Fatal(err)
	}
	film(2, "Long Way", "2020", 181)
	film(3, "Orchard", "2021", 118)
	show, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: "show", Title: "Signal Box", ReleaseDate: "2023", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 4}, Metadata: json.RawMessage(`{}`),
		Seasons: []store.CatalogSeason{{Number: 1, Title: "Season 1", ExternalIDs: map[string]any{"tmdb": 41}}}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := (&store.Shared{DB: d}).SetSeasonEpisodes(ctx, show.Seasons[0], json.RawMessage(`{"episodes":[
		{"episode_number":1,"air_date":"2023-01-01","runtime":47},{"episode_number":2,"air_date":"2023-01-08","runtime":47},{"episode_number":3,"air_date":"2023-01-15","runtime":47}]}`)); err != nil {
		t.Fatal(err)
	}
	film(5, "Harvest", "2021", 100)
	c.post("/add", form("type", "book", "title", "Atlas", "then", "backlog"))
	film(6, "Someday", "2026-10-25", 90)
	return c
}

var rowTitle = regexp.MustCompile(`<a class="title" data-hook="title" href="(/entries/\w+)">([^<]+)</a>`)

// listed are the titles of a page's rows, in order.
func listed(page string) []string {
	var out []string
	for _, m := range rowTitle.FindAllStringSubmatch(page, -1) {
		out = append(out, m[2])
	}
	return out
}

func TestFitsTonight(t *testing.T) {
	t.Parallel()
	c := fitsClient(t)
	all := []string{"Ferryman", "Long Way", "Orchard", "Signal Box", "Harvest", "Atlas", "Someday"}
	page := c.get("/backlog")
	if got := listed(page); !slices.Equal(got, all) {
		t.Fatalf("the backlog: %v", got)
	}
	contains(t, "lengths", page, "3h\u00a01min</span>", "1h\u00a058min</span>", `data-hook="sitting">47min an episode</span>`)
	if n := strings.Count(page, `data-hook="sitting"`); n != 6 {
		t.Errorf("%d rows say how long they take, want every one but the book", n)
	}
	contains(t, "menu", page, "Fits tonight", `<a href="/backlog" aria-current="true">Any length</a>`, `<a href="/backlog?fits=30">30min</a>`,
		`<a href="/backlog?fits=180">3h</a>`, `href="/backlog/surprise" data-sheet`)
	lacks(t, "any length", page, `data-hook="unknown"`, "no known length")

	page = c.get("/backlog?fits=100")
	if got := listed(page); !slices.Equal(got, []string{"Ferryman", "Signal Box", "Harvest"}) {
		t.Errorf("what fits in 1h 40min: %v", got)
	}
	contains(t, "filtered", page, "Fits in 1h\u00a040min", "1 more has no known length.", `href="/backlog/surprise?fits=100" data-sheet`,
		`href="/backlog?fits=100">All <span class="n">3</span>`, `href="/backlog?fits=100&amp;type=movie">Movies <span class="n">2</span>`,
		`<a href="/backlog?fits=120">2h</a>`, `<a href="/backlog">Any length</a>`, `name="fits" value="100"`)
	lacks(t, "filtered", page, "Books", `aria-current="true"`)

	// The type and the time keep each other.
	page = c.get("/backlog?type=movie&fits=120")
	if got := listed(page); !slices.Equal(got, []string{"Ferryman", "Orchard", "Harvest"}) {
		t.Errorf("films that fit in 2h: %v", got)
	}
	contains(t, "both", page, `<a href="/backlog?fits=120&amp;type=movie" aria-current="true">2h</a>`, `<a href="/backlog?type=movie">Any length</a>`,
		`href="/backlog?fits=120&amp;type=show">Shows`)
	lacks(t, "every film's length is known", page, `data-hook="unknown"`)

	// A move steps over what's hidden, and comes back to the same list.
	at := map[string]string{}
	for _, m := range rowTitle.FindAllStringSubmatch(page, -1) {
		at[m[2]] = m[1]
	}
	if loc := c.post(at["Harvest"]+"/move", form("move", "up", "type", "movie", "fits", "120", "back", "/backlog?fits=120&type=movie")); loc != "/backlog?fits=120&type=movie" {
		t.Errorf("moved, back to %s", loc)
	}
	c.post(at["Ferryman"]+"/move", form("move", "down", "fits", "100"))
	if got, want := listed(c.get("/backlog")), []string{"Long Way", "Harvest", "Ferryman", "Orchard", "Signal Box", "Atlas", "Someday"}; !slices.Equal(got, want) {
		t.Errorf("moved: %v, want %v", got, want)
	}

	// Nothing fits: the way back to any length keeps the type.
	page = c.get("/backlog?type=movie&fits=30")
	contains(t, "nothing fits", page, "Nothing fits.", `<a class="button primary" href="/backlog?type=movie">Any length</a>`, "Fits in 30min")
	lacks(t, "nothing to pick from", page, "/backlog/surprise")
	contains(t, "nothing fits, but", c.get("/backlog?fits=30"), "Nothing fits.", "1 more has no known length.")
	// What isn't a time doesn't filter.
	for _, v := range []string{"0", "-5", "none", "1441", "x"} {
		page := c.get("/backlog?fits=" + v)
		if got := listed(page); len(got) != len(all) {
			t.Errorf("?fits=%s lists %v", v, got)
		}
		contains(t, "?fits="+v, page, `<a href="/backlog" aria-current="true">Any length</a>`)
	}
	if got := listed(c.get("/backlog?fits=1440")); len(got) != len(all)-2 {
		t.Errorf("what fits in a day: %v", got)
	}
	// Out where it's tomorrow already.
	c.tz = "Pacific/Kiritimati"
	if got := listed(c.get("/backlog?fits=100")); !slices.Contains(got, "Someday") {
		t.Errorf("on the day it's out: %v", got)
	}
}

var (
	pickTitle = regexp.MustCompile(`<h1 id="surprise-title"><a href="(/entries/\w+)" data-hook="title">([^<]+)</a>`)
	pickNext  = regexp.MustCompile(`name="(seed|place)" value="(\w+)"`)
)

func TestSurpriseMe(t *testing.T) {
	t.Parallel()
	c := fitsClient(t)
	// Another one, until all that can be started have come up, then again.
	path, seen := "/backlog/surprise?fits=100&seed=7&place=0", []string{}
	var first string
	for i := range 4 {
		page := c.get(path)
		m := pickTitle.FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("pick %d: no title in %s", i, page)
		}
		contains(t, "pick", page, `href="`+m[1]+`/start"`, `data-hook="another"`, `name="fits" value="100"`, `data-say="`+m[2]+`"`, `href="/backlog?fits=100"`)
		if m[2] == "Ferryman" {
			contains(t, "a film", page, "Movie · 2022 · 1h\u00a028min", "Recommended by Sam", "About Ferryman.")
		}
		if m[2] == "Signal Box" {
			contains(t, "a show", page, "Show · 2023 · 47min an episode")
		}
		q := url.Values{"fits": {"100"}}
		for _, n := range pickNext.FindAllStringSubmatch(page, -1) {
			q.Set(n[1], n[2])
		}
		path = "/backlog/surprise?" + q.Encode()
		if i == 0 {
			first = m[2]
		}
		if i == 3 {
			if m[2] != first {
				t.Errorf("after them all came %s, want %s again", m[2], first)
			}
			break
		}
		seen = append(seen, m[2])
	}
	slices.Sort(seen)
	if want := []string{"Ferryman", "Harvest", "Signal Box"}; !slices.Equal(seen, want) {
		t.Errorf("picked %v, want each of %v", seen, want)
	}
	// Its address shows the same again.
	a, b := pickTitle.FindString(c.get("/backlog/surprise?seed=5&place=2")), pickTitle.FindString(c.get("/backlog/surprise?seed=5&place=2"))
	if a == "" || a != b {
		t.Errorf("the same address shows %q, then %q", a, b)
	}
	// Only one: no other to ask for.
	one := c.get("/backlog/surprise?type=show&seed=7&place=0")
	contains(t, "one", one, "Signal Box", `name="type" value="show"`)
	lacks(t, "one", one, `data-hook="another"`)
	for _, q := range []string{"type=comic", "fits=20", "type=live_event"} {
		page := c.get("/backlog/surprise?seed=7&place=0&" + q)
		contains(t, q, page, "There&#39;s nothing here to start yet.", `<a class="back" href="/backlog?`+q+`">`)
		lacks(t, q, page, `class="surprise"`, `class="button primary"`)
	}
	// An address that says no pick goes to one's, but for a sheet's,
	// which app.js fetches: it shows the pick.
	for _, q := range []string{"", "seed=5", "place=1", "seed=!&place=0", "seed=5&place=-1", "seed=5&place=1048577", "seed=5&place=99999999999999999999"} {
		w := c.req(http.MethodGet, "/backlog/surprise?type=movie&fits=100&"+q, nil)
		loc := w.Header().Get("Location")
		if w.Code != http.StatusSeeOther || !regexp.MustCompile(`^/backlog/surprise\?fits=100&place=0&seed=\w+&type=movie$`).MatchString(loc) {
			t.Errorf("?%s: %d to %s", q, w.Code, loc)
			continue
		}
		contains(t, "a first pick", c.get(loc), `name="place" value="1"`)
		sheet := *c
		sheet.mode = "cors"
		if page := sheet.get("/backlog/surprise?type=movie&fits=100&" + q); !pickTitle.MatchString(page) || !strings.Contains(page, `name="place" value="1"`) {
			t.Errorf("fetched ?%s isn't a first pick", q)
		}
	}
	contains(t, "the furthest", c.get("/backlog/surprise?seed=5&place=1048576"), `name="place" value="1048577"`)
	// An event waits for its day, so its tab has no pick to offer.
	c.post("/add", form("type", "live_event", "title", "Lanterns", "then", "backlog"))
	lacks(t, "events", c.get("/backlog?type=live_event"), "/backlog/surprise")
}
