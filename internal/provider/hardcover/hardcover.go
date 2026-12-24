// Package hardcover searches Hardcover's GraphQL API for books.
//
// Limits (docs/research/providers.md): 60/min with a burst of 10 and
// 5,000/day, one unit per top-level field, so every request here has
// exactly one top-level field. The RateLimit header says what's left;
// Butaca pauses before it reaches zero.
package hardcover

import (
	"context"
	"encoding/json"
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

// Limits: 1 request/s, one at a time.
var Limits = provider.Limits{Interval: time.Second, MaxInFlight: 1}

const (
	Endpoint  = "https://api.hardcover.app/v1/graphql"
	searchTTL = 7 * 24 * time.Hour
	fetchTTL  = 30 * 24 * time.Hour
)

type Source struct {
	Client   *provider.Client
	Token    string
	Endpoint string
}

// New returns a Hardcover source. token may carry a "Bearer " prefix.
func New(c *provider.Client, token string) *Source {
	s := &Source{Client: c, Token: strings.TrimPrefix(token, "Bearer "), Endpoint: Endpoint}
	c.OnResponse = func(_ int, h http.Header) {
		if d := quotaWait(h.Get("RateLimit")); d > 0 {
			c.PauseUntil(c.Now().Add(d))
		}
	}
	return s
}

func (s *Source) ID() string              { return "hardcover" }
func (s *Source) Types() []string         { return []string{"book"} }
func (s *Source) Status() provider.Status { return s.Client.Status() }

// quotaWait reads a RateLimit header such as
// `"Free";r=1;t=12, "daily";r=4231;t=51234` and returns how long to wait
// before the next request: until the latest reset among policies with at
// most one request left, else 0.
func quotaWait(h string) time.Duration {
	var wait time.Duration
	for policy := range strings.SplitSeq(h, ",") {
		r, t := -1, 0
		for param := range strings.SplitSeq(policy, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(param), "=")
			if !ok {
				continue
			}
			n, err := strconv.Atoi(v)
			if err != nil {
				continue
			}
			switch k {
			case "r":
				r = n
			case "t":
				t = n
			}
		}
		if r >= 0 && r <= 1 {
			wait = max(wait, time.Duration(t)*time.Second)
		}
	}
	return wait
}

func (s *Source) query(ctx context.Context, q string, vars map[string]any, ttl time.Duration, out any) ([]byte, error) {
	h := http.Header{"Authorization": {"Bearer " + s.Token}}
	return provider.GraphQL(ctx, s.Client, s.Endpoint, h, q, vars, ttl, out)
}

const searchQuery = `query ($q: String!) {
  search(query: $q, query_type: "Book", per_page: 15) { results }
}`

type hit struct {
	Document document `json:"document"`
}

type document struct {
	ID          string   `json:"id"`
	Slug        string   `json:"slug"`
	Title       string   `json:"title"`
	ReleaseDate string   `json:"release_date"`
	ReleaseYear int      `json:"release_year"`
	AuthorNames []string `json:"author_names"`
	SeriesNames []string `json:"series_names"`
	Description string   `json:"description"`
	Compilation bool     `json:"compilation"`
	UsersCount  int      `json:"users_count"`
	Image       *struct {
		URL string `json:"url"`
	} `json:"image"`
}

// Search finds books, most-read first: Hardcover's text ranking puts
// obscure study guides above the novel they're about. Box sets and
// compilations are left out; they're rarely what was read.
func (s *Source) Search(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	if typ != "book" {
		return nil, fmt.Errorf("hardcover: can't search %s", typ)
	}
	var resp struct {
		Search struct {
			Results struct {
				Hits []hit `json:"hits"`
			} `json:"results"`
		} `json:"search"`
	}
	if _, err := s.query(ctx, searchQuery, map[string]any{"q": query}, searchTTL, &resp); err != nil {
		return nil, err
	}
	hits := resp.Search.Results.Hits
	slices.SortStableFunc(hits, func(a, b hit) int { return b.Document.UsersCount - a.Document.UsersCount })
	var out []provider.Candidate
	for _, h := range hits {
		d := h.Document
		if d.Compilation || d.ID == "" {
			continue
		}
		c := provider.Candidate{
			Source: "hardcover", ID: d.ID, Type: "book", Title: d.Title,
			ReleaseDate: releaseDate(d.ReleaseDate, d.ReleaseYear), Overview: d.Description,
			Hint: hint(d.AuthorNames, d.SeriesNames), URL: bookURL(d.Slug),
		}
		if d.Image != nil {
			c.CoverURL = d.Image.URL
		}
		out = append(out, c)
	}
	return out, nil
}

// bookURL is a book's page, or "" without a slug.
func bookURL(slug string) string {
	if slug == "" {
		return ""
	}
	return "https://hardcover.app/books/" + url.PathEscape(slug)
}

// releaseDate prefers the full date, except that Hardcover fills unknown
// days with January 1st (Frankenstein: 1818-01-01), so that's a year.
func releaseDate(date string, year int) fuzzy.Date {
	if d := provider.DateOrYear(date); d != "" {
		return d
	}
	if year > 0 {
		return provider.Date(strconv.Itoa(year))
	}
	return ""
}

// unknownAuthors are the authors Hardcover credits when it knows none.
// "Anonymous" and "Various" are credits a book can really have.
var unknownAuthors = []string{"unknown", "unknown author", "author unknown", "n/a"}

func hint(authors, series []string) string {
	known := slices.DeleteFunc(slices.Clone(authors), func(a string) bool {
		return slices.Contains(unknownAuthors, strings.ToLower(strings.TrimSpace(a)))
	})
	h := strings.Join(known, ", ")
	if len(series) > 0 {
		if h != "" {
			h += " · "
		}
		h += series[0]
	}
	return h
}

const bookQuery = `query ($id: Int!) {
  books(where: {id: {_eq: $id}}) {
    id title subtitle release_date release_year pages slug description cached_tags
    image { url }
    contributions { author { name } contribution }
    book_series { featured series { id name } }
  }
}`

// Fetch returns one book with its authors and series. A book in several
// series (Discworld and its City Watch) is kept in the one Hardcover
// features for it.
func (s *Source) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	n, err := strconv.Atoi(id)
	if typ != "book" || err != nil {
		return nil, fmt.Errorf("hardcover: bad %s id %q", typ, id)
	}
	var resp struct {
		Books []struct {
			ID          int    `json:"id"`
			Title       string `json:"title"`
			Subtitle    string `json:"subtitle"`
			ReleaseDate string `json:"release_date"`
			ReleaseYear int    `json:"release_year"`
			Description string `json:"description"`
			Slug        string `json:"slug"`
			Image       *struct {
				URL string `json:"url"`
			} `json:"image"`
			Contributions []struct {
				Author struct {
					Name string `json:"name"`
				} `json:"author"`
				Contribution *string `json:"contribution"`
			} `json:"contributions"`
			BookSeries []bookSeries `json:"book_series"`
		} `json:"books"`
	}
	raw, err := s.query(ctx, bookQuery, map[string]any{"id": n}, fetchTTL, &resp)
	if err != nil {
		return nil, err
	}
	if len(resp.Books) == 0 {
		return nil, provider.ErrNotFound
	}
	b := resp.Books[0]
	var authors, series []string
	for _, c := range b.Contributions {
		// Translators, illustrators and the like have a contribution set.
		if c.Contribution == nil || *c.Contribution == "" || *c.Contribution == "Author" {
			authors = append(authors, c.Author.Name)
		}
	}
	ids := map[string]any{"hardcover": b.ID}
	if b.Slug != "" {
		ids["hardcover_slug"] = b.Slug
	}
	slices.SortStableFunc(b.BookSeries, func(x, y bookSeries) int { return boolInt(y.Featured) - boolInt(x.Featured) })
	for _, bs := range b.BookSeries {
		series = append(series, bs.Series.Name)
	}
	if len(b.BookSeries) > 0 {
		ids["hardcover_series"] = b.BookSeries[0].Series.ID
	}
	title := b.Title
	w := &provider.Work{
		Candidate: provider.Candidate{
			Source: "hardcover", ID: strconv.Itoa(b.ID), Type: "book", Title: title,
			ReleaseDate: releaseDate(b.ReleaseDate, b.ReleaseYear), Overview: b.Description,
			Hint: hint(authors, series), URL: bookURL(b.Slug),
		},
		ExternalIDs: ids,
		Raw:         raw,
	}
	if b.Image != nil {
		w.CoverURL = b.Image.URL
	}
	return w, nil
}

type bookSeries struct {
	Featured bool `json:"featured"`
	Series   struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	} `json:"series"`
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Describe returns the description in a stored Fetch.
func Describe(raw json.RawMessage) string {
	var d struct {
		Books []struct {
			Description string `json:"description"`
		} `json:"books"`
	}
	if json.Unmarshal(raw, &d) != nil || len(d.Books) == 0 {
		return ""
	}
	return strings.TrimSpace(d.Books[0].Description)
}
