package web

import (
	"html"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

var (
	passRE = regexp.MustCompile(`id="pass-(` + idRE + `)"`)
	nowRE  = regexp.MustCompile(`data-hook="(?:rate|change-score)" open data-shown-at="([^"]+)"`)
)

// Already finished opens the done sheet: a tap on a score logs it, and
// All details is the whole form with what's known.
func TestAlreadyFinished(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	sheet := c.post("/add", form("type", "book", "title", "The Copper Atlas", "then", "done"))
	e := strings.TrimSuffix(sheet, "/finish")
	page := c.get(sheet)
	contains(t, "done sheet", page, `action="`+e+`/finish"`, "Finished", "The Copper Atlas", `name="finished" value="2026-10-24"`,
		`name="format" value="print"`, "How was it?", `href="`+e+`/log?date=2026-10-24&amp;status=done"`)
	lacks(t, "done sheet", page, "Season", `name="hours"`, `data-hook="facts"`, `name="status"`, `class="notice"`)
	contains(t, "all details", c.get(e+"/log?date=2026-10-24&status=done"), `value="done" required checked`, `name="finished_d" value="24"`)
	if n := len(passRE.FindAllString(c.get(e), -1)); n != 0 {
		t.Fatalf("opening the sheet logged %d reads", n)
	}

	w := c.req(http.MethodPost, sheet, form("finished", "2026-10-20", "with", "Sam", "format", "ebook", "notes", "Slow start", "score", "8"))
	if to := w.Header().Get("Location"); w.Code != http.StatusSeeOther || to != e {
		t.Fatalf("saving: %d to %q, want the book", w.Code, to)
	}
	v := toastValues(t, w)
	if v.Get("m") != "toast.done" || v.Get("t") != "The Copper Atlas" || v.Get("s") != "with Sam · 8" {
		t.Errorf("toast %v", v)
	}
	contains(t, "the book", c.get(e), ">Done<", "20 Oct 2026", ">8<", "Ebook", ">Sam<", "Slow start")
	c.post(e+"/undo", form("from", v.Get("f"), "to", v.Get("to")))
	lacks(t, "undone", c.get(e), `id="pass-`)

	// It comes back to the page it was opened from, and only on this site.
	if to := c.post(sheet, form("finished", "2026-10-20", "score", "0", "back", "/inbox")); to != "/inbox" {
		t.Errorf("saved from the inbox: on to %q", to)
	}
	contains(t, "with a way back", c.get(sheet+"?back=/inbox"), `name="back" value="/inbox"`, `back=%2Finbox`)
	lacks(t, "with a way off the site", c.get(sheet+"?back=//evil.example"), "evil")

	robin := c.as(robin)
	if w := robin.req(http.MethodGet, sheet, nil); w.Code != http.StatusNotFound {
		t.Errorf("robin's look: %d", w.Code)
	}
	if w := robin.req(http.MethodPost, sheet, form("score", "1")); w.Code != http.StatusNotFound {
		t.Errorf("robin's save: %d", w.Code)
	}
}

// Refused, the sheet comes back as it was sent, with what it hides.
func TestAlreadyFinishedRefused(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	sheet := c.post("/add", form("type", "game", "title", "Dune Drift", "then", "done"))
	e := strings.TrimSuffix(sheet, "/finish")
	contains(t, "a day not to the day", c.get(sheet+"?date=2026-05"), `name="finished" value="2026-10-24"`)
	contains(t, "a day to come", c.get(sheet+"?date=2027-05-01"), `name="finished" value="2026-10-24"`)
	contains(t, "hours to the minute", c.get(sheet+"?hours=12.57"), "hours=12.57&amp;")
	page := c.get(sheet + "?date=2026-10-20&service=gog&platform=PC&hours=2.5")
	contains(t, "from a store", page, `name="service" value="gog"`, `name="platform" value="PC"`, `name="hours" inputmode="decimal"`, `value="2.5"`,
		`name="finished" value="2026-10-20"`, "GOG", "<span>PC</span>", `/log?date=2026-10-20&amp;hours=2.5&amp;platform=PC&amp;service=gog&amp;status=done"`)
	lacks(t, "from a store", page, "Started", "Inferred")

	sent := []string{"finished", "2026-10-20", "started", "2026-10-22", "service", "gog", "platform", "PC", "hours", "2.5", "score", "none", "notes", "Short", "with", "Sam"}
	w := c.req(http.MethodPost, sheet, form(sent...))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("finished before it started: %d", w.Code)
	}
	contains(t, "refused", w.Body.String(), "It can&#39;t finish before it started.", `class="field-chip invalid"`, `name="started" value="2026-10-22"`, "<span>Started 22 Oct 2026</span>",
		`name="service" value="gog"`, `name="platform" value="PC"`, `value="2.5"`, ">Short<", `value="Sam"`, noScorePressed, `action="`+sheet+`"`)
	sent[3] = "2026-13-40"
	if w := c.req(http.MethodPost, sheet, form(sent...)); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("started on no day: %d", w.Code)
	}
	sent[3] = "2026-10-18"
	w = c.req(http.MethodPost, sheet, form(sent...))
	if v := toastValues(t, w); v.Get("m") != "toast.logged_owned" || v.Get("t") != "GOG" || v.Get("s") != "" {
		t.Errorf("toast %v", v)
	}
	contains(t, "logged", c.get(e), "18 Oct 2026 – 20 Oct 2026", "PC", "3h", "Short", `data-hook="no-score"`)
}

// The sheet asks which season it was, unless it was opened from one.
func TestAlreadyFinishedSeason(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	sheet := c.post("/add", form("type", "show", "title", "Paper Moons", "seasons", "2", "then", "done"))
	e := strings.TrimSuffix(sheet, "/finish")
	s1 := regexp.MustCompile(`href="` + e + `/finish\?season=(` + idRE + `)" data-sheet`).FindStringSubmatch(c.get(e))[1]
	page := c.get(sheet)
	contains(t, "any season", page, `<select name="season">`, `<option value="">Whole show</option>`, `<option value="`+s1+`" selected>Paper Moons S1</option>`)

	page = c.get(sheet + "?season=" + s1)
	contains(t, "season 1", page, `Paper Moons</span><span class="clip"> · Paper Moons S1</span></h1>`, `<input type="hidden" name="season" value="`+s1+`">`, `season=`+s1+`&amp;status=done"`)
	lacks(t, "season 1", page, "<select", "Whole show")
	w := c.req(http.MethodPost, sheet, form("season", s1, "known", "1", "finished", "nonsense"))
	contains(t, "season 1, refused", w.Body.String(), `Paper Moons</span><span class="clip"> · Paper Moons S1</span></h1>`)
	lacks(t, "season 1, refused", w.Body.String(), "<select")
	w = c.req(http.MethodPost, sheet, form("season", "", "finished", "nonsense"))
	contains(t, "the whole show, refused", w.Body.String(), `season=&amp;status=done"`)
	contains(t, "someone else's season", c.get(sheet+"?season=aaaaaaaaaaaaa"), "<select")

	c.post(e+"/log", form("season", s1, "status", "in_progress"))
	contains(t, "under way", c.get(sheet+"?season="+s1), `<a class="notice" href="/passes/`, "You&#39;re on this now")
	c.post(sheet, form("season", s1, "finished", "2026-10-20", "score", "9"))
	contains(t, "logged", c.get(e), "Rewatch")
	// Logged again, it says when it was last.
	contains(t, "again", c.get(sheet+"?season="+s1), `data-hook="previous-pass"`, "20 Oct 2026")
	w = c.req(http.MethodPost, sheet, form("season", s1, "known", "1", "finished", "nonsense"))
	contains(t, "again, refused", w.Body.String(), `data-hook="previous-pass"`)

	one := c.post("/add", form("type", "show", "title", "Short Moons", "seasons", "1", "then", "done"))
	page = c.get(one)
	contains(t, "its only season", page, `type="hidden" name="season"`, `<span class="clip"> · Short Moons S1</span></h1>`)
	lacks(t, "its only season", page, "<select")
}

// What needs a place, or has plays rather than passes, gets the whole form.
func TestAlreadyFinishedWholeForm(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	for _, typ := range []string{"live_event", "board_game"} {
		sheet := c.post("/add", form("type", typ, "title", "The Glass Opera", "then", "done"))
		w := c.req(http.MethodGet, sheet+"?back=/inbox", nil)
		want := strings.TrimSuffix(sheet, "/finish") + "/log?back=%2Finbox&status=done"
		if to := w.Header().Get("Location"); w.Code != http.StatusSeeOther || to != want {
			t.Errorf("%s: %d to %q, want %q", typ, w.Code, to, want)
		}
	}
}

// Give up is in the menu of what's under way, and leaves a date.
func TestGiveUp(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := strings.TrimSuffix(c.post("/add", form("type", "movie", "title", "Velvet Tide", "then", "start")), "/start")
	lacks(t, "not started", c.get(e), "Give up")
	c.post(e+"/log", form("status", "in_progress", "started_y", "2026", "started_m", "10", "started_d", "20", "ongoing", "1"))
	link := regexp.MustCompile(`<a href="(/passes/` + idRE + `/finish)\?status=dropped&amp;back=[^"]+" data-sheet>Give up</a>`).FindStringSubmatch(c.get(e))
	if link == nil {
		t.Fatal("no Give up in the menu")
	}
	finish, edit := link[1], strings.TrimSuffix(link[1], "/finish")+"/edit"
	sheet := c.get(finish + "?status=dropped&back=" + e)
	contains(t, "sheet", sheet, "Gave up", "Score it anyway?", "Date you gave up", `name="finished" value="2026-10-24"`, `name="status" value="dropped"`,
		`href="`+edit+`?back=`)
	lacks(t, "sheet", sheet, "How was it?", `<p class="meta">Finished</p>`)
	contains(t, "all details", sheet, "status=dropped\"")
	lacks(t, "done sheet", c.get(finish), "Gave up", "Score it anyway?", `name="status"`)

	w := c.req(http.MethodPost, finish, form("status", "dropped", "finished", "2026-10-19", "score", "0"))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("before the start: %d", w.Code)
	}
	contains(t, "refused", w.Body.String(), "Score it anyway?", `name="status" value="dropped"`, `/edit?date=2026-10-19&amp;status=dropped"`)

	// All details goes on ending it, today; the pass is as it was until saved.
	details := c.get(edit + "?status=dropped")
	contains(t, "all details", details, `value="dropped" required checked`, `name="finished_today" value="1" data-today="2026-10-24" checked`, `name="finished_d" value="24"`)
	// On the day picked on the sheet, unless that's no day it can end on.
	picked := c.get(edit + "?status=dropped&date=2026-10-23")
	contains(t, "all details, dated", picked, `name="finished_y" value="2026"`, `name="finished_d" value="23"`)
	lacks(t, "all details, dated", picked, `name="finished_today" value="1" data-today="2026-10-24" checked`)
	for _, day := range []string{"2026-10-24", "2026-10-25", "nonsense"} {
		contains(t, "all details, "+day, c.get(edit+"?status=dropped&date="+day), `name="finished_today" value="1" data-today="2026-10-24" checked`, `name="finished_d" value="24"`)
	}
	lacks(t, "all details", details, `name="ongoing" value="1" checked`)
	contains(t, "all details, done", c.get(edit+"?status=done"), `value="done" required checked`)
	contains(t, "all details, nonsense", c.get(edit+"?status=paused"), `value="in_progress" required checked`)
	lacks(t, "plain edit", c.get(edit), `value="dropped" required checked`, `name="finished_today" value="1" data-today="2026-10-24" checked`)

	w = c.req(http.MethodPost, finish, form("status", "dropped", "finished", "2026-10-22", "score", "0", "back", e))
	if v := toastValues(t, w); v.Get("m") != "toast.gave_up" || v.Get("s") != "" {
		t.Errorf("toast %v", v)
	}
	item := c.get(e)
	contains(t, "given up", item, "Gave up", "20 Oct 2026 – 22 Oct 2026")
	lacks(t, "given up", item, "Give up", "Ongoing", `data-hook="rate"`)
	contains(t, "a date kept", c.get(edit+"?status=done"), `name="finished_d" value="22"`)
	contains(t, "another picked", c.get(edit+"?status=done&date=2026-10-24"), `name="finished_d" value="24"`)
}

// All details takes along the hours typed on a playthrough's done sheet,
// also from one that comes back refused.
func TestDoneSheetHours(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := strings.TrimSuffix(c.post("/add", form("type", "game", "title", "Dune Drift", "then", "start")), "/start")
	c.post(e+"/log", form("status", "in_progress", "started_y", "2026", "started_m", "10", "started_d", "20", "hours", "5"))
	finish := regexp.MustCompile(`/passes/` + idRE + `/finish`).FindString(c.get(e))
	edit := strings.TrimSuffix(finish, "/finish") + "/edit?status=done"
	for _, x := range []struct{ q, want string }{{"", "5"}, {"&hours=7,5", "7.5"}, {"&hours=", ""}, {"&hours=many", "5"}} {
		contains(t, "whole form"+x.q, c.get(edit+x.q), `name="hours" value="`+x.want+`"`)
	}
	was := regexp.MustCompile(`name="was" value="([^"]+)"`).FindStringSubmatch(c.get(finish))[1]
	for _, x := range []struct{ hours, link string }{{"7.5", "/edit?hours=7.5&amp;status=done"}, {"5", "/edit?status=done"}, {"", "/edit?hours=&amp;status=done"}} {
		w := c.req(http.MethodPost, finish, form("was", html.UnescapeString(was), "finished", "nonsense", "hours", x.hours))
		contains(t, "refused with "+x.hours, w.Body.String(), strings.Replace(x.link, "?", "?date=nonsense&amp;", 1))
	}
	w := c.req(http.MethodPost, finish, form("finished", "nonsense"))
	contains(t, "refused, no hours sent", w.Body.String(), "/edit?date=nonsense&amp;status=done")
}

// A finished title without a score has a Rate button, on it and on each
// of its watches, and a Rate badge elsewhere that opens it with that up.
func TestRateFromTheEntry(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := strings.TrimSuffix(c.post("/add", form("type", "movie", "title", "Kettle Weather", "then", "done")), "/finish")
	c.post(e+"/finish", form("finished", "2026-10-01", "score", "0"))
	item := c.get(e)
	older := passRE.FindStringSubmatch(item)[1]
	if n := strings.Count(item, `data-hook="rate"`); n != 2 {
		t.Errorf("%d Rate buttons, want the title's and the watch's", n)
	}
	lacks(t, "before a badge", item, "data-shown-at")
	c.post(e+"/finish", form("finished", "2026-10-20", "score", "0"))
	latest := passRE.FindStringSubmatch(c.get(e))[1]
	if latest == older {
		t.Fatal("the latest watch isn't first")
	}

	// The badges: Home's names its watch, Library's the title.
	contains(t, "home", c.get("/"), `<a class="rate-corner" href="`+e+`?rate=`+latest+`" aria-label="Rate Kettle Weather">`, e+`?rate=`+older+`"`)
	contains(t, "library", c.get("/library"), `href="`+e+`?rate=1" aria-label="Rate Kettle Weather"`)
	up := func(q string) string {
		t.Helper()
		page := c.get(e + q)
		m := nowRE.FindAllStringSubmatchIndex(page, -1)
		if len(m) == 0 {
			return ""
		}
		if len(m) > 1 || page[m[0][2]:m[0][3]] != e {
			t.Errorf("%s: %d sheets up, at %s", q, len(m), page[m[0][2]:m[0][3]])
		}
		return regexp.MustCompile(`/passes/(` + idRE + `)/score`).FindStringSubmatch(page[m[0][0]:])[1]
	}
	for q, want := range map[string]string{"": "", "?rate=1": latest, "?rate=" + latest: latest, "?rate=" + older: older, "?rate=nonsense": latest} {
		if got := up(q); got != want {
			t.Errorf("%q opens the sheet of %q, want %q", q, got, want)
		}
	}

	// Rate later says nothing; a score is saved, said and undone.
	score := "/passes/" + latest + "/score"
	if w := c.req(http.MethodPost, score, form("score", "0")); w.Header().Get("Location") != e || len(w.Result().Cookies()) != 0 {
		t.Errorf("rate later: on to %q, cookies %v", w.Header().Get("Location"), w.Result().Cookies())
	}
	w := c.req(http.MethodPost, score, form("score", "8"))
	v := toastValues(t, w)
	if w.Header().Get("Location") != e || v.Get("m") != "toast.rated" || v.Get("t") != "Kettle Weather" || v.Get("s") != "8" {
		t.Errorf("rated: on to %q, toast %v", w.Header().Get("Location"), v)
	}
	// The title is scored; its older watch can still be.
	if got := up("?rate=1"); got != "" {
		t.Errorf("a scored title opens the sheet of %s", got)
	}
	if got := up("?rate=" + older); got != older {
		t.Errorf("the older watch's badge opens the sheet of %q", got)
	}
	c.post(e+"/undo", form("from", v.Get("f"), "to", v.Get("to")))
	if got := up("?rate=1"); got != latest {
		t.Errorf("undone, opens the sheet of %q", got)
	}
	if v := toastValues(t, c.req(http.MethodPost, score, form("score", "none"))); v.Get("m") != "toast.rated_none" || v.Has("s") && v.Get("s") != "" {
		t.Errorf("no score: toast %v", v)
	}
	if got := up("?rate=" + latest); got != older {
		t.Errorf("with the latest answered, opens the sheet of %q, want the other's", got)
	}
	// With its finishes answered, a time given up is what Library's badge
	// is for.
	c.post("/passes/"+older+"/score", form("score", "none"))
	lacks(t, "all answered", c.get("/library"), "?rate=")
	c.post(e+"/log", form("status", "dropped", "finished_y", "2024"))
	contains(t, "given up once", c.get("/library"), e+"?rate=1")
	given := up("?rate=1")
	if given == "" || given == latest || given == older {
		t.Errorf("given up once, opens the sheet of %q", given)
	}
	c.post(e+"/log", form("status", "dropped", "finished_y", "2025", "score", "none"))
	if got := up("?rate=1"); got != given {
		t.Errorf("given up twice, one answered: opens the sheet of %q, want %q", got, given)
	}
	if w := c.as(robin).req(http.MethodPost, score, form("score", "1")); w.Code != http.StatusNotFound {
		t.Errorf("robin rating: %d", w.Code)
	}
	contains(t, "after robin", c.get(e), `data-hook="no-score"`)
}

// A season's Rate names the season, and a board game's badge opens the
// sheet it already had.
func TestRateSeasonAndBoardGame(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := strings.TrimSuffix(c.post("/add", form("type", "show", "title", "Paper Moons", "seasons", "2", "then", "done")), "/finish")
	s1 := regexp.MustCompile(`/finish\?season=(` + idRE + `)`).FindStringSubmatch(c.get(e))[1]
	c.post(e+"/finish", form("season", s1, "finished", "2026-10-01", "score", "0"))
	contains(t, "season 1 to rate", c.get(e), `How was it? <span class="muted">Paper Moons S1</span>`, `aria-label="Rate Paper Moons S1">Rate</summary>`)

	g := strings.TrimSuffix(c.post("/add", form("type", "board_game", "title", "Harbour Masters", "then", "none")), "/finish")
	lacks(t, "board game", c.get(g), "data-shown-at")
	if m := nowRE.FindStringSubmatch(c.get(g + "?rate=1")); m == nil || m[1] != g {
		t.Errorf("its badge opens %v, want its score sheet", m)
	}
	// Its badge at Home, for a pass logged on it, is for the game's score.
	c.post(g+"/log", form("status", "done", "finished_y", "2026", "finished_m", "10", "finished_d", "20"))
	contains(t, "at home", c.get("/"), `aria-label="Rate Harbour Masters"`)
	for _, score := range []string{"8", "none"} {
		c.post(g+"/score", form("score", score))
		lacks(t, "at home, scored "+score, c.get("/"), `aria-label="Rate Harbour Masters"`)
	}
}
