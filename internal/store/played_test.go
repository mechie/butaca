package store

import (
	"database/sql"
	"reflect"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

func pass(started, finished fuzzy.Date, hours int) playPass {
	return playPass{id: 1, minutes: hours * 60, started: started, finished: finished}
}

func onSteam(p playPass) playPass { p.steam = true; return p }
func open(p playPass) playPass    { p.open = true; return p }
func again(p playPass) playPass   { p.repeat = true; return p }

func in(p playPass, platform, service string) playPass {
	p.platform, p.service = platform, service
	return p
}

func TestPlayedIn(t *testing.T) {
	t.Parallel()
	const year = 2025
	mar := monthIn(year, 3)
	steam := func(months ...int) map[monthNo]int { // from March 2025, minutes
		out := map[monthNo]int{}
		for i, n := range months {
			out[mar+monthNo(i)] = n
		}
		return out
	}
	mins := func(at map[int]int) (out [12]int) {
		for m, n := range at {
			out[m-1] = n
		}
		return out
	}
	share := func(platform, service string, n int) []PlayShare {
		return []PlayShare{{platform, service, n}}
	}
	for _, c := range []struct {
		name   string
		months map[monthNo]int
		passes []playPass
		total  int // on Steam; 0: enough for all of it
		unread bool
		today  int
		want   PlayedGame
	}{
		{name: "never played"},
		{name: "Steam alone", months: steam(60, 30),
			want: PlayedGame{Minutes: 90, Months: mins(map[int]int{3: 60, 4: 30}), Shares: share("", "steam", 90)}},
		{name: "Steam, on the platform its playthrough says", months: steam(60), passes: []playPass{in(onSteam(pass("2025-03", "2025-03", 5)), "Steam Deck", "steam")},
			want: PlayedGame{Minutes: 60, Months: mins(map[int]int{3: 60}), Shares: share("Steam Deck", "steam", 60)}},
		{name: "Steam last year", months: map[monthNo]int{monthIn(2024, 12): 60},
			want: PlayedGame{Before: true}},
		{name: "Steam next year", months: map[monthNo]int{monthIn(2026, 1): 60}},
		{name: "by hand, within a month", passes: []playPass{in(pass("2025-05-02", "2025-05-20", 8), "Switch", "eshop")},
			want: PlayedGame{Minutes: 480, Months: mins(map[int]int{5: 480}), Shares: share("Switch", "eshop", 480)}},
		{name: "by hand, over two months", passes: []playPass{pass("2025-05", "2025-06", 8)},
			want: PlayedGame{Minutes: 480, Shares: share("", "", 480)}},
		{name: "by hand, the same month a year on", passes: []playPass{pass("2024-05", "2025-05", 8)},
			want: PlayedGame{Minutes: 480, Begun: 480, Before: true, Shares: share("", "", 480)}},
		{name: "by hand, ended next year", passes: []playPass{pass("2025-05", "2026-01", 8)}},
		{name: "by hand, ended with no start", passes: []playPass{pass("", "2025", 8)},
			want: PlayedGame{Minutes: 480, Shares: share("", "", 480)}},
		{name: "by hand, dropped with no end", passes: []playPass{pass("2025", "", 8)},
			want: PlayedGame{Minutes: 480, Shares: share("", "", 480)}},
		{name: "by hand, no dates", passes: []playPass{pass("", "", 8)}},
		{name: "by hand, still open in its first year", passes: []playPass{open(pass("2025-05", "", 8))},
			want: PlayedGame{Minutes: 480, Shares: share("", "", 480)}},
		{name: "by hand, still open a year on", passes: []playPass{open(pass("2025-05", "", 8))}, today: 2026},
		{name: "by hand, open since last year", passes: []playPass{open(pass("2024-05", "", 8))},
			want: PlayedGame{Before: true}},
		{name: "two at the same place", passes: []playPass{in(pass("2025-07", "2025-07", 1), "Switch", ""), in(pass("2025-05", "2025-05", 2), "switch", "")},
			want: PlayedGame{Minutes: 180, Months: mins(map[int]int{5: 120, 7: 60}), Shares: share("Switch", "", 180)}},
		{name: "a replay of an earlier, unlogged time", passes: []playPass{again(pass("2025-05", "2025-05", 1))},
			want: PlayedGame{Minutes: 60, Months: mins(map[int]int{5: 60}), Before: true, Shares: share("", "", 60)}},
		{name: "first played and replayed in the year", passes: []playPass{again(pass("2025-07", "2025-07", 1)), pass("2025-05", "2025-05", 1)},
			want: PlayedGame{Minutes: 120, Months: mins(map[int]int{5: 60, 7: 60}), Shares: share("", "", 120)}},
		{name: "Steam's word over the playthrough's", months: steam(60), passes: []playPass{onSteam(pass("2025-03", "2025-03", 9))},
			want: PlayedGame{Minutes: 60, Months: mins(map[int]int{3: 60}), Shares: share("", "steam", 60)}},
		{name: "Steam never read: the playthrough's, when more", months: steam(60), passes: []playPass{onSteam(pass("2025-03", "2025-03", 9))}, unread: true,
			want: PlayedGame{Minutes: 540, Months: mins(map[int]int{3: 60}), Shares: share("", "steam", 540)}},
		{name: "Steam never read: Steam's, when more", months: steam(600), passes: []playPass{onSteam(pass("2025-03", "2025-03", 9))}, unread: true,
			want: PlayedGame{Minutes: 600, Months: mins(map[int]int{3: 600}), Shares: share("", "steam", 600)}},
		{name: "Steam has nothing of its years", passes: []playPass{onSteam(pass("2025-03", "2025-03", 9))},
			want: PlayedGame{Minutes: 540, Months: mins(map[int]int{3: 540}), Shares: share("", "steam", 540)}},
		{name: "Steam has its first year only: all its play", months: map[monthNo]int{monthIn(2024, 12): 60}, passes: []playPass{onSteam(pass("2024-12", "2025-01", 9))},
			want: PlayedGame{Before: true}},
		{name: "less what Steam has of its first year", months: map[monthNo]int{monthIn(2024, 12): 60, monthIn(2023, 12): 600}, passes: []playPass{onSteam(pass("2024-12", "2025-01", 9))}, unread: true,
			want: PlayedGame{Minutes: 480, Begun: 480, Before: true, Shares: share("", "steam", 480)}},
		{name: "Steam's whole total, less another year's", months: map[monthNo]int{monthIn(2023, 5): 4800}, passes: []playPass{onSteam(pass("2025-06", "2025-06", 100))}, total: 6000, unread: true,
			want: PlayedGame{Minutes: 1200, Months: mins(map[int]int{6: 1200}), Before: true, Shares: share("", "steam", 1200)}},
		{name: "Steam's whole total, less a later year's", months: map[monthNo]int{monthIn(2026, 5): 3600}, passes: []playPass{onSteam(pass("2025", "2025", 100))}, total: 6000, unread: true,
			want: PlayedGame{Minutes: 2400, Shares: share("", "steam", 2400)}},
		{name: "more hours than Steam's total", months: map[monthNo]int{monthIn(2023, 5): 600}, passes: []playPass{onSteam(pass("2025", "2025", 100))}, total: 600, unread: true,
			want: PlayedGame{Minutes: 5400, Before: true, Shares: share("", "steam", 5400)}},
		{name: "two playthroughs of what's left", months: map[monthNo]int{monthIn(2023, 5): 600}, passes: []playPass{onSteam(pass("2025", "2025", 10)), onSteam(pass("2025", "2025", 10))}, total: 900, unread: true,
			want: PlayedGame{Minutes: 600, Before: true, Shares: share("", "steam", 600)}},
		{name: "on Steam and off it", months: steam(60), passes: []playPass{in(pass("2025-03", "2025-03", 2), "Switch", "eshop"), in(onSteam(pass("2025-03", "", 1)), "PC", "")},
			want: PlayedGame{Minutes: 180, Months: mins(map[int]int{3: 180}), Shares: []PlayShare{{"Switch", "eshop", 120}, {"PC", "steam", 60}}}},
	} {
		if c.today == 0 {
			c.today = year
		}
		if c.total == 0 {
			c.total = 1e6
		}
		if got := playedIn(year, c.today, c.months, c.passes, c.total, !c.unread); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got, c.want)
		}
	}
}

func TestPlayedInHome(t *testing.T) {
	t.Parallel()
	months := map[monthNo]int{monthIn(2025, 3): 60}
	passes := []playPass{
		in(onSteam(pass("2026", "2026", 1)), "Later", ""), in(pass("2025", "2025", 0), "Elsewhere", "gog"),
		in(onSteam(pass("2025", "2025", 1)), "Then", ""), in(onSteam(pass("2024", "2025", 1)), "Second", ""),
	}
	for i := range passes {
		passes[i].id = int64(i + 1)
	}
	if got := playedIn(2025, 2026, months, passes, 60, true).Shares; len(got) != 1 || got[0].Platform != "Then" {
		t.Errorf("that year's playthrough: %v", got)
	}
	if got := playedIn(2025, 2026, months, append(passes[:2:2], in(onSteam(playPass{id: 9}), "Undated", "")), 60, true).Shares; len(got) != 1 || got[0].Platform != "Later" {
		t.Errorf("no playthrough that year: %v", got)
	}
}

func TestPlayedEver(t *testing.T) {
	t.Parallel()
	passes := []playPass{in(onSteam(pass("", "", 2)), "PC", ""), in(pass("", "", 3), "Switch", "eshop")}
	for _, c := range []struct {
		total int
		want  []PlayShare
	}{
		{0, []PlayShare{{"PC", "steam", 120}, {"Switch", "eshop", 180}}},
		{120, []PlayShare{{"PC", "steam", 120}, {"Switch", "eshop", 180}}},
		{121, []PlayShare{{"PC", "steam", 121}, {"Switch", "eshop", 180}}},
	} {
		got := playedEver(c.total, passes)
		if !reflect.DeepEqual(got.Shares, c.want) || got.Minutes != c.want[0].Minutes+180 {
			t.Errorf("%d: %d of %v, want %v", c.total, got.Minutes, got.Shares, c.want)
		}
	}
}

func TestComeback(t *testing.T) {
	t.Parallel()
	const year = 2025
	today := monthIn(year, 11)
	mar := monthIn(year, 3)
	all := map[int]time.Time{}
	for y := FirstSteamYear; y <= year; y++ {
		all[y] = time.Date(y+1, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	but := func(y int) map[int]time.Time {
		out := map[int]time.Time{}
		for k, v := range all {
			if k != y {
				out[k] = v
			}
		}
		return out
	}
	played := func(m map[monthNo]int) map[monthNo]int { return m }
	for _, c := range []struct {
		name    string
		months  map[monthNo]int
		passes  []playPass
		off     bool // not on Steam
		seen    []fuzzy.Date
		read    map[int]time.Time
		gap     int
		back    monthNo
		minutes int
	}{
		{name: "twelve months without", months: played(map[monthNo]int{mar - 13: 60, mar: 20, mar + 2: 10}), gap: 12, back: mar, minutes: 30},
		{name: "eleven", months: played(map[monthNo]int{mar - 12: 60, mar: 60})},
		{name: "a look", months: played(map[monthNo]int{mar - 13: 60, mar: 29})},
		{name: "new", months: played(map[monthNo]int{mar: 60})},
		{name: "played between", months: played(map[monthNo]int{mar - 20: 60, mar - 5: 1, mar: 60})},
		{name: "the next year's isn't this one's", months: played(map[monthNo]int{mar - 13: 60, mar: 60, mar + 10: 60}), gap: 12, back: mar, minutes: 60},
		{name: "back last year", months: played(map[monthNo]int{mar - 30: 60, mar - 5: 60})},
		{name: "a Replay not read", months: played(map[monthNo]int{mar - 26: 60, mar: 60}), read: but(2024)},
		{name: "this year's not read", months: played(map[monthNo]int{mar - 26: 60, mar: 60}), read: but(2025)},
		{name: "one before it needn't be", months: played(map[monthNo]int{monthIn(2023, 1): 60, mar: 60}), read: but(2022), gap: 25, back: mar, minutes: 60},
		{name: "last ended long ago", months: played(map[monthNo]int{mar: 60}), passes: []playPass{onSteam(pass("2019-01", "2020-02", 5))}, gap: 60, back: mar, minutes: 60},
		{name: "an end in some month of a year", months: played(map[monthNo]int{mar: 60}), passes: []playPass{onSteam(pass("", "2020", 5))}, gap: 50, back: mar, minutes: 60},
		{name: "undated: perhaps in between", months: played(map[monthNo]int{mar - 13: 60, mar: 60}), passes: []playPass{onSteam(pass("", "", 5))}},
		{name: "by hand", off: true, passes: []playPass{pass("2025-03-02", "2025-04", 5), pass("2023", "2023-06", 9)}, gap: 20, back: mar, minutes: 300},
		{name: "by hand, twelve", off: true, passes: []playPass{pass("2025-03", "2025-04", 5), pass("2024-01", "2024-02", 9)}, gap: 12, back: mar, minutes: 300},
		{name: "by hand, eleven", off: true, passes: []playPass{pass("2025-03", "2025-04", 5), pass("2024-01", "2024-03", 9)}},
		{name: "by hand, begun some time in the year", off: true, passes: []playPass{pass("2025", "2025", 5), pass("2020", "2020", 9)}},
		{name: "by hand, played on until", off: true, passes: []playPass{pass("2025-03", "2025-04", 5), open(pass("2020-01", "", 9))}},
		{name: "by hand, no known end", off: true, passes: []playPass{pass("2025-03", "2025-04", 5), pass("2020-01", "", 9)}},
		{name: "by hand, no known start, perhaps in between", off: true, passes: []playPass{pass("", "2025-04", 5), pass("2025-03", "2025-03", 5), pass("2020-01", "2020-02", 9)}},
		{name: "by hand, no known start, before", off: true, passes: []playPass{pass("2025-03", "2025-04", 5), pass("", "2020-02", 9)}, gap: 60, back: mar, minutes: 300},
		{name: "seen between", off: true, passes: []playPass{pass("2025-03", "2025-04", 5), pass("2021-01", "2021-02", 9)}, seen: []fuzzy.Date{"2024"}},
		{name: "seen long before", off: true, passes: []playPass{pass("2025-03", "2025-04", 5), pass("2021-01", "2021-02", 9)}, seen: []fuzzy.Date{"2022-02-05"}, gap: 36, back: mar, minutes: 300},
		{name: "seen in the years played", off: true, passes: []playPass{pass("2025-03", "2025-04", 5), pass("2021-01", "2021-02", 9)}, seen: []fuzzy.Date{"2021", "2025"}, gap: 48, back: mar, minutes: 300},
		{name: "by hand, ends next year", off: true, passes: []playPass{open(pass("2025-03", "", 5)), pass("2020-01", "2020-02", 9)}, gap: 60, back: mar, minutes: 300},
	} {
		if c.read == nil {
			c.read = all
		}
		got, ok := comeback(year, today, c.months, c.passes, c.seen, !c.off, c.read)
		want := Comeback{}
		if c.gap > 0 {
			want = Comeback{Last: (c.back - monthNo(c.gap) - 1).first(), Back: c.back.first(), Months: c.gap, Minutes: c.minutes}
		}
		if ok != (c.gap > 0) || got != want {
			t.Errorf("%s: %+v, %v, want %+v", c.name, got, ok, want)
		}
	}
}

func TestLongestRun(t *testing.T) {
	t.Parallel()
	days := func(list ...fuzzy.Date) map[fuzzy.Date]bool {
		out := map[fuzzy.Date]bool{}
		for _, d := range list {
			out[d] = true
		}
		return out
	}
	for _, c := range []struct {
		name string
		days map[fuzzy.Date]bool
		want DayRun
	}{
		{"none", nil, DayRun{}},
		{"across a month", days("2025-02-27", "2025-02-28", "2025-03-01", "2025-05-01"), DayRun{3, "2025-02-27", "2025-03-01"}},
		{"only this year's part", days("2024-12-30", "2024-12-31", "2025-01-01", "2025-12-30", "2025-12-31", "2026-01-01"), DayRun{2, "2025-12-30", "2025-12-31"}},
		{"the later of two", days("2025-02-01", "2025-02-02", "2025-04-01", "2025-04-02"), DayRun{2, "2025-04-01", "2025-04-02"}},
	} {
		if got := longestRun(c.days, 2025); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestPlayed reads it all from the database: two Steam apps of one game,
// a game off Steam, one never logged, and what doesn't count.
func TestPlayed(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	check(t, s.SetSteamID(ctx, u, steamA))
	today := time.Date(2025, 11, 5, 12, 0, 0, 0, time.UTC)
	add := func(title string, ids map[string]any, passes ...PassInput) int64 {
		t.Helper()
		id := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: title, ExternalIDs: ids}))
		for _, p := range passes {
			must[int64](t)(s.AddPass(ctx, u, id, p))
		}
		return id
	}
	sync := func(at time.Time, minutes ...int64) {
		t.Helper()
		var owned []SteamOwned
		for i, n := range minutes {
			owned = append(owned, SteamOwned{AppID: int64(i + 1), Name: "App", Minutes: n, LastPlayed: at.Add(-time.Hour)})
		}
		check(t, s.SaveSteamGames(ctx, u, owned, at))
	}
	orbit := add("Orbit Gardener", map[string]any{"steam": "1"}, PassInput{Status: "done", Started: "2025-01", Finished: "2025-02", Platform: "pc", Hours: 4})
	harbor := add("Harbor Tram Depot", nil, PassInput{Status: "done", Started: "2024-12", Finished: "2025-01", Platform: "Switch", Service: "nintendo", Hours: 30})
	add("Copper Canyon Line", nil, PassInput{Status: "done", Finished: "2025"})
	add("Lantern Market", nil, PassInput{Status: "done", Finished: "2024", Hours: 10})
	must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Tidebound"}))

	start := time.Date(2025, 10, 30, 12, 0, 0, 0, time.UTC)
	sync(start, 600, 50)
	sync(start.AddDate(0, 0, 1), 630, 60)
	sync(start.AddDate(0, 0, 2), 645, 60)
	check(t, s.SaveSteamYear(ctx, u, steamA, 2025, []SteamMonth{
		{AppID: 1, Month: "2025-02", Minutes: 200}, {AppID: 1, Month: "2025-10", Minutes: 25}, {AppID: 2, Month: "2025-02", Minutes: 900},
	}, time.Date(2025, 10, 15, 0, 0, 0, 0, time.UTC)))

	got := must[Played](t)(s.Played(ctx, u, 2025, today))
	want := []PlayedGame{
		{EntryID: harbor, Title: "Harbor Tram Depot", Minutes: 1800, Begun: 1800, Before: true, Shares: []PlayShare{{"Switch", "nintendo", 1800}}},
		{EntryID: orbit, Title: "Orbit Gardener", Minutes: 270, Months: [12]int{1: 200, 9: 55, 10: 15}, Shares: []PlayShare{{"pc", "steam", 270}}},
	}
	if !reflect.DeepEqual(got.Games, want) {
		t.Errorf("games:\n got %+v\nwant %+v", got.Games, want)
	}
	if got.Minutes() != 2070 || got.Of != 3 || got.Passes != 3 || got.Timed != 2 || got.Fillable {
		t.Errorf("%d minutes, of %d, %d of %d", got.Minutes(), got.Of, got.Timed, got.Passes)
	}
	must[int64](t)(s.AddPass(ctx, u, add("Tin Lighthouse", map[string]any{"steam": "2"}), PassInput{Status: "done", Finished: "2025-06"}))
	if !must[Played](t)(s.Played(ctx, u, 2025, today)).Fillable {
		t.Error("Steam has the hours of one without")
	}
	if must[Played](t)(s.Played(ctx, u, 2024, today)).Fillable {
		t.Error("in a year it wasn't played")
	}
	if want := (DayRun{2, "2025-10-31", "2025-11-01"}); got.Run != want {
		t.Errorf("run %v, want %v", got.Run, want)
	}

	ever := must[Played](t)(s.Played(ctx, u, 0, today))
	if ever.Minutes() != 1800+645+600+60 || ever.Games[1].EntryID != orbit || ever.Games[1].Minutes != 645 || ever.Of != 5 || ever.Passes != 5 || ever.Timed != 3 || !ever.Fillable {
		t.Errorf("ever %+v", ever)
	}

	// Seen in a year, with no playthrough, it counts, its time not known.
	comet := add("Paper Comet", nil)
	must[sql.Result](t)(s.DB.ExecContext(ctx, `INSERT INTO activity (entry_id, date) VALUES (?, '2024')`, comet))
	if g := must[Played](t)(s.Played(ctx, u, 2024, today)); g.Of != 3 || g.Passes != 2 {
		t.Errorf("2024: of %d, %d playthroughs", g.Of, g.Passes)
	}
	// One on a Steam Deck is Steam's too.
	check(t, s.TrashPass(ctx, u, must[[]Pass](t)(s.Passes(ctx, u, orbit))[0].ID))
	must[int64](t)(s.AddPass(ctx, u, orbit, PassInput{Status: "done", Started: "2025-01", Finished: "2025-02", Platform: "Steam Deck", Hours: 4}))
	if g := must[Played](t)(s.Played(ctx, u, 0, today)).Games[1]; g.EntryID != orbit || g.Minutes != 645 {
		t.Errorf("on a Steam Deck: %+v", g)
	}

	check(t, s.SetSteamID(ctx, u, steamB))
	if other := must[Played](t)(s.Played(ctx, u, 2025, today)); other.Run.Days != 0 || other.Games[1].Minutes != 240 {
		t.Errorf("another Steam account: %+v", other)
	}
	if other := must[Played](t)(s.Played(ctx, user(t, s, "sam@example.com"), 2025, today)); !reflect.DeepEqual(other, Played{}) {
		t.Errorf("another user: %+v", other)
	}
}
