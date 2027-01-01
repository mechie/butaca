package web

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var playEditRE = regexp.MustCompile(`/plays/` + idRE + `/edit`)

// A play's pencil opens the play sheet filled in, and saving changes what
// was changed in it.
func TestEditPlay(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := c.post("/add", form("type", "board_game", "title", "Harbor Lights", "then", "none"))
	c.post(e+"/plays", form("date", "2026-10-01", "outcome", "coop_win", "played", "1", "players", "Robin, Kai"))
	c.post(e+"/plays", form("date", "2026-10-02", "outcome", "competitive", "played", "1", "my_score", "41", "players", "Alex, Jordan",
		"notes", "Close."))
	c.post(e+"/plays", form("date", "2026-10-03", "outcome", "coop_win", "played", "1", "player", "Robin", "player", "Kai"))
	edit := playEditRE.FindAllString(c.get(e), -1)[1]
	page := c.get(edit)
	contains(t, "edit form", page, "Edit play", `action="`+edit+`"`, `name="date" value="2026-10-02"`, `name="my_score" value="41"`, `rows="3">Close.</textarea>`,
		strings.TrimSuffix(edit, "/edit")+`/delete`)
	if strings.Contains(page, "(optional)") || !strings.Contains(c.get(e), "(optional)") {
		t.Error("the fields to log a play say which are optional, a logged one's don't")
	}
	// Who played comes first, ticked, though others played more.
	ids := map[string]string{}
	var order []string
	for _, m := range regexp.MustCompile(`name="player" value="(`+idRE+`)"( checked)?>.*?<span class="name">([^<]*)`).FindAllStringSubmatch(page, -1) {
		ids[m[3]] = m[1]
		order = append(order, m[3]+m[2])
	}
	if got := strings.Join(order, ", "); got != "Alex checked, Jordan checked, Kai, Robin" {
		t.Errorf("rows: %s", got)
	}

	old := c.stale(edit)
	w := c.req(http.MethodPost, edit, with(old, "player", ids["Alex"], "winner", ids["Alex"], "players", "Sam", "my_score", "43"))
	if v := toastValues(t, w); w.Header().Get("Location") != e || v.Get("m") != "toast.play_edited" || v.Get("t") != "Harbor Lights" || v.Get("f") == "" {
		t.Errorf("saved: %q, toast %v", w.Header().Get("Location"), v)
	}
	now := form("date", "2026-10-02", "outcome", "competitive", "played", "1", "player", ids["Alex"], "winner", ids["Alex"], "my_score", "43", "notes", "Close.")
	page = c.get(edit)
	now.Add("player", regexp.MustCompile(`value="(` + idRE + `)" checked>[^\n]*<span class="name">Sam`).FindStringSubmatch(page)[1])
	c.want(edit, now)
	contains(t, "history", c.get(e+"/history"), "Changed the play of 2 Oct 2026", "Players: Me, Alex, Jordan → Me, Alex, Sam", "Won: Alex", "My score: 41 → 43")

	// A form left open keeps what changed since, but for what it changes.
	c.post(edit, with(old, "date", "2026-10-05", "notes", "Close.\r\n"))
	now.Set("date", "2026-10-05")
	c.want(edit, now)

	// Nothing changed, nothing said; back to every play when it was there.
	w = c.req(http.MethodPost, edit+"?plays=all", c.stale(edit))
	if loc := w.Header().Get("Location"); loc != e+"?plays=all" || len(w.Result().Cookies()) != 0 {
		t.Errorf("an untouched save: to %q, cookies %v", loc, w.Result().Cookies())
	}
	contains(t, "every play", c.get(e+"?plays=all"), edit+"?plays=all")
	del := strings.TrimSuffix(edit, "edit") + "delete?back=" + e + "%3Fplays=all"
	contains(t, "every play's edit form", c.get(edit+"?plays=all"), `href="`+del+`"`)
	contains(t, "deleting from every play", c.get(del), `href="`+e+`?plays=all"`)

	// Refused, it comes back as typed.
	w = c.req(http.MethodPost, edit, with(c.stale(edit), "my_score", "lots", "players", "Riley", "others_won", "1"))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a score that isn't a number: %d", w.Code)
	}
	contains(t, "refused", w.Body.String(), `name="my_score" value="lots"`, `name="players" value="Riley"`, `name="others_won" value="1" checked`, `name="date" value="2026-10-05"`)
	c.want(edit, now)
	if w := c.req(http.MethodPost, edit, with(c.stale(edit), "player", "Alex")); w.Code != http.StatusNotFound {
		t.Errorf("a row that isn't a person: %d", w.Code)
	}
	for _, path := range []string{"/plays/7/edit", "/plays/" + c.id(999) + "/edit"} {
		if w := c.req(http.MethodGet, path, nil); w.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d", path, w.Code)
		}
	}
}

// openPlay is a play's edit form as a browser without JavaScript sends it
// untouched, from its page.
func (c *client) openPlay(page string) url.Values {
	f := c.formIn(page)
	for _, m := range regexp.MustCompile(`name="there" value="([^"]*)"`).FindAllStringSubmatch(page, -1) {
		f.Add("there", m[1])
	}
	for _, field := range []string{"player", "winner", "played", "won"} {
		f.Del(field)
		for _, m := range regexp.MustCompile(`name="`+field+`" value="([^"]*)" checked`).FindAllStringSubmatch(page, -1) {
			f.Add(field, m[1])
		}
	}
	return f
}

// Unticking who won takes them off the play, though without JavaScript
// their Won stays ticked; ticking Won for someone who wasn't there adds
// them. Whatever became of them meanwhile.
func TestEditPlayWinners(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := c.post("/add", form("type", "board_game", "title", "Harbor Lights", "then", "none"))
	c.post(e+"/plays", form("date", "2026-10-01", "outcome", "competitive", "players", "Kai, Alex, Sam"))
	c.post(e+"/plays", form("date", "2026-10-02", "outcome", "competitive", "players", "Alex, Sam", "others_won", "1"))
	edit := playEditRE.FindString(c.get(e))
	alex, sam, kai := c.playRow(edit, "Alex"), c.playRow(edit, "Sam"), c.playRow(edit, "Kai")
	open := func() url.Values { return c.openPlay(c.get(edit)) }
	// is checks who the play has, and who of them won.
	is := func(what string, players, winners []string) {
		t.Helper()
		f := open()
		slices.Sort(f["player"])
		slices.Sort(players)
		slices.Sort(f["winner"])
		slices.Sort(winners)
		if !slices.Equal(f["player"], players) || !slices.Equal(f["winner"], winners) {
			t.Errorf("%s: players %q, winners %q; want %q, %q", what, f["player"], f["winner"], players, winners)
		}
	}
	as := func(f url.Values, player, winner []string) url.Values {
		f = with(f)
		f["player"], f["winner"] = player, winner
		return f
	}
	both := []string{alex, sam}
	is("logged", both, []string{alex, sam})
	c.post(edit, as(open(), []string{alex}, both))
	is("Sam unticked", []string{alex}, []string{alex})
	c.post(edit, as(open(), []string{alex}, []string{alex, sam}))
	is("Sam won, unticked", []string{alex, sam}, []string{alex, sam})
	c.post(edit, with(as(open(), []string{sam}, []string{alex, sam, kai}), "outcome", "coop_win"))
	is("co-op, its Won toggles hidden", []string{sam}, nil)
	c.post(edit, with(as(open(), both, nil), "outcome", "competitive"))

	// Alex, as a form left open has them, is merged into Robin.
	old := open()
	robin := c.merge("Robin", alex)
	c.post(edit, as(old, both, []string{alex}))
	is("Alex won, now Robin", []string{robin, sam}, []string{robin})
	c.post(edit, as(old, []string{sam}, []string{alex}))
	is("Alex unticked, now Robin", []string{sam}, nil)

	// Sam, taken off meanwhile, is said to have won.
	old = open()
	c.post(edit, as(open(), []string{kai}, nil))
	c.post(edit, as(old, []string{sam}, []string{sam}))
	is("Sam won, taken off meanwhile", []string{kai, sam}, []string{sam})

	// On a refused form's page, what it shows ticked can be unticked.
	w := c.req(http.MethodPost, edit, with(as(open(), []string{kai, robin}, []string{robin}), "my_score", "99999999999999999999"))
	f := c.openPlay(w.Body.String())
	if w.Code != http.StatusUnprocessableEntity || !slices.Equal(f["winner"], []string{robin}) {
		t.Fatalf("refused: %d, %v", w.Code, f)
	}
	c.post(edit, with(as(f, []string{kai}, []string{robin}), "my_score", ""))
	is("unticked once refused", []string{kai}, nil)

	// Someone who won is ticked on a refused form's page too.
	f = c.openPlay(c.req(http.MethodPost, edit, with(as(open(), []string{kai}, []string{sam}), "my_score", "99999999999999999999")).Body.String())
	if !slices.Contains(f["player"], sam) || !slices.Contains(f["winner"], sam) {
		t.Errorf("Sam won, refused: %v", f)
	}

	// The user's own row goes the same way.
	mine := func(what, played, won string) {
		t.Helper()
		if f := open(); f.Get("played") != played || f.Get("won") != won {
			t.Errorf("%s: played %q, won %q; want %q, %q", what, f.Get("played"), f.Get("won"), played, won)
		}
	}
	mine("not at the table", "", "")
	c.post(edit, with(open(), "won", "1"))
	mine("won", "1", "1")
	f = open()
	f.Del("played")
	c.post(edit, f)
	mine("unticked", "", "")
	c.post(edit, with(open(), "won", "1"))
	f = with(open(), "my_score", "99999999999999999999")
	f.Del("played")
	c.post(edit, with(c.openPlay(c.req(http.MethodPost, edit, f).Body.String()), "my_score", ""))
	mine("unticked, once refused", "", "")
}

// merge merges the person with an ID into a new one, whose ID it returns.
func (c *client) merge(into, from string) string {
	c.t.Helper()
	p := c.post("/people", form("name", into))
	c.post(p+"/merge", form("from", from))
	return strings.TrimPrefix(p, "/people/")
}

// playRow is the ID that someone's row sends on a play's edit form.
func (c *client) playRow(edit, name string) string {
	c.t.Helper()
	m := regexp.MustCompile(`name="player" value="(` + idRE + `)"[^\n]*<span class="name">` + name + `<`).FindStringSubmatch(c.get(edit))
	if m == nil {
		c.t.Fatalf("no row for %s on %s", name, edit)
	}
	return m[1]
}

// A refused form keeps everyone ticked in it, whatever became of them
// meanwhile.
func TestRefusedPlayKeepsPlayers(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := c.post("/add", form("type", "board_game", "title", "Harbor Lights", "then", "none"))
	c.post(e+"/plays", form("date", "2026-10-01", "outcome", "competitive", "players", "Kai"))
	c.post(e+"/plays", form("date", "2026-10-02", "outcome", "competitive", "players", "Alex"))
	edits := playEditRE.FindAllString(c.get(e), -1)
	edit := edits[0]
	alex, kai := c.playRow(edit, "Alex"), c.playRow(edit, "Kai")
	old := c.stale(edit)
	c.post(strings.TrimSuffix(edits[1], "edit")+"delete", nil)
	robin := c.merge("Robin", alex)

	f := with(old, "my_score", "99999999999999999999")
	f["player"], f["winner"] = []string{alex, kai}, []string{kai}
	w := c.req(http.MethodPost, edit, f)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a score too long: %d", w.Code)
	}
	contains(t, "refused", w.Body.String(), `name="player" value="`+robin+`" checked`, `name="player" value="`+kai+`" checked`, `name="winner" value="`+kai+`" checked`)
}

// A play known by its year keeps the fields that say only that, and one
// with no date the calendar, empty.
func TestEditPlayDates(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := c.post("/add", form("type", "board_game", "title", "Harbor Lights", "then", "none"))
	c.post(e+"/plays", form("date", "2024", "outcome", "coop_win", "played", "1"))
	edit := playEditRE.FindString(c.get(e))
	page := c.get(edit)
	contains(t, "a year's form", page, `name="date_y" value="2024"`, `name="date_m"`, `name="date_d"`)
	lacks(t, "a year's form", page, `name="date"`)
	old := c.stale(edit)
	c.post(edit, with(old, "notes", "A long one."))
	c.want(edit, form("date_y", "2024", "outcome", "coop_win", "played", "1", "notes", "A long one."))
	c.post(edit, with(old, "date_m", "6", "date_d", "9"))
	now := form("date", "2024-06-09", "outcome", "coop_win", "played", "1", "notes", "A long one.")
	c.want(edit, now)
	// Left open on the year, it neither puts it back nor loses a new one.
	c.post(edit, with(old, "outcome", "coop_loss"))
	now.Set("outcome", "coop_loss")
	c.want(edit, now)
	day := c.stale(edit)
	c.post(edit, with(old, "date_y", "2023"))
	now.Del("date")
	now.Set("date_y", "2023")
	c.want(edit, now)
	c.post(edit, with(day, "date", ""))
	now.Del("date_y")
	c.want(edit, now)
	contains(t, "an undated form", c.get(edit), `name="date" value=""`)
	if w := c.req(http.MethodPost, edit, with(old, "date_m", "13")); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("a month that isn't one: %d", w.Code)
	}
}
