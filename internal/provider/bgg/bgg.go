// Package bgg searches BoardGameGeek's XML API2 for board games.
//
// Response shapes and terms: docs/research/providers.md.
//
// Limits: no published number; Butaca makes one request every 5 s, one
// in flight. A search is two requests: /search (names, years, no images)
// and one batched /thing for its first maxHits hits (covers, designers,
// descriptions); a search with no hits is one. A fetch is one /thing.
// 202 (queued) is retried like 429/503. Every request carries the app
// token as a bearer header, which stays out of cache keys.
package bgg

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/provider"
)

var Limits = provider.Limits{Interval: 5 * time.Second, MaxInFlight: 1}

const (
	searchTTL = 7 * 24 * time.Hour
	fetchTTL  = 30 * 24 * time.Hour
	// maxHits is how many search hits get details (and are returned):
	// /thing takes at most 20 IDs.
	maxHits = 10
)

// Source is the BoardGameGeek client.
type Source struct {
	Client *provider.Client
	Token  string
	Base   string
}

// New returns a BoardGameGeek source. It makes c retry 202 responses.
func New(c *provider.Client, token string) *Source {
	c.RetryAccepted = true
	return &Source{Client: c, Token: token, Base: "https://boardgamegeek.com/xmlapi2"}
}

func (s *Source) ID() string              { return "bgg" }
func (s *Source) Types() []string         { return []string{"board_game"} }
func (s *Source) Status() provider.Status { return s.Client.Status() }

// attr is an element whose content is its value attribute
// (<yearpublished value="2019"/>).
type attr string

func (a *attr) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	for _, at := range start.Attr {
		if at.Name.Local == "value" {
			*a = attr(at.Value)
		}
	}
	return d.Skip()
}

type name struct {
	Type  string `xml:"type,attr" json:"type"` // primary or alternate
	Value string `xml:"value,attr" json:"value"`
}

type link struct {
	Type  string `xml:"type,attr" json:"type"` // boardgamedesigner, boardgamepublisher, …
	ID    int64  `xml:"id,attr" json:"id"`
	Value string `xml:"value,attr" json:"value"`
}

// item is a search hit or a thing; it's also the snapshot kept in
// works.metadata (as JSON: the column holds JSON).
type item struct {
	Type          string `xml:"type,attr" json:"type"`
	ID            int64  `xml:"id,attr" json:"id"`
	Names         []name `xml:"name" json:"names"`
	YearPublished attr   `xml:"yearpublished" json:"yearpublished,omitempty"`
	Image         string `xml:"image" json:"image,omitempty"`
	Thumbnail     string `xml:"thumbnail" json:"thumbnail,omitempty"`
	Description   string `xml:"description" json:"description,omitempty"`
	MinPlayers    attr   `xml:"minplayers" json:"minplayers,omitempty"`
	MaxPlayers    attr   `xml:"maxplayers" json:"maxplayers,omitempty"`
	PlayingTime   attr   `xml:"playingtime" json:"playingtime,omitempty"`
	MinAge        attr   `xml:"minage" json:"minage,omitempty"`
	Links         []link `xml:"link" json:"links,omitempty"`
}

// document is a response: <items> normally, <error> or <errors> when
// the API refuses a request.
type document struct {
	XMLName xml.Name
	Items   []item `xml:"item"`
	Message string `xml:"message"`
	Errors  []struct {
		Message string `xml:"message"`
	} `xml:"error"`
}

func parse(body []byte) (document, error) {
	var doc document
	if err := xml.Unmarshal(body, &doc); err != nil {
		return doc, fmt.Errorf("bgg: %w", err)
	}
	switch doc.XMLName.Local {
	case "items":
		return doc, nil
	case "error", "errors":
		msg := strings.TrimSpace(doc.Message)
		if len(doc.Errors) > 0 {
			msg = strings.TrimSpace(doc.Errors[0].Message)
		}
		return doc, fmt.Errorf("bgg: %s", msg)
	}
	return doc, fmt.Errorf("bgg: unexpected <%s> response", doc.XMLName.Local)
}

func (s *Source) get(ctx context.Context, path string, q url.Values, ttl time.Duration) (document, error) {
	key := path + "?" + q.Encode()
	body, err := s.Client.Do(ctx, provider.Request{
		URL:      s.Base + key,
		Header:   http.Header{"Authorization": {"Bearer " + s.Token}},
		CacheKey: key,
		TTL:      ttl,
		Check: func(b []byte) error {
			_, err := parse(b)
			return err
		},
	})
	if err != nil {
		return document{}, err
	}
	return parse(body)
}

// boardGame: the thing types that are board games.
func boardGame(typ string) bool { return typ == "boardgame" || typ == "boardgameexpansion" }

// title is the primary name, else the first.
func (it item) title() string {
	for _, n := range it.Names {
		if n.Type == "primary" {
			return n.Value
		}
	}
	if len(it.Names) > 0 {
		return it.Names[0].Value
	}
	return ""
}

func (it item) candidate() provider.Candidate {
	c := provider.Candidate{
		Source: "bgg", ID: strconv.FormatInt(it.ID, 10), Type: "board_game", Title: it.title(),
		ReleaseDate: provider.Date(string(it.YearPublished)),
		// The description is HTML-escaped inside the XML (&amp;mdash;).
		Overview: strings.TrimSpace(html.UnescapeString(it.Description)),
	}
	img := strings.TrimSpace(it.Image)
	if strings.HasPrefix(img, "//") {
		img = "https:" + img
	}
	if strings.HasPrefix(img, "https://") {
		c.CoverURL = img
	}
	var designers []string
	for _, l := range it.Links {
		if l.Type == "boardgamedesigner" && l.Value != "" && l.Value != "(Uncredited)" {
			designers = append(designers, l.Value)
		}
	}
	c.Hint = strings.Join(designers, ", ")
	return c
}

// rank puts the hits whose name is the query first, then those starting
// with it: BGG returns hits in no useful order, and only maxHits get
// details.
func rank(hits []item, query string) {
	q := strings.ToLower(strings.TrimSpace(query))
	order := func(it item) int {
		best := 2
		for _, n := range it.Names {
			switch v := strings.ToLower(strings.TrimSpace(n.Value)); {
			case v == q:
				return 0
			case strings.HasPrefix(v, q):
				best = 1
			}
		}
		return best
	}
	slices.SortStableFunc(hits, func(a, b item) int { return order(a) - order(b) })
}

// Search finds board games and expansions.
func (s *Source) Search(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	if typ != "board_game" {
		return nil, fmt.Errorf("bgg: can't search %s", typ)
	}
	doc, err := s.get(ctx, "/search", url.Values{"query": {query}, "type": {"boardgame"}}, searchTTL)
	if err != nil {
		return nil, err
	}
	var hits []item
	seen := map[int64]bool{}
	for _, it := range doc.Items {
		if boardGame(it.Type) && it.ID > 0 && !seen[it.ID] {
			seen[it.ID] = true
			hits = append(hits, it)
		}
	}
	if len(hits) == 0 {
		return nil, nil
	}
	rank(hits, query)
	if len(hits) > maxHits {
		hits = hits[:maxHits]
	}
	ids := make([]string, len(hits))
	for i, h := range hits {
		ids[i] = strconv.FormatInt(h.ID, 10)
	}
	things, err := s.get(ctx, "/thing", url.Values{"id": {strings.Join(ids, ",")}, "stats": {"0"}}, searchTTL)
	if err != nil {
		return nil, err
	}
	byID := map[int64]item{}
	for _, it := range things.Items {
		byID[it.ID] = it
	}
	out := make([]provider.Candidate, 0, len(hits))
	for _, h := range hits {
		c := h.candidate()
		if it, ok := byID[h.ID]; ok {
			c = it.candidate()
			// A hit found by another name keeps it, for matching.
			if n := h.title(); n != "" && n != c.Title {
				c.OriginalTitle = n
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// Fetch returns one board game.
func (s *Source) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if typ != "board_game" || err != nil || n <= 0 {
		return nil, fmt.Errorf("bgg: bad %s id %q", typ, id)
	}
	doc, err := s.get(ctx, "/thing", url.Values{"id": {strconv.FormatInt(n, 10)}, "stats": {"0"}}, fetchTTL)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(doc.Items, func(it item) bool { return it.ID == n && boardGame(it.Type) })
	if i < 0 {
		return nil, provider.ErrNotFound
	}
	it := doc.Items[i]
	raw, err := json.Marshal(it)
	if err != nil {
		return nil, fmt.Errorf("bgg: %w", err)
	}
	return &provider.Work{Candidate: it.candidate(), ExternalIDs: map[string]any{"bgg": it.ID}, Raw: raw}, nil
}

// Describe returns the description in a stored Fetch (the item, as
// JSON), unescaped as a search's is.
func (s *Source) Describe(raw json.RawMessage) string {
	var d struct {
		Description string `json:"description"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return ""
	}
	return strings.TrimSpace(html.UnescapeString(d.Description))
}
