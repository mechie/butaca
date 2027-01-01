package web

import (
	"database/sql"
	"regexp"
	"strings"
	"testing"
)

func TestStillPlaying(t *testing.T) {
	t.Parallel()
	var d *sql.DB
	c, _, r, _ := newSteamClient(t, true, func(c *Config) { d = c.DB })
	c.post("/settings/stores/steam", form("input", "76561190000000001"))
	runJobs(t, r)
	page, _, _ := strings.Cut(c.post("/inbox/steam/20/track", form("then", "start")), "/start")
	c.post(page+"/start", form("service", "steam", "platform", "PC"))
	const note = `data-hook="still-playing"`
	lacks(t, "played this week", c.get(page), note)
	if _, err := d.ExecContext(t.Context(), `UPDATE steam_games SET last_played = '2026-08-03T21:00:00Z';
		UPDATE passes SET started = '2026-07-01'`); err != nil {
		t.Fatal(err)
	}

	body := c.get(page)
	contains(t, "unplayed for months", body, note, "Not played since 3 Aug 2026", `value="paused">Pause`, ">Still playing<")
	if n := len(regexp.MustCompile(`/finish\?status=dropped&amp;back=[^"]+" data-sheet>Give up</a>`).FindAllString(body, -1)); n != 2 {
		t.Errorf("%d Give ups on the dated sheet, want the menu's and this one", n)
	}
	c.checkCatalan(page)
	stats := c.get("/stats/all")
	contains(t, "stats", stats, `id="stalled"`, "last played 3 Aug 2026", `value="paused">Pause`)
	c.checkCatalan("/stats/all")
	lacks(t, "inbox", c.get("/inbox"), note)

	pass := regexp.MustCompile(`/passes/` + idRE + `/still`).FindString(body)
	c.post(pass, form("back", page))
	lacks(t, "still playing", c.get(page), note)
	contains(t, "its history", c.get(page+"/history"), "Still on it")
	lacks(t, "stats", c.get("/stats/all"), "last played 3 Aug 2026")

	c.post(strings.TrimSuffix(pass, "/still")+"/status", form("status", "paused", "back", page))
	lacks(t, "paused", c.get(page), note)
}
