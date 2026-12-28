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
			m := store.StoreMatch{Asked: g, Game: g.IGDBID}
			if g.IGDBID != 0 {
				m.CoverURL = igdbCoverURL(g.IGDBID)
			}
			asked = append(asked, m)
		}
		return s.SetStoreMatches(ctx, u, asked, sd.now)
	})
	sd.storeWishes()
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

// storeWishes reads the wishlists there twice, as wishlist does Steam's.
func (sd *seeder) storeWishes() {
	ctx, s, u := sd.ctx, sd.s, sd.u
	known, skipped := map[string]int64{}, map[string]bool{}
	for _, d := range demostores.All {
		if d.Wishes == nil {
			continue
		}
		sd.do("the wishlist on "+d.Service, func() error { return s.SetStoreWishlist(ctx, u, d.Service, true) })
		for _, ago := range []int{21, 0} {
			var list []store.StoreWish
			for _, w := range d.Wished(sd.now, ago) {
				list = append(list, store.StoreWish(w))
			}
			sd.do("reading the wishlist on "+d.Service, func() error {
				return s.SaveStoreWishes(ctx, u, d.Service, demostores.Secret, list, sd.now.AddDate(0, 0, -ago))
			})
		}
		for _, w := range d.Wishes {
			known[w.Name], skipped[w.Name] = w.IGDB, w.Skipped
		}
	}
	sd.do("matching store wishes", func() error {
		games, err := s.StoreWishesToAsk(ctx, u, sd.now, sd.now, 1000)
		if err != nil {
			return err
		}
		var asked []store.StoreMatch
		for _, g := range games {
			m := store.StoreMatch{Asked: g, Game: known[g.Name]}
			if m.Game != 0 {
				m.CoverURL = igdbCoverURL(m.Game)
			}
			asked = append(asked, m)
			if skipped[g.Name] {
				if err := s.SkipWish(ctx, u, g.ID, 0, true); err != nil {
					return err
				}
			}
		}
		return s.SetStoreWishMatches(ctx, u, asked, sd.now)
	})
}
