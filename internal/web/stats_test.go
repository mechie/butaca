package web

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

func TestStatsEmpty(t *testing.T) {
	c := newClient(t)
	page := c.get("/stats")
	contains(t, "empty stats", page, "Nothing logged yet.", "No companions logged here.", "No recommendations yet.",
		"Nothing consumed more than once yet.", "No plays logged yet.", "Nothing finished yet.", "Not enough scores yet",
		`href="/rate"`, "Nothing stalled.")
	contains(t, "more menu", c.get("/"), `href="/stats"`)
	contains(t, "empty review", c.get("/stats/2025"), "2025 in review", "Nothing logged in this year.")
	for _, p := range []string{"/stats/999", "/stats/abc", "/stats/3000"} {
		if w := c.req(http.MethodGet, p, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, w.Code)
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
	c.post(game+"/plays", form("date_y", "2025", "outcome", "competitive", "played", "1", "won", "1", "players", "Jordan"))
	c.post(game+"/plays", form("date_y", "2025", "outcome", "coop_loss", "played", "1", "players", "Jordan, Sam"))
	waiting := c.post("/add", form("type", "game", "title", "Tidebreaker", "then", "backlog"))
	c.post(waiting+"/recommendations", form("people", "Riley"))
	stuck := c.post("/add", form("type", "game", "title", "Ember Road", "then", "none"))
	c.post(stuck+"/log", form("status", "paused", "started_y", "2021"))

	page := c.get("/stats")
	contains(t, "stats", page,
		// Per year, each year linking to its review and each segment to the library.
		`href="/stats/2025"`, `href="/library?type=movie&year_from=2025&year_to=2025"`, `class="t-board_game"`,
		// Companions: Sam on two passes and a play; Jordan at two plays.
		`href="/stats?with=board_game#companions"`, "Sam</a><span class=\"n\">3 times", "Jordan</a><span class=\"n\">2 times",
		// Riley recommended two things; one consumed.
		"2 recommended", "got to 1 of 2 (50%)",
		// The second viewing of Northbound.
		"of all passes were repeats (1 of 4)", "Northbound", "×2",
		// Board games, co-op and competitive apart.
		"competitive wins (1 of 1)", "co-op wins (0 of 1)", "2 plays · won 50%",
		// Scores: the book and the board game have none; too few for a spread.
		"2 of 2 scored", "0 of 1 scored", `href="/rate?type=book"`, `href="/rate?type=board_game"`, "Not enough scores yet",
		// Nobody has 3 scored picks, so no averages yet.
		"Averages show once 3",
		// Backlog and stalled.
		`href="/backlog?type=game"`, "Ember Road", "last touched 2021")
	lacks(t, "stats", page, `href="/rate?type=movie"`, "average ")

	// The companions filter: board games only, then movies.
	bg := c.get("/stats?with=board_game")
	contains(t, "board game companions", bg, `aria-current="page" href="/stats?with=board_game#companions">Board games <span class="n">2</span>`, "Jordan</a><span class=\"n\">2 times", "Sam</a><span class=\"n\">1 time<")
	movies := c.get("/stats?with=movie")
	contains(t, "movie companions", movies, "Sam</a><span class=\"n\">2 times")
	lacks(t, "movie companions", movies, "Jordan</a>")
	contains(t, "unknown filter", c.get("/stats?with=nonsense"), `aria-current="page" href="/stats#companions">`)

	// The year in review.
	review := c.get("/stats/2025")
	contains(t, "review", review, "2025 in review", `href="/year/2025"`,
		"Movies", "Books", "Board games", // headline counts
		"top scores", "Northbound", // best of the year, by score: nothing ranked
		"Sam", "Jordan", "New faces", // companions and new people
		"No repeats this year.", "competitive wins (1 of 1)", "1 of 3 finished titles scored", `href="/rate?year=2025"`)
	review26 := c.get("/stats/2026?with=movie")
	contains(t, "2026 review", review26, "1 of the 1 passes this year were repeats", "Northbound", `href="/stats/2026?with=movie#companions"`)
	contains(t, "year page", c.get("/year/2025"), `href="/stats/2025"`)

	// Ranking a book makes it the year's best, in ranking order.
	c.post("/year/2025/rank/book/"+strings.TrimPrefix(book, "/entries/")+"/add", form())
	contains(t, "review with a ranking", c.get("/stats/2025"), "your ranking", "Salt Roads")

	// Another user sees none of it.
	robin := c.as("robin@example.com").get("/stats")
	lacks(t, "other user's stats", robin, "Sam", "Northbound", "Harbor Lights", "Ember Road", "Riley")
	contains(t, "other user's stats", robin, "Nothing logged yet.")
	if n := len(regexp.MustCompile(`/people/`+idRE).FindAllString(c.as("robin@example.com").get("/stats/2025"), -1)); n != 0 {
		t.Errorf("other user's review links %d people", n)
	}
}
