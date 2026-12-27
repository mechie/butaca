package demo

import (
	"github.com/mechie/butaca/internal/demostores"
	"github.com/mechie/butaca/internal/store"
)

// stores gives the user libraries on other stores, as their syncs would
// leave them.
func (sd *seeder) stores() {
	ctx, s, u := sd.ctx, sd.s, sd.u
	pending, ignored := map[string]bool{}, map[string]bool{}
	for _, d := range demostores.All {
		var games []store.StoreOwned
		for _, g := range d.Owned(sd.now) {
			games = append(games, store.StoreOwned(g))
		}
		for _, g := range d.Games {
			pending[g.Name] = pending[g.Name] || g.Pending
			ignored[g.Name] = ignored[g.Name] || g.Ignored
		}
		at := sd.now.AddDate(0, 0, -d.Ago)
		sd.do("the library on "+d.Service, func() error {
			if d.Name == "" {
				return s.ImportStoreGames(ctx, u, d.Service, games, at)
			}
			if err := s.ConnectStore(ctx, u, d.Service, d.Name, demostores.Secret); err != nil {
				return err
			}
			return s.SaveStoreGames(ctx, u, d.Service, demostores.Secret, games, at)
		})
		if d.SignedOut {
			sd.do("signing out of "+d.Service, func() error { return s.SetStoreSignedOut(ctx, u, d.Service, demostores.Secret) })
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
