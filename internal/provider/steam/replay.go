package steam

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/provider"
)

// ErrNoReplay: Steam has no Replay of that year for the account, or
// won't show it to the key's owner.
var ErrNoReplay = errors.New("steam: no Replay of that year")

// MonthPlay is a month's play of a game, as Replay has it.
type MonthPlay struct {
	AppID                                 int64
	Month                                 time.Time // its first day, UTC
	Played                                time.Duration
	Sessions, Windows, MacOS, Linux, Deck int
}

// Year is a year's Replay: its months' play, which add up to Played.
type Year struct {
	Played time.Duration
	Months []MonthPlay
	Whole  bool // the months add up to Played; not: some are missing
}

// Replay returns a year's play by month and game. Undocumented by Valve
// (docs/research/providers.md).
func (a *API) Replay(ctx context.Context, steamID string, year int) (*Year, error) {
	if !validID(steamID) {
		return nil, errors.New("steam: not a SteamID64")
	}
	q := url.Values{"key": {a.Key}, "steamid": {steamID}, "year": {strconv.Itoa(year)}}
	var resp struct {
		Response struct {
			Stats struct {
				Year     int `json:"year"`
				Playtime struct {
					Total struct {
						Seconds int64 `json:"total_playtime_seconds"`
					} `json:"total_stats"`
					Months []struct {
						Month int64 `json:"rtime_month"`
						Games []struct {
							AppID int64 `json:"appid"`
							Stats struct {
								Seconds  int64 `json:"total_playtime_seconds"`
								Sessions int   `json:"total_sessions"`
								Windows  int   `json:"windows_sessions"`
								MacOS    int   `json:"macos_sessions"`
								Linux    int   `json:"linux_sessions"`
								Deck     int   `json:"deck_sessions"`
							} `json:"stats"`
						} `json:"appid"`
					} `json:"months"`
				} `json:"playtime_stats"`
			} `json:"stats"`
		} `json:"response"`
	}
	_, err := a.Replays.JSON(ctx, provider.Request{URL: a.Base + "/ISaleFeatureService/GetUserYearInReview/v1/?" + q.Encode(), Forbids: true}, &resp)
	if provider.Forbidden(err) {
		return nil, ErrNoReplay
	}
	if err != nil {
		return nil, err
	}
	// It answers {"response": {}} with HTTP 200 when it has none.
	if resp.Response.Stats.Year != year {
		return nil, ErrNoReplay
	}
	out := &Year{Played: time.Duration(resp.Response.Stats.Playtime.Total.Seconds) * time.Second}
	var sum int64
	for _, m := range resp.Response.Stats.Playtime.Months {
		for _, g := range m.Games {
			sum += g.Stats.Seconds
		}
		at := time.Unix(m.Month, 0).UTC()
		if at.Year() != year {
			continue
		}
		month := time.Date(year, at.Month(), 1, 0, 0, 0, 0, time.UTC)
		for _, g := range m.Games {
			if g.AppID <= 0 || g.Stats.Seconds <= 0 {
				continue
			}
			out.Months = append(out.Months, MonthPlay{AppID: g.AppID, Month: month, Played: time.Duration(g.Stats.Seconds) * time.Second,
				Sessions: max(g.Stats.Sessions, 0), Windows: max(g.Stats.Windows, 0), MacOS: max(g.Stats.MacOS, 0),
				Linux: max(g.Stats.Linux, 0), Deck: max(g.Stats.Deck, 0)})
		}
	}
	out.Whole = sum >= resp.Response.Stats.Playtime.Total.Seconds
	return out, nil
}
