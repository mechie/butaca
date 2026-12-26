// Package steam reads a user's owned games, lifetime playtime and
// achievements from the Steam Web API.
//
// Limits (docs/research/providers.md): 100,000 calls a day per key; Butaca
// makes at most one request a second. The key and the Steam ID travel in
// the query string: neither goes into logs or errors, and responses aren't
// cached (a sync wants today's playtime).
//
// Terms: fetch a user's data only when that user asks (they enter their
// own Steam ID); don't imply any relationship with Valve.
package steam

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/provider"
)

// Limits is Butaca's budget for the Steam Web API, and IconLimits for its
// image host, a CDN: a library's icons run to thousands of small files.
var (
	Limits     = provider.Limits{Interval: time.Second, MaxInFlight: 1}
	IconLimits = provider.Limits{Interval: 100 * time.Millisecond, MaxInFlight: 1}
)

// ErrPrivate means Steam returned no game list: the profile's game
// details aren't visible to the key's owner.
var ErrPrivate = errors.New("steam: no game list (are the profile's game details public?)")

// ErrNoAchievements means a game has no achievements to ask about.
var ErrNoAchievements = errors.New("steam: the game has no achievements")

type API struct {
	Client *provider.Client
	Icons  *provider.Client // the image host's
	// Replays is Replay's own: undocumented, it may fail for good, which
	// would park Client for the rest.
	Replays *provider.Client
	Key     string
	Base    string
	// IconBase is where icons are served from.
	IconBase string
}

// New returns a client for the Steam Web API.
func New(c, icons, replays *provider.Client, key string) *API {
	return &API{Client: c, Icons: icons, Replays: replays, Key: key, Base: "https://api.steampowered.com", IconBase: "https://steamcdn-a.akamaihd.net"}
}

// Game is one owned game.
type Game struct {
	AppID      int64
	Name       string
	Minutes    int64     // lifetime playtime, all platforms
	LastPlayed time.Time // zero: never, or Steam doesn't know
}

// launched is when Steam opened. It gives games it has no last-played time
// for one just after the Unix epoch (86400).
var launched = time.Date(2003, time.September, 12, 0, 0, 0, 0, time.UTC)

// OwnedGames returns every game the account owns, free games it has
// played and those Steam hasn't vetted (skip_unvetted_apps) included.
func (a *API) OwnedGames(ctx context.Context, steamID string) ([]Game, error) {
	if !validID(steamID) {
		return nil, errors.New("steam: not a SteamID64")
	}
	q := url.Values{
		"key": {a.Key}, "steamid": {steamID}, "format": {"json"},
		"include_appinfo": {"1"}, "include_played_free_games": {"1"}, "skip_unvetted_apps": {"false"},
	}
	var resp struct {
		Response struct {
			GameCount *int `json:"game_count"`
			Games     []struct {
				AppID           int64  `json:"appid"`
				Name            string `json:"name"`
				PlaytimeForever int64  `json:"playtime_forever"`
				LastPlayed      int64  `json:"rtime_last_played"`
			} `json:"games"`
		} `json:"response"`
	}
	if _, err := a.Client.JSON(ctx, provider.Request{URL: a.Base + "/IPlayerService/GetOwnedGames/v1/?" + q.Encode()}, &resp); err != nil {
		return nil, err
	}
	// A private profile gets {"response": {}}, with HTTP 200.
	if resp.Response.GameCount == nil {
		return nil, ErrPrivate
	}
	out := make([]Game, 0, len(resp.Response.Games))
	for _, g := range resp.Response.Games {
		if g.AppID <= 0 {
			continue
		}
		game := Game{AppID: g.AppID, Name: strings.TrimSpace(g.Name), Minutes: max(g.PlaytimeForever, 0)}
		if at := time.Unix(g.LastPlayed, 0).UTC(); !at.Before(launched) {
			game.LastPlayed = at
		}
		out = append(out, game)
	}
	return out, nil
}

// MaxProgressApps is how many games one Progress call may ask about.
const MaxProgressApps = 100

// Named is an achievement as Progress lists it: without its internal
// name, but its name and icon together tell it apart in its game.
type Named struct{ Name, Icon string }

// Progress is how many achievements a game has, and those unlocked.
type Progress struct {
	AppID    int64
	Total    int
	Unlocked []Named
}

// Progress returns the unlocked achievements of up to MaxProgressApps
// games, without dates. It answers for the key's owner whatever their
// privacy settings, and for others whose game details are public.
// Undocumented by Valve (docs/research/providers.md).
func (a *API) Progress(ctx context.Context, steamID string, apps []int64) ([]Progress, error) {
	if !validID(steamID) {
		return nil, errors.New("steam: not a SteamID64")
	}
	if len(apps) == 0 || len(apps) > MaxProgressApps {
		return nil, fmt.Errorf("steam: progress of %d games", len(apps))
	}
	// Without max_achievements the unlocked list may be cut short.
	q := url.Values{"key": {a.Key}, "steamid": {steamID}, "language": {"english"}, "max_achievements": {"10000"}}
	for i, app := range apps {
		q.Set(fmt.Sprintf("appids[%d]", i), strconv.FormatInt(app, 10))
	}
	var resp struct {
		Response struct {
			Games []struct {
				AppID        int64 `json:"appid"`
				Total        int   `json:"total_achievements"`
				Achievements []struct {
					Name string `json:"name"`
					Icon string `json:"icon"`
				} `json:"achievements"`
			} `json:"games"`
		} `json:"response"`
	}
	if _, err := a.Client.JSON(ctx, provider.Request{URL: a.Base + "/IPlayerService/GetTopAchievementsForGames/v1/?" + q.Encode()}, &resp); err != nil {
		return nil, err
	}
	if resp.Response.Games == nil {
		return nil, ErrPrivate
	}
	out := make([]Progress, 0, len(resp.Response.Games))
	for _, g := range resp.Response.Games {
		p := Progress{AppID: g.AppID, Total: max(g.Total, 0)}
		for _, ach := range g.Achievements {
			p.Unlocked = append(p.Unlocked, Named{Name: strings.TrimSpace(ach.Name), Icon: iconName(ach.Icon)})
		}
		out = append(out, p)
	}
	return out, nil
}

// Unlock is an unlocked achievement, by its internal name.
type Unlock struct {
	Key string
	At  time.Time // zero: Steam has no date (some from 2009)
}

// Unlocks returns what the account has unlocked in a game, and when.
// ErrPrivate: Steam won't say, either for the account (its game details
// aren't public, even to the key's owner) or for this game alone.
func (a *API) Unlocks(ctx context.Context, steamID string, app int64) ([]Unlock, error) {
	if !validID(steamID) {
		return nil, errors.New("steam: not a SteamID64")
	}
	q := url.Values{"key": {a.Key}, "steamid": {steamID}, "appid": {strconv.FormatInt(app, 10)}}
	var resp struct {
		Stats struct {
			Achievements []struct {
				Key      string `json:"apiname"`
				Achieved int    `json:"achieved"`
				At       int64  `json:"unlocktime"`
			} `json:"achievements"`
		} `json:"playerstats"`
	}
	_, err := a.Client.JSON(ctx, provider.Request{URL: a.Base + "/ISteamUserStats/GetPlayerAchievements/v1/?" + q.Encode(), Forbids: true}, &resp)
	switch {
	case provider.Forbidden(err):
		return nil, ErrPrivate
	case provider.Rejected(err):
		return nil, ErrNoAchievements
	case err != nil:
		return nil, err
	}
	var out []Unlock
	for _, ach := range resp.Stats.Achievements {
		if ach.Achieved == 0 || ach.Key == "" {
			continue
		}
		u := Unlock{Key: ach.Key}
		if ach.At > 0 {
			u.At = time.Unix(ach.At, 0).UTC()
		}
		out = append(out, u)
	}
	return out, nil
}

// Achievement is one of a game's achievements.
type Achievement struct {
	Key, Name, Description string
	Hidden                 bool
	Rarity                 float64 // percentage of players who have it; -1: unknown
	Icon                   string  // its file name (API.Icon)
}

// Achievements returns every achievement of a game, hidden ones included.
// Undocumented by Valve (docs/research/providers.md).
func (a *API) Achievements(ctx context.Context, app int64) ([]Achievement, error) {
	q := url.Values{"key": {a.Key}, "appid": {strconv.FormatInt(app, 10)}, "language": {"english"}}
	var resp struct {
		Response struct {
			Achievements []struct {
				Key     string `json:"internal_name"`
				Name    string `json:"localized_name"`
				Desc    string `json:"localized_desc"`
				Icon    string `json:"icon"`
				Hidden  bool   `json:"hidden"`
				Percent string `json:"player_percent_unlocked"`
			} `json:"achievements"`
		} `json:"response"`
	}
	if _, err := a.Client.JSON(ctx, provider.Request{URL: a.Base + "/IPlayerService/GetGameAchievements/v1/?" + q.Encode()}, &resp); err != nil {
		return nil, err
	}
	out := make([]Achievement, 0, len(resp.Response.Achievements))
	for _, x := range resp.Response.Achievements {
		if x.Key == "" {
			continue
		}
		ach := Achievement{Key: x.Key, Name: strings.TrimSpace(x.Name), Description: strings.TrimSpace(x.Desc), Hidden: x.Hidden, Rarity: -1, Icon: iconName(x.Icon)}
		if ach.Name == "" {
			ach.Name = x.Key
		}
		if p, err := strconv.ParseFloat(x.Percent, 64); err == nil && p >= 0 && p <= 100 {
			ach.Rarity = p
		}
		out = append(out, ach)
	}
	return out, nil
}

// iconName is an icon's file name; "" for what isn't one.
func iconName(s string) string {
	if !iconRE.MatchString(s) {
		return ""
	}
	return s
}

// iconRE is what an icon's file name may be, since it goes in a URL.
var iconRE = regexp.MustCompile(`^[0-9a-zA-Z_-]{1,80}\.(jpg|png)$`)

// maxIcon bounds an icon's download; they are a few kilobytes.
const maxIcon = 1 << 20

// Icon downloads an achievement's icon.
func (a *API) Icon(ctx context.Context, app int64, icon string) ([]byte, error) {
	if !iconRE.MatchString(icon) {
		return nil, provider.ErrNotFound
	}
	return a.Icons.Do(ctx, provider.Request{
		URL:      fmt.Sprintf("%s/steamcommunity/public/images/apps/%d/%s", a.IconBase, app, icon),
		MaxBytes: maxIcon,
	})
}

var (
	idRE      = regexp.MustCompile(`^7656\d{13}$`)
	profileRE = regexp.MustCompile(`^(?:https?://)?(?:www\.)?steamcommunity\.com/profiles/(\d{17})/?$`)
)

func validID(s string) bool { return idRE.MatchString(s) }

// ParseID reads a SteamID64, as typed or inside a profile URL
// (steamcommunity.com/profiles/<id>). Custom profile URLs (/id/<name>)
// aren't resolved: that would take another API call.
func ParseID(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if m := profileRE.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	return s, validID(s)
}
