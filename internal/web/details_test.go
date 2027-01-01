package web

import (
	"regexp"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/store"
)

func TestSeasonsOf(t *testing.T) {
	t.Parallel()
	works := []store.Work{
		{ID: 1, ReleaseDate: "2020"}, {ID: 2, ReleaseDate: "2022-03-01"}, {ID: 3, ReleaseDate: "2026"},
		{ID: 4, ReleaseDate: "2027-01"}, {ID: 6, ReleaseDate: "2026-11", Unreleased: true}, {ID: 5, IsCustom: true},
	}
	// Newest first, as the store lists them.
	passes := []store.Pass{
		{ID: 16, SeasonID: 3, Status: "in_progress", Ongoing: true},
		{ID: 15, SeasonID: 2, Status: "paused"},
		{ID: 14, SeasonID: 1, Status: "done"},
		{ID: 13, SeasonID: 1, Status: "dropped"},
		{ID: 12, SeasonID: 1, Status: "done", Score: 8},
		{ID: 11, SeasonID: 1, Status: "done", Score: 6, IsRepeat: true},
		{ID: 10, Status: "done", Score: 9},
	}
	got := seasonsOf(works, passes, fuzzy.Date("2026-11-13"))
	type row struct {
		pass                int64
		score, rewatches    int
		watching, announced bool
		removable           bool
	}
	want := []row{
		{pass: 14, score: 8, rewatches: 3},
		{pass: 15, watching: true},
		{pass: 16},
		{announced: true},
		{announced: true},
		{removable: true},
	}
	for i, se := range got {
		r := row{score: se.Score, rewatches: se.Rewatches, watching: se.Watching(), announced: se.Announced, removable: se.Removable}
		if se.Pass != nil {
			r.pass = se.Pass.ID
		}
		if r != want[i] {
			t.Errorf("season %d: %+v, want %+v", i+1, r, want[i])
		}
	}
	// Season 4 is next without a pass, but isn't out yet.
	if next := nextSeason(got, passes); next != 5 {
		t.Errorf("next season %d, want 5", next)
	}
	if next := nextSeason(got[:4], passes); next != 0 {
		t.Errorf("next season with every one out started: %d, want the whole show", next)
	}
	whole := []store.Pass{{ID: 10, Status: "done"}}
	if next := nextSeason(seasonsOf(works, whole, fuzzy.Date("2026-11-13")), whole); next != 0 {
		t.Errorf("next season after whole-show watches: %d, want the whole show", next)
	}
	if next := nextSeason(seasonsOf(works, nil, fuzzy.Date("2026-11-13")), nil); next != 1 {
		t.Errorf("next season, never watched: %d, want 1", next)
	}
}

// A season's row ends in what fits where it stands: Log, a tick that
// opens the done sheet, Rate, or its score.
func TestSeasonRows(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	entry := c.post("/add", form("type", "show", "title", "Paper Moons", "seasons", "2", "then", "none"))
	seasons := regexp.MustCompile(`href="`+entry+`/finish\?season=(`+idRE+`)"`).FindAllStringSubmatch(c.get(entry), -1)
	if len(seasons) != 2 {
		t.Fatalf("%d seasons to log, want 2", len(seasons))
	}
	s1, s2 := seasons[0][1], seasons[1][1]

	c.post(entry+"/log", form("season", s1, "status", "in_progress"))
	item := c.get(entry)
	tick := regexp.MustCompile(`<a class="icon-button season-done" href="/passes/(` + idRE + `)/finish\?back=[^"]+" data-sheet`).FindStringSubmatch(item)
	if tick == nil {
		t.Fatal("a season under way has no tick to the done sheet")
	}
	contains(t, "watching", item, `href="#pass-`+tick[1]+`"`, `id="pass-`+tick[1]+`"`, `/finish?season=`+s2)
	lacks(t, "watching", item, `/finish?season=`+s1, "Rewatch")

	c.post("/passes/"+tick[1]+"/finish", form("score", "0"))
	item = c.get(entry)
	contains(t, "done, no score", item, `<summary class="rate-pill" aria-label="Rate Paper Moons S1">Rate</summary>`, `action="/passes/`+tick[1]+`/score"`)
	contains(t, "its badge at home", c.get("/"), `aria-label="Rate Paper Moons · Paper Moons S1"`)
	lacks(t, "done, no score", item, "season-done", `/finish?season=`+s1)

	c.post(entry+"/log", form("season", s1, "status", "done", "finished_y", "2025", "score", "8"))
	c.post(entry+"/log", form("season", s1, "status", "done", "finished_y", "2026"))
	item = c.get(entry)
	contains(t, "watched three times", item, "Rewatch ×2", `<span class="score" data-hook="score" title="Score">8</span>`)
	// The row has its score; the two watches without one can still get it.
	if n := strings.Count(item, `class="rate-pill"`); n != 2 {
		t.Errorf("watched three times, two of them unrated: %d Rate buttons, want 2", n)
	}
}

// With two seasons under way, each is finished from its row; the cards
// don't repeat it.
func TestTwoSeasonsUnderWay(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	entry := c.post("/add", form("type", "show", "title", "Paper Moons", "seasons", "2", "then", "none"))
	seasons := regexp.MustCompile(`href="`+entry+`/finish\?season=(`+idRE+`)"`).FindAllStringSubmatch(c.get(entry), -1)
	if len(seasons) != 2 {
		t.Fatalf("%d seasons to log, want 2", len(seasons))
	}
	for _, se := range seasons {
		c.post(entry+"/log", form("season", se[1], "status", "in_progress"))
	}
	item := c.get(entry)
	if n := len(regexp.MustCompile(`class="icon-button season-done"`).FindAllString(item, -1)); n != 2 {
		t.Errorf("%d ticks, want 2", n)
	}
	lacks(t, "two under way", item, `<a class="button small" href="/passes/`)
}

func TestBoardGameLatestPlays(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := c.post("/add", form("type", "board_game", "title", "Harbor Lights", "then", "none"))
	for _, day := range []string{"01", "02", "03"} {
		c.post(e+"/plays", form("date", "2026-10-"+day, "outcome", "coop_win", "played", "1"))
	}
	lacks(t, "three plays", c.get(e), "plays=all")
	c.post(e+"/plays", form("date", "2026-10-04", "outcome", "coop_loss", "played", "1"))
	item := c.get(e)
	contains(t, "four plays", item, `href="`+e+`?plays=all#plays">All 4 plays`, "4 Oct 2026", "2 Oct 2026", "<strong>4</strong>", "75%")
	lacks(t, "four plays", item, "1 Oct 2026")
	all := c.get(e + "?plays=all")
	contains(t, "all plays", all, "1 Oct 2026", "4 Oct 2026")
	lacks(t, "all plays", all, "plays=all#plays")
}
