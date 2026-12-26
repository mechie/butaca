package steamsync

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/store"
)

// KindYear reads a year's Replay: what was played each month.
const KindYear = "steam_year"

// askYearAgain is how long to wait before asking for a year again, while
// it can still change or Steam has none.
const askYearAgain = 7 * 24 * time.Hour

// yearsApart spreads a sync's years, so what the user is waiting for
// (their games, an achievement) isn't behind them.
const yearsApart = time.Minute

type yearJob struct {
	UserID int64 `json:"user_id"`
	Year   int   `json:"year"`
}

func (s *Syncer) queueYears(ctx context.Context, userID int64) error {
	now := s.now()
	years, err := s.Store.SteamYearsToAsk(ctx, userID, now, now.Add(-askYearAgain))
	if err != nil {
		return err
	}
	for i, y := range years {
		at := now.Add(time.Duration(i+1) * yearsApart)
		if err := s.Queue.Enqueue(ctx, KindYear, key(userID)+":year:"+strconv.Itoa(y), yearJob{userID, y}, at); err != nil {
			return err
		}
	}
	return nil
}

func (s *Syncer) year(ctx context.Context, payload json.RawMessage) error {
	var j yearJob
	if err := json.Unmarshal(payload, &j); err != nil {
		return jobs.Permanent(err)
	}
	steamID, err := s.Store.SteamID(ctx, j.UserID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && steamID == "") {
		return nil // the user cleared their Steam ID meanwhile
	}
	if err != nil {
		return err
	}
	got, err := s.Steam.Replay(ctx, steamID, j.Year)
	if err != nil {
		// The job tries again by itself; later syncs needn't until next week.
		asked := gone(s.Store.AskedSteamYear(ctx, j.UserID, steamID, j.Year, s.now()))
		if errors.Is(err, steam.ErrNoReplay) {
			return asked
		}
		return errors.Join(err, asked)
	}
	months := make([]store.SteamMonth, len(got.Months))
	for i, m := range got.Months {
		months[i] = store.SteamMonth{AppID: m.AppID, Month: m.Month.Format("2006-01"), Minutes: int64(m.Played.Round(time.Minute) / time.Minute),
			Sessions: m.Sessions, Windows: m.Windows, MacOS: m.MacOS, Linux: m.Linux, Deck: m.Deck}
	}
	if !got.Whole {
		s.Log.Warn("steam sync: a Replay's months don't add up to its year", "user", j.UserID, "year", j.Year)
		return gone(s.Store.SavePartOfSteamYear(ctx, j.UserID, steamID, j.Year, months, s.now()))
	}
	return gone(s.Store.SaveSteamYear(ctx, j.UserID, steamID, j.Year, months, s.now()))
}
