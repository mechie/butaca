package web

import (
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/store"
)

func TestHoursView(t *testing.T) {
	t.Parallel()
	game := func(shares ...store.PlayShare) store.PlayedGame {
		g := store.PlayedGame{Shares: shares}
		for _, s := range shares {
			g.Minutes += s.Minutes
		}
		return g
	}
	v := newHoursView(store.Played{
		Games: []store.PlayedGame{
			game(store.PlayShare{Platform: "PC", Service: "steam", Minutes: 300}, store.PlayShare{Platform: "PC", Service: "gog", Minutes: 29}),
			game(store.PlayShare{Platform: "R&D box", Minutes: 200}),
			game(store.PlayShare{Platform: "pc", Service: "epic", Minutes: 400}, store.PlayShare{Minutes: 30}),
			game(store.PlayShare{Platform: "Arcade", Minutes: 29}),
			game(store.PlayShare{Platform: "PC", Minutes: 60}),
		},
		Of: 9, Passes: 8, Timed: 7,
	}, 2025)
	const all = "/library?type=game&year_from=2025&year_to=2025"
	want := []platformHours{
		{"PC", all + "&platform=PC", 789, []storeHours{{"epic", 400}, {"steam", 300}, {"", 60}}},
		{"R&D box", all + "&platform=R%26D+box", 200, nil},
		{"", "", 30, nil},
	}
	if v.URL != all || !reflect.DeepEqual(v.Platforms, want) {
		t.Errorf("%s: %+v, want %+v", v.URL, v.Platforms, want)
	}
	if v.Minutes != 1048 || v.Games != 5 || v.Of != 9 || v.Passes != 8 || v.Timed != 7 || len(v.Top) != 3 || v.Rest != "" {
		t.Errorf("%+v", v)
	}
	if rest := newHoursView(store.Played{Fillable: true}, 0).Rest; rest != "/health?show=playtime" {
		t.Errorf("the rest at %q", rest)
	}
	if ever := newHoursView(store.Played{Games: []store.PlayedGame{game(store.PlayShare{Platform: "PC", Minutes: 30})}}, 0); !ever.Any() || ever.Platforms[0].URL != "/library?type=game&platform=PC" {
		t.Errorf("all time: %+v", ever)
	}
	if newHoursView(store.Played{Games: []store.PlayedGame{game(store.PlayShare{Minutes: 29})}}, 0).Any() {
		t.Error("29 minutes are hours")
	}
}

func TestStatsHours(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	log := func(title string, kv ...string) {
		t.Helper()
		e := c.post("/add", form("type", "game", "title", title, "then", "none"))
		c.post(e+"/log", form(append([]string{"status", "done"}, kv...)...))
	}
	log("Orbit Gardener", "finished_y", "2025", "hours", "12.5", "platform", "PC", "service", "gog")
	log("Harbor Tram Depot", "finished_y", "2025", "hours", "8", "platform", "Switch", "service", "physical")
	log("Tidebound", "finished_y", "2025")
	log("Lantern Market", "finished_y", "2024", "hours", "100")

	year := c.get("/stats/2025")
	contains(t, "the year", year, `<a href="#played"><strong>21h</strong><span>Played</span><span class="tile-meta" data-hook="meta">from 2 of 3 games</span></a>`,
		`<section id="played">`, `href="/library?type=game&amp;year_from=2025&amp;year_to=2025&amp;platform=Switch"`, "GOG 13h", "Physical copy 8h",
		"Hours on 2 of 3 playthroughs", ">67%<")
	lacks(t, "the year", year, "Lantern Market", "No platform")
	contains(t, "all time", c.get("/stats/all"), "<strong>121h</strong>", "<span>No platform</span>", "from 3 of 4 games", "Lantern Market")
	other := c.as("robin@example.com")
	lacks(t, "another user's", other.req(http.MethodGet, "/stats/all", nil).Body.String(), `id="played"`)
}

// A year with nothing logged but hours on Steam shows them, and has no
// Wrapped.
func TestStatsSteamYear(t *testing.T) {
	t.Parallel()
	ctx, d := t.Context(), dbtest.Migrated(t)
	st := &store.Store{DB: d}
	u, err := (&store.Shared{DB: d}).EnsureUser(ctx, alex, "")
	if err != nil {
		t.Fatal(err)
	}
	e, err := st.AddEntry(ctx, u.ID, store.NewEntry{Type: "game", Title: "Orbit Gardener", ExternalIDs: map[string]any{"steam": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.AddEntry(ctx, u.ID, store.NewEntry{Type: "game", Title: "Copper Canyon Line", ExternalIDs: map[string]any{"steam": "2"}})
	if err != nil {
		t.Fatal(err)
	}
	const account = "76561190000000001"
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	_, err = st.AddPass(ctx, u.ID, e, store.PassInput{Status: "done", Started: "2023-02", Finished: "2023-03"})
	_, otherErr := st.AddPass(ctx, u.ID, other, store.PassInput{Status: "done", Finished: "2023"})
	for _, err := range []error{
		err, otherErr, st.SetSteamID(ctx, u.ID, account),
		st.SaveSteamGames(ctx, u.ID, []store.SteamOwned{{AppID: 1, Name: "Orbit Gardener", Minutes: 600}, {AppID: 2, Name: "Copper Canyon Line", Minutes: 60}}, at),
		st.SaveSteamYear(ctx, u.ID, account, 2025, []store.SteamMonth{{AppID: 1, Month: "2025-04", Minutes: 120}}, at),
		st.SaveSteamYear(ctx, u.ID, account, 2024, []store.SteamMonth{{AppID: 1, Month: "2024-04", Minutes: 29}}, at),
		st.SaveSteamYear(ctx, u.ID, account, 2022, []store.SteamMonth{{AppID: 1, Month: "2022-04", Minutes: 15}, {AppID: 2, Month: "2022-05", Minutes: 15}}, at),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	c := newApp(t, d)
	page := c.get("/stats/2025")
	contains(t, "2025", page, `<section id="played">`, "Orbit Gardener", "2h", "Logged games", "Most played")
	lacks(t, "2025", page, `id="by-type"`, "/stats/2025/wrapped", "Nothing logged")
	if w := c.req(http.MethodGet, "/stats/2025/wrapped", nil); w.Code != http.StatusNotFound {
		t.Errorf("Wrapped: %d", w.Code)
	}
	contains(t, "2024", c.get("/stats/2024"), "Nothing logged")
	ever := c.get("/stats/all")
	contains(t, "all time", ever, "Every game", `<a href="/stats/2025">2025</a><a href="/stats/2023">2023</a><a href="/stats/2022">2022</a>`)
	few := c.get("/stats/2022")
	contains(t, "half an hour of two games", few, `<section id="played">`)
	lacks(t, "half an hour of two games", few, "Most played")
}

func TestHoursViewSums(t *testing.T) {
	t.Parallel()
	share := func(platform string, minutes int) store.PlayedGame {
		return store.PlayedGame{Minutes: minutes, Shares: []store.PlayShare{{Platform: platform, Service: "gog", Minutes: minutes}}}
	}
	v := newHoursView(store.Played{Games: []store.PlayedGame{share("PC", 90), share("pc", hourShown), share("PC", hourShown-1)}}, 2025)
	if len(v.Platforms) != 1 || v.Platforms[0].Minutes != 149 || len(v.Platforms[0].Stores) != 1 || v.Platforms[0].Stores[0].Minutes != 149 {
		t.Errorf("platforms %+v", v.Platforms)
	}
	if len(v.Top) != 2 || v.Top[1].Minutes != hourShown {
		t.Errorf("top %+v", v.Top)
	}
}
