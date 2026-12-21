package web

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

const (
	noScoreMark    = `data-hook="no-score"`
	noScorePressed = `name="score" value="none" class="none" aria-pressed="true"`
	noScorePicked  = `name="score" value="none" checked`
	laterPicked    = `name="score" value="" checked`
)

// The user can say they won't score something, from every form that
// scores, and take it back; it then isn't asked for again.
func TestNoScore(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	film := c.post("/add", form("type", "movie", "title", "Northbound", "then", "none"))
	c.post(film+"/log", form("status", "done", "finished_y", "2024"))
	contains(t, "home", c.get("/"), "1 to rate", `class="corner rate"`)

	// Quick rating.
	page := c.get("/rate")
	loc := c.post("/rate", form("card", cardKey(t, page), "score", "none"))
	page = c.get(loc)
	contains(t, "after no score", page, "No score for Northbound.", "Nothing left to rate here.")
	home := c.get("/")
	contains(t, "home", home, noScoreMark)
	lacks(t, "home", home, "to rate", `class="corner rate"`)
	contains(t, "entry", c.get(film), noScoreMark)
	lacks(t, "year in review", c.get("/stats/2024"), "finished titles scored")
	page = c.get("/rate?unscored=1")
	contains(t, "unscored cards", page, "Northbound", noScorePressed, `<option value="1" selected>`, `name="unscored" value="1"`)
	loc = c.post("/rate", form("card", cardKey(t, page), "skip", "1", "unscored", "1"))
	lacks(t, "the unscored list's end", c.get(loc), "You skipped")
	contains(t, "entry after a skip", c.get(film), noScoreMark)

	// The library's two filters.
	unscored := c.get("/library?unscored=1")
	contains(t, "unscored", unscored, "Northbound", `<option value="1" selected>`, noScoreMark)
	lacks(t, "unscored", unscored, "rate-pill")
	if got := activeChips(unscored); !slices.Equal(got, []string{"Unscored"}) {
		t.Errorf("filters on, unscored: %q", got)
	}
	pending := c.get("/library?unscored=pending")
	if got := activeChips(pending); !slices.Equal(got, []string{"Pending rating"}) {
		t.Errorf("filters on, pending: %q", got)
	}
	contains(t, "pending", pending, `<option value="pending" selected>`)
	lacks(t, "pending", pending, film)

	// The pass's form shows what it has, and saves the change.
	edit := c.get(film)
	edit = edit[strings.Index(edit, "/passes/"):]
	edit = edit[:strings.Index(edit, `"`)]
	form1 := c.get(edit)
	contains(t, "pass form", form1, noScorePicked)
	lacks(t, "pass form", form1, laterPicked)
	c.post(edit, form("status", "done", "finished_y", "2024", "score", ""))
	contains(t, "pass form, to rate again", c.get(edit), laterPicked)
	contains(t, "pending again", c.get("/library?unscored=pending"), film, "rate-pill")
	c.post(edit, form("status", "done", "finished_y", "2024", "score", "none"))
	contains(t, "pass form, no score again", c.get(edit), noScorePicked)
	c.post(edit, form("status", "done", "finished_y", "2024", "score", "8"))
	contains(t, "scored after all", c.get(film), ">8<")
	lacks(t, "scored after all", c.get(film), noScoreMark)

	// The done sheet: refused, it comes back as sent; saved, it says so.
	book := c.post("/add", form("type", "book", "title", "The Long Orbit", "then", "none"))
	c.post(book+"/log", form("status", "in_progress", "started_y", "2025"))
	finish := c.get(book)
	finish = finish[strings.Index(finish, "/passes/"):]
	finish = finish[:strings.IndexAny(finish, `"?`)]
	finish = strings.TrimSuffix(strings.TrimSuffix(finish, "/edit"), "/finish") + "/finish"
	if w := c.req(http.MethodPost, finish, form("finished", "nope", "score", "none")); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), noScorePressed) {
		t.Errorf("refused done sheet: %d, no score pressed: %v", w.Code, strings.Contains(w.Body.String(), noScorePressed))
	}
	c.post(finish, form("finished", "2025-05", "score", "none"))
	contains(t, "finished book", c.get(book), noScoreMark)
	contains(t, "done sheet again", c.get(finish), noScorePressed)
	if w := c.req(http.MethodPost, finish, form("finished", "nope")); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), noScorePressed) {
		t.Errorf("refused without a score sent: %d, no score pressed: %v", w.Code, strings.Contains(w.Body.String(), noScorePressed))
	}
	c.post(finish, form("finished", "2025-05"))
	contains(t, "score left out", c.get(book), noScoreMark)
	c.post(finish, form("finished", "2025-05", "score", "0"))
	lacks(t, "rate later", c.get(book), noScoreMark)

	// A season has no Rate link once it's to have no score.
	show := c.post("/add", form("type", "show", "title", "Night Ferry", "seasons", "1", "then", "none"))
	page = c.get(show + "/log")
	season := page[strings.Index(page, `name="season"`):]
	season = season[strings.Index(season, `value="`)+7:]
	season = season[:strings.Index(season, `"`)]
	c.post(show+"/log", form("status", "done", "finished_y", "2023", "season", season, "score", "none"))
	page = c.get(show)
	contains(t, "season", page, noScoreMark)
	lacks(t, "season", page, `class="rate-pill"`)

	// Board games, scored on the entry.
	game := c.post("/add", form("type", "board_game", "title", "Tidebreaker", "then", "none"))
	c.post(game+"/plays", form("date", "2026-03", "outcome", "coop_win", "played", "1"))
	page = c.get("/rate?type=board_game")
	c.post("/rate", form("card", cardKey(t, page), "score", "none", "type", "board_game"))
	contains(t, "board game", c.get(game), noScoreMark, noScorePressed)
	contains(t, "board game's form", c.get(game+"/edit"), noScorePicked)
	c.post(game+"/score", form("score", "0"))
	lacks(t, "board game, to rate again", c.get(game), noScoreMark)
	c.post(game+"/score", form("score", "none"))
	contains(t, "board game, no score again", c.get(game), noScoreMark)
	c.post(game+"/edit", form("title", "Tidebreaker", "score", "none"))
	contains(t, "board game's form saved", c.get(game), noScoreMark)
}

var chipLabel = regexp.MustCompile(`<a class="chip removable"[^>]*><span class="clip">([^<]*)`)

// activeChips are the labels of the library's filters that are on.
func activeChips(page string) []string {
	var out []string
	for _, m := range chipLabel.FindAllStringSubmatch(page, -1) {
		out = append(out, strings.TrimSpace(m[1]))
	}
	return out
}

func TestFinishSummary(t *testing.T) {
	t.Parallel()
	p := i18n.For(i18n.Default)
	for _, c := range []struct {
		name string
		was  store.Pass
		in   store.PassInput
		want string
	}{
		{"scored", store.Pass{}, store.PassInput{Score: 8}, "8"},
		{"no score, by choice", store.Pass{}, store.PassInput{ScoreDeclined: true}, "no score"},
		{"its score cleared", store.Pass{Score: 7}, store.PassInput{}, "no score"},
		{"nothing said", store.Pass{}, store.PassInput{}, ""},
	} {
		if got := finishSummary(p, c.was, c.in); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// Quick rating takes a score from 1 to 10 or no score, and goes on with
// the cards it was showing.
func TestRateFormValues(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	film := c.post("/add", form("type", "movie", "title", "Northbound", "then", "none"))
	c.post(film+"/log", form("status", "done", "finished_y", "2024"))
	key := cardKey(t, c.get("/rate"))
	for _, bad := range []string{"", "0", "-1", "11", "abc", "None"} {
		if w := c.req(http.MethodPost, "/rate", form("card", key, "score", bad)); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("score %q: %d, want it refused", bad, w.Code)
		}
	}
	contains(t, "after refused scores", c.get("/rate"), "Northbound", "1 to go")
	for _, unscored := range []string{"", "0", "1"} {
		for _, action := range [][]string{{"skip", "1"}, {"score", "none"}, {"score", "8"}} {
			loc := c.post("/rate", form(append([]string{"card", key, "unscored", unscored}, action...)...))
			u, err := url.Parse(loc)
			if err != nil || u.Query().Get("unscored") != unscored {
				t.Errorf("unscored=%q after %v: on to %s", unscored, action, loc)
			}
		}
	}
}

// The library's Any shows everything, and a saved view keeps Pending
// rating.
func TestPendingRatingView(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	add := func(title, score string) string {
		e := c.post("/add", form("type", "movie", "title", title, "then", "none"))
		c.post(e+"/log", form("status", "done", "finished_y", "2024", "score", score))
		return e
	}
	scored, declined, pending := add("Scored", "8"), add("Declined", "none"), add("Pending", "")
	contains(t, "any", c.get("/library?unscored="), scored, declined, pending)
	c.post("/views", form("name", "To rate", "query", "unscored=pending"))
	m := regexp.MustCompile(`href="(/library\?[^"]*unscored=pending[^"]*)"`).FindStringSubmatch(c.get("/library"))
	if m == nil {
		t.Fatal("no saved view on pending rating")
	}
	view := c.get(m[1])
	contains(t, "saved view", view, pending, `<option value="pending" selected>`)
	lacks(t, "saved view", view, scored, declined)
}

// enterRating matches what the done sheet's Enter saves as the score.
var enterRating = regexp.MustCompile(`<button hidden name="score" value="([^"]*)"`)

// Enter on the done sheet saves the rating it shows, a refused one's too.
func TestFinishEnter(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	film := c.post("/add", form("type", "movie", "title", "Northbound", "then", "none"))
	c.post(film+"/log", form("status", "in_progress", "started_y", "2025"))
	finish := regexp.MustCompile(`/passes/[^/"?]+/finish`).FindString(c.get(film))
	enter := func(page string) string {
		t.Helper()
		m := enterRating.FindStringSubmatch(page)
		if m == nil {
			t.Fatal("no default button with the score")
		}
		return m[1]
	}
	if got := enter(c.get(finish)); got != "0" {
		t.Errorf("not rated yet: Enter sends %q", got)
	}
	for _, score := range []string{"none", "8", "0"} {
		w := c.req(http.MethodPost, finish, form("finished", "nope", "score", score))
		if got := enter(w.Body.String()); w.Code != http.StatusUnprocessableEntity || got != score {
			t.Errorf("refused (%d) with score %s: Enter sends %q", w.Code, score, got)
		}
		c.post(finish, form("finished", "2025-05", "score", score))
		if got := enter(c.get(finish)); got != score {
			t.Errorf("saved with score %s: Enter sends %q", score, got)
		}
	}
}
