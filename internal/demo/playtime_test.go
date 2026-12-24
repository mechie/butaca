package demo

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestSteamPlay(t *testing.T) {
	t.Parallel()
	s, u := newStore(t)
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	if err := Seed(t.Context(), s, u, now, filepath.Join(t.TempDir(), "covers")); err != nil {
		t.Fatal(err)
	}
	list := func(query string) []string {
		t.Helper()
		rows, err := s.DB.QueryContext(t.Context(), query)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var x string
			if err := rows.Scan(&x); err != nil {
				t.Fatal(err)
			}
			out = append(out, x)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	// Each evening's play, seen two hours after by a sync a day after the
	// one before.
	var want []string
	for _, e := range []struct{ app, day, minutes int }{{3910010, 16, 95}, {3910003, 22, 45}, {3910003, 23, 130}, {3910007, 24, 40},
		{3910004, 25, 130}, {3910003, 26, 70}, {3910016, 27, 185}, {3910001, 28, 160}, {3910003, 29, 160}} {
		want = append(want, fmt.Sprintf("%d %d 2026-10-%dT14:00:00Z 2026-10-%dT14:00:00Z 2026-10-%dT12:00:00Z", e.app, e.minutes, e.day-1, e.day, e.day))
	}
	if got := list(`SELECT app_id || ' ' || minutes || ' ' || since || ' ' || seen_at || ' ' || played_at FROM steam_playtime
		WHERE app_id >= 3910000 AND seen_at > '2026-10-15' ORDER BY seen_at`); !slices.Equal(got, want) {
		t.Errorf("played %q, want %q", got, want)
	}
	// The syncs of four days missed: their play in one stretch.
	want = []string{"3910003 200 2026-10-07T14:00:00Z 2026-10-12T14:00:00Z 2026-10-10T12:00:00Z"}
	if got := list(`SELECT app_id || ' ' || minutes || ' ' || since || ' ' || seen_at || ' ' || played_at FROM steam_playtime
		WHERE julianday(seen_at) - julianday(since) > 2`); !slices.Equal(got, want) {
		t.Errorf("played in the outage %q, want %q", got, want)
	}
	want = []string{"2024-08 420 6 6", "2025-07 1650 23 23", "2025-08 2200 30 30", "2026-01 1310 18 18", "2026-08 900 13 13", "2026-09 540 8 8"}
	if got := list(`SELECT month || ' ' || minutes || ' ' || sessions || ' ' || windows_sessions FROM steam_months WHERE app_id = 3910004 ORDER BY month`); !slices.Equal(got, want) {
		t.Errorf("months %q, want %q", got, want)
	}
}
