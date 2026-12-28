package web

import (
	"database/sql"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/store"
)

// playedApp is an app whose user played one game for 40minutes since the
// sync before the last, with the playthroughs given.
type playedApp struct {
	*client
	db     *sql.DB
	entry  string
	passes []string // latest first, as the game's page lists them
}

func newPlayedApp(t *testing.T, passes ...store.PassInput) playedApp {
	t.Helper()
	d := dbtest.Migrated(t)
	c := newApp(t, d)
	c.get("/")
	ctx, s := t.Context(), &store.Store{DB: d}
	fatal := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var u int64
	fatal(d.QueryRowContext(ctx, `SELECT id FROM users ORDER BY id LIMIT 1`).Scan(&u))
	fatal(s.SetSteamID(ctx, u, "76561190000000001"))
	id, err := s.AddEntry(ctx, u, store.NewEntry{Type: "game", Title: "Orbit Gardener", ExternalIDs: map[string]any{"steam": "10"}})
	fatal(err)
	for _, in := range passes {
		_, err := s.AddPass(ctx, u, id, in)
		fatal(err)
	}
	_, err = d.ExecContext(ctx, `UPDATE passes SET stopped_at = '2026-07-08T12:00:00Z' WHERE status = 'paused'`)
	fatal(err)
	at := time.Now().Add(time.Hour)
	for i, m := range []int64{600, 640} {
		at := at.Add(time.Duration(i) * time.Hour)
		fatal(s.SaveSteamGames(ctx, u, []store.SteamOwned{{AppID: 10, Name: "Orbit Gardener", Minutes: m, LastPlayed: at}}, at))
	}
	a := playedApp{client: c, db: d, entry: "/entries/" + c.id(id)}
	for _, m := range regexp.MustCompile(`id="pass-(\w+)"`).FindAllStringSubmatch(c.get(a.entry), -1) {
		a.passes = append(a.passes, m[1])
	}
	return a
}

const playWaits = `data-hook="play-offer"`

func TestPlayOfferPages(t *testing.T) {
	t.Parallel()
	steamOn := func(status string) store.PassInput {
		return store.PassInput{Status: status, Service: "steam", Hours: 5}
	}
	for _, tc := range []struct {
		name    string
		passes  []store.PassInput
		meta    string // in the inbox
		buttons []string
	}{
		{"paused", []store.PassInput{steamOn("paused")}, "· paused 8 Jul 2026", []string{"Resume", "Just add it", "New playthrough", "Skip"}},
		{"finished", []store.PassInput{{Status: "done", Service: "steam", Finished: "2025-09-10"}}, "· finished 10 Sep 2025", []string{"Playing again", "Add to last", "Skip"}},
		{"finished sometime", []store.PassInput{{Status: "done", Service: "gog"}}, "· finished<", []string{"Playing again", "Skip"}},
		{"given up", []store.PassInput{steamOn("dropped")}, "· given up", []string{"Playing again", "Add to last", "Skip"}},
		{"several", []store.PassInput{steamOn("in_progress"), steamOn("in_progress")}, "· 2 in progress", []string{"Skip"}},
		{"no service", []store.PassInput{{Status: "in_progress"}}, "· in progress", []string{"Add to it", "New playthrough", "Skip"}},
		{"on a console", []store.PassInput{{Status: "in_progress", Service: "physical", Platform: "Switch"}}, "· playing on Switch", []string{"New playthrough", "Skip"}},
		{"elsewhere", []store.PassInput{{Status: "in_progress", Service: "gog", Platform: "PC"}}, "· playing on GOG", []string{"New playthrough", "Skip"}},
	} {
		a := newPlayedApp(t, tc.passes...)
		inbox, page := a.get("/inbox"), a.get(a.entry)
		contains(t, tc.name+", searched", a.get("/inbox?show=played&q=orbit"), "<h2>Played again</h2>", "&#43;40min since")
		lacks(t, tc.name+", searched for another", a.get("/inbox?show=played&q=moss"), "Played again")
		contains(t, tc.name, inbox, "<h2>Played again</h2>", "&#43;40min since", tc.meta, `<a href="/inbox?show=played">Games <span class="n">1</span></a>`)
		contains(t, tc.name, page, playWaits, "Played 40min more on Steam")
		button := regexp.MustCompile(`(?s)<button[^>]*name="(?:to|resume)"[^>]*>([^<]*)</button>`)
		for where, html := range map[string]string{"inbox": inbox, "page": page} {
			var got []string
			for _, m := range button.FindAllStringSubmatch(html, -1) {
				got = append(got, m[1])
			}
			if strings.Join(got, ",") != strings.Join(tc.buttons, ",") {
				t.Errorf("%s, %s: buttons %q, want %q", tc.name, where, got, tc.buttons)
			}
		}
		if chooses := strings.Contains(inbox, a.entry+"/play?show=all") && strings.Contains(page, `href="`+a.entry+`/play"`); chooses != (tc.name == "several") {
			t.Errorf("%s: chooser offered: %v", tc.name, chooses)
		}
		a.checkCatalan("/inbox")
		a.checkCatalan(a.entry)
	}
}

// Play to place counts beside untracked games, and is Steam's.
func TestPlayOfferTab(t *testing.T) {
	t.Parallel()
	a := newPlayedApp(t, store.PassInput{Status: "paused", Service: "steam", Hours: 5})
	var u int64
	if err := a.db.QueryRowContext(t.Context(), `SELECT id FROM users ORDER BY id LIMIT 1`).Scan(&u); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(3 * time.Hour)
	if err := (&store.Store{DB: a.db}).SaveSteamGames(t.Context(), u, []store.SteamOwned{
		{AppID: 10, Name: "Orbit Gardener", Minutes: 640, LastPlayed: at.Add(-time.Hour)}, {AppID: 20, Name: "Moss Circuit", Minutes: 95, LastPlayed: at}}, at); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"", "&store=steam"} {
		contains(t, "played"+q, a.get("/inbox?show=played"+q), "Played again", "Orbit Gardener", "Moss Circuit", `Played <span class="n">2</span>`)
	}
	ofGOG := a.get("/inbox?show=played&store=gog")
	contains(t, "GOG's", ofGOG, `Played <span class="n">0</span>`)
	lacks(t, "GOG's", ofGOG, "Played again", "Orbit Gardener", "Moss Circuit")
}

func TestPlayOfUnloggedGame(t *testing.T) {
	t.Parallel()
	a := newPlayedApp(t)
	for _, path := range []string{"/inbox", "/inbox?show=played"} {
		page := a.get(path)
		contains(t, path, page, "<h2>Games you&#39;ve played</h2>", "11h · in your library", `action="/inbox/steam/10/track"`)
		lacks(t, path, page, "Played again")
	}
	contains(t, "Steam's own tabs", a.get("/inbox?show=played"), `<a aria-current="page" href="/inbox?show=played">Played <span class="n">1</span></a>`)
	contains(t, "searched", a.get("/inbox?show=played&q=%C3%B3rbit"), "11h · in your library")
	lacks(t, "searched for another", a.get("/inbox?show=played&q=moss"), "11h · in your library")
	contains(t, "page", a.get(a.entry), playWaits, "Played 11h on Steam")
	lacks(t, "another tab", a.get("/inbox?show=unplayed"), "11h")
	a.post(a.entry+"/play", form("to", "skip"))
	lacks(t, "page once skipped", a.get(a.entry), playWaits)
}

func TestPlayAnswers(t *testing.T) {
	t.Parallel()
	paused := store.PassInput{Status: "paused", Service: "steam", Hours: 5}
	for _, tc := range []struct {
		field, value string
		want, not    []string
	}{
		{"resume", "", []string{"5h\u00a040min", "status-in_progress"}, []string{"status-paused"}},
		{"to", "", []string{"5h\u00a040min", "status-paused"}, []string{"status-in_progress"}},
		{"to", "new", []string{"<span>40min</span>", "<span>5h</span>", "status-in_progress", "status-paused"}, nil},
		{"to", "skip", []string{"<span>5h</span>", "status-paused"}, []string{"status-in_progress"}},
	} {
		a := newPlayedApp(t, paused)
		if tc.value == "" {
			tc.value = a.passes[0]
		}
		if to := a.post(a.entry+"/play", form(tc.field, tc.value, "show", "played")); to != "/inbox?show=played" {
			t.Errorf("answered in the inbox: on to %q", to)
		}
		lacks(t, "inbox", a.get("/inbox"), "Played again")
		page := a.get(a.entry)
		contains(t, tc.field+" "+tc.value, page, tc.want...)
		lacks(t, tc.field+" "+tc.value, page, append(tc.not, playWaits)...)
		if to := a.post(a.entry+"/play", form(tc.field, tc.value)); to != a.entry {
			t.Errorf("answered again on the page: on to %q", to)
		}
		if got := a.get(a.entry); strings.Count(got, `class="card pass"`) != strings.Count(page, `class="card pass"`) {
			t.Error("the second answer logged a playthrough")
		}
	}
	a := newPlayedApp(t, paused)
	for _, bad := range []string{"", "nope", a.id(9999)} {
		if w := a.req(http.MethodPost, a.entry+"/play", form("to", bad)); w.Code != http.StatusNotFound {
			t.Errorf("to %q: %d", bad, w.Code)
		}
	}
	contains(t, "still waiting", a.get(a.entry), playWaits)
}

func TestPlayChooser(t *testing.T) {
	t.Parallel()
	a := newPlayedApp(t, store.PassInput{Status: "in_progress", Service: "steam", Hours: 14, Started: "2026-06-09", Companions: []string{"Alex"}},
		store.PassInput{Status: "in_progress", Service: "steam"})
	page := a.get(a.entry + "/play?show=played")
	contains(t, "chooser", page, "Which playthrough?", "40min on Steam since", "Started 9 Jun 2026", "14h → 15h", "With Alex", `name="show" value="played"`, `href="/inbox?show=played"`)
	if n := strings.Count(page, " checked"); n != 1 {
		t.Errorf("%d choices picked", n)
	}
	a.checkCatalan(a.entry + "/play")
	alex := regexp.MustCompile(`(?s)value="(\w+)"[^>]*>\s*<span>Started 9 Jun 2026`).FindStringSubmatch(page)
	if alex == nil {
		t.Fatal("no choice started in June")
	}
	a.post(a.entry+"/play", form("to", alex[1]))
	contains(t, "chosen", a.get(a.entry), "15h")
	if w := a.req(http.MethodGet, a.entry+"/play", nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != a.entry {
		t.Errorf("nothing to choose: %d to %q", w.Code, w.Header().Get("Location"))
	}
	one := newPlayedApp(t, store.PassInput{Status: "paused", Service: "steam", Hours: 5})
	if w := one.req(http.MethodGet, one.entry+"/play", nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != one.entry {
		t.Errorf("only one to choose: %d to %q", w.Code, w.Header().Get("Location"))
	}
}

// All shows the start of each section and links to the rest: play of
// games with no playthrough counts with the untracked ones.
func TestInboxPreviews(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	c := newApp(t, d)
	c.get("/")
	ctx, s := t.Context(), &store.Store{DB: d}
	fatal := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var u int64
	fatal(d.QueryRowContext(ctx, `SELECT id FROM users ORDER BY id LIMIT 1`).Scan(&u))
	fatal(s.SetSteamID(ctx, u, "76561190000000001"))
	var before, after []store.SteamOwned
	at := time.Now().Add(time.Hour)
	for i := int64(1); i <= 9; i++ {
		name := fmt.Sprint("Game ", i)
		if i <= 6 { // four paused, two with no playthrough, three untracked
			id, err := s.AddEntry(ctx, u, store.NewEntry{Type: "game", Title: name, ExternalIDs: map[string]any{"steam": fmt.Sprint(i)}})
			fatal(err)
			if i <= 4 {
				_, err := s.AddPass(ctx, u, id, store.PassInput{Status: "paused", Service: "steam", Hours: 5})
				fatal(err)
			}
		}
		before = append(before, store.SteamOwned{AppID: i, Name: name, Minutes: 600, LastPlayed: at})
		after = append(after, store.SteamOwned{AppID: i, Name: name, Minutes: 640, LastPlayed: at.Add(time.Hour)})
	}
	fatal(s.SaveSteamGames(ctx, u, before, at))
	fatal(s.SaveSteamGames(ctx, u, after, at.Add(time.Hour)))
	inbox := c.get("/inbox")
	contains(t, "inbox", inbox, `<a href="/inbox?show=played">See all 4 ›</a>`, `<a href="/inbox?show=played">See all 5 ›</a>`)
	if n := strings.Count(inbox, `<li class="row`); n != 6 {
		t.Errorf("%d rows, want three of each section", n)
	}
}
