// Package tmdb searches The Movie Database for movies and shows.
//
// Terms (docs/research/providers.md): non-commercial use, attribution on
// the About page, and no TMDB data kept for more than 6 months; the
// refresh job re-fetches works before BUTACA_TMDB_MAX_AGE_DAYS.
package tmdb

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/provider"
)

// Limits is Butaca's budget for TMDB: TMDB sends no rate headers and
// allows ~40 req/s, so 4 req/s with 4 in flight.
var Limits = provider.Limits{Interval: 250 * time.Millisecond, MaxInFlight: 4}

const (
	searchTTL = 7 * 24 * time.Hour
	fetchTTL  = 30 * 24 * time.Hour
	// Poster size; see /configuration.
	imageBase = "https://image.tmdb.org/t/p/w500"
)

// Source is the TMDB client.
type Source struct {
	Client *provider.Client
	Token  string // v4 read access token
	Base   string // API root; tests point it at a fake server
	Lang   string // e.g. en-US
}

// New returns a TMDB source using the given client and token.
func New(c *provider.Client, token string) *Source {
	return &Source{Client: c, Token: token, Base: "https://api.themoviedb.org/3", Lang: "en-US"}
}

func (s *Source) ID() string { return "tmdb" }

// Status reports whether the client's breaker is open.
func (s *Source) Status() provider.Status { return s.Client.Status() }
func (s *Source) Types() []string         { return []string{"movie", "show"} }

func (s *Source) get(ctx context.Context, path string, q url.Values, ttl time.Duration, v any) (json.RawMessage, error) {
	q.Set("language", s.Lang)
	u := s.Base + path + "?" + q.Encode()
	body, err := s.Client.Do(ctx, provider.Request{
		URL:      u,
		Header:   http.Header{"Authorization": {"Bearer " + s.Token}, "Accept": {"application/json"}},
		CacheKey: path + "?" + q.Encode(), // the token is in a header, not the key
		TTL:      ttl,
	})
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(body, v); err != nil {
		return nil, fmt.Errorf("tmdb %s: %w", path, err)
	}
	return body, nil
}

type result struct {
	ID            int64  `json:"id"`
	Title         string `json:"title"`
	OriginalTitle string `json:"original_title"`
	ReleaseDate   string `json:"release_date"`
	Name          string `json:"name"`
	OriginalName  string `json:"original_name"`
	FirstAirDate  string `json:"first_air_date"`
	PosterPath    string `json:"poster_path"`
	Overview      string `json:"overview"`
}

func (r result) candidate(typ string) provider.Candidate {
	c := provider.Candidate{
		Source: "tmdb", ID: strconv.FormatInt(r.ID, 10), Type: typ,
		Title: r.Title, OriginalTitle: r.OriginalTitle, ReleaseDate: provider.Date(r.ReleaseDate),
		Overview: r.Overview,
	}
	if typ == "show" {
		c.Title, c.OriginalTitle, c.ReleaseDate = r.Name, r.OriginalName, provider.Date(r.FirstAirDate)
	}
	if c.OriginalTitle == c.Title {
		c.OriginalTitle = ""
	}
	if r.PosterPath != "" {
		c.CoverURL = imageBase + r.PosterPath
	}
	return c
}

func endpoint(typ string) (string, error) {
	switch typ {
	case "movie":
		return "movie", nil
	case "show":
		return "tv", nil
	}
	return "", fmt.Errorf("tmdb: can't search %s", typ)
}

// Search finds movies or shows by title.
func (s *Source) Search(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	ep, err := endpoint(typ)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Results []result `json:"results"`
	}
	q := url.Values{"query": {query}, "include_adult": {"false"}, "page": {"1"}}
	if _, err := s.get(ctx, "/search/"+ep, q, searchTTL, &resp); err != nil {
		return nil, err
	}
	out := make([]provider.Candidate, 0, len(resp.Results))
	for _, r := range resp.Results {
		out = append(out, r.candidate(typ))
	}
	return out, nil
}

type details struct {
	result
	ImdbID      string `json:"imdb_id"`
	ExternalIDs struct {
		ImdbID string `json:"imdb_id"`
		TvdbID int64  `json:"tvdb_id"`
	} `json:"external_ids"`
	Collection *struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"belongs_to_collection"`
	Seasons []struct {
		ID           int64  `json:"id"`
		SeasonNumber int    `json:"season_number"`
		Name         string `json:"name"`
		AirDate      string `json:"air_date"`
		PosterPath   string `json:"poster_path"`
	} `json:"seasons"`
}

// Fetch returns a movie or a show with its seasons (specials left out).
func (s *Source) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	ep, err := endpoint(typ)
	if err != nil {
		return nil, err
	}
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return nil, fmt.Errorf("tmdb: bad id %q", id)
	}
	var d details
	raw, err := s.get(ctx, "/"+ep+"/"+id, url.Values{"append_to_response": {"external_ids"}}, fetchTTL, &d)
	if err != nil {
		return nil, err
	}
	w := &provider.Work{Candidate: d.candidate(typ), Raw: raw, ExternalIDs: map[string]any{"tmdb": d.ID}}
	imdb := d.ImdbID
	if imdb == "" {
		imdb = d.ExternalIDs.ImdbID
	}
	if imdb != "" {
		w.ExternalIDs["imdb"] = imdb
	}
	if d.ExternalIDs.TvdbID != 0 {
		w.ExternalIDs["tvdb"] = d.ExternalIDs.TvdbID
	}
	if d.Collection != nil {
		w.ExternalIDs["tmdb_collection"] = d.Collection.ID
	}
	for _, se := range d.Seasons {
		if se.SeasonNumber < 1 {
			continue
		}
		season := provider.Season{
			Number: se.SeasonNumber, Title: se.Name, ReleaseDate: provider.Date(se.AirDate),
			ExternalIDs: map[string]any{"tmdb": se.ID},
		}
		if se.PosterPath != "" {
			season.CoverURL = imageBase + se.PosterPath
		}
		w.Seasons = append(w.Seasons, season)
	}
	return w, nil
}
