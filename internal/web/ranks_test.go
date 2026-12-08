package web

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

func TestYearRanking(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	ids := map[string]string{} // title → entry ID
	for _, b := range []struct{ title, score string }{{"Amber Lines", "6"}, {"Brass Tide", "9"}, {"Cold Lantern", "7"}} {
		e := c.post("/add", form("type", "book", "title", b.title, "then", "none"))
		c.post(e+"/log", form("status", "done", "finished_y", "2024", "score", b.score))
		ids[b.title] = strings.TrimPrefix(e, "/entries/")
	}
	const page = "/year/2024/rank/book"
	act := func(title, what string, kv ...string) string {
		t.Helper()
		return c.post(page+"/"+ids[title]+"/"+what, form(kv...))
	}
	ranked := func() []string {
		t.Helper()
		b := c.get(page)
		list := b[strings.Index(b, "data-reorder"):]
		if i := strings.Index(list, "</ol>"); i >= 0 {
			list = list[:i]
		}
		var out []string
		for _, m := range regexp.MustCompile(`#(\d)</span>\s*(?:<img[^>]*>|<span class="thumb.*?</span>)\s*<span class="row-main">\s*<a class="title" data-hook="title" href="/entries/`+idRE+`">([^<]+)</a>`).FindAllStringSubmatch(list, -1) {
			out = append(out, m[1]+" "+m[2])
		}
		return out
	}

	// The year in review links each type's ranking; nothing is ranked yet.
	year := c.get("/stats/2024")
	contains(t, "year in review", year, `href="`+page+`"`)
	lacks(t, "year in review", year, ", #1")
	b := c.get(page)
	contains(t, "empty ranking", b, "Book ranking, 2024", "Nothing ranked yet", "Not ranked")

	if loc := act("Amber Lines", "add"); loc != page {
		t.Errorf("after adding: %s", loc)
	}
	act("Cold Lantern", "add")
	act("Brass Tide", "add")
	if got := strings.Join(ranked(), ", "); got != "1 Amber Lines, 2 Cold Lantern, 3 Brass Tide" {
		t.Errorf("added: %s", got)
	}
	act("Brass Tide", "move", "move", "top")
	act("Amber Lines", "move", "move", "down")
	if got := strings.Join(ranked(), ", "); got != "1 Brass Tide, 2 Cold Lantern, 3 Amber Lines" {
		t.Errorf("moved: %s", got)
	}
	// A drag from app.js: above another row.
	w := c.req(http.MethodPost, page+"/"+ids["Amber Lines"]+"/move", form("before", ids["Brass Tide"]))
	if w.Code != http.StatusSeeOther {
		t.Errorf("drop: %d", w.Code)
	}
	if got := strings.Join(ranked(), ", "); got != "1 Amber Lines, 2 Brass Tide, 3 Cold Lantern" {
		t.Errorf("dropped: %s", got)
	}
	if w := c.req(http.MethodPost, page+"/"+ids["Amber Lines"]+"/move", form("before", "nonsense")); w.Code != http.StatusNotFound {
		t.Errorf("drop above nonsense: %d", w.Code)
	}
	if got := strings.Join(ranked(), ", "); got != "1 Amber Lines, 2 Brass Tide, 3 Cold Lantern" {
		t.Errorf("drop above nonsense moved: %s", got)
	}
	contains(t, "drag markup", c.get(page), "data-reorder", `data-move="`+page+"/"+ids["Amber Lines"]+`/move"`)

	// The year in review's best is the ranking's first.
	year = c.get("/stats/2024")
	contains(t, "year in review", year, "Amber Lines, Score 6, First in your ranking")
	if strings.Contains(year, "Brass Tide, Score") {
		t.Error("the year in review shows more than the type's first")
	}

	act("Brass Tide", "remove")
	if got := strings.Join(ranked(), ", "); got != "1 Amber Lines, 2 Cold Lantern" {
		t.Errorf("removed: %s", got)
	}
	contains(t, "unranked", c.get(page), `action="`+page+"/"+ids["Brass Tide"]+`/add"`)

	// Bad paths and other users get 404s, and change nothing.
	for _, p := range []string{"/year/2024/rank/novel", "/year/99/rank/book", "/year/2024/rank/movie/" + ids["Amber Lines"] + "/add"} {
		method := http.MethodGet
		if strings.HasSuffix(p, "/add") {
			method = http.MethodPost
		}
		if w := c.req(method, p, form()); w.Code != http.StatusNotFound {
			t.Errorf("%s %s: %d", method, p, w.Code)
		}
	}
	robin := c.as("robin@example.com")
	if b := robin.get(page); strings.Contains(b, "Amber Lines") {
		t.Error("another user sees the ranking")
	}
	for _, what := range []string{"add", "remove", "move"} {
		w := robin.req(http.MethodPost, page+"/"+ids["Cold Lantern"]+"/"+what, form("move", "top"))
		if w.Code != http.StatusNotFound {
			t.Errorf("another user's %s: %d", what, w.Code)
		}
	}
	if got := strings.Join(ranked(), ", "); got != "1 Amber Lines, 2 Cold Lantern" {
		t.Errorf("after another user's tries: %s", got)
	}
}
