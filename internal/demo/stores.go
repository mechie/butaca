package demo

import (
	"time"

	"github.com/mechie/butaca/internal/store"
)

// demoSecret stands where a store's credentials would be: no one's.
const demoSecret = "demo"

// demoStores are the user's store accounts: one read this morning, one
// signed out since last week, one with bundles, and a store whose games
// came in a file. IGDB has no game for those with none here, but the
// pending, which it wasn't asked about yet.
var demoStores = []struct {
	service, name string // no name: a file
	ago           int    // days since it was read
	signedOut     bool
	games         []demoOwned
}{
	{"gog", "orbit-gardener", 0, false, []demoOwned{
		{id: "1910001", name: "Orbit Gardener", igdb: 9910001}, // tracked, on Steam too
		{id: "1910004", name: "Endless Pastures", igdb: 9910004, minutes: 7800, played: 520},
		{id: "1910020", name: "Marble Monastery", igdb: 9910020, minutes: 1260, played: 35},
		{id: "1910010", name: "Ridge Runner", igdb: 9910010, minutes: 180, played: 400}, // in the inbox from Steam
		{id: "1910021", name: "Vesper Rail", minutes: 45, played: 90},                   // IGDB has none
		{id: "1910022", name: "Teacup Armada", igdb: 9910022, ignored: true},
		{id: "1910023", name: "Glasshouse Gambit", igdb: 9910023},
	}},
	{"epic", "Orbit Gardener", 8, true, []demoOwned{
		{id: "0a51f0c2", name: "Marble Monastery", igdb: 9910020, minutes: 95, played: 12},
		{id: "0b7be4d9", name: "Copper Canyon Line", igdb: 9910007},
		{id: "0c0d8812", name: "Teacup Armada: Regatta Edition", igdb: 9910022}, // ignored with GOG's
		{id: "0d3c5e77", name: "Night Ferry Tycoon", pending: true},
	}},
	{"itch", "orbit-gardener", 0, false, []demoOwned{
		{id: "710001", name: "Snail Courier"},
		{id: "710002", name: "Vesper Rail"}, // GOG's, by its title
		{id: "710003", name: "A Lamp for the Fog", bundled: true},
		{id: "710004", name: "Moth Hotel", igdb: 9910017, bundled: true}, // tracked
	}},
	{"battlenet", "", 120, false, []demoOwned{
		{id: "ember-siege", name: "Ember Siege", igdb: 9910024},
		{id: "lantern-market", name: "Lantern Market", igdb: 9910003},
	}},
}

type demoOwned struct {
	id, name                  string
	igdb, minutes             int64
	played                    int // days ago
	bundled, ignored, pending bool
}

// stores gives the user libraries on other stores, as their syncs would
// leave them.
func (sd *seeder) stores() {
	ctx, s, u := sd.ctx, sd.s, sd.u
	pending, ignored := map[string]bool{}, map[string]bool{}
	for _, d := range demoStores {
		var games []store.StoreOwned
		for _, g := range d.games {
			o := store.StoreOwned{ID: g.id, Name: g.name, Minutes: g.minutes, IGDBID: g.igdb, Bundled: g.bundled}
			if g.played > 0 {
				o.LastPlayed = sd.now.AddDate(0, 0, -g.played).Truncate(time.Minute)
			}
			games = append(games, o)
			pending[g.name] = pending[g.name] || g.pending
			ignored[g.name] = ignored[g.name] || g.ignored
		}
		at := sd.now.AddDate(0, 0, -d.ago)
		sd.do("the library on "+d.service, func() error {
			if d.name == "" {
				return s.ImportStoreGames(ctx, u, d.service, games, at)
			}
			if err := s.ConnectStore(ctx, u, d.service, d.name, demoSecret); err != nil {
				return err
			}
			return s.SaveStoreGames(ctx, u, d.service, demoSecret, games, at)
		})
		if d.signedOut {
			sd.do("signing out of "+d.service, func() error { return s.SetStoreSignedOut(ctx, u, d.service, demoSecret) })
		}
	}
	sd.do("matching store games", func() error {
		games, err := s.StoreToMatch(ctx, u, sd.now, 1000)
		if err != nil {
			return err
		}
		var asked []store.StoreMatch
		for _, g := range games {
			if pending[g.Name] {
				continue
			}
			m := store.StoreMatch{ID: g.ID, Game: g.IGDBID}
			if g.IGDBID != 0 {
				m.CoverURL = igdbCoverURL(g.IGDBID)
			}
			asked = append(asked, m)
		}
		return s.SetStoreMatches(ctx, u, asked, sd.now)
	})
	sd.do("ignoring store games", func() error {
		games, err := s.UntrackedGames(ctx, u, "")
		if err != nil {
			return err
		}
		for _, g := range games {
			if ignored[g.Name] {
				if err := s.SetUntrackedIgnored(ctx, u, g.ID, g.AppID, true); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
