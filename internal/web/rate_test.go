package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var rateCardField = regexp.MustCompile(`name="card" value="([^"]+)"`)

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

	contains(t, "home", c.get("/"), "3 unscored", `href="/rate"`)
	contains(t, "menu", c.get("/library"), `href="/rate"`)
	contains(t, "year in review", c.get("/stats/2024"), `href="/rate?year=2024"`)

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
		"the score was great", "With", "Sam", "Watched 2024", "/passes/"+c.id(3)+"/edit")
	contains(t, "item page", c.get("/entries/"+c.id(3)), ">6<")

	// Skip moves on without a score; the end offers another round.
	page = skip(t, c, page)
	contains(t, "after skipping", page, "Saltwater Static", "1 to go")
	lacks(t, "after skipping", page, "Scored")
	page = skip(t, c, page)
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

	// Where the unscored ones run out, a link goes over the scored ones
	// too, with their score picked; the filter form keeps that, with its
	// Unscored chip off.
	contains(t, "rescore link", c.get("/rate?type=book"), "Everything here has a score.", `href="/rate?type=book&amp;unscored=0"`)
	page = c.get("/rate?type=book&unscored=0")
	contains(t, "all books", page, "The Long Orbit", `value="6" aria-pressed="true"`, `name="unscored" value="0"`, `name="unscored" value="1"><span>`)

	// Board games are scored on the entry.
	game := c.post("/add", form("type", "board_game", "title", "Tidebreaker", "then", "none"))
	c.post(game+"/plays", form("date", "2026-03", "outcome", "coop_win", "played", "1"))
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
	if w := robin.req(http.MethodPost, "/rate", form("card", key, "skip", "1")); w.Code != http.StatusNotFound {
		t.Errorf("skipping another user's card: %d", w.Code)
	}
}

// A game's card asks for its completion and a book's for its format,
// saved with the score or with Skip; other cards ask nothing more.
func TestQuickRatingAsks(t *testing.T) {
	c := newClient(t)
	log := func(typ, title string, f url.Values) string {
		e := c.post("/add", form("type", typ, "title", title, "then", "none"))
		c.post(e+"/log", f)
		return e
	}
	game := log("game", "Lantern Keep", form("status", "done", "finished_y", "2025", "platform", "PC"))
	book := log("book", "The Long Orbit", form("status", "done", "finished_y", "2024", "format", "kindle"))
	movie := log("movie", "Northbound", form("status", "done", "finished_y", "2023"))

	page := c.get("/rate")
	contains(t, "game card", page, "Lantern Keep", `form="rate-form" name="completion" value="beaten"`,
		`name="completion" value="100%"`, `name="completion" value="endless"`, ">Endless<", `id="rate-form"`)
	lacks(t, "game card", page, `name="format"`)
	if regexp.MustCompile(`name="completion" value="[^"]*" checked`).MatchString(page) {
		t.Error("game card has a completion picked")
	}
	c.post("/rate", form("card", cardKey(t, page), "score", "9", "completion", "100%"))
	contains(t, "game", c.get(game), ">9<", "100%")

	// The usual formats, the one typed, picked; Skip saves a new pick.
	page = c.get("/rate")
	contains(t, "book card", page, "The Long Orbit", `name="format" value="print"`, ">Print<",
		`name="format" value="ebook"`, `name="format" value="audio"`, `name="format" value="kindle" checked`)
	lacks(t, "book card", page, `name="completion"`, `class="details"`)
	page = skip(t, c, page, "format", "audio")
	contains(t, "after skipping the book", page, "Northbound")
	lacks(t, "after skipping the book", page, "Scored")
	contains(t, "book", c.get(book), "Audio")
	lacks(t, "book", c.get(book), "kindle")

	// A movie asks nothing more, and takes nothing more.
	lacks(t, "movie card", page, `name="format"`, `name="completion"`)
	c.post("/rate", form("card", cardKey(t, page), "score", "7", "format", "audio", "completion", "beaten"))
	contains(t, "movie", c.get(movie), ">7<")
	lacks(t, "movie", c.get(movie), "audio", "Beaten")

	// A completion that isn't one is refused, and nothing is saved.
	page = c.get("/rate?unscored=0&type=game")
	if w := c.req(http.MethodPost, "/rate", form("card", cardKey(t, page), "score", "3", "completion", "most")); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("bad completion: %d", w.Code)
	}
	contains(t, "game unchanged", c.get(game), ">9<", "100%")

	// In Catalan.
	ca := *c
	ca.lang = "ca"
	contains(t, "book card in Catalan", ca.get("/rate?unscored=0&type=book"), ">Paper<", ">Digital<", ">Àudio<")
}

// skip skips the card on page, posting more form fields with it, and
// returns the next page.
func skip(t *testing.T, c *client, page string, more ...string) string {
	t.Helper()
	return c.get(c.post("/rate", form(append([]string{"card", cardKey(t, page), "skip", "1"}, more...)...)))
}
