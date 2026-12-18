package web

import (
	"net/http"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/store"
)

func TestStatsEmpty(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	contains(t, "empty review", c.get("/stats"), "Nothing logged in this year.", `href="/stats/all"`)
	contains(t, "empty all time", c.get("/stats/all"), "Nothing logged yet.", "No recommendations yet.", "Nothing stalled.")
	contains(t, "tab bar", c.get("/"), `href="/stats"`)
	contains(t, "empty past review", c.get("/stats/2025"), "Nothing logged in this year.", `<a href="/stats/2025" aria-current="page">`)
	for _, p := range []string{"/stats/999", "/stats/abc", "/stats/3000", "/year", "/year/2025"} {
		if w := c.req(http.MethodGet, p, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
}

func TestStats(t *testing.T) {
	t.Parallel()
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
	contains(t, "2026 review", review26, "</span> 2 fewer than 2025", "Revisited", "Northbound, Score 9")
	contains(t, "this year's review", c.get("/stats"), "<strong>1</strong> title so far", "</span> 2 fewer than 2025")

	// Ranking a book makes it the year's best, in ranking order.
	c.post("/year/2025/rank/book/"+strings.TrimPrefix(book, "/entries/")+"/add", form())
	contains(t, "review with a ranking", c.get("/stats/2025"), "Salt Roads, First in your ranking")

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
	t.Parallel()
	c := newClient(t)
	for i := range minSpreadScores {
		e := c.post("/add", form("type", "movie", "title", "Film "+string(rune('A'+i)), "then", "none"))
		c.post(e+"/log", form("status", "done", "finished_y", "2025", "score", []string{"7", "8"}[i%2]))
	}
	review := c.get("/stats/2025")
	contains(t, "spread", review, "How you score", `href="/library?score_min=7&score_max=7&year_from=2025&year_to=2025"`, `aria-label="8: 5"`)
	lacks(t, "spread", review, "Not enough scores yet", `score_min=1&`, "/rate?year=2025")
}

// The year in review says when things were finished, the longest run of
// weeks with something logged, how each type scores and the pages read;
// all time adds the pages and the time watched.
func TestStatsTime(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	c := newApp(t, d)
	logDay := func(e, started, finished, score string) {
		t.Helper()
		f := form("status", "done", "finished_y", finished[:4], "finished_m", finished[5:7], "finished_d", finished[8:], "score", score)
		if started != "" {
			f.Set("started_y", started[:4])
			f.Set("started_m", started[5:7])
			f.Set("started_d", started[8:])
		}
		c.post(e+"/log", f)
	}
	for i, day := range []string{"2026-03-03", "2026-03-10", "2026-03-17"} {
		e := c.post("/add", form("type", "movie", "title", "Film "+string(rune('A'+i)), "then", "none"))
		logDay(e, "", day, strconv.Itoa(7+i))
	}
	old := c.post("/add", form("type", "movie", "title", "Old Film", "then", "none"))
	c.post(old+"/log", form("status", "done", "finished_y", "2025", "finished_m", "6", "score", "5"))
	salt := c.post("/add", form("type", "book", "title", "Salt Roads", "then", "none"))
	c.post(salt+"/log", form("status", "done", "finished_y", "2026"))
	tide := c.post("/add", form("type", "book", "title", "Night Tide", "then", "none"))
	c.post(tide+"/log", form("status", "done", "finished_y", "2026", "finished_m", "5"))
	deep := c.post("/add", form("type", "book", "title", "Deep Current", "then", "none"))
	c.post(deep+"/log", form("status", "done", "finished_y", "2026", "finished_m", "7", "format", "audio", "hours", "7.5"))
	if _, err := d.ExecContext(t.Context(), `UPDATE works SET metadata = json('{"books":[{"pages":320}]}') WHERE title IN ('Salt Roads', 'Deep Current')`); err != nil {
		t.Fatal(err)
	}

	review := c.get("/stats/2026")
	contains(t, "months", review, "Month by month",
		"Busiest month: March, with 3 titles finished", "Plus 1 title finished in 2026 with no month.",
		`aria-label="Month by month: January 0, February 0, March 3,`)
	contains(t, "streak", review, "3 weeks", "Longest streak", "2 Mar to 22 Mar")
	// Movies: 7, 8, 9 this year; with 2025's 5, 7.25 over all time.
	contains(t, "scores by type", review, `data-hook="type-scores"`, "Movies", "3 scored · all time 7.3")
	contains(t, "pages", review, "<strong>320</strong><span>Pages read</span>", "from 1 of 2 books")
	// Deep Current was listened to: its time, not its pages.
	contains(t, "listened", review, "<strong>8h</strong><span>Audiobook time</span>")
	lacks(t, "scores by type", review, "Books 0")
	all := c.get("/stats/all")
	contains(t, "all time pages", all, "<strong>320</strong><span>Pages read</span>", "from 1 of 2 books", "<strong>8h</strong><span>Audiobook time</span>")
	lacks(t, "all time watched", all, "Watched") // custom films have no runtime

	// A run reaching this week (testNow is Saturday 24 Oct) is still going,
	// and longer than March's.
	run := c.post("/add", form("type", "game", "title", "Ember Road", "then", "none"))
	logDay(run, "2026-09-29", "2026-10-06", "")
	for _, day := range []string{"2026-10-13", "2026-10-20"} {
		e := c.post("/add", form("type", "game", "title", "Run "+day, "then", "none"))
		logDay(e, "", day, "")
	}
	contains(t, "still going", c.get("/stats/2026"), "4 weeks", "since 28 Sep, still going")
	ca := *c
	ca.lang = "ca"
	contains(t, "Catalan", ca.get("/stats/2026"), "4 setmanes", "des del 28 de set., i continua", "Mes a mes")

	// No month dated, no chart; a single week is no streak.
	robin := c.as("robin@example.com")
	e := robin.post("/add", form("type", "movie", "title", "Lone Film", "then", "none"))
	robin.post(e+"/log", form("status", "done", "finished_y", "2026", "finished_m", "3", "finished_d", "3"))
	other := robin.get("/stats/2026")
	contains(t, "other user", other, "Busiest month: March, with 1 title finished")
	lacks(t, "other user", other, "Longest streak", "Pages read", "Plus ", "Film A")
	// A year with no month dated says so without "Plus".
	e = robin.post("/add", form("type", "movie", "title", "Year Film", "then", "none"))
	robin.post(e+"/log", form("status", "done", "finished_y", "2024"))
	contains(t, "only undated", robin.get("/stats/2024"), "1 title finished in 2024, with no month.")

	// Only scored under way, with nothing finished: scores still show.
	for _, title := range []string{"Long Game", "Longer Game", "Longest Game"} {
		e = robin.post("/add", form("type", "game", "title", title, "then", "none"))
		robin.post(e+"/log", form("status", "in_progress", "started_y", "2023", "started_m", "4", "score", "8"))
	}
	under := robin.get("/stats/2023")
	contains(t, "under way", under, `data-hook="type-scores"`, "How you score")
	lacks(t, "under way", under, "Nothing finished yet.", "finished titles scored")
	// Only listened to, with month-only dates: the time still shows.
	e = robin.post("/add", form("type", "book", "title", "Heard Book", "then", "none"))
	robin.post(e+"/log", form("status", "done", "finished_y", "2022", "finished_m", "5", "format", "audio", "hours", "3"))
	contains(t, "only listened", robin.get("/stats/2022"), "<strong>3h</strong><span>Audiobook time</span>")
}

// The month chart's columns: 25 apart from 2.5, 20 wide, the busiest 80
// tall from the baseline at 100, each type stacked on the one before.
func TestMonthColumns(t *testing.T) {
	t.Parallel()
	var m store.MonthCounts
	m.Totals[0], m.Types[0] = 4, []store.TypeCount{{Type: "movie", Count: 3}, {Type: "book", Count: 1}}
	m.Totals[11], m.Types[11] = 2, []store.TypeCount{{Type: "game", Count: 2}}
	cols := monthColumns(m)
	if len(cols) != 12 {
		t.Fatalf("%d columns", len(cols))
	}
	jan := cols[0]
	want := monthColumn{Month: 1, Total: 4, X: 2.5, X2: 22.5, Y: 20, Segments: []monthSegment{
		{Type: "movie", Count: 3, Y: 40, H: 60, Bottom: 100}, {Type: "book", Count: 1, Y: 20, H: 20, Bottom: 40}}}
	if !reflect.DeepEqual(jan, want) {
		t.Errorf("January: got %+v, want %+v", jan, want)
	}
	dec := cols[11]
	if dec.X != 277.5 || dec.X2 != 297.5 || dec.Y != 60 || len(dec.Segments) != 1 || dec.Segments[0].H != 40 {
		t.Errorf("December: %+v", dec)
	}
	if c := cols[5]; c.Month != 6 || c.Total != 0 || c.Y != 100 || c.Segments != nil {
		t.Errorf("an empty month: %+v", c)
	}
	if c := monthColumns(store.MonthCounts{})[0]; c.Y != 100 || c.Segments != nil {
		t.Errorf("an empty year: %+v", c)
	}
}

// The streak tile: from two weeks, still going while its last week is
// this one or the one before, in this year.
func TestStreakView(t *testing.T) {
	t.Parallel()
	day := func(s string) time.Time {
		d, err := time.Parse(time.DateOnly, s)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	run := func(weeks int, from, to, last string) store.Streak {
		return store.Streak{Weeks: weeks, From: day(from), To: day(to), Last: day(last)}
	}
	// Saturday 24 October 2026; its week starts on Monday the 19th.
	sat := time.Date(2026, 10, 24, 23, 30, 0, 0, time.FixedZone("", -5*3600))
	for _, c := range []struct {
		name  string
		st    store.Streak
		today time.Time
		want  streakView
	}{
		{"one week", run(1, "2026-10-19", "2026-10-25", "2026-10-19"), sat, streakView{}},
		{"this week", run(2, "2026-10-12", "2026-10-25", "2026-10-19"), sat, streakView{Weeks: 2, FromM: 10, FromD: 12, ToM: 10, ToD: 25, Going: true}},
		{"last week", run(3, "2026-09-28", "2026-10-18", "2026-10-12"), sat, streakView{Weeks: 3, FromM: 9, FromD: 28, ToM: 10, ToD: 18, Going: true}},
		{"over", run(2, "2026-09-21", "2026-10-04", "2026-09-28"), sat, streakView{Weeks: 2, FromM: 9, FromD: 21, ToM: 10, ToD: 4}},
		// On a Monday, last week's run still counts; the week before's doesn't.
		{"Monday", run(2, "2026-10-05", "2026-10-18", "2026-10-12"), day("2026-10-19"), streakView{Weeks: 2, FromM: 10, FromD: 5, ToM: 10, ToD: 18, Going: true}},
		{"Monday, over", run(2, "2026-09-28", "2026-10-11", "2026-10-05"), day("2026-10-19"), streakView{Weeks: 2, FromM: 9, FromD: 28, ToM: 10, ToD: 11}},
		// On a Sunday, the week is the one that began six days before.
		{"Sunday", run(2, "2026-10-12", "2026-10-25", "2026-10-19"), day("2026-10-25"), streakView{Weeks: 2, FromM: 10, FromD: 12, ToM: 10, ToD: 25, Going: true}},
		{"ahead", run(2, "2026-11-02", "2026-11-15", "2026-11-09"), sat, streakView{Weeks: 2, FromM: 11, FromD: 2, ToM: 11, ToD: 15}},
		{"another year", run(2, "2025-12-15", "2025-12-28", "2025-12-22"), day("2026-01-02"), streakView{Weeks: 2, FromM: 12, FromD: 15, ToM: 12, ToD: 28}},
	} {
		if got := newStreakView(c.st, c.today); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

// Scores by type: types with 3 scored items, their bar in tenths.
func TestTypeScores(t *testing.T) {
	t.Parallel()
	got := typeScores([]store.TypeAverage{{Type: "book", Average: 7.4, N: 3}, {Type: "game", Average: 9, N: 2}})
	if want := []typeScore{{TypeAverage: store.TypeAverage{Type: "book", Average: 7.4, N: 3}, Bar: 74}}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}
