package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/store"
)

func TestHealthSteam(t *testing.T) {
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
	const account = "76561190000000001"
	fatal(s.SetSteamID(ctx, u, account))
	id, err := s.AddEntry(ctx, u, store.NewEntry{Type: "game", Title: "Orbit Gardener", ExternalIDs: map[string]any{"steam": "10"}})
	fatal(err)
	_, err = s.AddPass(ctx, u, id, store.PassInput{Status: "done", Score: 8})
	fatal(err)
	now := time.Now()
	fatal(s.SaveSteamGames(ctx, u, []store.SteamOwned{{AppID: 10, Name: "Orbit Gardener", Minutes: 180}}, now))
	fatal(s.SaveSteamYear(ctx, u, account, 2024, []store.SteamMonth{
		{AppID: 10, Month: "2024-02", Minutes: 120, Sessions: 1}, {AppID: 10, Month: "2024-10", Minutes: 60, Sessions: 1}}, now))
	entry := "/entries/" + c.id(id)

	page := c.get("/health")
	for _, want := range []string{"Steam 3h · no hours logged", "1 playthrough with no hours", `>Started Feb 2024<`, `>Finished Oct 2024<`, "Feb 2024, then Oct 2024",
		`href="/health?show=playtime"`, `action="` + entry + `/steam-dates"`, `href="` + entry + `/split"`} {
		contains(t, "health", page, want)
	}
	contains(t, "filling in keeps the list as long", c.get("/health?show=playtime&n=60"), `action="/health/hours">
  <input type="hidden" name="show" value="playtime"><input type="hidden" name="n" value="60">`)
	if one := c.get("/health?show=split"); strings.Contains(one, "no hours logged") || !strings.Contains(one, "then Oct 2024") {
		t.Error("one check shows another's games")
	}

	split := c.get(entry + "/split")
	for _, want := range []string{"Feb 2024 – Oct 2024", `viewBox="0 0 252 60"`, `<rect x="0" y="0" width="22" height="60"/>`, `<rect x="224" y="30" width="22" height="30" class="new"/>`, "score and notes stay here"} {
		contains(t, "split page", split, want)
	}

	if n := strings.Count(split, `<rect x=`); n != 2 {
		t.Errorf("%d bars for two months played", n)
	}

	contains(t, "filled in", c.post("/health/hours", form("show", "split", "n", "60")), "/health?n=60&show=split")
	if w := c.req(http.MethodPost, "/health/hours", nil); toastOf(t, w) != "" {
		t.Errorf("nothing to fill in: %s", toastOf(t, w))
	}
	if page := c.get("/health"); strings.Contains(page, "no hours logged") {
		t.Error("still no hours")
	}
	// What they'd do now isn't what the page showed.
	for _, x := range []struct{ path, back string }{{"/steam-dates", "/health?show=steam_dates"}, {"/split", entry + "/split"}} {
		w := c.req(http.MethodPost, entry+x.path, form("show", "steam_dates", "started", "2024-01", "finished", "2024-10", "shown", "2024-02 2024-02 9 2024-10 2024-10 1"))
		if w.Header().Get("Location") != x.back || toastOf(t, w) != "toast.steam_changed" {
			t.Errorf("%s as it isn't: %s, %s", x.path, w.Header().Get("Location"), toastOf(t, w))
		}
	}
	contains(t, "after other dates", c.get("/health"), ">Started Feb 2024<", "Feb 2024, then Oct 2024")
	contains(t, "dated", c.post(entry+"/steam-dates", form("show", "steam_dates", "started", "2024-02", "finished", "2024-10")), "/health?show=steam_dates")
	contains(t, "split", c.post(entry+"/split", form("shown", "2024-02 2024-02 2 2024-10 2024-10 1")), entry)
	page = c.get(entry)
	contains(t, "both playthroughs", page, "Feb 2024", "Oct 2024", "2h", "1h")
	// Nothing left: pressed twice, each goes back to the page.
	contains(t, "dated twice", c.post(entry+"/steam-dates", nil), "/health")
	contains(t, "split twice", c.post(entry+"/split", nil), "/health")
	if w := c.req(http.MethodPost, "/undo", form("from", c.id(5), "to", c.id(4))); w.Code != http.StatusNotFound {
		t.Errorf("a backwards undo: %d", w.Code)
	}
	if w := c.req(http.MethodPost, "/undo", form("to", c.id(100000))); w.Code != http.StatusNotFound {
		t.Errorf("an undo from nowhere: %d", w.Code)
	}
	if w := c.req(http.MethodPost, "/undo", nil); w.Code != http.StatusNotFound {
		t.Errorf("an undo of nothing: %d", w.Code)
	}
}
