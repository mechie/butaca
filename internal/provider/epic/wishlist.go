package epic

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/storesync"
)

const wishesQuery = `query { Wishlist { wishlistItems { elements { offerId created
	offer(locale: "en-US") { title offerType releaseDate pcReleaseDate effectiveDate prePurchase keyImages { type url } } } } } }`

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

// extras are the offers that aren't games.
var extras = []string{"ADD_ON", "DLC", "CONSUMABLE", "DEMO"}

// Wishes implements storesync.Wisher: the store's own list, which takes the
// launcher's token as the cookie its site keeps.
func (a *API) Wishes(ctx context.Context, secret string, renewed func(secret string) error) ([]storesync.Wish, error) {
	s, err := a.renew(ctx, secret, renewed)
	if err != nil {
		return nil, err
	}
	var data struct {
		Wishlist *struct {
			Items *struct {
				Elements []wish `json:"elements"`
			} `json:"wishlistItems"`
		} `json:"Wishlist"`
	}
	cookie := http.Header{"Cookie": {(&http.Cookie{Name: "EPIC_EG1", Value: s.AccessToken}).String()}}
	if _, err := provider.GraphQL(ctx, a.Client, a.StoreBase+"/graphql", cookie, wishesQuery, nil, 0, &data); err != nil {
		return nil, err
	}
	if data.Wishlist == nil || data.Wishlist.Items == nil || data.Wishlist.Items.Elements == nil {
		return nil, errors.New("epic: the answer holds no wishlist")
	}
	list := data.Wishlist.Items.Elements
	out := []storesync.Wish{}
	gone := 0
	for _, w := range list {
		switch {
		case w.Offer == "":
			return nil, errors.New("epic: a wish without its offer")
		case w.Sold == nil || w.Sold.name() == "":
			gone++
		case !slices.Contains(extras, w.Sold.Type):
			out = append(out, w.wish(a.Client.Now()))
		}
	}
	if gone > 0 && gone == len(list) {
		return nil, errors.New("epic: none of the wishlist's games have a name")
	}
	return out, nil
}

// undated is the first year that stands for no date.
const undated = 2090

func (w wish) wish(now time.Time) storesync.Wish {
	o := w.Sold
	out := storesync.Wish{ID: w.Offer, Name: strings.TrimSpace(o.Title), Added: w.Created, IGDBUIDs: []string{w.Offer}, CoverURL: o.cover()}
	release := cmp.Or(o.PCRelease, o.Release, o.Effective)
	out.Coming = o.PrePurchase != nil && *o.PrePurchase || release != nil && release.After(now)
	if release != nil && release.Year() < undated {
		out.Release = *release
	}
	return out
}
