package web

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var (
	rateCardField = regexp.MustCompile(`name="card" value="([^"]+)"`)
	rateSkip      = regexp.MustCompile(`class="button skip" href="([^"]+)"`)
)

// cardKey returns the key of the card on a quick-rating page.
func cardKey(t *testing.T, page string) string {
	t.Helper()
	m := rateCardField.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("no card on the page")
	}
	return m[1]
}

func TestQuickRating(t *testing.T) {
	c := newClient(t)
	log := func(typ, title string, f url.Values) string {
		e := c.post("/add", form("type", typ, "title", title, "then", "none"))
		c.post(e+"/log", f)
		return e
	}
	log("movie", "Northbound", form("status", "done", "finished_y", "2024", "notes", "the score was great", "companions", "Sam"))
	log("movie", "Saltwater Static", form("status", "done", "finished_y", "2023"))
	log("book", "The Long Orbit", form("status", "dropped", "started_y", "2025"))
	scored := log("book", "Orbit's End", form("status", "done", "finished_y", "2022", "score", "7"))

	contains(t, "home", c.get("/"), "3 finished items have no score.", `href="/rate"`)
	contains(t, "menu", c.get("/library"), `href="/rate"`)
	contains(t, "year page", c.get("/year/2024"), `href="/rate?year=2024"`)

	// Newest first: the book given up in 2025.
	page := c.get("/rate")
	contains(t, "first card", page, "The Long Orbit", "Gave up", "3 to go", `name="score" value="10"`)
	lacks(t, "first card", page, "Orbit&#39;s End", "Scored")

	// A score saves and moves on, saying what it saved.
	loc := c.post("/rate", form("card", cardKey(t, page), "score", "6"))
	if !strings.HasPrefix(loc, "/rate?after=") || !strings.Contains(loc, "saved=") {
		t.Fatalf("after scoring: %s", loc)
	}
	page = c.get(loc)
	contains(t, "after scoring", page, "Scored The Long Orbit: 6.", "Northbound", "2 to go",
		"the score was great", "With", "Sam", "finished 2024", `/passes/3/edit`)
	contains(t, "item page", c.get("/entries/3"), ">6<")

	// Skip moves on without saving; the end offers another round.
	skip := html.UnescapeString(rateSkip.FindStringSubmatch(page)[1])
	page = c.get(skip)
	contains(t, "after skipping", page, "Saltwater Static", "1 to go")
	lacks(t, "after skipping", page, "Scored")
	page = c.get(html.UnescapeString(rateSkip.FindStringSubmatch(page)[1]))
	contains(t, "the end", page, "That&#39;s the end of the list.", "You skipped 2.", `href="/rate"`)
	contains(t, "start over", c.get("/rate"), "Northbound", "2 to go")

	// Filters travel with the card and the redirect.
	page = c.get("/rate?type=movie&year=2023")
	contains(t, "filtered", page, "Saltwater Static", "1 to go", `name="type" value="movie"`, `name="year" value="2023"`,
		`<option value="2023" selected>`)
	loc = c.post("/rate", form("card", cardKey(t, page), "score", "9", "type", "movie", "year", "2023"))
	if q, _ := url.ParseQuery(strings.TrimPrefix(loc, "/rate?")); q.Get("type") != "movie" || q.Get("year") != "2023" {
		t.Errorf("filters lost: %s", loc)
	}
	contains(t, "filtered, done", c.get(loc), "Everything here has a score.")

	// "Unscored only" off shows scored cards with their score picked.
	page = c.get("/rate?type=book&unscored=0&unscored=0")
	contains(t, "all books", page, "The Long Orbit", `value="6" aria-pressed="true"`, `name="unscored" value="0"`)
	lacks(t, "unticked box", page, `value="1" checked`)
	page = c.get("/rate?type=book&unscored=0&unscored=1")
	contains(t, "ticked box", page, `name="unscored" value="1" checked`, "Everything here has a score.")

	// Board games are scored on the entry.
	game := c.post("/add", form("type", "board_game", "title", "Tidebreaker", "then", "none"))
	c.post(game+"/plays", form("date_y", "2026", "date_m", "3", "outcome", "coop_win", "played", "1"))
	page = c.get("/rate?type=board_game")
	contains(t, "board game card", page, "Tidebreaker", "1 play", "last played Mar 2026")
	c.post("/rate", form("card", cardKey(t, page), "score", "8", "type", "board_game"))
	contains(t, "board game scored", c.get(game), ">8<")

	// Someone else's card, a bad card and a bad score are refused.
	key := cardKey(t, c.get("/rate"))
	robin := c.as("robin@example.com")
	if w := robin.req(http.MethodPost, "/rate", form("card", key, "score", "3")); w.Code != http.StatusNotFound {
		t.Errorf("other user's card: %d", w.Code)
	}
	if w := c.req(http.MethodPost, "/rate", form("card", "nonsense", "score", "3")); w.Code != http.StatusNotFound {
		t.Errorf("bad card: %d", w.Code)
	}
	if w := c.req(http.MethodPost, "/rate", form("card", key, "score", "0")); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("score 0: %d", w.Code)
	}
	lacks(t, "other user's queue", robin.get("/rate"), "Northbound")
	contains(t, "unchanged", c.get(scored), ">7<")
}
