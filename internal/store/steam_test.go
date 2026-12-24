package store

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

func appIDs(gs []SteamGame) []int64 {
	var out []int64
	for _, g := range gs {
		out = append(out, g.AppID)
	}
	return out
}

func TestSteamID(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	a, b := user(t, s, "alex@example.com"), user(t, s, "sam@example.com")
	check(t, s.SetSteamID(ctx, a, "76561190000000001"))
	if id := must[string](t)(s.SteamID(ctx, a)); id != "76561190000000001" {
		t.Errorf("id %q", id)
	}
	if id := must[string](t)(s.SteamID(ctx, b)); id != "" {
		t.Errorf("other user's id %q", id)
	}
	if got := must[[]int64](t)(shared(s).SteamUserIDs(ctx)); !slices.Equal(got, []int64{a}) {
		t.Errorf("users %v", got)
	}
	if err := s.SetSteamID(ctx, b, "not-an-id"); err == nil {
		t.Error("schema accepted a bad Steam ID")
	}
	check(t, s.SetSteamID(ctx, a, ""))
	if got := must[[]int64](t)(shared(s).SteamUserIDs(ctx)); len(got) != 0 {
		t.Errorf("after clearing: %v", got)
	}
}

func TestSaveSteamGamesKeepsWhatWasKnown(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "sam@example.com")
	at := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	played, later := at.Add(-48*time.Hour), at.Add(-time.Hour)
	const first, second = "76561190000000001", "76561190000000002"
	check(t, s.SetSteamID(ctx, u, first))
	check(t, s.SaveSteamGames(ctx, other, []SteamOwned{{AppID: 10, Name: "Lantern Drift", Minutes: 500, LastPlayed: played}}, at))

	save := func(minutes int64, last time.Time) func() error {
		return func() error {
			return s.SaveSteamGames(ctx, u, []SteamOwned{{AppID: 10, Name: "Lantern Drift", Minutes: minutes, LastPlayed: last}}, at)
		}
	}
	id := func(id string) func() error { return func() error { return s.SetSteamID(ctx, u, id) } }
	for _, step := range []struct {
		name    string
		do      func() error
		minutes int64
		last    time.Time
	}{
		{"first sync", save(600, played), 600, played},
		{"nothing sent", save(0, time.Time{}), 600, played},
		{"a lower total", save(400, played), 600, played},
		{"more play", save(660, later), 660, later},
		{"the same account again", id(first), 660, later},
		{"no account", id(""), 660, later},
		{"another account", id(second), 0, time.Time{}},
		{"its first sync", save(30, played), 30, played},
	} {
		check(t, step.do())
		if g := must[SteamGame](t)(s.SteamGame(ctx, u, 10)); g.Minutes != step.minutes || !g.LastPlayed.Equal(step.last) {
			t.Errorf("%s: %d minutes, last played %v; want %d, %v", step.name, g.Minutes, g.LastPlayed, step.minutes, step.last)
		}
	}
	if g := must[SteamGame](t)(s.SteamGame(ctx, other, 10)); g.Minutes != 500 || !g.LastPlayed.Equal(played) {
		t.Errorf("another user's game %+v", g)
	}

	named := func(app int64, name string) string {
		t.Helper()
		check(t, s.SaveSteamGames(ctx, u, []SteamOwned{{AppID: app, Name: name}}, at))
		return must[SteamGame](t)(s.SteamGame(ctx, u, app)).Name
	}
	for _, c := range []struct {
		app        int64
		sent, want string
	}{
		{10, "", "Lantern Drift"},
		{10, "Lantern Drift II", "Lantern Drift II"},
		{20, "", "Steam app 20"},
		{20, "", "Steam app 20"},
		{20, "Moss Circuit", "Moss Circuit"},
	} {
		if got := named(c.app, c.sent); got != c.want {
			t.Errorf("app %d sent as %q is named %q, want %q", c.app, c.sent, got, c.want)
		}
	}

	// Steam's stand-in for no date, saved by versions that took it for one.
	check(t, save(30, time.Unix(86400, 0))())
	check(t, save(30, time.Time{})())
	if g := must[SteamGame](t)(s.SteamGame(ctx, u, 10)); !g.LastPlayed.IsZero() {
		t.Errorf("still last played %v", g.LastPlayed)
	}
}

func TestSteamInbox(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "sam@example.com")
	day1 := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	played := time.Date(2026, 9, 30, 20, 0, 0, 0, time.UTC)
	check(t, s.SaveSteamGames(ctx, u, []SteamOwned{
		{AppID: 10, Name: "Lantern Drift", Minutes: 90, LastPlayed: played},
		{AppID: 20, Name: "Moss Circuit"},
		{AppID: 30, Name: "Paper Harbor", Minutes: 600, LastPlayed: played.Add(-time.Hour)},
		{AppID: 40, Name: "Refunded Thing", Minutes: 5},
		{AppID: 50, Name: "Tidebreaker", Minutes: 30},
	}, day1))
	check(t, s.SaveSteamGames(ctx, other, []SteamOwned{{AppID: 10, Name: "Lantern Drift", Minutes: 1}}, day1))

	// IGDB knows 10 (with a cover) and 50; 20 has no match; the rest
	// weren't asked.
	todo := must[[]int64](t)(s.SteamToMatch(ctx, u, day1.Add(-24*time.Hour)))
	if !slices.Equal(todo, []int64{10, 20, 30, 40, 50}) {
		t.Errorf("to match %v", todo)
	}
	check(t, s.SetSteamMatches(ctx, u, []int64{10, 20, 50}, map[int64]SteamMatch{10: {7010, "https://images.igdb.com/c.jpg"}, 50: {Game: 7050}}, day1))
	if got := must[[]int64](t)(s.SteamToMatch(ctx, u, day1.Add(-24*time.Hour))); !slices.Equal(got, []int64{30, 40}) {
		t.Errorf("to match after %v", got)
	}
	// A month on, the unmatched one and the one without a cover are asked
	// again.
	if got := must[[]int64](t)(s.SteamToMatch(ctx, u, day1.Add(time.Hour))); !slices.Equal(got, []int64{20, 30, 40, 50}) {
		t.Errorf("recheck %v", got)
	}

	// A second sync: 40 is gone from the account.
	day2 := day1.Add(24 * time.Hour)
	check(t, s.SaveSteamGames(ctx, u, []SteamOwned{
		{AppID: 10, Name: "Lantern Drift", Minutes: 120, LastPlayed: played},
		{AppID: 20, Name: "Moss Circuit"},
		{AppID: 30, Name: "Paper Harbor", Minutes: 600, LastPlayed: played.Add(-time.Hour)},
		{AppID: 50, Name: "Tidebreaker", Minutes: 30},
	}, day2))

	// Tracked by IGDB ID (from the add page) and by Steam app (custom).
	igdbEntry := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "game", Title: "Tidebreaker", Source: "igdb",
		ExternalIDs: map[string]any{"igdb": int64(7050)}}, false)).EntryID
	steamEntry := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Paper Harbor",
		ExternalIDs: map[string]any{"steam": "30"}}))
	// The other user's entry for the same game doesn't count.
	must[Added](t)(s.AddFromCatalog(ctx, other, CatalogWork{Type: "game", Title: "Lantern Drift", Source: "igdb",
		ExternalIDs: map[string]any{"igdb": int64(7010)}}, false))

	if got := appIDs(must[[]SteamGame](t)(s.SteamInbox(ctx, u, SteamPlayed))); !slices.Equal(got, []int64{10}) {
		t.Errorf("played %v", got)
	}
	if got := appIDs(must[[]SteamGame](t)(s.SteamInbox(ctx, u, SteamUnplayed))); !slices.Equal(got, []int64{20}) {
		t.Errorf("unplayed %v", got)
	}
	g := must[SteamGame](t)(s.SteamGame(ctx, u, 10))
	if g.Minutes != 120 || g.Hours() != 2 || g.IGDBID != 7010 || !g.Matched || g.EntryID != 0 || !g.LastPlayed.Equal(played) {
		t.Errorf("game 10 %+v", g)
	}
	if g := must[SteamGame](t)(s.SteamGame(ctx, u, 50)); g.EntryID != igdbEntry {
		t.Errorf("game 50 tracked by %d, want %d", g.EntryID, igdbEntry)
	}
	if g := must[SteamGame](t)(s.SteamGame(ctx, u, 30)); g.EntryID != steamEntry {
		t.Errorf("game 30 tracked by %d, want %d", g.EntryID, steamEntry)
	}
	if _, err := s.SteamGame(ctx, other, 30); !errors.Is(err, ErrNotFound) {
		t.Errorf("another user's game: %v", err)
	}

	waiting := func() int { return must[Waiting](t)(s.Waiting(ctx, u, "2026-10-02")).Inbox }
	if n := waiting(); n != 1 {
		t.Errorf("inbox count %d, want the one untracked game played", n)
	}
	check(t, s.SetSteamIgnored(ctx, u, 10, true))
	if got := must[[]SteamGame](t)(s.SteamInbox(ctx, u, SteamPlayed)); len(got) != 0 {
		t.Errorf("played after ignoring %v", appIDs(got))
	}
	if got := appIDs(must[[]SteamGame](t)(s.SteamInbox(ctx, u, SteamIgnored))); !slices.Equal(got, []int64{10}) {
		t.Errorf("ignored %v", got)
	}
	sum := must[SteamSummary](t)(s.SteamSummary(ctx, u))
	if sum.Tracked != 2 || sum.Counts[SteamIgnored] != 1 || sum.Counts[SteamUnplayed] != 1 || sum.Counts[SteamPlayed] != 0 || !sum.LastSync.Equal(day2) {
		t.Errorf("summary %+v", sum)
	}
	check(t, s.SetSteamIgnored(ctx, u, 10, false))
	if got := appIDs(must[[]SteamGame](t)(s.SteamInbox(ctx, u, SteamPlayed))); !slices.Equal(got, []int64{10}) {
		t.Errorf("played after bringing back %v", got)
	}
	if err := s.SetSteamIgnored(ctx, other, 30, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("ignoring another user's game: %v", err)
	}
	// Trashing the entry untracks the game.
	check(t, s.TrashEntry(ctx, u, steamEntry))
	if got := appIDs(must[[]SteamGame](t)(s.SteamInbox(ctx, u, SteamPlayed))); !slices.Equal(got, []int64{10, 30}) {
		t.Errorf("played after trashing %v", got)
	}
	if n := waiting(); n != 2 {
		t.Errorf("inbox count %d after trashing, want 2", n)
	}
}

func TestSyncSteamHours(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	check(t, s.SaveSteamGames(ctx, u, []SteamOwned{
		{AppID: 1, Name: "First Run", Minutes: 125},
		{AppID: 2, Name: "Replayed", Minutes: 6000},
		{AppID: 3, Name: "Typed Higher", Minutes: 60},
		{AppID: 4, Name: "Finished", Minutes: 300},
		{AppID: 5, Name: "Two Apps", Minutes: 60},
		{AppID: 6, Name: "Two Apps Deluxe", Minutes: 30},
		{AppID: 7, Name: "Marked Repeat", Minutes: 120},
		{AppID: 8, Name: "Elsewhere", Minutes: 300},
		{AppID: 9, Name: "Doesn't Say", Minutes: 300},
	}, now))
	check(t, s.SetSteamMatches(ctx, u, []int64{5, 6}, map[int64]SteamMatch{5: {Game: 900}, 6: {Game: 900}}, now))
	game := func(app string, passes ...PassInput) (int64, []int64) {
		t.Helper()
		e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Game " + app, ExternalIDs: map[string]any{"steam": app}}))
		var ids []int64
		for _, p := range passes {
			ids = append(ids, must[int64](t)(s.AddPass(ctx, u, e, p)))
		}
		return e, ids
	}
	_, first := game("1", PassInput{Status: "in_progress", Started: "2026-09", Service: ServiceSteam})
	_, replay := game("2", PassInput{Status: "done", Started: "2024", Service: ServiceSteam, Finished: "2024", Hours: 80}, PassInput{Status: "in_progress", Started: "2026-09", Service: ServiceSteam})
	_, typed := game("3", PassInput{Status: "in_progress", Started: "2026-09", Service: ServiceSteam, Hours: 12})
	_, done := game("4", PassInput{Status: "done", Started: "2026-09", Service: ServiceSteam, Finished: "2026-09"})
	twoEntry := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "game", Title: "Two Apps", Source: "igdb",
		ExternalIDs: map[string]any{"igdb": int64(900)}}, false)).EntryID
	two := must[int64](t)(s.AddPass(ctx, u, twoEntry, PassInput{Status: "in_progress", Started: "2026-09", Service: ServiceSteam}))
	_, repeat := game("7", PassInput{Status: "in_progress", Started: "2026-09", Service: ServiceSteam, IsRepeat: true})

	_, unsaid := game("9", PassInput{Status: "in_progress", Started: "2026-09", Platform: "Switch", Hours: 1})
	_, gog := game("8", PassInput{Status: "in_progress", Started: "2026-09", Service: "gog", Hours: 1})

	if n := must[int](t)(s.SyncSteamHours(ctx, u)); n != 2 {
		t.Errorf("%d passes updated, want 2", n)
	}
	hoursOf := func(id int64) float64 {
		return must[Pass](t)(s.Pass(ctx, u, id)).Hours
	}
	for _, c := range []struct {
		name string
		pass int64
		want float64
	}{
		{"first playthrough", first[0], 2.1},
		{"replay", replay[1], 0},
		{"typed higher", typed[0], 12},
		{"finished", done[0], 0},
		{"two apps, one game", two, 1.5},
		{"marked as a repeat", repeat[0], 0},
		{"on another service", gog[0], 1},
		{"on none", unsaid[0], 1},
	} {
		if got := hoursOf(c.pass); got != c.want {
			t.Errorf("%s: %v hours, want %v", c.name, got, c.want)
		}
	}
	if p := must[Pass](t)(s.Pass(ctx, u, first[0])); p.Platform != SteamPlatform || p.Service != ServiceSteam {
		t.Errorf("synced pass on %q, %q", p.Service, p.Platform)
	}
	if h := must[float64](t)(s.SteamHours(ctx, u, twoEntry)); h != 1.5 {
		t.Errorf("SteamHours %v", h)
	}
	// Nothing new: nothing written.
	if n := must[int](t)(s.SyncSteamHours(ctx, u)); n != 0 {
		t.Errorf("second run updated %d", n)
	}
}

func TestSyncSteamHoursIgnoresMinutesThatRoundToNothing(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	check(t, s.SaveSteamGames(ctx, u, []SteamOwned{{AppID: 1, Name: "Brief", Minutes: 2}}, time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)))
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Brief", ExternalIDs: map[string]any{"steam": "1"}}))
	p := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "in_progress", Started: "2026-09", Service: ServiceSteam}))
	if n := must[int](t)(s.SyncSteamHours(ctx, u)); n != 0 {
		t.Errorf("%d passes updated for two minutes of play", n)
	}
	var hours *float64
	check(t, s.DB.QueryRowContext(ctx, `SELECT hours FROM passes WHERE id = ?`, p).Scan(&hours))
	if hours != nil {
		t.Errorf("hours %v, want none", *hours)
	}
}

func TestLoadSteamLinksSkipsUnusableIDs(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	for i, steam := range []any{0, -5, "abc", 730} {
		must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "game", Title: fmt.Sprintf("Game %d", i), Source: "igdb",
			ExternalIDs: map[string]any{"igdb": 900 + i, "steam": steam}}, false))
	}
	l := must[steamLinks](t)(loadSteamLinks(ctx, s.DB, u))
	if len(l.bySteam) != 1 || l.bySteam[730] == 0 {
		t.Errorf("by Steam ID %v, want only 730", l.bySteam)
	}
	if len(l.byIGDB) != 4 {
		t.Errorf("by IGDB ID %v, want all four", l.byIGDB)
	}
}
