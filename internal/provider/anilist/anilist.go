// Package anilist searches AniList for manga (comics) and anime: shows,
// whose seasons are the entries of a SEQUEL/PREQUEL chain (see Walk), and
// films.
//
// Limits (docs/research/providers.md): 90/min nominal, degraded to 30/min,
// so Butaca makes one request every 3 s and pauses when
// X-RateLimit-Remaining runs low. No key needed for public data.
package anilist

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
)

// Limits: one request every 3 s.
var Limits = provider.Limits{Interval: 3 * time.Second, MaxInFlight: 1}

const (
	Endpoint  = "https://graphql.anilist.co"
	searchTTL = 7 * 24 * time.Hour
	fetchTTL  = 30 * 24 * time.Hour
)

// Source is the AniList client.
type Source struct {
	Client   *provider.Client
	Endpoint string
}

// New returns an AniList source.
func New(c *provider.Client) *Source {
	c.OnResponse = func(_ int, h http.Header) {
		left, err := strconv.Atoi(h.Get("X-RateLimit-Remaining"))
		if err != nil || left > 1 {
			return
		}
		// Nearly out: wait for the reset, or a minute (the penalty
		// window) if none is given.
		until := c.Now().Add(time.Minute)
		if s, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			until = time.Unix(s, 0)
		}
		c.PauseUntil(until)
	}
	return &Source{Client: c, Endpoint: Endpoint}
}

func (s *Source) ID() string              { return "anilist" }
func (s *Source) Types() []string         { return []string{"comic", "show", "movie"} }
func (s *Source) Status() provider.Status { return s.Client.Status() }

const mediaFields = `id idMal type format status
  title { romaji english native }
  startDate { year month day }
  chapters volumes description(asHtml: false)
  coverImage { extraLarge }
  staff(perPage: 3, sort: [RELEVANCE]) { edges { role node { name { full } } } }`

type media struct {
	ID     int64  `json:"id"`
	IDMal  *int64 `json:"idMal"`
	Format string `json:"format"`
	Status string `json:"status"`
	Title  struct {
		Romaji  string `json:"romaji"`
		English string `json:"english"`
		Native  string `json:"native"`
	} `json:"title"`
	StartDate struct {
		Year  *int `json:"year"`
		Month *int `json:"month"`
		Day   *int `json:"day"`
	} `json:"startDate"`
	Chapters    *int   `json:"chapters"`
	Volumes     *int   `json:"volumes"`
	Description string `json:"description"`
	CoverImage  struct {
		// extraLarge: about 460 px wide where AniList has it, else the
		// same file as large (~230 px). docs/research/covers.md
		ExtraLarge string `json:"extraLarge"`
	} `json:"coverImage"`
	Staff struct {
		Edges []struct {
			Role string `json:"role"`
			Node struct {
				Name struct {
					Full string `json:"full"`
				} `json:"name"`
			} `json:"node"`
		} `json:"edges"`
	} `json:"staff"`
}

// cover is the cover URL, or "" for AniList's placeholder: media without
// art get .../cover/medium/default.jpg instead of null.
func (m media) cover() string {
	if strings.HasSuffix(m.CoverImage.ExtraLarge, "/default.jpg") {
		return ""
	}
	return m.CoverImage.ExtraLarge
}

// date builds a fuzzy date from AniList's partial one.
func (m media) date() fuzzy.Date {
	d := m.StartDate
	if d.Year == nil {
		return ""
	}
	s := strconv.Itoa(*d.Year)
	if d.Month != nil {
		s += fmt.Sprintf("-%02d", *d.Month)
		if d.Day != nil {
			s += fmt.Sprintf("-%02d", *d.Day)
		}
	}
	return provider.Date(s)
}

// candidate titles a work in English when AniList has an English title,
// else in romaji, keeping the other as the original title.
func (m media) candidate() provider.Candidate {
	title, original := m.Title.English, m.Title.Romaji
	if title == "" {
		title, original = m.Title.Romaji, m.Title.Native
	}
	if original == title {
		original = ""
	}
	var authors []string
	for _, e := range m.Staff.Edges {
		if strings.HasPrefix(e.Role, "Story") || strings.HasPrefix(e.Role, "Art") || e.Role == "Original Creator" {
			if !contains(authors, e.Node.Name.Full) {
				authors = append(authors, e.Node.Name.Full)
			}
		}
	}
	hint := strings.Join(authors, ", ")
	if m.Volumes != nil && *m.Volumes > 0 {
		if hint != "" {
			hint += " · "
		}
		hint += fmt.Sprintf("%d vol.", *m.Volumes)
	}
	return provider.Candidate{
		Source: "anilist", ID: strconv.FormatInt(m.ID, 10), Type: "comic",
		Title: title, OriginalTitle: original, ReleaseDate: m.date(),
		CoverURL: m.cover(), Overview: stripTags(m.Description), Hint: hint,
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// stripTags removes the few HTML tags AniList leaves in descriptions even
// with asHtml: false (<br>, <i>).
func stripTags(s string) string {
	s = strings.NewReplacer("<br>", "\n", "<br/>", "\n", "<br />", "\n").Replace(s)
	var b strings.Builder
	in := false
	for _, r := range s {
		switch {
		case r == '<':
			in = true
		case r == '>':
			in = false
		case !in:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// Search finds manga (and one-shots), anime shows or anime films.
func (s *Source) Search(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	switch typ {
	case "show", "movie":
		return s.searchAnime(ctx, typ, query)
	case "comic":
	default:
		return nil, fmt.Errorf("anilist: can't search %s", typ)
	}
	var resp struct {
		Page struct {
			Media []media `json:"media"`
		} `json:"Page"`
	}
	q := `query ($s: String) { Page(perPage: 15) { media(search: $s, type: MANGA, format_in: [MANGA, ONE_SHOT], sort: [SEARCH_MATCH, POPULARITY_DESC]) { ` + mediaFields + ` } } }`
	if _, err := provider.GraphQL(ctx, s.Client, s.Endpoint, nil, q, map[string]any{"s": query}, searchTTL, &resp); err != nil {
		return nil, err
	}
	out := make([]provider.Candidate, 0, len(resp.Page.Media))
	for _, m := range resp.Page.Media {
		out = append(out, m.candidate())
	}
	return out, nil
}

// Fetch returns one manga, anime film, or anime entry as a show.
func (s *Source) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	n, err := parseID(typ, id)
	if err != nil {
		return nil, err
	}
	switch typ {
	case "show", "movie":
		return s.fetchAnime(ctx, typ, n)
	case "comic":
	default:
		return nil, fmt.Errorf("anilist: can't fetch %s", typ)
	}
	var resp struct {
		Media *media `json:"Media"`
	}
	q := `query ($id: Int) { Media(id: $id, type: MANGA) { ` + mediaFields + ` } }`
	raw, err := provider.GraphQL(ctx, s.Client, s.Endpoint, nil, q, map[string]any{"id": n}, fetchTTL, &resp)
	if err != nil {
		return nil, err
	}
	if resp.Media == nil {
		return nil, provider.ErrNotFound
	}
	m := *resp.Media
	ids := map[string]any{"anilist": m.ID}
	if m.IDMal != nil {
		ids["mal"] = *m.IDMal
	}
	return &provider.Work{Candidate: m.candidate(), ExternalIDs: ids, Raw: raw}, nil
}

// Describe returns the description in a stored Fetch, of manga or anime,
// or in a walked show's snapshot (its chain).
func Describe(raw json.RawMessage) string {
	var d struct {
		Media *struct {
			Description string `json:"description"`
		} `json:"Media"`
		Chain *Chain `json:"anilist_chain"`
	}
	switch {
	case json.Unmarshal(raw, &d) != nil:
		return ""
	case d.Media != nil:
		return stripTags(d.Media.Description)
	case d.Chain != nil:
		return d.Chain.description()
	}
	return ""
}
