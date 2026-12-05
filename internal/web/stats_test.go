package web

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

func TestStatsEmpty(t *testing.T) {
	c := newClient(t)
	contains(t, "empty review", c.get("/stats"), "Nothing logged in this year.", `href="/stats/all"`)
	contains(t, "empty all time", c.get("/stats/all"), "Nothing logged yet.", "No recommendations yet.", "Nothing stalled.")
	contains(t, "tab bar", c.get("/"), `href="/stats"`)
	contains(t, "empty past review", c.get("/stats/2025"), "Nothing logged in this year.", `<a href="/stats/2025" aria-current="page">`)
	for _, p := range []string{"/stats/999", "/stats/abc", "/stats/3000", "/year/abc"} {
		if w := c.req(http.MethodGet, p, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	// The old year pages are the year in review now.
	for from, to := range map[string]string{"/year": "/stats", "/year/2025": "/stats/2025"} {
		if w := c.req(http.MethodGet, from, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != to {
			t.Errorf("%s: %d to %q, want %s", from, w.Code, w.Header().Get("Location"), to)
		}
	}
}

func TestStats(t *testing.T) {
	c := newClient(t)
	movie := c.post("/add", form("type", "movie", "title", "Northbound", "then", "none"))
	c.post(movie+"/log", form("status", "done", "finished_y", "2025", "score", "8", "companions", "Sam", "recommender", "Riley"))
	c.post(movie+"/log", form("status", "done", "finished_y", "2026", "score", "9", "companions", "Sam"))
	book := c.post("/add", form("type", "book", "title", "Salt Roads", "then", "none"))
	c.post(book+"/log", form("status", "done", "finished_y", "2025"))
	game := c.post("/add", form("type", "board_game", "title", "Harbor Lights", "then", "none"))
	c.post(game+"/plays", form("date", "2025", "outcome", "competitive", "played", "1", "won", "1", "players", "Jordan"))
	c.post(game+"/plays", form("date", "2025", "outcome", "coop_loss", "played", "1", "players", "Jordan, Sam"))
	waiting := c.post("/add", form("type", "game", "title", "Tidebreaker", "then", "backlog"))
	c.post(waiting+"/recommendations", form("people", "Riley"))
	stuck := c.post("/add", form("type", "game", "title", "Ember Road", "then", "none"))
	c.post(stuck+"/log", form("status", "paused", "started_y", "2021"))
	for _, title := range []string{"Night Tide", "Quiet Hours", "Low Orbit", "Paper Moons"} {
		e := c.post("/add", form("type", "game", "title", title, "then", "none"))
		c.post(e+"/log", form("status", "paused", "started_y", "2020"))
	}

	all := c.get("/stats/all")
	contains(t, "all time", all,
		// Per year, each year linking to its review and each segment to the library.
		`href="/stats/2025"`, `href="/library?type=movie&year_from=2025&year_to=2025"`, `class="t-board_game"`,
		// Riley recommended two things; one consumed. Nobody has 3 scored
		// picks, so no averages yet.
		"2 recommended", "got to 1 of 2 (50%)", "Averages show once 3",
		// Stalled: the oldest few, then all of them.
		"Night Tide", "last touched 2020", `href="/stats/all?stalled=all#stalled"`, "All 5")
	lacks(t, "all time", all, "average ", "Ember Road")
	contains(t, "all stalled", c.get("/stats/all?stalled=all"), "Ember Road", "last touched 2021")

	// The year in review.
	review := c.get("/stats/2025")
	contains(t, "review", review,
		`<a href="/stats/2025" aria-current="page">`, "<strong>3</strong> titles",
		`href="/library?type=movie&amp;year_from=2025&amp;year_to=2025"`, "Movies", "Books", "Board games",
		`href="/library?year_from=2025&year_to=2025&sort=type"`,
		// The best of the year, by the year's score (not 2026's 9): nothing ranked.
		"Northbound, Score 8", `href="/year/2025/rank/book"`,
		// People: Sam on a pass and a play; Jordan at two plays, both new.
		"Sam</a><span class=\"n\">2 times", "Jordan</a><span class=\"n\">2 times", "Movies 1 · Board games 1", "New this year",
		// Scores: the book and the board game have none.
		"1 of 3 finished titles scored", `href="/rate?year=2025"`, "Not enough scores yet",
		// Board games in numbers.
		"Won, 1 of 2", "Harbor Lights", "2 plays", "won 50%")
	lacks(t, "review", review, "Salt Roads, Score", "more than", "fewer than", "Revisited")
	if !regexp.MustCompile(`href="/library\?companion=` + idRE + `&year_from=2025&year_to=2025">Sam<`).MatchString(review) {
		t.Error("a companion doesn't lead to the titles with them that year")
	}
	review26 := c.get("/stats/2026")
	contains(t, "2026 review", review26, "2 fewer than 2025", "Revisited", "Northbound, Score 9")
	contains(t, "this year's review", c.get("/stats"), "<strong>1</strong> title so far", "2 fewer than 2025")

	// Ranking a book makes it the year's best, in ranking order.
	c.post("/year/2025/rank/book/"+strings.TrimPrefix(book, "/entries/")+"/add", form())
	contains(t, "review with a ranking", c.get("/stats/2025"), "Salt Roads, #1")

	// Another user sees none of it.
	robin := c.as("robin@example.com")
	lacks(t, "other user's stats", robin.get("/stats/all"), "Sam", "Northbound", "Harbor Lights", "Ember Road", "Riley")
	contains(t, "other user's stats", robin.get("/stats/all"), "Nothing logged yet.")
	if n := len(regexp.MustCompile(`/people/`+idRE+`|companion=`).FindAllString(robin.get("/stats/2025"), -1)); n != 0 {
		t.Errorf("other user's review links %d people", n)
	}
}

// With enough scores, the year's spread shows, each score leading to
// its titles in that year.
func TestStatsSpread(t *testing.T) {
	c := newClient(t)
	for i := range minSpreadScores {
		e := c.post("/add", form("type", "movie", "title", "Film "+string(rune('A'+i)), "then", "none"))
		c.post(e+"/log", form("status", "done", "finished_y", "2025", "score", []string{"7", "8"}[i%2]))
	}
	review := c.get("/stats/2025")
	contains(t, "spread", review, "How you score", `href="/library?score_min=7&score_max=7&year_from=2025&year_to=2025"`, `aria-label="8: 5"`)
	lacks(t, "spread", review, "Not enough scores yet", `score_min=1&`, "/rate?year=2025")
}
