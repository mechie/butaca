// Package openlibrary searches the Open Library for books, as a fallback
// to Hardcover that needs no key.
//
// Limits (docs/research/providers.md): 1 request/s, or 3/s when the
// User-Agent names a contact (BUTACA_CONTACT); Butaca uses half of that.
// Covers are always fetched by cover ID, which isn't rate-limited.
package openlibrary

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mechie/butaca/internal/provider"
)

// Limits returns the budget: with a contact in the User-Agent, 2 req/s.
func Limits(withContact bool) provider.Limits {
	if withContact {
		return provider.Limits{Interval: 500 * time.Millisecond, MaxInFlight: 1}
	}
	return provider.Limits{Interval: time.Second, MaxInFlight: 1}
}

const (
	searchTTL = 7 * 24 * time.Hour
	fetchTTL  = 30 * 24 * time.Hour
	fields    = "key,title,subtitle,author_name,first_publish_year,cover_i,edition_count"
	minQuery  = 3 // shorter queries get HTTP 422
)

// Source is the Open Library client.
type Source struct {
	Client *provider.Client
	Base   string
}

// New returns an Open Library source.
func New(c *provider.Client) *Source {
	return &Source{Client: c, Base: "https://openlibrary.org"}
}

func (s *Source) ID() string              { return "openlibrary" }
func (s *Source) Types() []string         { return []string{"book"} }
func (s *Source) Status() provider.Status { return s.Client.Status() }

type doc struct {
	Key              string   `json:"key"`
	Title            string   `json:"title"`
	Subtitle         string   `json:"subtitle"`
	AuthorName       []string `json:"author_name"`
	FirstPublishYear int      `json:"first_publish_year"`
	CoverI           int64    `json:"cover_i"`
	EditionCount     int      `json:"edition_count"`
}

func (d doc) candidate() provider.Candidate {
	c := provider.Candidate{
		Source: "openlibrary", ID: strings.TrimPrefix(d.Key, "/works/"), Type: "book",
		Title: d.Title, Hint: strings.Join(d.AuthorName, ", "),
	}
	if d.FirstPublishYear > 0 {
		c.ReleaseDate = provider.Date(strconv.Itoa(d.FirstPublishYear))
	}
	if d.CoverI > 0 {
		c.CoverURL = fmt.Sprintf("https://covers.openlibrary.org/b/id/%d-L.jpg", d.CoverI)
	}
	return c
}

func (s *Source) search(ctx context.Context, q string, limit int, ttl time.Duration) ([]doc, []byte, error) {
	v := url.Values{"q": {q}, "limit": {strconv.Itoa(limit)}, "fields": {fields}}
	path := "/search.json?" + v.Encode()
	body, err := s.Client.Do(ctx, provider.Request{URL: s.Base + path, CacheKey: path, TTL: ttl})
	if err != nil {
		return nil, nil, err
	}
	var resp struct {
		Docs []doc `json:"docs"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, nil, fmt.Errorf("openlibrary: %w", err)
	}
	return resp.Docs, body, nil
}

// Search finds works (not editions) by title and author words.
func (s *Source) Search(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	if typ != "book" {
		return nil, fmt.Errorf("openlibrary: can't search %s", typ)
	}
	if utf8.RuneCountInString(strings.TrimSpace(query)) < minQuery {
		return nil, nil
	}
	docs, _, err := s.search(ctx, query, 15, searchTTL)
	if err != nil {
		return nil, err
	}
	var out []provider.Candidate
	for _, d := range docs {
		if strings.HasPrefix(d.Key, "/works/") {
			out = append(out, d.candidate())
		}
	}
	return out, nil
}

var workID = regexp.MustCompile(`^OL[0-9]+W$`)

// Fetch returns one work. It asks the search endpoint for that key, which
// gives authors and the first publication year in one request, then the
// work's record for its description, which search can't return. The
// snapshot keeps both responses.
func (s *Source) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	if typ != "book" || !workID.MatchString(id) {
		return nil, fmt.Errorf("openlibrary: bad %s id %q", typ, id)
	}
	docs, found, err := s.search(ctx, "key:/works/"+id, 1, fetchTTL)
	if err != nil {
		return nil, err
	}
	if len(docs) == 0 {
		return nil, provider.ErrNotFound
	}
	path := "/works/" + id + ".json"
	record, err := s.Client.Do(ctx, provider.Request{URL: s.Base + path, CacheKey: path, TTL: fetchTTL})
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(snapshot{Search: found, Work: record})
	if err != nil {
		return nil, err
	}
	c := docs[0].candidate()
	c.Overview = Describe(raw)
	return &provider.Work{Candidate: c, ExternalIDs: map[string]any{"openlibrary": id}, Raw: raw}, nil
}

type snapshot struct {
	Search json.RawMessage `json:"search"`
	Work   json.RawMessage `json:"work"`
}

// Describe returns the work's description in a stored Fetch: a string,
// or a {type, value} object, in the record.
func Describe(raw json.RawMessage) string {
	var snap snapshot
	if json.Unmarshal(raw, &snap) != nil || snap.Work == nil {
		return ""
	}
	var w struct {
		Description json.RawMessage `json:"description"`
	}
	if json.Unmarshal(snap.Work, &w) != nil || w.Description == nil {
		return ""
	}
	var text string
	var typed struct {
		Value string `json:"value"`
	}
	if json.Unmarshal(w.Description, &typed) == nil {
		text = typed.Value
	} else if json.Unmarshal(w.Description, &text) != nil {
		return ""
	}
	return strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
}
