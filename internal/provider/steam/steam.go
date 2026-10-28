// Package steam reads a user's owned games and lifetime playtime from the
// Steam Web API.
//
// Limits (docs/research/providers.md): 100,000 calls a day per key; Butaca
// makes one request per user per sync, at most one a second. The key and
// the Steam ID travel in the query string: neither goes into logs or
// errors, and responses aren't cached (a sync wants today's playtime).
//
// Terms: fetch a user's data only when that user asks (they enter their
// own Steam ID); don't imply any relationship with Valve.
package steam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/provider"
)

// Limits is Butaca's budget for the Steam Web API.
var Limits = provider.Limits{Interval: time.Second, MaxInFlight: 1}

// ErrPrivate means Steam returned no game list: the profile's game
// details aren't visible to the key's owner.
var ErrPrivate = errors.New("steam: no game list (are the profile's game details public?)")

// API is the Steam Web API client.
type API struct {
	Client *provider.Client
	Key    string
	Base   string
}

// New returns a client for the Steam Web API.
func New(c *provider.Client, key string) *API {
	return &API{Client: c, Key: key, Base: "https://api.steampowered.com"}
}

// Game is one owned game.
type Game struct {
	AppID      int64
	Name       string
	Minutes    int64     // lifetime playtime, all platforms
	LastPlayed time.Time // zero: never
}

// OwnedGames returns every game the account owns, free games it has
// played included.
func (a *API) OwnedGames(ctx context.Context, steamID string) ([]Game, error) {
	if !validID(steamID) {
		return nil, errors.New("steam: not a SteamID64")
	}
	q := url.Values{
		"key": {a.Key}, "steamid": {steamID}, "format": {"json"},
		"include_appinfo": {"1"}, "include_played_free_games": {"1"},
	}
	body, err := a.Client.Do(ctx, provider.Request{URL: a.Base + "/IPlayerService/GetOwnedGames/v1/?" + q.Encode()})
	if err != nil {
		return nil, err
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
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("steam: %w", err)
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
		name := strings.TrimSpace(g.Name)
		if name == "" {
			name = fmt.Sprintf("Steam app %d", g.AppID)
		}
		game := Game{AppID: g.AppID, Name: name, Minutes: max(g.PlaytimeForever, 0)}
		if g.LastPlayed > 0 {
			game.LastPlayed = time.Unix(g.LastPlayed, 0).UTC()
		}
		out = append(out, game)
	}
	return out, nil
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
