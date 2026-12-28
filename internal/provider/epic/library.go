package epic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/storesync"
)

const (
	maxPages = 500 // of the library, 100 records each
	maxItems = 50  // in one catalog request, as the launcher asks
	// maxOffers is the most the catalog lists at once. A namespace with more
	// goes without its offers.
	maxOffers = 1000
	maxBody   = 16 << 20
	// maxFailing is how many namespaces in a row may fail before the rest
	// aren't asked about.
	maxFailing = 3
)

// Games implements storesync.Account. Each game's ID is its catalog item's.
func (a *API) Games(ctx context.Context, secret string, renewed func(secret string) error) ([]storesync.Game, error) {
	s, err := a.renew(ctx, secret, renewed)
	if err != nil {
		return nil, err
	}
	owned, err := a.owned(ctx, s)
	if err != nil {
		return nil, err
	}
	items, err := a.items(ctx, s, owned)
	if err != nil {
		return nil, err
	}
	played, err := a.playtime(ctx, s)
	if err != nil {
		return nil, err
	}
	out := []storesync.Game{}
	namespaces := []string{} // out's, side by side
	// How many games each namespace may have: an item the catalog lacks may
	// be one, and an add-on's own game is there, in the library or not.
	sharing := map[string]int{}
	for _, o := range owned {
		it, ok := items[o.item]
		if ok && !it.game() {
			continue
		}
		sharing[o.namespace]++
		if !ok {
			continue
		}
		if it.addOn() {
			sharing[o.namespace]++
		}
		var seconds int64
		for _, app := range o.apps {
			seconds += played[app]
		}
		out = append(out, storesync.Game{ID: o.item, Name: it.name(), Minutes: seconds / 60, CoverURL: it.cover()})
		namespaces = append(namespaces, o.namespace)
	}
	if err := a.addOffers(ctx, s, out, namespaces, sharing); err != nil {
		return nil, err
	}
	return out, nil
}

// get asks for url as the signed-in account.
func (a *API) get(ctx context.Context, s session, req provider.Request, out any) error {
	req.Header = http.Header{"Authorization": {"bearer " + s.AccessToken}}
	req.MaxBytes = maxBody
	_, err := a.Client.JSON(ctx, req, out)
	return err
}

// ownedItem is a catalog item in the library, and the apps it comes as (one
// for each platform, when they differ).
type ownedItem struct {
	namespace, item string
	apps            []string
}

// owned lists the library, installed or not, without what its records
// already tell isn't a game.
func (a *API) owned(ctx context.Context, s session) ([]ownedItem, error) {
	var out []ownedItem
	at := map[string]int{}
	asked := map[string]bool{}
	appless := 0
	for cursor := ""; ; {
		if len(asked) == maxPages {
			return nil, fmt.Errorf("epic: the library goes on past %d pages", maxPages)
		}
		asked[cursor] = true
		q := url.Values{"includeMetadata": {"true"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var page struct {
			Metadata *struct {
				Next string `json:"nextCursor"`
			} `json:"responseMetadata"`
			Records []struct {
				Namespace string `json:"namespace"`
				Item      string `json:"catalogItemId"`
				App       string `json:"appName"`
				Sandbox   string `json:"sandboxType"`
			} `json:"records"`
		}
		if err := a.get(ctx, s, provider.Request{URL: a.LibraryBase + "/library/api/public/items?" + q.Encode()}, &page); err != nil {
			return nil, err
		}
		if page.Metadata == nil || page.Records == nil {
			return nil, errors.New("epic: a page of the library without its records")
		}
		for _, r := range page.Records {
			// "ue" is Unreal Engine's marketplace, a private sandbox a
			// playtest or a developer's build, and "1" a broken app.
			switch {
			case r.Namespace == "" || r.Item == "":
				return nil, errors.New("epic: a record of the library without its item")
			case r.Namespace == "ue" || r.App == "1" || r.Sandbox == "PRIVATE":
				continue
			case r.App == "": // nothing to launch
				appless++
				continue
			}
			i, ok := at[r.Item]
			if !ok {
				i = len(out)
				at[r.Item] = i
				out = append(out, ownedItem{namespace: r.Namespace, item: r.Item})
			}
			if !slices.Contains(out[i].apps, r.App) {
				out[i].apps = append(out[i].apps, r.App)
			}
		}
		if cursor = page.Metadata.Next; cursor == "" {
			if appless > len(out) {
				return nil, fmt.Errorf("epic: %d of the library's records have no app", appless)
			}
			return out, nil
		}
		if asked[cursor] {
			return nil, errors.New("epic: the library's pages repeat")
		}
	}
}

// item is a catalog item, what a library record stands for.
type item struct {
	Title      string `json:"title"`
	Categories []struct {
		Path string `json:"path"`
	} `json:"categories"`
	Images []struct {
		Type string `json:"type"`
		URL  string `json:"url"`
	} `json:"keyImages"`
	// The game an add-on is for.
	Main  *struct{}  `json:"mainGameItem"`
	Mains []struct{} `json:"mainGameItemList"`
}

func (it item) name() string { return strings.TrimSpace(it.Title) }

// cover is the item's portrait; "": none.
func (it item) cover() string {
	for _, kind := range []string{"DieselGameBoxTall", "OfferImageTall"} {
		for _, img := range it.Images {
			u, err := url.Parse(img.URL)
			if img.Type == kind && err == nil && u.Scheme == "https" && slices.Contains(CoverHosts, u.Host) {
				return img.URL
			}
		}
	}
	return ""
}

func (it item) in(paths ...string) bool {
	for _, c := range it.Categories {
		if slices.Contains(paths, c.Path) {
			return true
		}
	}
	return false
}

// notGame are names of what Epic files under games all the same.
var notGame = regexp.MustCompile(`(?i)(\b(demo|play ?test|public test|soundtrack|art ?book|(pre-game|level|map) editor|resource archiver)|beta|\(test branch\))$`)

func (it item) addOn() bool {
	return it.Main != nil || len(it.Mains) > 0 || it.in("addons")
}

// game reports whether the item is a game, those the EA app or Ubisoft
// Connect runs included. An add-on that launches on its own counts.
func (it item) game() bool {
	return it.name() != "" && it.in("games", "applications") &&
		!it.in("software", "digitalextras", "mods", "plugins", "plugins/engine", "engines", "editors") &&
		(!it.addOn() || it.in("addons/launchable")) &&
		!notGame.MatchString(it.name())
}

// items asks the catalog about each owned item. The odd one it no longer
// has, or has no name or categories for, is missing.
func (a *API) items(ctx context.Context, s session, owned []ownedItem) (map[string]item, error) {
	out := map[string]item{}
	for batch := range slices.Chunk(owned, maxItems) {
		q := url.Values{"country": {"US"}, "locale": {"en-US"}, "includeDLCDetails": {"false"}, "includeMainGameDetails": {"true"}}
		for _, o := range batch {
			q.Add("id", o.item)
		}
		var found map[string]item
		if err := a.get(ctx, s, provider.Request{URL: a.CatalogBase + "/catalog/api/shared/bulk/items?" + q.Encode()}, &found); err != nil {
			return nil, err
		}
		missing := 0
		for _, o := range batch {
			if it := found[o.item]; it.name() != "" && it.Categories != nil {
				out[o.item] = it
			} else {
				missing++
			}
		}
		if missing > 1+len(batch)/10 {
			return nil, fmt.Errorf("epic: the catalog lacks %d of %d items", missing, len(batch))
		}
	}
	missing := len(owned) - len(out)
	if missing > len(out) {
		return nil, fmt.Errorf("epic: the catalog has only %d of the library's %d items", len(out), len(owned))
	}
	if missing > 0 {
		a.Client.Log.Warn("Epic's catalog lacks some of a library", "missing", missing, "of", len(owned))
	}
	return out, nil
}

// playtime returns the seconds each app was played.
func (a *API) playtime(ctx context.Context, s session) (map[string]int64, error) {
	var rows []struct {
		App     string `json:"artifactId"`
		Seconds int64  `json:"totalTime"`
	}
	err := a.get(ctx, s, provider.Request{URL: a.LibraryBase + "/library/api/public/playtime/account/" + url.PathEscape(s.AccountID) + "/all"}, &rows)
	if err != nil && !errors.Is(err, provider.ErrNotFound) {
		return nil, err
	}
	out := map[string]int64{}
	for _, r := range rows {
		out[r.App] = max(r.Seconds, 0)
	}
	return out, nil
}

// offer is a game as the store sells it. IGDB knows Epic's games by their
// offers' IDs, which the library doesn't have.
type offer struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Type   string `json:"offerType"`
	Status string `json:"status"`
}

func (o offer) active() bool { return o.Status == "ACTIVE" }

// addOffers sets the games' IGDBUIDs. They only help the matching, so a
// game whose offers fail goes without, and is matched by name; the answers
// the catalog gave are cached.
func (a *API) addOffers(ctx context.Context, s session, games []storesync.Game, namespaces []string, sharing map[string]int) error {
	offers := map[string][]offer{}
	failing := 0
	for i, ns := range namespaces {
		if _, ok := offers[ns]; !ok {
			got, err := a.offers(ctx, s, ns)
			switch {
			case ctx.Err() != nil:
				return ctx.Err()
			case err == nil, errors.Is(err, provider.ErrNotFound), errors.Is(err, provider.ErrTooLarge), provider.Rejected(err):
				failing = 0
			default:
				a.Client.Log.Warn("Epic's offers failed, matching by name", "err", err)
				var status *provider.StatusError
				limited := errors.Is(err, provider.ErrRateLimited) || errors.As(err, &status) && status.Status == http.StatusTooManyRequests
				if failing++; failing == maxFailing || limited || errors.Is(err, provider.ErrUnavailable) {
					return nil
				}
			}
			offers[ns] = got
		}
		games[i].IGDBUIDs = uids(games[i].Name, sharing[ns] == 1, offers[ns])
	}
	return nil
}

// offers returns a namespace's base-game offers, from the cache if it can.
func (a *API) offers(ctx context.Context, s session, namespace string) ([]offer, error) {
	var out []offer
	err := a.get(ctx, s, provider.Request{
		URL:      fmt.Sprintf("%s/catalog/api/shared/namespace/%s/offers?start=0&count=%d", a.CatalogBase, url.PathEscape(namespace), maxOffers),
		CacheKey: "offers " + namespace,
		TTL:      offersTTL(namespace),
		Shrink:   baseGames,
		Forbids:  true,
	}, &out)
	return out, err
}

// offersTTL is 60 to 119 days, by namespace, so that a library read in one
// go isn't asked for again in one go.
func offersTTL(namespace string) time.Duration {
	h := fnv.New32a()
	_, _ = h.Write([]byte(namespace))
	return time.Duration(60+h.Sum32()%60) * 24 * time.Hour
}

// baseGames cuts a page of offers down to the games' own: none, if there
// are more offers than the page has.
func baseGames(body []byte) ([]byte, error) {
	var page struct {
		Elements []offer `json:"elements"`
		Paging   struct {
			Total int `json:"total"`
		} `json:"paging"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, err
	}
	if page.Elements == nil {
		return nil, errors.New("no list of offers")
	}
	out := []offer{}
	if page.Paging.Total <= len(page.Elements) {
		for _, o := range page.Elements {
			if o.Type == "BASE_GAME" && o.ID != "" {
				out = append(out, o)
			}
		}
	}
	return json.Marshal(out)
}

// uids are the offers that are the game: those with its name, on sale
// first, then its namespace's only one on sale, if the game is alone there.
func uids(name string, alone bool, offers []offer) []string {
	var active, out []string
	for _, o := range offers {
		if o.active() {
			active = append(active, o.ID)
		}
	}
	for _, onSale := range []bool{true, false} {
		for _, o := range offers {
			if o.active() == onSale && plain(o.Title) == plain(name) && !slices.Contains(out, o.ID) {
				out = append(out, o.ID)
			}
		}
	}
	if alone && len(active) == 1 && !slices.Contains(out, active[0]) {
		out = append(out, active[0])
	}
	return out
}

var marks = strings.NewReplacer("™", "", "®", "", "©", "", "’", "'")

func plain(title string) string {
	return strings.Join(strings.Fields(strings.ToLower(marks.Replace(title))), " ")
}
