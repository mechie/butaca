// Package igdb searches IGDB for games. Auth is a Twitch app access
// token from client credentials, kept in provider_state and renewed a week
// before it expires or when IGDB says it's invalid.
//
// Limits (docs/research/providers.md): 4 req/s with at most 8 open;
// Butaca uses 3 req/s and 4 in flight.
package igdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
)

var Limits = provider.Limits{Interval: 334 * time.Millisecond, MaxInFlight: 4}

// TokenLimits paces token requests, which happen about every two months.
var TokenLimits = provider.Limits{Interval: 5 * time.Second, MaxInFlight: 1}

const (
	searchTTL   = 7 * 24 * time.Hour
	fetchTTL    = 30 * 24 * time.Hour
	renewBefore = 7 * 24 * time.Hour
	// 528×704; covers are shown up to 400 px wide
	imageBase   = "https://images.igdb.com/igdb/image/upload/t_cover_big_2x/"
	steamSource = 1 // external_game_source for Steam
)

type Source struct {
	Client       *provider.Client // api.igdb.com
	Tokens       *provider.Client // id.twitch.tv
	State        *provider.State
	ClientID     string
	ClientSecret string
	Base         string
	TokenURL     string
}

// New returns an IGDB source.
func New(api, tokens *provider.Client, state *provider.State, clientID, secret string) *Source {
	return &Source{
		Client: api, Tokens: tokens, State: state, ClientID: clientID, ClientSecret: secret,
		Base: "https://api.igdb.com/v4", TokenURL: "https://id.twitch.tv/oauth2/token",
	}
}

func (s *Source) ID() string              { return "igdb" }
func (s *Source) Types() []string         { return []string{"game"} }
func (s *Source) Status() provider.Status { return s.Client.Status() }

// token returns a valid access token, fetching a new one if needed.
func (s *Source) token(ctx context.Context, renew bool) (string, error) {
	now := s.Client.Now()
	if !renew {
		if t, ok, err := s.State.Get(ctx, "igdb", "token", now.Add(renewBefore)); err != nil || ok {
			return t, err
		}
	}
	q := url.Values{"client_id": {s.ClientID}, "client_secret": {s.ClientSecret}, "grant_type": {"client_credentials"}}
	body, err := s.Tokens.Do(ctx, provider.Request{Method: http.MethodPost, URL: s.TokenURL + "?" + q.Encode()})
	if err != nil {
		return "", fmt.Errorf("igdb token: %w", err)
	}
	var resp struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &resp); err != nil || resp.AccessToken == "" {
		return "", errors.New("igdb token: unexpected response")
	}
	exp := now.Add(time.Duration(resp.ExpiresIn) * time.Second)
	if err := s.State.Set(ctx, "igdb", "token", resp.AccessToken, exp); err != nil {
		return "", err
	}
	return resp.AccessToken, nil
}

// query posts an Apicalypse query, renewing the token once if IGDB
// rejects it.
func (s *Source) query(ctx context.Context, endpoint, q string, ttl time.Duration, out any) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		tok, err := s.token(ctx, attempt > 0)
		if err != nil {
			return nil, err
		}
		body, err := s.Client.JSON(ctx, provider.Request{
			Method: http.MethodPost, URL: s.Base + "/" + endpoint, Body: []byte(q),
			Header: http.Header{
				"Client-ID":     {s.ClientID},
				"Authorization": {"Bearer " + tok},
				"Content-Type":  {"text/plain"},
				"Accept":        {"application/json"},
			},
			CacheKey: provider.BodyKey(endpoint, []byte(q)), TTL: ttl,
		}, out)
		var se *provider.StatusError
		if errors.As(err, &se) && se.Status == http.StatusUnauthorized && attempt == 0 {
			continue
		}
		return body, err
	}
}

// quote makes a string safe inside an Apicalypse double-quoted literal.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", " ", "\r", " ").Replace(s) + `"`
}

// release is one of a game's releases, on one platform.
type release struct {
	Date     int64 `json:"date"`
	Format   int   `json:"date_format"`
	Platform int   `json:"platform"`
	Status   int   `json:"status"`
}

type game struct {
	ID               int64     `json:"id"`
	Name             string    `json:"name"`
	FirstReleaseDate int64     `json:"first_release_date"`
	ReleaseDates     []release `json:"release_dates"`
	Summary          string    `json:"summary"`
	Cover            *struct {
		ImageID string `json:"image_id"`
	} `json:"cover"`
	Platforms []struct {
		Name         string `json:"name"`
		Abbreviation string `json:"abbreviation"`
	} `json:"platforms"`
	ExternalGames []struct {
		UID    string `json:"uid"`
		Source int    `json:"external_game_source"`
	} `json:"external_games"`
	Collections []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"collections"`
	URL string `json:"url"` // its page, addressed by a slug
}

// releaseDate is the game's first release date, as precise as IGDB knows
// it, and the quarter of its year when that's all there is (else 0).
// first_release_date is always a day, the last one of the month, quarter or
// year the game is announced for; the formats of release_dates tell.
func (g game) releaseDate() (fuzzy.Date, int) {
	return dated(g.FirstReleaseDate, g.ReleaseDates)
}

// pcReleaseDate is releaseDate for the game's release on Windows, which
// may be later than on another platform; "" if IGDB has no date for it.
func (g game) pcReleaseDate() (fuzzy.Date, int) {
	var first int64
	var on []release
	for _, r := range g.ReleaseDates {
		if r.Platform != windows || r.Date <= 0 || !slices.Contains(released, r.Status) {
			continue
		}
		on = append(on, r)
		if first == 0 || r.Date < first {
			first = r.Date
		}
	}
	if slices.ContainsFunc(on, func(r release) bool { return r.Date == g.FirstReleaseDate }) {
		// Early access can come before what IGDB counts as the release.
		first = g.FirstReleaseDate
	}
	return dated(first, on)
}

const windows = 6 // IGDB's platform

// released are the statuses of a release that anyone can play: none given,
// early access and full. The others are alphas, betas, cancelled and offline.
var released = []int{0, 3, 6}

// dated is date as precisely as the most precise release on it has it.
func dated(date int64, releases []release) (fuzzy.Date, int) {
	if date <= 0 {
		return "", 0
	}
	format := 0
	for _, f := range []int{0, 1, 3, 4, 5, 6, 2, 7} {
		if slices.ContainsFunc(releases, func(r release) bool { return r.Date == date && r.Format == f }) {
			format = f
			break
		}
	}
	day := time.Unix(date, 0).UTC()
	switch format {
	case 1:
		return provider.Date(day.Format("2006-01")), 0
	case 2:
		return provider.Date(day.Format("2006")), 0
	case 3, 4, 5, 6:
		return provider.Date(day.Format("2006")), format - 2
	case 7: // to be decided
		return "", 0
	}
	return provider.Date(day.Format(time.DateOnly)), 0
}

func (g game) candidate() provider.Candidate {
	c := provider.Candidate{
		Source: "igdb", ID: strconv.FormatInt(g.ID, 10), Type: "game", Title: g.Name, Overview: g.Summary,
	}
	if strings.HasPrefix(g.URL, "https://www.igdb.com/") {
		c.URL = g.URL
	}
	c.ReleaseDate, _ = g.releaseDate()
	if g.Cover != nil && g.Cover.ImageID != "" {
		c.CoverURL = imageBase + g.Cover.ImageID + ".jpg"
	}
	var plats []string
	for _, p := range g.Platforms {
		name := p.Abbreviation
		if name == "" {
			name = p.Name
		}
		plats = append(plats, name)
	}
	c.Hint = strings.Join(plats, ", ")
	return c
}

const searchFields = "name,first_release_date,release_dates.date,release_dates.date_format,summary,cover.image_id,platforms.name,platforms.abbreviation,url"

// Search finds games by name.
func (s *Source) Search(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	if typ != "game" {
		return nil, fmt.Errorf("igdb: can't search %s", typ)
	}
	var games []game
	q := "search " + quote(query) + "; fields " + searchFields + "; limit 15;"
	if _, err := s.query(ctx, "games", q, searchTTL, &games); err != nil {
		return nil, err
	}
	out := make([]provider.Candidate, 0, len(games))
	for _, g := range games {
		out = append(out, g.candidate())
	}
	return out, nil
}

// Fetch returns one game, with its Steam app ID if IGDB knows it.
func (s *Source) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if typ != "game" || err != nil {
		return nil, fmt.Errorf("igdb: bad %s id %q", typ, id)
	}
	var games []game
	q := fmt.Sprintf("fields %s,genres.name,themes.name,collections.name,external_games.uid,external_games.external_game_source; where id = %d;", searchFields, n)
	raw, err := s.query(ctx, "games", q, fetchTTL, &games)
	if err != nil {
		return nil, err
	}
	if len(games) == 0 {
		return nil, provider.ErrNotFound
	}
	g := games[0]
	ids := map[string]any{"igdb": g.ID}
	if c := g.candidate(); c.URL != "" {
		ids["igdb_url"] = c.URL
	}
	for _, eg := range g.ExternalGames {
		if eg.Source == steamSource && eg.UID != "" {
			ids["steam"] = eg.UID
			break
		}
	}
	if len(g.Collections) > 0 {
		ids["igdb_collection"] = g.Collections[0].ID
	}
	return &provider.Work{Candidate: g.candidate(), ExternalIDs: ids, Raw: raw}, nil
}

// steamBatch is how many Steam app IDs one external_games query maps:
// IGDB's largest limit.
const steamBatch = 500

// SteamGame is the IGDB game a Steam app is. CoverURL is "" if IGDB has
// none, Release is when it's out on PC, and Quarter the quarter of Release's year when that's as much as
// is known (else 0).
type SteamGame struct {
	ID       int64
	Name     string
	Release  fuzzy.Date
	Quarter  int
	CoverURL string
}

// SteamGames maps Steam app IDs to IGDB games, with their covers, 500 per
// request. Apps IGDB doesn't know (tools, delisted games) are missing
// from the result. Several apps may map to one game (editions,
// re-releases).
func (s *Source) SteamGames(ctx context.Context, appIDs []int64) (map[int64]SteamGame, error) {
	out := map[int64]SteamGame{}
	for len(appIDs) > 0 {
		n := min(len(appIDs), steamBatch)
		chunk := appIDs[:n]
		appIDs = appIDs[n:]
		uids := make([]string, len(chunk))
		for i, id := range chunk {
			uids[i] = quote(strconv.FormatInt(id, 10))
		}
		q := fmt.Sprintf("fields uid,game.id,game.name,game.first_release_date,game.release_dates.date,game.release_dates.date_format,game.release_dates.platform,game.release_dates.status,game.cover.image_id; where external_game_source = %d & uid = (%s); limit %d;",
			steamSource, strings.Join(uids, ","), steamBatch)
		var rows []struct {
			Game game   `json:"game"`
			UID  string `json:"uid"`
		}
		if _, err := s.query(ctx, "external_games", q, fetchTTL, &rows); err != nil {
			return out, err
		}
		for _, r := range rows {
			app, err := strconv.ParseInt(r.UID, 10, 64)
			if err != nil || r.Game.ID <= 0 {
				continue
			}
			g := SteamGame{ID: r.Game.ID, Name: r.Game.Name}
			g.Release, g.Quarter = r.Game.pcReleaseDate()
			if c := r.Game.Cover; c != nil && c.ImageID != "" {
				g.CoverURL = imageBase + c.ImageID + ".jpg"
			}
			out[app] = g
		}
	}
	return out, nil
}

// Describe returns the summary in a stored Fetch (a list of one game).
func Describe(raw json.RawMessage) string {
	var g []struct {
		Summary string `json:"summary"`
	}
	if json.Unmarshal(raw, &g) != nil || len(g) == 0 {
		return ""
	}
	return strings.TrimSpace(g[0].Summary)
}
