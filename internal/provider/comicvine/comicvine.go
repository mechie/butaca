// Package comicvine searches ComicVine for Western comics, as volumes
// (series).
//
// Limits (docs/research/providers.md): 200 requests per resource per hour
// plus velocity detection, so each resource (search, volume) gets one
// request every 20 s, and 1/s overall. The key travels in the query
// string: it never goes into cache keys or errors.
//
// Terms: non-commercial, and every page showing ComicVine data links back
// to it (the item page links to the volume's ComicVine page).
package comicvine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
)

// Limits is per resource; see New.
var Limits = provider.Limits{Interval: 20 * time.Second, MaxInFlight: 1}

const (
	searchTTL = 7 * 24 * time.Hour
	fetchTTL  = 30 * 24 * time.Hour
	fields    = "id,name,start_year,publisher,count_of_issues,image,deck,site_detail_url"
)

type Source struct {
	SearchAPI *provider.Client // the search resource
	VolumeAPI *provider.Client // the volume resource
	Key       string
	Base      string
}

// New returns a ComicVine source; newClient makes a paced client per
// resource.
func New(newClient func(name string) *provider.Client, key string) *Source {
	return &Source{
		SearchAPI: newClient("comicvine:search"), VolumeAPI: newClient("comicvine:volume"),
		Key: key, Base: "https://comicvine.gamespot.com/api",
	}
}

func (s *Source) ID() string      { return "comicvine" }
func (s *Source) Types() []string { return []string{"comic"} }

// Status reports the worse of the two resources.
func (s *Source) Status() provider.Status {
	st := s.SearchAPI.Status()
	if v := s.VolumeAPI.Status(); v.BrokenUntil.After(st.BrokenUntil) {
		st.BrokenUntil = v.BrokenUntil
	}
	st.Name = "comicvine"
	return st
}

func (s *Source) get(ctx context.Context, c *provider.Client, path string, q url.Values, ttl time.Duration, v any) ([]byte, error) {
	q.Set("format", "json")
	q.Set("field_list", fields)
	key := path + "?" + q.Encode() // before the api_key goes in
	q.Set("api_key", s.Key)
	body, err := c.Do(ctx, provider.Request{
		URL: s.Base + path + "?" + q.Encode(), CacheKey: key, TTL: ttl,
		Check: func(b []byte) error {
			if _, err := results(b); err != nil && !errors.Is(err, provider.ErrNotFound) {
				return err
			}
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	res, err := results(body)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(res, v); err != nil {
		return nil, fmt.Errorf("comicvine: %w", err)
	}
	return body, nil
}

// results unwraps ComicVine's envelope, which reports errors with HTTP
// 200: status 101 is a missing resource, anything but 1 a failure.
func results(body []byte) (json.RawMessage, error) {
	var env struct {
		StatusCode int             `json:"status_code"`
		Error      string          `json:"error"`
		Results    json.RawMessage `json:"results"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("comicvine: %w", err)
	}
	switch env.StatusCode {
	case 1:
		return env.Results, nil
	case 101:
		return nil, provider.ErrNotFound
	default:
		return nil, fmt.Errorf("comicvine: %s (status %d)", env.Error, env.StatusCode)
	}
}

type volume struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	StartYear     string `json:"start_year"`
	CountOfIssues int    `json:"count_of_issues"`
	Deck          string `json:"deck"`
	SiteURL       string `json:"site_detail_url"`
	Publisher     *struct {
		Name string `json:"name"`
	} `json:"publisher"`
	Image *struct {
		MediumURL string `json:"medium_url"`
	} `json:"image"`
}

// blank is ComicVine's placeholder image for volumes without a cover.
var blank = regexp.MustCompile(`/[0-9]+-blank\.png$`)

func (v volume) candidate() provider.Candidate {
	c := provider.Candidate{
		Source: "comicvine", ID: strconv.FormatInt(v.ID, 10), Type: "comic", Title: v.Name, Overview: v.Deck,
	}
	if y, err := fuzzy.Parse(strings.TrimSpace(v.StartYear)); err == nil {
		c.ReleaseDate = y
	}
	var hint []string
	if v.Publisher != nil && v.Publisher.Name != "" {
		hint = append(hint, v.Publisher.Name)
	}
	if v.CountOfIssues > 0 {
		hint = append(hint, fmt.Sprintf("%d #", v.CountOfIssues))
	}
	c.Hint = strings.Join(hint, " · ")
	if v.Image != nil && v.Image.MediumURL != "" && !blank.MatchString(v.Image.MediumURL) {
		c.CoverURL = v.Image.MediumURL
	}
	return c
}

func (s *Source) Search(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	if typ != "comic" {
		return nil, fmt.Errorf("comicvine: can't search %s", typ)
	}
	var vols []volume
	q := url.Values{"resources": {"volume"}, "query": {query}, "limit": {"15"}}
	if _, err := s.get(ctx, s.SearchAPI, "/search/", q, searchTTL, &vols); err != nil {
		return nil, err
	}
	out := make([]provider.Candidate, 0, len(vols))
	for _, v := range vols {
		out = append(out, v.candidate())
	}
	return out, nil
}

func (s *Source) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if typ != "comic" || err != nil {
		return nil, fmt.Errorf("comicvine: bad %s id %q", typ, id)
	}
	var v volume
	raw, err := s.get(ctx, s.VolumeAPI, "/volume/4050-"+strconv.FormatInt(n, 10)+"/", url.Values{}, fetchTTL, &v)
	if err != nil {
		return nil, err
	}
	ids := map[string]any{"comicvine": v.ID}
	if strings.HasPrefix(v.SiteURL, "https://comicvine.gamespot.com/") {
		ids["comicvine_url"] = v.SiteURL
	}
	return &provider.Work{Candidate: v.candidate(), ExternalIDs: ids, Raw: raw}, nil
}

// Describe returns the deck (ComicVine's one-line summary) in a stored
// Fetch.
func Describe(raw json.RawMessage) string {
	var d struct {
		Results struct {
			Deck string `json:"deck"`
		} `json:"results"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return ""
	}
	return strings.TrimSpace(d.Results.Deck)
}
