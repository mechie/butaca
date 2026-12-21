package web

import (
	"net/http"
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
