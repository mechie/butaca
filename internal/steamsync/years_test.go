package steamsync

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider/steam"
)

func (f *fakeSteam) Replay(_ context.Context, _ string, year int) (*steam.Year, error) {
	f.yearsRead = append(f.yearsRead, year)
	if f.yearErr != nil {
		return nil, f.yearErr
	}
	if y := f.years[year]; y != nil {
		return y, nil
	}
	return nil, steam.ErrNoReplay
}

func TestSyncYears(t *testing.T) {
	t.Parallel()
	s, fs, _, r, u := setup(t)
	ctx := t.Context()
	now := time.Date(2023, 12, 20, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	r.Queue.Now = s.Now
	if err := s.Store.SetSteamID(ctx, u, "76561190000000001"); err != nil {
		t.Fatal(err)
	}
	fs.years = map[int]*steam.Year{2022: {Whole: true, Months: []steam.MonthPlay{
		{AppID: 10, Month: time.Date(2022, 3, 1, 0, 0, 0, 0, time.UTC), Played: 90*time.Minute + 30*time.Second, Sessions: 4, Windows: 1, MacOS: 2, Linux: 3, Deck: 5},
	}}}
	sync := func(want ...int) {
		t.Helper()
		fs.yearsRead = nil
		if err := s.SyncNow(ctx, u); err != nil {
			t.Fatal(err)
		}
		runAll(t, r)
		if len(fs.yearsRead) != 0 {
			t.Errorf("read %v ahead of everything else", fs.yearsRead)
		}
		for i := range want {
			now = now.Add(time.Minute)
			runAll(t, r)
			if len(fs.yearsRead) != i+1 {
				t.Errorf("read %v after %d minutes", fs.yearsRead, i+1)
			}
		}
		if !slices.Equal(fs.yearsRead, want) {
			t.Errorf("%s: asked for %v, want %v", now.Format(time.DateOnly), fs.yearsRead, want)
		}
	}
	sync(2022, 2023)
	var got [6]int
	if err := s.Store.DB.QueryRowContext(ctx, `SELECT minutes, sessions, windows_sessions, macos_sessions, linux_sessions, deck_sessions
		FROM steam_months WHERE user_id = ? AND app_id = 10 AND month = '2022-03'`, u).Scan(&got[0], &got[1], &got[2], &got[3], &got[4], &got[5]); err != nil || got != [6]int{91, 4, 1, 2, 3, 5} {
		t.Errorf("month %v, %v", got, err)
	}
	// 2022 is settled; 2023 had none yet, so it's asked for again in a week.
	sync()
	now = now.Add(askYearAgain)
	sync(2023)
	// So is one with months missing, once the year is settled too.
	fs.years[2023] = &steam.Year{Months: []steam.MonthPlay{{AppID: 10, Month: time.Date(2023, 3, 1, 0, 0, 0, 0, time.UTC), Played: time.Hour}}}
	now = now.AddDate(0, 2, 0)
	sync(2023, 2024)
	var months int
	if err := s.Store.DB.QueryRowContext(ctx, `SELECT count(*) FROM steam_months WHERE user_id = ? AND month = '2023-03'`, u).Scan(&months); err != nil || months != 1 {
		t.Errorf("%d of its months, %v", months, err)
	}

	// A failed job tries again by itself; the next sync doesn't ask too.
	now = now.Add(askYearAgain)
	fs.yearErr = errors.New("steam is down")
	if err := s.queueYears(ctx, u); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	runAll(t, r)
	fs.yearErr = nil
	if years, err := s.Store.SteamYearsToAsk(ctx, u, now, now.Add(-askYearAgain)); err != nil || len(years) != 0 {
		t.Errorf("to ask after failing: %v, %v", years, err)
	}
	fs.yearsRead = nil
	now = now.Add(24 * time.Hour)
	runAll(t, r)
	slices.Sort(fs.yearsRead)
	if !slices.Equal(fs.yearsRead, []int{2023, 2024}) {
		t.Errorf("the failed jobs read %v again", fs.yearsRead)
	}
}

func TestYearWithoutAccount(t *testing.T) {
	t.Parallel()
	s, fs, _, _, u := setup(t)
	if err := s.year(t.Context(), []byte(`{"user_id": 1, "year": 2024}`)); err != nil || len(fs.yearsRead) != 0 {
		t.Errorf("user %d without a Steam ID: %v, read %v", u, err, fs.yearsRead)
	}
	if err := s.year(t.Context(), []byte(`{"user_id": 99, "year": 2024}`)); err != nil || len(fs.yearsRead) != 0 {
		t.Errorf("no such user: %v, read %v", err, fs.yearsRead)
	}
	if err := s.year(t.Context(), []byte(`nonsense`)); err == nil {
		t.Error("nonsense accepted")
	}
}
