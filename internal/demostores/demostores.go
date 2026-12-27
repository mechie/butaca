// Package demostores is the demo library's accounts at game stores: what
// each has (internal/demo seeds it), and connectors that answer with it
// where the real ones would call the store.
package demostores

import (
	"context"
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
	}},
	{"epic", "Orbit Gardener", 8, true, []Game{
		{ID: "0a51f0c2", Name: "Marble Monastery", IGDB: 9910020, Minutes: 95, Played: 12},
		{ID: "0b7be4d9", Name: "Copper Canyon Line", IGDB: 9910007},
		{ID: "0c0d8812", Name: "Teacup Armada: Regatta Edition", IGDB: 9910022}, // ignored with GOG's
		{ID: "0d3c5e77", Name: "Night Ferry Tycoon", Pending: true},
	}},
	{"itch", "orbit-gardener", 0, false, []Game{
		{ID: "710001", Name: "Snail Courier"},
		{ID: "710002", Name: "Vesper Rail"}, // GOG's, by its title
		{ID: "710003", Name: "A Lamp for the Fog", Bundled: true},
		{ID: "710004", Name: "Moth Hotel", IGDB: 9910017, Bundled: true}, // tracked
	}},
	{"battlenet", "", 120, false, []Game{
		{ID: "ember-siege", Name: "Ember Siege", IGDB: 9910024},
		{ID: "lantern-market", Name: "Lantern Market", IGDB: 9910003},
	}},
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

// Connectors are every store's, none of which calls it.
func Connectors() (accounts []storesync.Account, files []storesync.File) {
	for _, s := range All {
		switch {
		case s.Name == "":
			files = append(files, file{s})
		case s.Service == "itch":
			accounts = append(accounts, signIn{owned{s}})
		default:
			accounts = append(accounts, typed{owned{s}})
		}
	}
	return accounts, files
}

// taken says whether a connector takes what was typed: any letter or
// digit will do.
func taken(input string) bool {
	return strings.ContainsFunc(input, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
}

type owned struct{ s Store }

func (a owned) Service() string { return a.s.Service }

func (a owned) Games(context.Context, string, func(string) error) ([]storesync.Game, error) {
	return a.s.Owned(time.Now()), nil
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
