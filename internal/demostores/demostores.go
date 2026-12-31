// Package demostores is the demo library's accounts at game stores: what
// each has (internal/demo seeds it), and connectors that answer with it
// where the real ones would call the store.
package demostores

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/mechie/butaca/internal/storesync"
)

// Secret stands where an account's credentials would be, whatever was
// typed: nothing a visitor types is kept.
const Secret = "demo"

// Store is an account, or a store whose games came in a file.
type Store struct {
	Service, Name string // no Name: a file
	Ago           int    // days since it was read
	SignedOut     bool
	Games         []Game
	Wishes        []Wish // nil: its wishlist isn't read
}

// Wish is a game on the wishlist there.
type Wish struct {
	ID, Name string
	IGDB     int64
	Days     int  // since it came out; below 0: until it does
	Undated  bool // to come, no day known
	Skipped  bool
	Cover    string
}

// Game is a game owned there.
type Game struct {
	ID, Name                  string
	IGDB, Minutes             int64
	Played                    int // days ago; 0: never, or the store doesn't say
	Bundled, Ignored, Pending bool
	Cover                     string // the store's, for a game IGDB has none of
}

// All are the user's: one read this morning, one signed out since last
// week, one with bundles, and one from a file. IGDB has no game for those
// with none here, but the pending, which it wasn't asked about yet.
var All = []Store{
	{"gog", "orbit-gardener", 0, false, []Game{
		{ID: "1910001", Name: "Orbit Gardener", IGDB: 9910001}, // tracked, on Steam too
		{ID: "1910004", Name: "Endless Pastures", IGDB: 9910004, Minutes: 7800, Played: 520},
		{ID: "1910020", Name: "Marble Monastery", IGDB: 9910020, Minutes: 1260, Played: 35},
		{ID: "1910010", Name: "Ridge Runner", IGDB: 9910010, Minutes: 180, Played: 400},                                    // in the inbox from Steam
		{ID: "1910021", Name: "Vesper Rail", Minutes: 45, Played: 90, Cover: "https://covers.example.com/vesper-rail.jpg"}, // IGDB has none
		{ID: "1910022", Name: "Teacup Armada", IGDB: 9910022, Ignored: true},
		{ID: "1910023", Name: "Glasshouse Gambit", IGDB: 9910023},
	}, []Wish{
		{ID: "1910029", Name: "The Quiet Cartographer", IGDB: 9910029, Days: 1500}, // on Steam's too
		{ID: "1910031", Name: "Paper Lighthouse", IGDB: 9910031, Days: 6},
		{ID: "1910032", Name: "Gravel & Grace", IGDB: 9910032, Days: 820},
		{ID: "1910033", Name: "Tallow Street", Days: -55, Cover: "https://covers.example.com/tallow-street.jpg"}, // IGDB has none
		{ID: "1910034", Name: "Bramble Post", Undated: true},
		{ID: "1910035", Name: "Seven Sluices", IGDB: 9910035, Days: 300, Skipped: true},
	}},
	{"epic", "Orbit Gardener", 8, true, []Game{
		{ID: "0a51f0c2", Name: "Marble Monastery", IGDB: 9910020, Minutes: 95, Played: 12},
		{ID: "0b7be4d9", Name: "Copper Canyon Line", IGDB: 9910007},
		{ID: "0c0d8812", Name: "Teacup Armada: Regatta Edition", IGDB: 9910022}, // ignored with GOG's
		{ID: "0d3c5e77", Name: "Night Ferry Tycoon", Pending: true},
	}, []Wish{
		{ID: "0e5512ab", Name: "Paper Lighthouse", IGDB: 9910031, Days: 6}, // on GOG's too
		{ID: "0f98c3d4", Name: "Kiln & Kettle", IGDB: 9910036, Days: -90},
	}},
	{"itch", "orbit-gardener", 0, false, []Game{
		{ID: "710001", Name: "Snail Courier"},
		{ID: "710002", Name: "Vesper Rail"}, // GOG's, by its title
		{ID: "710003", Name: "A Lamp for the Fog", Bundled: true},
		{ID: "710004", Name: "Moth Hotel", IGDB: 9910017, Bundled: true}, // tracked
	}, nil},
	{"battlenet", "", 120, false, []Game{
		{ID: "ember-siege", Name: "Ember Siege", IGDB: 9910024},
		{ID: "lantern-market", Name: "Lantern Market", IGDB: 9910003},
	}, nil},
}

// Owned lists the store's games as its connector does.
func (s Store) Owned(now time.Time) []storesync.Game {
	var out []storesync.Game
	for _, g := range s.Games {
		o := storesync.Game{ID: g.ID, Name: g.Name, Minutes: g.Minutes, IGDBID: g.IGDB, Bundled: g.Bundled, CoverURL: g.Cover}
		if g.Played > 0 {
			o.LastPlayed = now.AddDate(0, 0, -g.Played).Truncate(time.Minute)
		}
		out = append(out, o)
	}
	return out
}

// Wished lists the store's wishlist as its connector does, as it was some
// days ago.
func (s Store) Wished(now time.Time, ago int) []storesync.Wish {
	var out []storesync.Wish
	for _, w := range s.Wishes {
		x := storesync.Wish{ID: w.ID, Name: w.Name, Coming: w.Undated || w.Days < ago, CoverURL: w.Cover}
		if !w.Undated {
			x.Release = now.AddDate(0, 0, -w.Days)
		}
		out = append(out, x)
	}
	return out
}

// Connectors are every store's, none of which calls it. A sync first asks
// the server at ask, if there's one, whether to go on (owned.goOn).
func Connectors(ask string) (accounts []storesync.Account, files []storesync.File) {
	for _, s := range All {
		switch {
		case s.Name == "":
			files = append(files, file{s})
		case s.Service == "itch":
			accounts = append(accounts, signIn{owned{s, ask}})
		case s.Wishes != nil:
			accounts = append(accounts, wisher{typed{owned{s, ask}}})
		default:
			accounts = append(accounts, typed{owned{s, ask}})
		}
	}
	return accounts, files
}

// taken says whether a connector takes what was typed: any letter or
// digit will do.
func taken(input string) bool {
	return strings.ContainsFunc(input, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
}

type owned struct {
	s   Store
	ask string
}

func (a owned) Service() string { return a.s.Service }

func (a owned) Games(ctx context.Context, _ string, _ func(string) error) ([]storesync.Game, error) {
	if err := a.goOn(ctx); err != nil {
		return nil, err
	}
	return a.s.Owned(time.Now()), nil
}

// goOn asks for the store's name under a.ask: no answer yet holds the
// sync, 401 is signed out, 403 private, and anything but 200 fails it.
func (a owned) goOn(ctx context.Context) error {
	if a.ask == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.ask+"/"+a.s.Service, nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized:
		return storesync.ErrSignedOut
	case http.StatusForbidden:
		return storesync.ErrPrivate
	}
	return errors.New(res.Status)
}

func (a owned) credentials() storesync.Credentials {
	return storesync.Credentials{Name: a.s.Name, Secret: Secret}
}

// typed is an account that takes anything typed.
type typed struct{ owned }

func (a typed) Connect(_ context.Context, input string) (storesync.Credentials, error) {
	if !taken(input) {
		return storesync.Credentials{}, storesync.ErrInput
	}
	return a.credentials(), nil
}

// wisher is a typed account with a wishlist.
type wisher struct{ typed }

func (a wisher) Wishes(context.Context, string, func(string) error) ([]storesync.Wish, error) {
	return a.s.Wished(time.Now(), 0), nil
}

// signIn is an account with a sign-in on its store's site: it lets anyone in, and
// sends them straight back.
type signIn struct{ owned }

func (a signIn) SignInURL(_, state, _ string) string {
	return "/settings/stores/" + a.s.Service + "/callback?" + url.Values{"code": {Secret}, "state": {state}}.Encode()
}

func (a signIn) SignedIn(context.Context, string, string) (storesync.Credentials, error) {
	return a.credentials(), nil
}

type file struct{ s Store }

func (f file) Service() string { return f.s.Service }

func (f file) Read(data []byte) ([]storesync.Game, error) {
	if !taken(string(data)) {
		return nil, storesync.ErrInput
	}
	return f.s.Owned(time.Now()), nil
}
