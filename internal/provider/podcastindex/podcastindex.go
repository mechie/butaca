// Package podcastindex searches Podcast Index for podcasts (show level).
//
// Every request is signed: X-Auth-Key, X-Auth-Date (Unix seconds, valid
// for 3 minutes) and Authorization = sha1(key + secret + date) in hex.
// No published limit; Butaca makes 1 request/s.
package podcastindex

import (
	"context"
	"crypto/sha1" // #nosec G505 -- the API's auth header is a SHA-1
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/provider"
)

var Limits = provider.Limits{Interval: time.Second, MaxInFlight: 1}

const (
	searchTTL = 7 * 24 * time.Hour
	fetchTTL  = 30 * 24 * time.Hour
)

// Source is the Podcast Index client.
type Source struct {
	Client      *provider.Client
	Key, Secret string
	Base        string
}

// New returns a Podcast Index source.
func New(c *provider.Client, key, secret string) *Source {
	return &Source{Client: c, Key: key, Secret: secret, Base: "https://api.podcastindex.org/api/1.0"}
}

func (s *Source) ID() string              { return "podcastindex" }
func (s *Source) Types() []string         { return []string{"podcast"} }
func (s *Source) Status() provider.Status { return s.Client.Status() }

func (s *Source) get(ctx context.Context, path string, q url.Values, ttl time.Duration, v any) ([]byte, error) {
	date := strconv.FormatInt(s.Client.Now().Unix(), 10)
	sum := sha1.Sum([]byte(s.Key + s.Secret + date)) // #nosec G401 -- see the import
	body, err := s.Client.Do(ctx, provider.Request{
		URL: s.Base + path + "?" + q.Encode(),
		Header: http.Header{
			"X-Auth-Key":    {s.Key},
			"X-Auth-Date":   {date},
			"Authorization": {hex.EncodeToString(sum[:])},
			"Accept":        {"application/json"},
		},
		CacheKey: path + "?" + q.Encode(),
		TTL:      ttl,
	})
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(body, v); err != nil {
		return nil, fmt.Errorf("podcastindex: %w", err)
	}
	return body, nil
}

type feed struct {
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	Author      string `json:"author"`
	URL         string `json:"url"`
	Description string `json:"description"`
	Image       string `json:"image"`
	Artwork     string `json:"artwork"`
	ItunesID    *int64 `json:"itunesId"`
	Language    string `json:"language"`
	Dead        int    `json:"dead"`
}

func (f feed) candidate() provider.Candidate {
	c := provider.Candidate{
		Source: "podcastindex", ID: strconv.FormatInt(f.ID, 10), Type: "podcast",
		Title: f.Title, Overview: f.Description, Hint: f.Author, CoverURL: f.Artwork,
	}
	if c.CoverURL == "" {
		c.CoverURL = f.Image
	}
	return c
}

// Search finds podcasts by title, author or owner. Dead feeds are left
// out.
func (s *Source) Search(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	if typ != "podcast" {
		return nil, fmt.Errorf("podcastindex: can't search %s", typ)
	}
	var resp struct {
		Feeds []feed `json:"feeds"`
	}
	if _, err := s.get(ctx, "/search/byterm", url.Values{"q": {query}, "max": {"15"}}, searchTTL, &resp); err != nil {
		return nil, err
	}
	var out []provider.Candidate
	for _, f := range resp.Feeds {
		if f.Dead == 0 {
			out = append(out, f.candidate())
		}
	}
	return out, nil
}

// ByFeedURL finds the podcast whose feed is at feedURL (as an AntennaPod
// backup names it): provider.ErrNotFound if Podcast Index doesn't know
// that URL, which it answers with HTTP 400.
func (s *Source) ByFeedURL(ctx context.Context, feedURL string) (provider.Candidate, error) {
	var resp struct {
		Feed json.RawMessage `json:"feed"`
	}
	_, err := s.get(ctx, "/podcasts/byfeedurl", url.Values{"url": {feedURL}}, fetchTTL, &resp)
	var se *provider.StatusError
	if errors.As(err, &se) && se.Status == http.StatusBadRequest {
		return provider.Candidate{}, provider.ErrNotFound
	}
	if err != nil {
		return provider.Candidate{}, err
	}
	var f feed
	if len(resp.Feed) == 0 || resp.Feed[0] != '{' || json.Unmarshal(resp.Feed, &f) != nil || f.ID == 0 {
		return provider.Candidate{}, provider.ErrNotFound
	}
	return f.candidate(), nil
}

// Fetch returns one podcast by feed ID.
func (s *Source) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if typ != "podcast" || err != nil {
		return nil, fmt.Errorf("podcastindex: bad %s id %q", typ, id)
	}
	var resp struct {
		Feed json.RawMessage `json:"feed"`
	}
	raw, err := s.get(ctx, "/podcasts/byfeedid", url.Values{"id": {strconv.FormatInt(n, 10)}}, fetchTTL, &resp)
	if err != nil {
		return nil, err
	}
	// An unknown ID comes back as an empty list instead of an object.
	var f feed
	if len(resp.Feed) == 0 || resp.Feed[0] != '{' || json.Unmarshal(resp.Feed, &f) != nil || f.ID == 0 {
		return nil, provider.ErrNotFound
	}
	ids := map[string]any{"podcastindex": f.ID}
	if f.ItunesID != nil && *f.ItunesID > 0 {
		ids["itunes"] = *f.ItunesID
	}
	if f.URL != "" {
		ids["feed_url"] = f.URL
	}
	return &provider.Work{Candidate: f.candidate(), ExternalIDs: ids, Raw: raw}, nil
}

// Describe returns the feed's description in a stored Fetch.
func Describe(raw json.RawMessage) string {
	var d struct {
		Feed struct {
			Description string `json:"description"`
		} `json:"feed"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return ""
	}
	return strings.TrimSpace(d.Feed.Description)
}
