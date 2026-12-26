package steam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
)

// ErrNoWishlist means Steam listed nothing: the wishlist is empty, or
// hidden, which look the same.
var ErrNoWishlist = errors.New("steam: no wishlist (is it public?)")

// Wish is a game on a wishlist.
type Wish struct {
	AppID int64
	Added time.Time // zero: Steam doesn't say
}

// Wishlist returns the games on an account's public wishlist, without
// their names. It needs no key. Undocumented by Valve
// (docs/research/providers.md).
func (a *API) Wishlist(ctx context.Context, steamID string) ([]Wish, error) {
	if !validID(steamID) {
		return nil, errors.New("steam: not a SteamID64")
	}
	var resp struct {
		Response struct {
			Items []struct {
				AppID int64 `json:"appid"`
				Added int64 `json:"date_added"`
			} `json:"items"`
		} `json:"response"`
	}
	if _, err := a.Client.JSON(ctx, provider.Request{URL: a.Base + "/IWishlistService/GetWishlist/v1/?" + url.Values{"steamid": {steamID}}.Encode()}, &resp); err != nil {
		return nil, err
	}
	var out []Wish
	for _, it := range resp.Response.Items {
		if it.AppID <= 0 {
			continue
		}
		w := Wish{AppID: it.AppID}
		if at := time.Unix(it.Added, 0).UTC(); !at.Before(launched) {
			w.Added = at
		}
		out = append(out, w)
	}
	if len(out) == 0 {
		return nil, ErrNoWishlist
	}
	return out, nil
}

// MaxStoreApps is how many games one StoreItems call may ask about.
const MaxStoreApps = 100

// StoreItem is a game as Steam's store has it.
type StoreItem struct {
	AppID   int64
	Name    string
	Release fuzzy.Date // as precise as it's announced; "": not said
	Quarter int        // of Release's year, when that's as much as is said; else 0
	Coming  bool       // not out yet
	Cover   string     // the URL of its library cover, 600 by 900; "": none
}

// CoverHost serves the store's pictures.
const CoverHost = "shared.akamai.steamstatic.com"

// StoreItems returns the names, release dates and covers of up to MaxStoreApps
// games; those the store won't show are missing. It needs no key.
// Undocumented by Valve (docs/research/providers.md).
func (a *API) StoreItems(ctx context.Context, apps []int64) ([]StoreItem, error) {
	if len(apps) == 0 || len(apps) > MaxStoreApps {
		return nil, fmt.Errorf("steam: store items of %d games", len(apps))
	}
	type id struct {
		AppID int64 `json:"appid"`
	}
	ids := make([]id, len(apps))
	for i, app := range apps {
		ids[i].AppID = app
	}
	input, err := json.Marshal(map[string]any{
		"ids":          ids,
		"context":      map[string]string{"language": "english", "country_code": "US"},
		"data_request": map[string]bool{"include_release": true, "include_assets": true},
	})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Response struct {
			Items []struct {
				AppID   int64  `json:"appid"`
				Name    string `json:"name"`
				Release struct {
					At      int64  `json:"steam_release_date"`
					Coming  bool   `json:"is_coming_soon"`
					Display string `json:"coming_soon_display"`
				} `json:"release"`
				Assets struct {
					Format string `json:"asset_url_format"`
					Cover  string `json:"library_capsule_2x"`
				} `json:"assets"`
			} `json:"store_items"`
		} `json:"response"`
	}
	if _, err := a.Client.JSON(ctx, provider.Request{URL: a.Base + "/IStoreBrowseService/GetItems/v1/?" + url.Values{"input_json": {string(input)}}.Encode()}, &resp); err != nil {
		return nil, err
	}
	var out []StoreItem
	for _, x := range resp.Response.Items {
		name := strings.TrimSpace(x.Name)
		if x.AppID <= 0 || name == "" {
			continue
		}
		it := StoreItem{AppID: x.AppID, Name: name, Coming: x.Release.Coming}
		if path, ok := strings.CutSuffix(strings.Split(x.Assets.Format, "?")[0], "${FILENAME}"); ok && x.Assets.Cover != "" {
			it.Cover = "https://" + CoverHost + "/store_item_assets/" + path + x.Assets.Cover
		}
		if at := time.Unix(x.Release.At, 0).UTC(); x.Release.At > 0 {
			it.Release, it.Quarter = released(at, x.Release.Coming, x.Release.Display)
		}
		out = append(out, it)
	}
	return out, nil
}

// released is a release date as precise as Steam announces it: at is
// always a moment, whatever is known.
func released(at time.Time, coming bool, display string) (fuzzy.Date, int) {
	if !coming {
		return provider.Date(at.Format(time.DateOnly)), 0
	}
	switch display {
	case "date_full":
		return provider.Date(at.Format(time.DateOnly)), 0
	case "date_month":
		return provider.Date(at.Format("2006-01")), 0
	case "date_quarter":
		return provider.Date(at.Format("2006")), (int(at.Month()) + 2) / 3
	case "date_year":
		return provider.Date(at.Format("2006")), 0
	}
	return "", 0
}
