package web

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

func TestYearRanking(t *testing.T) {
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
		for _, m := range regexp.MustCompile(`#(\d)</span>\s*(?:<img[^>]*>|<span class="thumb"></span>)\s*<span class="row-main">\s*<a class="title" href="/entries/`+idRE+`">([^<]+)</a>`).FindAllStringSubmatch(list, -1) {
			out = append(out, m[1]+" "+m[2])
		}
		return out
	}

	// The year page links each type's ranking; nothing is ranked yet.
	year := c.get("/year/2024")
	contains(t, "year page", year, `href="`+page+`"`)
	lacks(t, "year page", year, "?sort=rank", `class="rank"`)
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
	// A drag from app.js: above another row, no page back.
	w := c.req(http.MethodPost, page+"/"+ids["Amber Lines"]+"/move", form("before", ids["Brass Tide"], "js", "1"))
	if w.Code != http.StatusNoContent {
		t.Errorf("drop: %d", w.Code)
	}
	if got := strings.Join(ranked(), ", "); got != "1 Amber Lines, 2 Brass Tide, 3 Cold Lantern" {
		t.Errorf("dropped: %s", got)
	}
	contains(t, "drag markup", c.get(page), "data-reorder", `data-move="`+page+"/"+ids["Amber Lines"]+`/move"`)

	// The year page shows places and sorts by them on request; by score
	// otherwise.
	year = c.get("/year/2024")
	contains(t, "year page", year, `<span class="rank">#1</span>`, `href="/year/2024?sort=rank"`)
	pos := func(body, title string) int { return strings.Index(body, title+"</a>") }
	if !(pos(year, "Brass Tide") < pos(year, "Cold Lantern") && pos(year, "Cold Lantern") < pos(year, "Amber Lines")) {
		t.Error("the year page isn't sorted by score")
	}
	byRank := c.get("/year/2024?sort=rank")
	if !(pos(byRank, "Amber Lines") < pos(byRank, "Brass Tide") && pos(byRank, "Brass Tide") < pos(byRank, "Cold Lantern")) {
		t.Error("the year page isn't sorted by rank")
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
