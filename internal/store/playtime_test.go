package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

const steamA, steamB = "76561190000000001", "76561190000000002"

// played lists a user's recorded play, oldest first.
func played(t *testing.T, s *Store, userID int64) []string {
	t.Helper()
	return must[[]string](t)(queryList(t.Context(), s.DB, scanOne[string], `SELECT app_id || ' ' || minutes || ' ' || substr(since, 6, 11) || ' ' || substr(seen_at, 6, 11)
		|| ' ' || coalesce(substr(played_at, 6, 11), '-') || CASE steam_id WHEN '`+steamB+`' THEN ' B' ELSE '' END
		FROM steam_playtime WHERE user_id = ? ORDER BY seen_at, id`, userID))
}

func TestSteamPlaytime(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	at := func(day, hour int) time.Time { return time.Date(2026, 10, day, hour, 0, 0, 0, time.UTC) }
	never := time.Time{}
	var want []string
	sync := func(what string, now time.Time, games ...SteamOwned) {
		t.Helper()
		check(t, s.SaveSteamGames(ctx, u, games, now))
		if got := played(t, s, u); !slices.Equal(got, want) {
			t.Fatalf("%s: recorded %q, want %q", what, got, want)
		}
	}
	game := func(app, minutes int64, last time.Time) SteamOwned {
		return SteamOwned{AppID: app, Name: fmt.Sprintf("Game %d", app), Minutes: minutes, LastPlayed: last}
	}

	sync("without a Steam ID", at(1, 0), game(1, 600, never))
	sync("nor its next", at(1, 6), game(1, 700, never))
	check(t, s.SetSteamID(ctx, u, steamA))
	sync("the first sync", at(2, 0), game(1, 800, at(1, 1)), game(2, 0, never))
	sync("nothing played", at(2, 6), game(1, 800, at(1, 1)), game(2, 0, never))
	want = append(want, "1 45 10-02T06:00 10-02T12:00 10-02T11:00", "2 30 10-02T06:00 10-02T12:00 -")
	sync("two played", at(2, 12), game(1, 845, at(2, 11)), game(2, 30, never))
	sync("a bad answer", at(2, 18), game(1, 0, never), game(2, 29, never))
	want = append(want, "1 5 10-02T12:00 10-03T00:00 10-02T23:00")
	sync("only what's above the highest", at(3, 0), game(1, 850, at(2, 23)), game(2, 30, never))
	sync("a game missing", at(3, 6), game(1, 850, at(2, 23)))
	want = append(want, "2 1000 10-03T00:00 10-03T12:00 10-03T08:00")
	sync("is back, played offline", at(3, 12), game(1, 850, at(2, 23)), game(2, 1030, at(3, 8)))

	// Games listed for the first time.
	want = append(want, "3 360 10-03T12:00 10-03T18:00 10-03T12:00", "4 60 10-03T12:00 10-03T18:00 -")
	sync("new games", at(3, 18), game(3, 360, at(3, 12)), game(4, 60, never),
		game(5, 361, at(3, 17)), game(6, 60, at(3, 12).Add(-time.Second)), game(7, 0, never))
	want = append(want, "5 9 10-03T18:00 10-04T00:00 10-03T23:00")
	sync("and play of one that came with old play", at(4, 0), game(5, 370, at(3, 23)))

	// Twice in the same second: its play adds up.
	want[len(want)-1] = "5 10 10-03T18:00 10-04T00:00 10-03T23:30"
	check(t, s.SaveSteamGames(ctx, u, []SteamOwned{game(5, 371, at(3, 23).Add(30*time.Minute))}, at(4, 0)))
	want[len(want)-1] = "5 10 10-03T18:00 10-04T00:00 10-03T23:30"
	if got := played(t, s, u); !slices.Equal(got, want) {
		t.Fatalf("twice in a second: %q, want %q", got, want)
	}

	// Another account starts anew, and so does this one when it's back;
	// what was recorded stays.
	check(t, s.SetSteamID(ctx, u, steamB))
	sync("another account", at(4, 6), game(1, 20, at(4, 5)))
	want = append(want, "1 5 10-04T06:00 10-04T12:00 10-04T11:00 B")
	sync("its play", at(4, 12), game(1, 25, at(4, 11)))
	check(t, s.SetSteamID(ctx, u, steamA))
	sync("back to the first", at(4, 18), game(1, 900, at(4, 17)))
	want = append(want, "1 1 10-04T18:00 10-05T00:00 10-04T23:00")
	sync("and its play", at(5, 0), game(1, 901, at(4, 23)))

	other := user(t, s, "sam@example.com")
	if got := played(t, s, other); len(got) != 0 {
		t.Errorf("another user's play %q", got)
	}
}

// 0 minutes may be a bad answer: what follows is only play if it could
// have been played since.
func TestSteamPlaytimeAfterNothing(t *testing.T) {
	t.Parallel()
	first := time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)
	next, old := first.Add(6*time.Hour), first.AddDate(-1, 0, 0)
	never := time.Time{}
	for name, c := range map[string]struct {
		zero    time.Time // last played, as the bad answer has it
		minutes int64
		last    time.Time
		want    []string
	}{
		"old play, dated":                    {old, 30000, old, nil},
		"a little old play, dated":           {old, 30, old, nil},
		"play since, dated":                  {old, 30, next.Add(-time.Hour), []string{"1 30 10-02T00:00 10-02T06:00 10-02T05:00"}},
		"old play and new":                   {old, 30000, next.Add(-time.Hour), nil},
		"old play, undated":                  {never, 30000, old, nil},
		"too much of it, never dated":        {never, 361, never, nil},
		"never dated":                        {never, 360, never, []string{"1 360 10-02T00:00 10-02T06:00 -"}},
		"play offline before the sync":       {never, 360, first.Add(-time.Second), []string{"1 360 10-02T00:00 10-02T06:00 10-01T23:59"}},
		"more than there was time for":       {never, 361, first.Add(-time.Second), nil},
		"more than that, but as of the sync": {never, 361, first, []string{"1 361 10-02T00:00 10-02T06:00 10-02T00:00"}},
	} {
		s := newStore(t)
		u := user(t, s, "alex@example.com")
		check(t, s.SetSteamID(t.Context(), u, steamA))
		for _, g := range []SteamOwned{{Minutes: 0, LastPlayed: c.zero}, {Minutes: c.minutes, LastPlayed: c.last}} {
			g.AppID, g.Name = 1, "Lantern Drift"
			at := first
			if g.Minutes > 0 {
				at = next
			}
			check(t, s.SaveSteamGames(t.Context(), u, []SteamOwned{g, {AppID: 2, Name: "Moss Circuit", Minutes: 5}}, at))
		}
		if got := played(t, s, u); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
		// Whatever it was, the next play counts from there.
		check(t, s.SaveSteamGames(t.Context(), u, []SteamOwned{{AppID: 1, Name: "Lantern Drift", Minutes: c.minutes + 7, LastPlayed: next.Add(time.Hour)}}, next.Add(6*time.Hour)))
		if got, want := played(t, s, u), append(c.want, "1 7 10-02T06:00 10-02T12:00 10-02T07:00"); !slices.Equal(got, want) {
			t.Errorf("%s, then: %q, want %q", name, got, want)
		}
	}
}

// A first sync of nothing but bad answers is still where recording starts.
func TestSteamPlaytimeAfterOnlyNothing(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	first := time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)
	old := first.AddDate(-1, 0, 0)
	save := func(at time.Time, one, two SteamOwned) {
		t.Helper()
		one.AppID, one.Name, two.AppID, two.Name = 1, "Lantern Drift", 2, "Moss Circuit"
		check(t, s.SaveSteamGames(ctx, u, []SteamOwned{one, two}, at))
	}
	check(t, s.SetSteamID(ctx, u, steamA))
	save(first, SteamOwned{LastPlayed: old}, SteamOwned{LastPlayed: old})
	save(first.Add(6*time.Hour), SteamOwned{Minutes: 30, LastPlayed: first.Add(5 * time.Hour)}, SteamOwned{Minutes: 30, LastPlayed: old})
	want := []string{"1 30 10-02T00:00 10-02T06:00 10-02T05:00"}
	if got := played(t, s, u); !slices.Equal(got, want) {
		t.Errorf("recorded %q, want %q", got, want)
	}
	// Another account's first sync is its own.
	check(t, s.SetSteamID(ctx, u, steamB))
	save(first.Add(12*time.Hour), SteamOwned{Minutes: 20, LastPlayed: first.Add(11 * time.Hour)}, SteamOwned{Minutes: 20})
	if got := played(t, s, u); !slices.Equal(got, want) {
		t.Errorf("another account: %q, want %q", got, want)
	}
}

func steamMonths(t *testing.T, s *Store, userID int64) []string {
	t.Helper()
	return must[[]string](t)(queryList(t.Context(), s.DB, scanOne[string], `SELECT app_id || ' ' || month || ' ' || minutes || ' ' || sessions
		|| ' ' || windows_sessions || ' ' || macos_sessions || ' ' || linux_sessions || ' ' || deck_sessions
		FROM steam_months WHERE user_id = ? ORDER BY month, app_id`, userID))
}

func TestSaveSteamYear(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	check(t, s.SetSteamID(ctx, u, steamA))
	at := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	check(t, s.SaveSteamYear(ctx, u, steamA, 2023, []SteamMonth{
		{AppID: 1, Month: "2023-03", Minutes: 50, Sessions: 14, Windows: 5, MacOS: 4, Linux: 3, Deck: 2},
		{AppID: 2, Month: "2023-04", Minutes: 60, Sessions: 1},
	}, at))
	check(t, s.SaveSteamYear(ctx, u, steamA, 2023, []SteamMonth{{AppID: 1, Month: "2023-03", Minutes: 40, Sessions: 13, Windows: 4, MacOS: 3, Linux: 2, Deck: 1}}, at))
	if got, want := steamMonths(t, s, u), []string{"1 2023-03 50 14 5 4 3 2", "2 2023-04 60 1 0 0 0 0"}; !slices.Equal(got, want) {
		t.Errorf("after a lower answer %q, want %q", got, want)
	}
	check(t, s.SaveSteamYear(ctx, u, steamA, 2023, []SteamMonth{{AppID: 1, Month: "2023-03", Minutes: 51, Sessions: 24, Windows: 9, MacOS: 8, Linux: 7, Deck: 6}}, at))
	if got := steamMonths(t, s, u); got[0] != "1 2023-03 51 24 9 8 7 6" {
		t.Errorf("after a higher one %q", got)
	}
	if err := s.SaveSteamYear(ctx, u, steamB, 2023, nil, at); !errors.Is(err, ErrNotFound) {
		t.Errorf("another account's year: %v", err)
	}
	if err := s.AskedSteamYear(ctx, u, steamB, 2023, at); !errors.Is(err, ErrNotFound) {
		t.Errorf("another account's asking: %v", err)
	}
}

func TestSteamYearsToAsk(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	check(t, s.SetSteamID(ctx, u, steamA))
	const week = 7 * 24 * time.Hour
	ask := func(now time.Time, want ...int) {
		t.Helper()
		if got := must[[]int](t)(s.SteamYearsToAsk(ctx, u, now, now.Add(-week))); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", now.Format(time.DateTime), got, want)
		}
	}
	dec := time.Date(2023, 12, 31, 23, 59, 59, 0, time.UTC)
	ask(dec, 2022, 2023)
	ask(dec.Add(time.Second), 2022, 2023, 2024)

	// 2022 had none; 2023 was read before it ended.
	check(t, s.AskedSteamYear(ctx, u, steamA, 2022, dec))
	check(t, s.SaveSteamYear(ctx, u, steamA, 2023, nil, dec))
	ask(dec)
	ask(dec.Add(week-time.Second), 2024)
	ask(dec.Add(week), 2022, 2023, 2024)

	// Read once settled, it's not asked for again; a second before, it is.
	settled := time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC)
	check(t, s.SaveSteamYear(ctx, u, steamA, 2023, nil, settled.Add(-time.Second)))
	check(t, s.SaveSteamYear(ctx, u, steamA, 2022, nil, settled))
	ask(settled.Add(week), 2023, 2024)
	check(t, s.SaveSteamYear(ctx, u, steamA, 2023, nil, settled))
	ask(settled.Add(week), 2024)

	// Asking without an answer, or with part of one, keeps when it was read.
	check(t, s.AskedSteamYear(ctx, u, steamA, 2023, settled.Add(week)))
	check(t, s.SavePartOfSteamYear(ctx, u, steamA, 2022, nil, settled.Add(week)))
	ask(settled.Add(3*week), 2024)
	// Part of one isn't the year read.
	check(t, s.SavePartOfSteamYear(ctx, u, steamA, 2024, []SteamMonth{{AppID: 1, Month: "2024-03", Minutes: 50}}, settled.AddDate(1, 0, 0)))
	ask(settled.AddDate(1, 0, 0).Add(week), 2024, 2025)
	if got := steamMonths(t, s, u); len(got) != 1 {
		t.Errorf("part of a year left %q", got)
	}
	// Nor does it touch one that was.
	check(t, s.SaveSteamYear(ctx, u, steamA, 2024, []SteamMonth{{AppID: 1, Month: "2024-03", Minutes: 60}}, settled))
	check(t, s.SavePartOfSteamYear(ctx, u, steamA, 2024, []SteamMonth{{AppID: 1, Month: "2024-03", Minutes: 70}}, settled.Add(week)))
	if got := steamMonths(t, s, u); len(got) != 1 || !strings.HasPrefix(got[0], "1 2024-03 60 ") {
		t.Errorf("part of a year read whole left %q", got)
	}

	check(t, s.SetSteamID(ctx, u, steamB))
	ask(settled, 2022, 2023, 2024)
}
