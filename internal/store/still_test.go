package store

import (
	"slices"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

func TestStillPlaying(t *testing.T) {
	t.Parallel()
	const played = "2035-03-01T12:00:00Z"
	now := func(day string) time.Time { return parseTS((day + "T12")[:13] + ":00:00Z") }
	in := func(change func(*PassInput)) PassInput {
		p := PassInput{Status: "in_progress", Service: ServiceSteam, Hours: 5}
		change(&p)
		return p
	}
	nothing := func(*PassInput) {}
	for name, tc := range map[string]struct {
		pass    PassInput
		now     string
		note    bool
		stalled bool
	}{
		"two months":                         {in(nothing), "2035-05-02", true, true},
		"not yet":                            {in(nothing), "2035-05-01", false, false},
		"two months to a day February lacks": {in(nothing), "2035-04-30", false, false},
		"no service":                         {in(func(p *PassInput) { p.Service = "" }), "2035-05-02", true, true},
		"on GOG":                             {in(func(p *PassInput) { p.Service = "gog" }), "2035-05-02", false, false},
		"on a Switch":                        {in(func(p *PassInput) { p.Service, p.Platform = "", "Switch" }), "2035-05-02", false, false},
		"on a Steam Deck":                    {in(func(p *PassInput) { p.Service, p.Platform = "", "Steam Deck" }), "2035-05-02", true, true},
		"started since, long ago":            {in(func(p *PassInput) { p.Started = "2035-03-10" }), "2035-06-02", false, false},
		"started since":                      {in(func(p *PassInput) { p.Started = "2035-03-10" }), "2035-05-02", false, false},
		"ongoing":                            {in(func(p *PassInput) { p.Ongoing = true }), "2035-05-02", false, false},
		"paused":                             {in(func(p *PassInput) { p.Status = "paused" }), "2035-05-02", false, false},
		"paused years ago":                   {in(func(p *PassInput) { p.Status, p.Started = "paused", "2033" }), "2037-01-01", false, true},
		"started the day it was last played": {in(func(p *PassInput) { p.Started = "2035-03-01" }), "2035-05-01T13", true, true},
		"started years before":               {in(func(p *PassInput) { p.Started = "2033" }), "2035-04-01", false, false},
	} {
		c := newPlayClock(t, 6000)
		id := c.log(tc.pass)
		c.save(now(played[:10]))
		x, ok, err := c.s.StillPlaying(c.ctx, c.u, c.entry, now(tc.now))
		check(t, err)
		if ok != tc.note || ok && (x.PassID != id || x.LastDay() != "2035-03-01" || x.LastYear != 2035) {
			t.Errorf("%s: %v, %+v", name, ok, x)
		}
		if all := must[[]StalledPass](t)(c.s.Stalled(c.ctx, c.u, now(tc.now))); (len(all) == 1) != tc.stalled {
			t.Errorf("%s: stalled %+v", name, all)
		}
		if name != "two months" {
			continue
		}
		asks := func(day string) bool {
			t.Helper()
			_, ok, err := c.s.StillPlaying(c.ctx, c.u, c.entry, now(day))
			check(t, err)
			return ok
		}
		must[int64](t)(execRows(c, `UPDATE passes SET started = '2033' WHERE id = ?`, id))
		undo := c.tap(func() error { return c.s.StillOnPass(c.ctx, c.u, id, "2035-05-02") })
		if asks("2036-05-02") {
			t.Error("asks again without more play")
		}
		if all := must[[]StalledPass](t)(c.s.Stalled(c.ctx, c.u, now("2036-12-31"))); len(all) != 0 {
			t.Errorf("stalled the year after: %+v", all)
		}
		if asks("2037-01-01") {
			t.Error("asks again years on, without more play")
		}
		if all := must[[]StalledPass](t)(c.s.Stalled(c.ctx, c.u, now("2037-01-01"))); len(all) != 1 || all[0].LastDay() != "2035-03-01" {
			t.Errorf("stalled years on: %+v", all)
		}
		must[int64](t)(execRows(c, `UPDATE passes SET still_on = '2035-03-01' WHERE id = ?`, id))
		if asks("2036-05-02") {
			t.Error("asks again, told so on the day it was last played")
		}
		must[int64](t)(execRows(c, `UPDATE passes SET still_on = '2037-03-01' WHERE id = ?`, id))
		if all := must[[]StalledPass](t)(c.s.Stalled(c.ctx, c.u, now("2037-03-01"))); len(all) != 0 {
			t.Errorf("stalled years after Steam's last play, just said to go on: %+v", all)
		}
		must[int64](t)(execRows(c, `UPDATE passes SET still_on = '2035-05-02' WHERE id = ?`, id))
		seen := must[int64](t)(execRows(c, `INSERT INTO activity (entry_id, date) VALUES (?, '2036-02')`, c.entry))
		must[int64](t)(execRows(c, `UPDATE passes SET still_on = NULL WHERE id = ?`, id))
		if x, ok, err := c.s.StillPlaying(c.ctx, c.u, c.entry, now("2036-06-02")); err != nil || !ok || x.LastYear != 2036 || seen != 1 {
			t.Errorf("seen since Steam's last play: %v, %+v", ok, x)
		}
		must[int64](t)(execRows(c, `DELETE FROM activity`))
		must[int64](t)(execRows(c, `UPDATE passes SET still_on = '2035-05-02' WHERE id = ?`, id))
		c.save(now("2035-05-03"))
		if !asks("2035-08-02") {
			t.Error("doesn't ask after playing and stopping again")
		}
		check(t, undo())
		if !asks("2035-08-02") {
			t.Error("undone, and still doesn't ask")
		}
		check(t, c.s.SetPassStatus(c.ctx, c.u, id, "paused", ""))
		if err := c.s.StillOnPass(c.ctx, c.u, id, "2035-05-02"); err == nil {
			t.Error("still on a paused one")
		}
		check(t, c.s.SetPassStatus(c.ctx, c.u, id, "in_progress", ""))
		if day := must[Pass](t)(c.s.Pass(c.ctx, c.u, id)); day.Status != "in_progress" {
			t.Error("not resumed")
		}
		must[int64](t)(execRows(c, `UPDATE steam_games SET last_played = '2020-01-01T00:00:00Z'`))
		if asks("2035-08-02") {
			t.Error("asks about one just resumed")
		}
		on := func() (day string) {
			t.Helper()
			check(t, c.s.DB.QueryRowContext(c.ctx, `SELECT still_on FROM passes WHERE id = ?`, id).Scan(&day))
			return day
		}
		check(t, c.s.SetPassStatus(c.ctx, c.u, id, "in_progress", "2035-08-01"))
		if day := on(); day == "2035-08-01" {
			t.Error("still on it for being in progress already")
		}
		check(t, c.s.SetPassStatus(c.ctx, c.u, id, "paused", "2035-08-01"))
		check(t, c.s.SetPassStatus(c.ctx, c.u, id, "in_progress", "2035-08-02"))
		if day := on(); day != "2035-08-02" {
			t.Errorf("resumed on %s", day)
		}
		check(t, c.s.SetPassStatus(c.ctx, c.u, id, "paused", "2035-08-03"))
		check(t, c.s.UpdatePass(c.ctx, c.u, id, in(func(p *PassInput) { p.Today = "2035-08-04" })))
		if day := on(); day != "2035-08-04" {
			t.Errorf("resumed from its form on %s", day)
		}
	}
}

// A paused one gives Steam's day when nothing says it was touched in a
// later year.
func TestStalledLastPlayed(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	id := c.log(PassInput{Status: "paused", Service: ServiceSteam, Started: "2033", Hours: 5})
	c.save(parseTS("2035-03-01T12:00:00Z"))
	for _, x := range []struct {
		change string
		year   int
		day    fuzzy.Date
	}{
		{"", 2035, "2035-03-01"},
		{`UPDATE passes SET started = '2035-01'`, 2035, "2035-03-01"},
		{`INSERT INTO activity (entry_id, date) SELECT id, '2036' FROM library_entries`, 2036, ""},
	} {
		if x.change != "" {
			must[int64](t)(execRows(c, x.change))
		}
		all := must[[]StalledPass](t)(c.s.Stalled(c.ctx, c.u, parseTS("2039-01-01T12:00:00Z")))
		if len(all) != 1 || all[0].PassID != id || all[0].LastYear != x.year || all[0].LastPlayed.IsZero() != (x.day == "") || x.day != "" && all[0].LastDay() != x.day {
			t.Errorf("%s: %+v", x.change, all)
		}
	}
}

// A game of two apps was last played when the later of them was.
func TestStillPlayingTwoApps(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	c.log(PassInput{Status: "in_progress", Service: ServiceSteam, Hours: 5})
	now := parseTS("2035-06-02T12:00:00Z")
	for _, days := range [][2]string{{"2035-03-01", "2035-06-01"}, {"2035-06-01", "2035-03-01"}} {
		check(t, c.s.SaveSteamGames(c.ctx, c.u, []SteamOwned{
			{AppID: 1, Name: "Orbit Gardener", Minutes: 6000, LastPlayed: parseTS(days[0] + "T12:00:00Z")},
			{AppID: 2, Name: "Orbit Gardener Remastered", Minutes: 60, LastPlayed: parseTS(days[1] + "T12:00:00Z")},
		}, now))
		must[int64](t)(execRows(c, `UPDATE steam_games SET igdb_id = 500`))
		must[int64](t)(execRows(c, `UPDATE works SET external_ids = json_set(external_ids, '$.igdb', 500)`))
		if got := must[map[int64]time.Time](t)(c.s.steamLastPlayed(c.ctx, c.u))[c.entry]; !got.Equal(parseTS("2035-06-01T12:00:00Z")) {
			t.Errorf("%v: last played %v", days, got)
		}
	}
}

func execRows(c *playClock, q string, args ...any) (int64, error) {
	res, err := c.s.DB.ExecContext(c.ctx, q, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func TestInProgressByLastPlayed(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 6000)
	add := func(title, app, service, platform string, started fuzzy.Date) {
		t.Helper()
		id := must[int64](t)(c.s.AddEntry(c.ctx, c.u, NewEntry{Type: "game", Title: title, ExternalIDs: map[string]any{"steam": app}}))
		must[int64](t)(c.s.AddPass(c.ctx, c.u, id, PassInput{Status: "in_progress", Service: service, Platform: platform, Started: started, Hours: 1}))
	}
	add("Old, played yesterday", "2", ServiceSteam, "", "2030")
	add("Started in May", "3", "", "", "2035-05-01")
	add("Dropped by itself", "4", ServiceSteam, "", "2035-02")
	add("On GOG", "5", "gog", "", "2034")
	add("On a Switch", "6", "", "Switch", "2033")
	owned := func(app int64, last string) SteamOwned {
		return SteamOwned{AppID: app, Name: "Game", Minutes: 60, LastPlayed: parseTS(last + "T12:00:00Z")}
	}
	check(t, c.s.SaveSteamGames(c.ctx, c.u, []SteamOwned{owned(2, "2035-06-01"), owned(4, "2035-02-03"), owned(5, "2035-06-02"), owned(6, "2035-06-03")}, c.now.Add(time.Hour)))
	var got []string
	for _, r := range must[[]Row](t)(c.s.InProgress(c.ctx, c.u, "")) {
		got = append(got, r.Title)
	}
	if want := []string{"Old, played yesterday", "Started in May", "Dropped by itself", "On GOG", "On a Switch"}; !slices.Equal(got, want) {
		t.Errorf("in progress: %q", got)
	}
}
