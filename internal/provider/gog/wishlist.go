package gog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/storesync"
)

// maxWishBytes bounds a page of the wishlist: the web page is some 450 KB
// before its games, 3 KB each.
const maxWishBytes = 4 << 20

// wishPages bounds a wishlist, 100 games a page, at 10,000.
const wishPages = 100

type wishPage struct {
	Page     int    `json:"page"`
	Pages    *int   `json:"totalPages"`
	Total    *int   `json:"totalProducts"`
	Products []wish `json:"products"`
	User     struct {
		ID string `json:"id"`
	} `json:"userInfo"` // on the web page alone
}

type wish struct {
	ID      json.Number `json:"id"`
	Title   string      `json:"title"`
	Image   string      `json:"image"`
	Release *int64      `json:"releaseDate"` // 1970, for none
	Coming  bool        `json:"isComingSoon"`
	Unsold  bool        `json:"isTBA"` // so are those to come, dated or not, and one taken off sale
	Film    bool        `json:"isMovie"`
}

// Wishes returns the account's wishlist, which GOG shows by the profile's
// privacy, not the library's. The first page is in the wishlist's web page,
// which alone says the account's ID, and the others are asked for by that.
func (a *API) Wishes(ctx context.Context, secret string, _ func(string) error) ([]storesync.Wish, error) {
	name, ok := ParseName(secret)
	if !ok {
		return nil, storesync.ErrSignedOut
	}
	first, err := a.firstWishes(ctx, name)
	if err != nil {
		return nil, err
	}
	pages, total := *first.Pages, *first.Total
	if pages > wishPages {
		return nil, fmt.Errorf("gog: a wishlist of %d pages", pages)
	}
	if pages > 1 && !productID.MatchString(first.User.ID) {
		return nil, errors.New("gog: the wishlist doesn't say whose it is")
	}
	var out []storesync.Wish
	seen := map[string]bool{}
	for n, p := 1, first; ; {
		for _, w := range p.Products {
			id := w.ID.String()
			if !productID.MatchString(id) {
				return nil, errors.New("gog: a wish without a product ID")
			}
			if seen[id] {
				return nil, errWishes
			}
			seen[id] = true
			if !w.Film {
				out = append(out, w.wish(id))
			}
		}
		if n >= pages {
			break
		}
		if len(p.Products) == 0 {
			return nil, fmt.Errorf("gog: wishlist page %d of %d is empty", n, pages)
		}
		n++
		if p, err = a.moreWishes(ctx, first.User.ID, n); err != nil {
			return nil, fmt.Errorf("gog: wishlist page %d of %d: %w", n, pages, err)
		}
		if *p.Pages != pages || *p.Total != total {
			return nil, errWishes
		}
	}
	if len(seen) == 0 && total > 0 {
		return nil, fmt.Errorf("gog: none of the wishlist's %d games were listed", total)
	}
	return out, nil
}

// errWishes: the pages read don't add up to one wishlist.
var errWishes = errors.New("gog: the wishlist changed while it was read")

var wishData = []byte("var gogData = ")

func (a *API) firstWishes(ctx context.Context, name string) (wishPage, error) {
	page, err := a.Client.Do(ctx, provider.Request{
		URL:      a.Base + "/u/" + url.PathEscape(name) + "/wishlist",
		Header:   http.Header{"Accept": {"text/html"}},
		MaxBytes: maxWishBytes,
	})
	if errors.Is(err, provider.ErrNotFound) {
		return wishPage{}, storesync.ErrPrivate // or there's no such name, which the library says
	}
	if err != nil {
		return wishPage{}, err
	}
	_, data, ok := bytes.Cut(page, wishData)
	if !ok {
		return wishPage{}, errors.New("gog: the wishlist's page holds no data")
	}
	var p wishPage
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&p); err != nil {
		// Without err, which can quote the page.
		return wishPage{}, errors.New("gog: the wishlist's page has another shape")
	}
	return p, p.check(1)
}

func (a *API) moreWishes(ctx context.Context, account string, n int) (wishPage, error) {
	var p wishPage
	_, err := a.Client.JSON(ctx, provider.Request{
		URL:      fmt.Sprintf("%s/public_wishlist/%s/search?hiddenFlag=0&page=%d&sortBy=date_added", a.Base, account, n),
		MaxBytes: maxWishBytes,
	}, &p)
	if err != nil {
		return wishPage{}, err
	}
	return p, p.check(n)
}

func (p wishPage) check(n int) error {
	switch {
	case p.Products == nil:
		return errors.New("gog: the answer holds no wishlist")
	case p.Pages == nil || p.Total == nil:
		return errors.New("gog: the answer doesn't say how long the wishlist is")
	case p.Page != n:
		return fmt.Errorf("gog: asked for page %d of the wishlist, got %d", n, p.Page)
	}
	return nil
}

// ahead is how far GOG's clock is from UTC, at most: a release's time is
// midnight there, or shortly after.
const ahead = 3 * time.Hour

func (w wish) wish(id string) storesync.Wish {
	out := storesync.Wish{ID: id, Name: strings.TrimSpace(w.Title), Coming: w.Coming || w.Unsold, IGDBUIDs: []string{id}, CoverURL: coverURL(w.Image)}
	if w.Release != nil && *w.Release > 0 {
		out.Release = time.Unix(*w.Release, 0).UTC().Add(ahead)
	}
	return out
}
