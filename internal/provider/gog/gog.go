// Package gog reads the games a GOG account owns, with their playtime, from
// its public profile: the list behind gog.com/u/<name>/games; and its
// wishlist (wishlist.go). There is no
// sign-in, so the "secret" of these credentials is only the user's name.
//
// The list is undocumented (docs/research/providers.md). The profile's games
// must be visible to everyone; GOG shows them to friends alone unless told
// otherwise.
package gog

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/storesync"
)

// Limits is Butaca's budget for gog.com: it publishes none, and a library is
// a page per 50 games.
var Limits = provider.Limits{Interval: 2 * time.Second, MaxInFlight: 1}

// CoverHost is where covers come from.
const CoverHost = "images.gog-statics.com"

const (
	// maxPages bounds a library at 10,000 games.
	maxPages     = 200
	maxPageBytes = 1 << 20
)

type API struct {
	Client *provider.Client
	Base   string
}

var (
	_ storesync.Typed  = (*API)(nil)
	_ storesync.Wisher = (*API)(nil)
)

// New returns a client for GOG's public profiles.
func New(c *provider.Client) *API {
	c.HTTP.Transport = noBlockPage{cmp.Or(c.HTTP.Transport, http.DefaultTransport)}
	return &API{Client: c, Base: "https://www.gog.com"}
}

// Service is GOG's key in store.Services.
func (a *API) Service() string { return "gog" }

// Connect takes a GOG user name or the address of a profile. One whose
// games are private connects too: GOG knows the name, and syncs say what's
// wrong until its owner opens them.
func (a *API) Connect(ctx context.Context, input string) (storesync.Credentials, error) {
	name, ok := ParseName(input)
	if !ok {
		return storesync.Credentials{}, storesync.ErrInput
	}
	if _, err := a.page(ctx, name, 1); err != nil && !errors.Is(err, storesync.ErrPrivate) {
		if errors.Is(err, provider.ErrNotFound) {
			err = fmt.Errorf("%w: GOG has no such profile", storesync.ErrInput)
		}
		return storesync.Credentials{}, err
	}
	return storesync.Credentials{Name: name, Secret: name}, nil
}

// errChanged: the pages read don't add up to one list.
var errChanged = errors.New("gog: the list of games changed while it was read")

// Games returns every game the account owns. The secret never changes, so
// renewed isn't called.
func (a *API) Games(ctx context.Context, secret string, _ func(string) error) ([]storesync.Game, error) {
	name, ok := ParseName(secret)
	if !ok {
		return nil, storesync.ErrSignedOut
	}
	first, err := a.page(ctx, name, 1)
	if errors.Is(err, provider.ErrNotFound) {
		return nil, fmt.Errorf("%w: GOG no longer has this profile", storesync.ErrSignedOut)
	}
	if err != nil {
		return nil, err
	}
	if *first.Pages > maxPages {
		return nil, fmt.Errorf("gog: a library of %d pages", *first.Pages)
	}
	var out []storesync.Game
	pageOf := map[string]int{}
	for n, p := 1, first; ; {
		for _, it := range p.Embedded.Items {
			g, ok, err := it.game()
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			switch pageOf[g.ID] {
			case 0:
				pageOf[g.ID] = n
				if !extra.MatchString(g.Name) {
					out = append(out, g)
				}
			case n:
			default:
				// A game seen on an earlier page means the list moved, and
				// another may have slipped between the two.
				return nil, errChanged
			}
		}
		if n >= *first.Pages {
			break
		}
		if len(p.Embedded.Items) == 0 {
			return nil, fmt.Errorf("gog: page %d of %d is empty", n, *first.Pages)
		}
		n++
		if p, err = a.page(ctx, name, n); err != nil {
			return nil, fmt.Errorf("gog: page %d of %d: %w", n, *first.Pages, err)
		}
		if *p.Pages != *first.Pages || *p.Total != *first.Total {
			return nil, errChanged
		}
	}
	if len(pageOf) == 0 && *first.Total > 0 {
		return nil, fmt.Errorf("gog: none of the account's %d games were listed", *first.Total)
	}
	return out, nil
}

type page struct {
	Page     int  `json:"page"`
	Pages    *int `json:"pages"`
	Total    *int `json:"total"` // more than are listed: it counts what GOG can't show
	Embedded struct {
		Items []item `json:"items"`
	} `json:"_embedded"`
}

type item struct {
	Game *struct { // null for some games GOG no longer sells
		ID    json.RawMessage `json:"id"`
		Title string          `json:"title"`
		Image string          `json:"image"` // a wide one, at its full size
	} `json:"game"`
	// Stats are keyed by the account's Galaxy ID; [] for a game never played.
	Stats json.RawMessage `json:"stats"`
}

type stats struct {
	Playtime    int64  `json:"playtime"` // minutes
	LastSession string `json:"lastSession"`
}

// page reads one page of the account's games, the first being 1.
func (a *API) page(ctx context.Context, name string, n int) (page, error) {
	var p page
	_, err := a.Client.JSON(ctx, provider.Request{
		URL:      fmt.Sprintf("%s/u/%s/games/stats?page=%d", a.Base, url.PathEscape(name), n),
		Header:   http.Header{"Accept": {"application/hal+json, application/json"}},
		MaxBytes: maxPageBytes,
		Forbids:  true,
	}, &p)
	switch {
	case provider.Forbidden(err):
		return page{}, storesync.ErrPrivate
	case err != nil:
		return page{}, err
	case p.Embedded.Items == nil:
		return page{}, errors.New("gog: the answer holds no list of games")
	case p.Pages == nil || p.Total == nil || *p.Pages < 1 && (*p.Total > 0 || len(p.Embedded.Items) > 0):
		return page{}, errors.New("gog: the answer doesn't say how long the list is")
	case p.Page != n:
		// Past the end, GOG may answer with the last page again.
		return page{}, fmt.Errorf("gog: asked for page %d, got %d", n, p.Page)
	}
	return p, nil
}

var (
	productID = regexp.MustCompile(`^[0-9]{1,19}$`)
	// extra is what GOG lists as if it were a game: goodies to download.
	extra = regexp.MustCompile(`(?i)\bgoodies( (collection|pack))?$|[-–—:]\s*((digital|official|original)\s+)*(soundtrack|ost|art ?book|wallpapers?)$`)
)

// launched is when GOG opened; an earlier session is a placeholder.
var launched = time.Date(2008, time.September, 1, 0, 0, 0, 0, time.UTC)

// game is the item as a game; false if GOG doesn't say which it is.
func (it item) game() (storesync.Game, bool, error) {
	if it.Game == nil {
		return storesync.Game{}, false, nil
	}
	id := strings.Trim(string(it.Game.ID), `"`)
	if !productID.MatchString(id) {
		return storesync.Game{}, false, errors.New("gog: a game without a product ID")
	}
	g := storesync.Game{ID: id, Name: strings.TrimSpace(it.Game.Title), IGDBUIDs: []string{id}, CoverURL: coverURL(it.Game.Image)}
	if g.Name == "" {
		g.Name = "GOG Product " + id // as GOG itself calls one it has no title for
	}
	if !bytes.HasPrefix(it.Stats, []byte("{")) {
		return g, true, nil
	}
	var byAccount map[string]stats
	if err := json.Unmarshal(it.Stats, &byAccount); err != nil {
		// Without err, which can quote the account's ID.
		return storesync.Game{}, false, fmt.Errorf("gog: playtime of product %s has another shape", id)
	}
	for _, s := range byAccount {
		g.Minutes = max(g.Minutes, s.Playtime)
		// One that doesn't read as a time is a placeholder too.
		if at, err := time.Parse(time.RFC3339, s.LastSession); err == nil && at.After(launched) && at.After(g.LastPlayed) {
			g.LastPlayed = at.UTC()
		}
	}
	return g, true, nil
}

var imageRE = regexp.MustCompile(`^(?:https?:)?//images(?:-\d+)?\.gog-statics\.com/([0-9a-f]{64})(?:[._]|$)`)

// coverURL is the upright cut of a game's image that GOG Galaxy shows,
// 342×482; "" for an address that isn't a game's image.
func coverURL(image string) string {
	m := imageRE.FindStringSubmatch(image)
	if m == nil {
		return ""
	}
	return "https://" + CoverHost + "/" + m[1] + "_glx_vertical_cover.jpg"
}

var (
	nameRE = regexp.MustCompile(`^[\p{L}\p{N}._-]{1,100}$`)
	// profileRE is a profile's address, any page of it, in any language.
	profileRE = regexp.MustCompile(`(?i)^(?:https?://)?(?:www\.|embed\.)?gog\.com/(?:[a-z]{2}(?:-[a-z]{2,4})?/)?u/([^/?#]+)`)
)

// ParseName reads a GOG user name, as typed or inside a profile's address.
func ParseName(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if m := profileRE.FindStringSubmatch(s); m != nil {
		name, err := url.PathUnescape(m[1])
		if err != nil {
			return "", false
		}
		s = name
	}
	s = strings.TrimPrefix(s, "@")
	// Dots alone would climb the URL's path.
	if !nameRE.MatchString(s) || strings.Trim(s, ".") == "" {
		return "", false
	}
	return s, true
}

// noBlockPage refuses a 403 that's a web page: that's the site turning the
// server away, and says nothing about a profile. GOG's own answers aren't
// pages.
type noBlockPage struct{ http.RoundTripper }

func (t noBlockPage) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(r)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		return resp, err
	}
	if kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); kind == "text/html" {
		_ = resp.Body.Close()
		return nil, provider.ErrRefused
	}
	return resp, nil
}
