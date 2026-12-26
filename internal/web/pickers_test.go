package web

import (
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
)

// Home and the year page show one type at a time, from a strip of tabs.
func TestTypeStrips(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	book := strings.TrimSuffix(c.post("/add", form("type", "book", "title", "The Long Orbit", "then", "start")), "/start")
	c.post(book+"/log", form("status", "in_progress", "started_y", "2026"))
	c.post("/add", form("type", "game", "title", "Quiet Valley", "then", "backlog"))
	movie := strings.TrimSuffix(c.post("/add", form("type", "movie", "title", "Northbound", "then", "done")), "/log?status=done")
	c.post(movie+"/log", form("status", "done", "finished_y", "2026"))

	home := c.get("/")
	contains(t, "home", home, `href="/?type=book"`, `href="/?type=game"`, `href="/?type=movie"`, "The Long Orbit", "Quiet Valley", "Northbound")
	lacks(t, "home", home, "Whole backlog")
	games := c.get("/?type=game")
	contains(t, "home's games", games, "Quiet Valley", `aria-current="page" href="/?type=game"`)
	lacks(t, "home's games", games, "The Long Orbit", "Northbound")
	contains(t, "home's movies", c.get("/?type=movie"), "Northbound", `href="/rate?type=movie"`)

	// The year in review's type bars lead to that type in that year.
	review := c.get("/stats/2026")
	contains(t, "year in review", review, `href="/library?type=movie&amp;year_from=2026&amp;year_to=2026"`, `href="/library?year_from=2026&year_to=2026&sort=type"`)
	year := c.get("/library?type=movie&year_from=2026&year_to=2026")
	contains(t, "year's movies", year, "Northbound")
	lacks(t, "year's movies", year, "The Long Orbit")
	contains(t, "year, all", c.get("/library?year_from=2026&year_to=2026&sort=type"), "Northbound", "The Long Orbit")
}

// The library hides (and ignores) filters that don't fit the types
// picked; "Unscored only" overrides the score range.
func TestLibraryFiltersFitTypes(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	book := strings.TrimSuffix(c.post("/add", form("type", "book", "title", "The Long Orbit", "then", "start")), "/start")
	c.post(book+"/log", form("status", "in_progress", "started_y", "2026", "format", "audio"))

	contains(t, "all types", c.get("/library"), `data-types="game">`)
	books := c.get("/library?type=book")
	contains(t, "books", books, `data-types="game" hidden>`, `data-types="show" hidden>`)
	lacks(t, "books", books, `data-types="movie show book comic podcast live_event other" hidden`)
	contains(t, "platform ignored for books", c.get("/library?type=book&platform=Switch"), "The Long Orbit")
	contains(t, "service ignored for books", c.get("/library?type=book&service=steam"), "The Long Orbit")
	contains(t, "a service no longer used", c.get("/library?type=game&service=gog"), `name="service" value="gog" checked`)
	game := strings.TrimSuffix(c.post("/add", form("type", "game", "title", "Moss Circuit", "then", "start")), "/start")
	c.post(game+"/log", form("status", "in_progress", "started_y", "2026", "service", "gog"))
	if n := strings.Count(c.get("/library?type=game&service=gog"), `name="service" value="gog"`); n != 1 {
		t.Errorf("a service in use is listed %d times", n)
	}
	contains(t, "unknown service ignored", c.get("/library?service=nope"), "The Long Orbit")
	contains(t, "score ignored when unscored", c.get("/library?unscored=1&score_min=9"), "The Long Orbit")
	if all, junk := c.get("/library?count=1"), c.get("/library?count=1&score_min=-13&score_max=abc&year_from=0"); junk != all {
		t.Errorf("out-of-range filters count %q, want them ignored (%q)", junk, all)
	}

	// Seasons are asked of shows only.
	contains(t, "add a movie", c.get("/add?type=movie"), `data-types="show" hidden>`)
	lacks(t, "add a show", c.get("/add?type=show"), `data-types="show" hidden>`)
}

// Settings save as they change, list providers A–Z, and leave the
// version to the last line of About.
func TestSettingsPage(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	c := newApp(t, d, withSources(&fakeSource{}, manySource{}), func(c *Config) { c.Version = "9.9.9" })
	page := c.get("/settings")
	contains(t, "settings", page, "data-autosave", "data-save", `data-hook="account"`, ">"+alex+"</span>")
	lacks(t, "settings", page, "brand-mono", "podcastindex.svg")
	if i, j := strings.Index(page, ">IGDB<"), strings.Index(page, ">TMDB<"); i < 0 || j < 0 || i > j {
		t.Errorf("providers not A–Z: IGDB at %d, TMDB at %d", i, j)
	}
	if n := strings.Count(page, "9.9.9"); n != 1 {
		t.Errorf("version shown %d times, want once (About)", n)
	}
}

// A long description starts folded, with More and Less; a short one is
// just shown.
func TestLongDescription(t *testing.T) {
	t.Parallel()
	c, _, _ := newCatalogClient(t, &fakeSource{})
	entry := c.post("/add/catalog", form("source", "tmdb", "id", "101", "type", "movie", "then", "none"))
	contains(t, "long", c.get(entry), `<details class="description" data-hook="description"><summary><span class="text">A ferry crew heads north.`,
		`<span class="toggle more" data-hook="show-more">More</span>`, `<span class="toggle less" data-hook="show-less">Less</span>`)
	for in, want := range map[string]bool{"Short.": false, strings.Repeat("x", 161): true, "a\nb\nc": true, "a\nb": false} {
		if got := longText(in); got != want {
			t.Errorf("longText(%q) = %v", in, got)
		}
	}
}

// None, next to Any, finds what lacks a field: picked in the sheet,
// named in its chip, kept by a saved view, and ignored for types without
// the field.
func TestLibraryNone(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	add := func(typ, title string, fields ...string) {
		t.Helper()
		entry := strings.TrimSuffix(c.post("/add", form("type", typ, "title", title, "then", "start")), "/start")
		c.post(entry+"/log", form(append([]string{"status", "done"}, fields...)...))
	}
	add("game", "Moss Circuit")
	add("game", "Tin Harbor", "finished_y", "2025", "service", "gog", "platform", "PC", "completion", "beaten", "hours", "9")
	add("book", "The Long Orbit")
	add("live_event", "The Glass Opera")

	for _, tc := range []struct{ query, chip, field, has, other string }{
		{"service=none", "No service", `name="service" value="none" checked`, "Moss Circuit", "book"},
		{"platform=none", "No platform", `<option value="none" selected>None</option>`, "Moss Circuit", "book"},
		{"completion=none", "No completion", `<option value="none" selected>None</option>`, "Moss Circuit", "book"},
		{"no_hours=1", "No hours", `name="no_hours" value="1" checked`, "Moss Circuit", "book"},
		{"no_finish=1", "No finish date", `name="no_finish" value="1" checked`, "Moss Circuit", "board_game"},
		{"format=none", "No format", `<option value="none" selected>None</option>`, "The Long Orbit", "game"},
		{"city=none", "No city", `<option value="none" selected>None</option>`, "The Glass Opera", "game"},
	} {
		page := c.get("/library?" + tc.query)
		contains(t, tc.query, page, tc.has, tc.field, `aria-label="Remove filter: `+tc.chip+`"`, `<details class="more-filters" open>`)
		lacks(t, tc.query, page, "Tin Harbor")
		if name, value, _ := strings.Cut(tc.query, "="); value == "none" && name != "service" {
			_, sel, _ := strings.Cut(page, `<select name="`+name+`">`)
			sel, _, _ = strings.Cut(sel, "</select>")
			contains(t, name+"'s own select", sel, `<option value="none" selected>`)
			if n := strings.Count(page, `<option value="none" selected>`); n != 1 {
				t.Errorf("%s: None picked in %d selects", tc.query, n)
			}
		}
		lacks(t, tc.query+" for a type without it", c.get("/library?type="+tc.other+"&"+tc.query), "Remove filter: "+tc.chip)
		if loc := c.post("/views", form("name", "view "+tc.query, "query", tc.query)); loc != "/library?"+tc.query {
			t.Errorf("%s saved as %s", tc.query, loc)
		}
	}
	// A value still has its own chip, and None only the one.
	contains(t, "values", c.get("/library?service=gog&platform=PC"), "Tin Harbor", `aria-label="Remove filter: GOG"`, `aria-label="Remove filter: PC"`)
	if n := strings.Count(c.get("/library?service=none&platform=none"), `aria-label="Remove filter: `); n != 2 {
		t.Errorf("%d chips for two filters", n)
	}
	contains(t, "service summary", c.get("/library?service=none"), `<summary data-hook="service"><span>None</span>`)

	// Typed, "none" is the same choice, once.
	add("game", "Pale Orchard", "platform", "None")
	typed := c.get("/library?platform=none")
	contains(t, "typed none", typed, "Pale Orchard", "Moss Circuit")
	lacks(t, "typed none", typed, "<option>None</option>")
	// A view saved for the typed one finds the same, and the sheet keeps it.
	old := c.get("/library?platform=None")
	contains(t, "typed None", old, "Pale Orchard", "Moss Circuit", `aria-label="Remove filter: No platform"`, `<option value="none" selected>None</option>`)

	// A pick outlives its field being hidden, for when the type is back.
	contains(t, "hidden pick", c.get("/library?type=book&platform=PC"), "<option selected>PC</option>")

	// Any and None are one choice each.
	for query, value := range map[string]string{"": "", "?service=none": "none"} {
		if n := strings.Count(c.get("/library"+query), `name="service" value="`+value+`"`); n != 1 {
			t.Errorf("service %q is listed %d times", value, n)
		}
	}

	// None is there before any value of the field is.
	empty := newClient(t).get("/library")
	for _, name := range []string{"service", "platform", "format", "city"} {
		contains(t, name+" unused", empty, `name="`+name+`"`)
	}
}
