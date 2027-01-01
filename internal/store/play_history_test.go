package store

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func utc(s string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		panic(err)
	}
	return t
}

// seenPlay is minutes of app 1 between two syncs, played at the later one.
func seenPlay(minutes int64, since, seen string) PlayStretch {
	return PlayStretch{AppID: 1, Minutes: minutes, Since: utc(since), Seen: utc(seen), Played: utc(seen)}
}

func playedMonths(rec PlayRecord, loc *time.Location) []string {
	out := []string{}
	for _, m := range rec.Months(loc) {
		out = append(out, fmt.Sprintf("%s %d/%d", m.Month.Format("2006-01"), m.Minutes, m.Sessions))
	}
	return out
}

func TestPlayedMonths(t *testing.T) {
	t.Parallel()
	replay := func(month string, minutes int64, sessions int) SteamMonth {
		return SteamMonth{AppID: 1, Month: month, Minutes: minutes, Sessions: sessions}
	}
	read := func(at string) map[int]time.Time { return map[int]time.Time{utc(at).Year(): utc(at)} }
	of2026 := func(at string) map[int]time.Time { return map[int]time.Time{2026: utc(at)} }
	skipped := func(p PlayStretch) PlayStretch { p.Skipped = true; return p }
	other := func(p PlayStretch) PlayStretch { p.AppID = 2; return p }
	undated := func(p PlayStretch) PlayStretch { p.Played = time.Time{}; return p }
	settled := of2026("2027-02-01 00:00")
	for name, c := range map[string]struct {
		replay    []SteamMonth
		stretches []PlayStretch
		read      map[int]time.Time
		want      []string
	}{
		"nothing": {},
		"Replay alone": {replay: []SteamMonth{replay("2026-02", 90, 2), replay("2026-03", 0, 1)}, read: settled,
			want: []string{"2026-02 90/2"}},
		"syncs alone": {stretches: []PlayStretch{seenPlay(30, "2026-03-02 00:00", "2026-03-02 06:00"), seenPlay(40, "2026-03-09 00:00", "2026-03-09 06:00")},
			want: []string{"2026-03 70/0"}},
		"both, once the month was over": {replay: []SteamMonth{replay("2026-12", 90, 2)}, read: settled,
			stretches: []PlayStretch{seenPlay(200, "2026-12-02 00:00", "2026-12-02 06:00")}, want: []string{"2026-12 90/2"}},
		"both, a minute before it was": {replay: []SteamMonth{replay("2026-12", 90, 2)}, read: read("2026-12-31 23:59"),
			stretches: []PlayStretch{seenPlay(200, "2026-12-02 00:00", "2026-12-02 06:00")}, want: []string{"2026-12 200/0"}},
		"Replay has more of a month under way": {replay: []SteamMonth{replay("2026-12", 90, 2)}, read: read("2026-12-18 00:00"),
			stretches: []PlayStretch{seenPlay(80, "2026-12-02 00:00", "2026-12-02 06:00")}, want: []string{"2026-12 90/2"}},
		"play since Replay was read adds to it": {replay: []SteamMonth{replay("2026-12", 90, 2)}, read: read("2026-12-18 00:00"),
			stretches: []PlayStretch{seenPlay(30, "2026-12-17 18:00", "2026-12-18 00:00"), seenPlay(20, "2026-12-18 00:00", "2026-12-18 06:00")},
			want:      []string{"2026-12 110/0"}},
		// Read a few minutes after a sync, as it is; the next one's play is after it.
		"played since, across the reading": {replay: []SteamMonth{replay("2026-12", 90, 2)}, read: read("2026-12-18 00:05"),
			stretches: []PlayStretch{seenPlay(30, "2026-12-17 18:00", "2026-12-18 00:00"), seenPlay(20, "2026-12-18 00:00", "2026-12-18 06:00")},
			want:      []string{"2026-12 110/0"}},
		"more than fits after the reading": {replay: []SteamMonth{replay("2026-12", 90, 2)}, read: read("2026-12-18 05:50"),
			stretches: []PlayStretch{seenPlay(80, "2026-12-18 00:00", "2026-12-18 06:00")}, want: []string{"2026-12 100/0"}},
		"undated, seen just before the reading": {replay: []SteamMonth{replay("2026-12", 90, 2)}, read: read("2026-12-18 06:05"),
			stretches: []PlayStretch{undated(seenPlay(80, "2026-12-18 00:00", "2026-12-18 06:00"))}, want: []string{"2026-12 90/2"}},
		"December, read before January was over": {replay: []SteamMonth{replay("2026-12", 90, 2)}, read: of2026("2027-01-31 23:59"),
			stretches: []PlayStretch{seenPlay(200, "2026-12-02 00:00", "2026-12-02 06:00")}, want: []string{"2026-12 200/0"}},
		"November, read before January was over": {replay: []SteamMonth{replay("2026-11", 90, 2)}, read: of2026("2027-01-01 00:00"),
			stretches: []PlayStretch{seenPlay(200, "2026-11-02 00:00", "2026-11-02 06:00")}, want: []string{"2026-11 90/2"}},
		"across New Year, read before January was over": {replay: []SteamMonth{replay("2026-12", 150, 3)}, read: of2026("2027-01-10 00:00"),
			stretches: []PlayStretch{seenPlay(50, "2026-12-10 00:00", "2026-12-10 06:00"), seenPlay(300, "2026-12-30 00:00", "2027-01-02 00:00")},
			want:      []string{"2026-12 150/3", "2027-01 200/0"}},
		"across New Year, read before it": {replay: []SteamMonth{replay("2026-12", 100, 3)}, read: read("2026-12-31 00:00"),
			stretches: []PlayStretch{seenPlay(300, "2026-12-30 00:00", "2027-01-02 00:00")}, want: []string{"2026-12 100/3", "2027-01 200/0"}},
		"across New Year, all since it was read": {replay: []SteamMonth{replay("2026-12", 100, 3)}, read: read("2026-12-29 00:00"),
			stretches: []PlayStretch{seenPlay(300, "2026-12-30 00:00", "2027-01-02 00:00")}, want: []string{"2026-12 100/3", "2027-01 300/0"}},
		"across New Year, Replay never read whole": {replay: []SteamMonth{replay("2026-12", 100, 3)},
			stretches: []PlayStretch{seenPlay(300, "2026-12-30 00:00", "2027-01-02 00:00")}, want: []string{"2026-12 100/3", "2027-01 200/0"}},
		"not in a Replay that was read": {read: settled, stretches: []PlayStretch{seenPlay(30, "2026-05-01 00:00", "2026-05-01 06:00")},
			want: []string{"2026-05 30/0"}},
		"in it, but not that month": {replay: []SteamMonth{replay("2026-02", 90, 2)}, read: settled,
			stretches: []PlayStretch{seenPlay(30, "2026-05-01 00:00", "2026-05-01 06:00")}, want: []string{"2026-02 90/2"}},
		// Of 300 minutes over New Year, December's Replay has 100.
		"across a month Replay has the start of": {replay: []SteamMonth{replay("2026-12", 150, 3)}, read: settled,
			stretches: []PlayStretch{seenPlay(50, "2026-12-10 00:00", "2026-12-10 06:00"), seenPlay(300, "2026-12-30 00:00", "2027-01-02 00:00")},
			want:      []string{"2026-12 150/3", "2027-01 200/0"}},
		"across, all of it before": {replay: []SteamMonth{replay("2026-12", 400, 3)}, read: settled,
			stretches: []PlayStretch{seenPlay(300, "2026-12-30 00:00", "2027-01-02 00:00")}, want: []string{"2026-12 400/3"}},
		"across, none of it before": {replay: []SteamMonth{replay("2026-12", 40, 1)}, read: settled,
			stretches: []PlayStretch{seenPlay(50, "2026-12-10 00:00", "2026-12-10 06:00"), seenPlay(300, "2026-12-30 00:00", "2027-01-02 00:00")},
			want:      []string{"2026-12 40/1", "2027-01 300/0"}},
		"across, none played the month before": {replay: []SteamMonth{replay("2026-02", 40, 1)}, read: settled,
			stretches: []PlayStretch{seenPlay(300, "2026-12-30 00:00", "2027-01-02 00:00")}, want: []string{"2026-02 40/1", "2027-01 300/0"}},
		"across two months Replay has parts of": {replay: []SteamMonth{replay("2026-11", 100, 1), replay("2026-12", 100, 1)}, read: settled,
			stretches: []PlayStretch{seenPlay(300, "2026-11-30 00:00", "2027-01-02 00:00")},
			want:      []string{"2026-11 100/1", "2026-12 100/1", "2027-01 100/0"}},
		// November's may be from before syncs saw anything; December's isn't.
		"across, the last month's first": {replay: []SteamMonth{replay("2026-11", 900, 1), replay("2026-12", 100, 1)}, read: settled,
			stretches: []PlayStretch{skipped(seenPlay(150, "2026-11-30 00:00", "2027-01-02 00:00"))},
			want:      []string{"2026-11 850/1"}},
		"across, not before it began": {replay: []SteamMonth{replay("2026-10", 100, 1), replay("2026-11", 40, 1)}, read: settled,
			stretches: []PlayStretch{seenPlay(300, "2026-11-01 00:00", "2027-01-02 00:00")},
			want:      []string{"2026-10 100/1", "2026-11 40/1", "2027-01 260/0"}},
		"across, one after the other": {replay: []SteamMonth{replay("2026-11", 100, 1), replay("2026-12", 90, 1)}, read: settled,
			stretches: []PlayStretch{seenPlay(200, "2026-12-30 00:00", "2027-01-02 00:00"), seenPlay(160, "2026-11-30 00:00", "2026-12-02 00:00")},
			want:      []string{"2026-11 100/1", "2026-12 90/1", "2027-01 170/0"}},
		"across, skipped": {replay: []SteamMonth{replay("2026-12", 150, 3)}, read: settled,
			stretches: []PlayStretch{seenPlay(50, "2026-12-10 00:00", "2026-12-10 06:00"), skipped(seenPlay(300, "2026-12-30 00:00", "2027-01-02 00:00"))},
			want:      []string{"2026-12 50/3"}},
		"across two months syncs saw": {stretches: []PlayStretch{seenPlay(300, "2026-10-30 00:00", "2026-11-02 00:00")},
			want: []string{"2026-11 300/0"}},
		"since the month began": {replay: []SteamMonth{replay("2026-12", 400, 1)}, read: settled,
			stretches: []PlayStretch{seenPlay(300, "2027-01-01 00:00", "2027-01-02 00:00")}, want: []string{"2026-12 400/1", "2027-01 300/0"}},
		"without a last-played date, when it began": {stretches: []PlayStretch{undated(seenPlay(30, "2026-10-31 20:00", "2026-11-01 02:00"))},
			want: []string{"2026-10 30/0"}},
		"skipped": {replay: []SteamMonth{replay("2026-02", 90, 2)}, read: settled,
			stretches: []PlayStretch{skipped(seenPlay(30, "2026-02-01 00:00", "2026-02-01 06:00"))}, want: []string{"2026-02 60/2"}},
		"skipped twice": {replay: []SteamMonth{replay("2026-02", 90, 2)}, read: settled,
			stretches: []PlayStretch{skipped(seenPlay(30, "2026-02-01 00:00", "2026-02-01 06:00")), skipped(seenPlay(20, "2026-02-03 00:00", "2026-02-03 06:00"))}, want: []string{"2026-02 40/2"}},
		"twice since Replay was read": {replay: []SteamMonth{replay("2026-12", 90, 2)}, read: of2026("2026-12-16 00:00"),
			stretches: []PlayStretch{seenPlay(20, "2026-12-20 00:00", "2026-12-20 06:00"), seenPlay(30, "2026-12-22 00:00", "2026-12-22 06:00")}, want: []string{"2026-12 140/0"}},
		"skipped, all of it": {stretches: []PlayStretch{skipped(seenPlay(30, "2026-02-01 00:00", "2026-02-01 06:00"))}},
		"two apps": {replay: []SteamMonth{replay("2026-02", 90, 2), {AppID: 2, Month: "2026-02", Minutes: 10, Sessions: 1}, replay("2026-03", 5, 1)}, read: settled,
			stretches: []PlayStretch{other(seenPlay(7, "2026-03-01 00:00", "2026-03-01 06:00"))}, want: []string{"2026-02 100/3", "2026-03 5/1"}},
		"two apps, one of them seen by syncs": {replay: []SteamMonth{replay("2026-02", 90, 2)}, read: settled,
			stretches: []PlayStretch{other(seenPlay(7, "2026-02-01 00:00", "2026-02-01 06:00"))}, want: []string{"2026-02 97/0"}},
	} {
		want := c.want
		if want == nil {
			want = []string{}
		}
		for range 5 { // maps are walked in any order
			if got := playedMonths(PlayRecord{Replay: c.replay, Stretches: c.stretches, ReplayRead: c.read}, time.UTC); !slices.Equal(got, want) {
				t.Errorf("%s: %q, want %q", name, got, want)
				break
			}
		}
	}

	east := time.FixedZone("east", 3*60*60)
	rec := PlayRecord{Stretches: []PlayStretch{seenPlay(30, "2026-10-31 20:59", "2026-10-31 21:00"), seenPlay(20, "2026-10-31 20:00", "2026-10-31 20:59")}}
	if got, want := playedMonths(rec, east), []string{"2026-10 20/0", "2026-11 30/0"}; !slices.Equal(got, want) {
		t.Errorf("in another zone: %q, want %q", got, want)
	}
}

func TestPlayRecordComplete(t *testing.T) {
	t.Parallel()
	past := map[int]time.Time{2022: utc("2026-06-01 00:00"), 2023: utc("2026-06-01 00:00"), 2024: utc("2026-06-01 00:00"), 2025: utc("2026-02-01 00:00")}
	with := func(year int, at string) map[int]time.Time {
		m := map[int]time.Time{}
		for y, t := range past {
			m[y] = t
		}
		if m[year] = utc(at); at == "0001-01-01 00:00" {
			delete(m, year)
		}
		return m
	}
	const never = "0001-01-01 00:00"
	for name, c := range map[string]struct {
		read      map[int]time.Time
		from, now string
		want      bool
	}{
		"this year's Replay isn't out, seen since it began":    {past, "2026-01-01 00:00", "2026-07-01 00:00", true},
		"nor seen from the start":                              {past, "2026-01-01 00:01", "2026-07-01 00:00", false},
		"nothing seen":                                         {past, never, "2026-07-01 00:00", false},
		"this year's is out, without its end, which syncs saw": {with(2026, "2026-12-18 00:00"), "2026-12-01 00:00", "2026-12-24 00:00", true},
		"which they didn't":                                    {with(2026, "2026-12-18 00:00"), "2026-12-01 00:01", "2026-12-24 00:00", false},
		"last year's wasn't read":                              {with(2025, never), "2026-01-01 00:00", "2026-07-01 00:00", false},
		"last year's was read just before it settled":          {with(2025, "2026-01-31 23:59"), "2026-01-01 00:00", "2026-07-01 00:00", false},
		"but syncs saw its end":                                {with(2025, "2026-01-31 23:59"), "2025-12-01 00:00", "2026-07-01 00:00", true},
		"the first year's wasn't read":                         {with(2022, never), "2026-01-01 00:00", "2026-07-01 00:00", false},
	} {
		rec := PlayRecord{ReplayRead: c.read}
		if c.from != never {
			rec.RecordedFrom = utc(c.from)
		}
		if got := rec.Complete(utc(c.now)); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestPlayRecordKnows(t *testing.T) {
	t.Parallel()
	// 2024's Replay was read before the year was over.
	for from, want := range map[string]string{"2024-12-01 00:00": "2023 2024 2025 2026", "2024-12-01 00:01": "2023 2025 2026", "2025-01-01 00:01": "2023 2026", "": "2023"} {
		rec := PlayRecord{ReplayRead: map[int]time.Time{2023: utc("2024-02-01 00:00"), 2024: utc("2024-12-18 00:00")}}
		if from != "" {
			rec.RecordedFrom = utc(from)
		}
		var years []string
		for y := 2022; y <= 2026; y++ {
			if rec.Knows(y, time.UTC) {
				years = append(years, fmt.Sprint(y))
			}
		}
		if got := strings.Join(years, " "); got != want {
			t.Errorf("recorded from %q: knows %s, want %s", from, got, want)
		}
	}
}

// Of a stretch that takes in the end or all of a year, some may be that
// year's; only a settled Replay says.
func TestPlayRecordKnowsStretches(t *testing.T) {
	t.Parallel()
	undated := seenPlay(60, "2024-12-31 00:00", "2026-02-02 00:00")
	undated.Played = time.Time{}
	for name, c := range map[string]struct {
		stretch PlayStretch
		settled bool
		want    bool
	}{
		"all of it":                          {seenPlay(60, "2024-12-31 00:00", "2026-02-02 00:00"), false, false},
		"all of it, with its Replay":         {seenPlay(60, "2024-12-31 00:00", "2026-02-02 00:00"), true, true},
		"all of it, not known when":          {undated, false, false},
		"its last minute":                    {seenPlay(60, "2025-12-31 23:59", "2026-01-01 05:00"), false, false},
		"begun once it was over":             {seenPlay(60, "2026-01-01 00:00", "2026-01-01 05:00"), false, true},
		"over before it began":               {seenPlay(60, "2024-12-31 00:00", "2024-12-31 23:59"), false, true},
		"its first moment":                   {seenPlay(60, "2024-12-31 00:00", "2025-01-01 00:00"), false, false},
		"last played before it, seen within": {PlayStretch{Minutes: 60, Since: utc("2024-12-31 00:00"), Seen: utc("2025-03-01 00:00"), Played: utc("2024-12-31 05:00")}, false, true},
	} {
		rec := PlayRecord{RecordedFrom: utc("2024-01-01 00:00"), Stretches: []PlayStretch{c.stretch}, ReplayRead: map[int]time.Time{}}
		if c.settled {
			rec.ReplayRead[2025] = utc("2026-02-01 00:00")
		}
		if got := rec.Knows(2025, time.UTC); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// Play a game brings when it turns up may be of any time before: only from
// then on is its play surely recorded.
func TestPlayRecordOldPlay(t *testing.T) {
	t.Parallel()
	c := newPlayClock(t, 100)
	first := c.now
	late := must[int64](t)(c.s.AddEntry(c.ctx, c.u, NewEntry{Type: "game", Title: "Kite Season", ExternalIDs: map[string]any{"steam": "2"}}))
	c.plays(30, 0)
	from := func(entry int64) time.Time {
		t.Helper()
		return must[PlayRecord](t)(c.s.PlayRecord(c.ctx, c.u, entry)).RecordedFrom
	}
	save := func(minutes int64, last time.Time) time.Time {
		t.Helper()
		c.now = c.now.Add(6 * time.Hour)
		check(t, c.s.SaveSteamGames(c.ctx, c.u, []SteamOwned{{AppID: 1, Name: "Orbit Gardener", Minutes: c.total, LastPlayed: c.now},
			{AppID: 2, Name: "Kite Season", Minutes: minutes, LastPlayed: last}}, c.now))
		return c.now
	}
	months := first.AddDate(0, -5, 0)
	found := save(600, months)
	if got := from(late); !got.Equal(found) {
		t.Errorf("listed with old play at %s: recorded from %s", found, got)
	}
	save(600, months)
	save(630, c.now)
	if got := from(late); !got.Equal(found) {
		t.Errorf("played since: recorded from %s, not %s", got, found)
	}
	if got := from(c.entry); !got.Equal(first) {
		t.Errorf("one there from the start: recorded from %s, not %s", got, first)
	}

	// Another account's first sync finds nothing late.
	check(t, c.s.SetSteamID(c.ctx, c.u, steamB))
	second := save(600, months)
	if got := from(late); !got.IsZero() {
		t.Errorf("another account with nothing recorded: recorded from %s", got)
	}
	c.total += 20
	save(600, months)
	if got := from(late); !got.Equal(second) {
		t.Errorf("another account: recorded from %s, not %s", got, second)
	}
}

// What was played while an account was disconnected isn't on record, nor is
// the old play found before that.
func TestPlayRecordReconnected(t *testing.T) {
	t.Parallel()
	for name, away := range map[string][]string{"disconnected": {""}, "another meanwhile": {steamB}} {
		c := newPlayClock(t, 100)
		first := c.now
		entries := map[int64]int64{1: c.entry}
		for app, title := range map[int64]string{2: "Kite Season", 3: "Paper Comet", 4: "Salt Roads", 5: "Lantern Bay"} {
			entries[app] = must[int64](t)(c.s.AddEntry(c.ctx, c.u, NewEntry{Type: "game", Title: title, ExternalIDs: map[string]any{"steam": strconv.FormatInt(app, 10)}}))
		}
		save := func(games ...SteamOwned) time.Time {
			t.Helper()
			c.now = c.now.Add(6 * time.Hour)
			check(t, c.s.SaveSteamGames(c.ctx, c.u, games, c.now))
			return c.now
		}
		game := func(app, minutes int64, last time.Time) SteamOwned {
			return SteamOwned{AppID: app, Name: "Game", Minutes: minutes, LastPlayed: last}
		}
		years := first.AddDate(-2, 0, 0)
		found := save(game(1, 130, c.now), game(2, 600, years))
		for _, id := range append(away, steamA) {
			check(t, c.s.SetSteamID(c.ctx, c.u, id))
		}
		back := save(game(1, 130, found), game(2, 600, years), game(3, 40, found.Add(time.Second)), game(4, 40, time.Time{}), game(5, 0, time.Time{}))
		for app, want := range map[int64]time.Time{1: first, 2: found, 3: back, 4: back, 5: first} {
			if got := must[PlayRecord](t)(c.s.PlayRecord(c.ctx, c.u, entries[app])).RecordedFrom; !got.Equal(want) {
				t.Errorf("%s: game %d recorded from %s, want %s", name, app, got, want)
			}
		}
	}
}

func TestPlayRecord(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "sam@example.com")
	entries := map[int64]int64{}
	for _, id := range []int64{u, other} {
		check(t, s.SetSteamID(ctx, id, steamB))
		entries[id] = must[int64](t)(s.AddEntry(ctx, id, NewEntry{Type: "game", Title: "Orbit Gardener", ExternalIDs: map[string]any{"steam": "1", "igdb": "7"}}))
	}
	unplayed := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "game", Title: "Paper Comet"}))
	start := utc("2026-10-02 00:00")
	sync := func(user int64, hours int, one, deluxe, elsewhere int64) {
		at := start.Add(time.Duration(hours) * time.Hour)
		check(t, s.SaveSteamGames(ctx, user, []SteamOwned{{AppID: 1, Name: "Orbit Gardener", Minutes: one}, {AppID: 2, Name: "Orbit Gardener Deluxe", Minutes: deluxe, LastPlayed: at},
			{AppID: 3, Name: "Kite Season", Minutes: elsewhere}}, at))
	}
	year := func(user int64, account string, minutes int64) {
		check(t, s.SaveSteamYear(ctx, user, account, 2025, []SteamMonth{{AppID: 1, Month: "2025-04", Minutes: minutes, Sessions: 3}, {AppID: 2, Month: "2025-03", Minutes: 5, Sessions: 1},
			{AppID: 3, Month: "2025-01", Minutes: 999}}, utc("2026-02-01 00:00")))
	}
	// Another account's, and another user's, aren't theirs.
	sync(u, 0, 100, 0, 0)
	sync(u, 6, 140, 0, 0)
	year(u, steamB, 77)
	sync(other, 0, 500, 0, 0)
	sync(other, 6, 555, 0, 0)
	year(other, steamB, 66)
	check(t, s.SetSteamID(ctx, u, steamA))
	sync(u, 12, 600, 60, 10)
	sync(u, 18, 600, 60, 20)
	sync(u, 24, 630, 70, 20)
	year(u, steamA, 400)
	check(t, s.AskedSteamYear(ctx, u, steamA, 2024, start))
	check(t, s.SetSteamMatches(ctx, u, []int64{2}, map[int64]SteamMatch{2: {Game: 7}}, start))

	check(t, s.SaveSteamProgress(ctx, u, steamA, []SteamProgress{{AppID: 1, Unlocked: 3, Total: 4}}))
	check(t, s.SaveSteamUnlocks(ctx, u, 1, steamA, []SteamUnlock{{Key: "b", At: start}, {Key: "a", At: start.Add(-time.Hour)}, {Key: "c"}}))

	rec := must[PlayRecord](t)(s.PlayRecord(ctx, u, entries[u]))
	if rec.Total != 700 || !rec.RecordedFrom.Equal(start.Add(12*time.Hour)) {
		t.Errorf("total %d from %s", rec.Total, rec.RecordedFrom)
	}
	if got, want := playedMonths(rec, time.UTC), []string{"2025-03 5/1", "2025-04 400/3", "2026-10 40/0"}; !slices.Equal(got, want) {
		t.Errorf("months %q, want %q", got, want)
	}
	if len(rec.ReplayRead) != 1 || !rec.ReplayRead[2025].Equal(utc("2026-02-01 00:00")) {
		t.Errorf("Replays read %v", rec.ReplayRead)
	}
	if len(rec.Unlocks) != 2 || !rec.Unlocks[0].Equal(start.Add(-time.Hour)) || !rec.Unlocks[1].Equal(start) {
		t.Errorf("unlocks %v", rec.Unlocks)
	}
	for _, p := range rec.Stretches {
		at := map[int64]time.Time{1: start.Add(18 * time.Hour), 2: start.Add(24 * time.Hour)}[p.AppID]
		if !p.Since.Equal(start.Add(18*time.Hour)) || !p.Seen.Equal(start.Add(24*time.Hour)) || !p.At().Equal(at) || p.Skipped {
			t.Errorf("stretch %+v", p)
		}
	}

	check(t, s.SkipSteamPlay(ctx, u, entries[u]))
	rec = must[PlayRecord](t)(s.PlayRecord(ctx, u, entries[u]))
	if got, want := playedMonths(rec, time.UTC), []string{"2025-03 5/1", "2025-04 400/3"}; !slices.Equal(got, want) || rec.Total != 660 {
		t.Errorf("once skipped: %q of %d, want %q", got, rec.Total, want)
	}
	for _, c := range []struct{ user, entry int64 }{{u, unplayed}, {other, entries[u]}} {
		if rec = must[PlayRecord](t)(s.PlayRecord(ctx, c.user, c.entry)); rec.Total != 0 || len(rec.Stretches)+len(rec.Replay) != 0 {
			t.Errorf("user %d has play in entry %d: %+v", c.user, c.entry, rec)
		}
	}
}
