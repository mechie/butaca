package epic

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/storesync"
)

// A wishlist is read in pages, 10,000 games at most: asked for a long one
// whole, Epic often times out.
const (
	wishesPage   = 100
	maxWishPages = 100
)

const wishesQuery = `query wishes($start: Int!, $count: Int!) { Wishlist { wishlistItems(start: $start, count: $count) { elements { offerId created
	offer(locale: "en-US") { title offerType releaseDate pcReleaseDate effectiveDate prePurchase categories { path } keyImages { type url } } } } } }`

type wish struct {
	Offer   string    `json:"offerId"`
	Created time.Time `json:"created"`
	Sold    *struct { // null for one no longer there
		item
		Type        string     `json:"offerType"`
		Release     *time.Time `json:"releaseDate"`
		PCRelease   *time.Time `json:"pcReleaseDate"`
		Effective   *time.Time `json:"effectiveDate"` // on sale since, or from
		PrePurchase *bool      `json:"prePurchase"`
	} `json:"offer"`
}

// extras are the offers that aren't games, as are those filed under
// add-ons: a bundle can be of either.
var extras = []string{"ADD_ON", "DLC", "CONSUMABLE", "DEMO"}

// Wishes implements storesync.Wisher: the store's own list, which takes the
// launcher's token as the cookie its site keeps.
func (a *API) Wishes(ctx context.Context, secret string, renewed func(secret string) error) ([]storesync.Wish, error) {
	s, err := a.renew(ctx, secret, renewed)
	if err != nil {
		return nil, err
	}
	var list []wish
	seen := map[string]bool{}
	for n := 0; ; n++ {
		// From the last game read, still there unless the list moved.
		page, err := a.wishes(ctx, s, max(len(list)-1, 0))
		if err != nil {
			return nil, err
		}
		if n > 0 {
			if len(page) == 0 || page[0].Offer != list[len(list)-1].Offer {
				return nil, errWishes
			}
			page = page[1:]
		}
		if len(page) == 0 {
			break
		}
		if n == maxWishPages {
			return nil, fmt.Errorf("epic: the wishlist goes on past %d pages", maxWishPages)
		}
		for _, w := range page {
			if seen[w.Offer] {
				return nil, errWishes
			}
			seen[w.Offer] = true
		}
		list = append(list, page...)
	}
	out := []storesync.Wish{}
	gone := 0
	for _, w := range list {
		switch {
		case w.Offer == "":
			return nil, errors.New("epic: a wish without its offer")
		case w.Sold == nil || w.Sold.name() == "":
			gone++
		case !slices.Contains(extras, w.Sold.Type) && !w.Sold.in("addons"):
			out = append(out, w.wish(a.Client.Now()))
		}
	}
	if gone > 1 && gone == len(list) {
		return nil, errors.New("epic: none of the wishlist's games have a name")
	}
	return out, nil
}

var errWishes = errors.New("epic: the wishlist changed while it was read")

// wishes returns the page of the wishlist from a game on: none, past its end.
func (a *API) wishes(ctx context.Context, s session, start int) ([]wish, error) {
	var data struct {
		Wishlist *struct {
			Items *struct {
				Elements []wish `json:"elements"`
			} `json:"wishlistItems"`
		} `json:"Wishlist"`
	}
	cookie := http.Header{"Cookie": {(&http.Cookie{Name: "EPIC_EG1", Value: s.AccessToken}).String()}} // #nosec G124 -- sent to Epic, not set in a browser
	ask := func() error {
		_, err := provider.GraphQL(ctx, a.Client, a.StoreBase+"/graphql", cookie, wishesQuery, map[string]any{"start": start, "count": wishesPage}, 0, &data)
		return err
	}
	err := ask()
	if err != nil && strings.Contains(err.Error(), "Timed out") { // the store's own service did, in an HTTP 200
		err = ask()
	}
	if err != nil {
		return nil, err
	}
	if data.Wishlist == nil || data.Wishlist.Items == nil || data.Wishlist.Items.Elements == nil {
		return nil, errors.New("epic: the answer holds no wishlist")
	}
	return data.Wishlist.Items.Elements, nil
}

// undated is the first year that stands for no date.
const undated = 2090

func (w wish) wish(now time.Time) storesync.Wish {
	o := w.Sold
	out := storesync.Wish{ID: w.Offer, Name: strings.TrimSpace(o.Title), Added: w.Created, IGDBUIDs: []string{w.Offer}, CoverURL: o.cover()}
	release := cmp.Or(o.PCRelease, o.Release, o.Effective)
	unsold := o.Effective != nil && o.Effective.After(now)
	if unsold && !release.After(now) { // out elsewhere first
		release = o.Effective
	}
	out.Coming = unsold || release != nil && release.After(now)
	if release == nil {
		out.Coming = o.PrePurchase != nil && *o.PrePurchase
	}
	// Sold from no known day, the last of a month stands for that month, its
	// quarter or its year.
	vague := unsold && o.Effective.Year() >= undated && release.UTC().AddDate(0, 0, 1).Day() == 1
	if release != nil && release.Year() < undated && !vague {
		out.Release = *release
	}
	return out
}
