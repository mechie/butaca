package bgg

import "github.com/mechie/butaca/internal/provider"

// Info describes BoardGameGeek to the app.
var Info = provider.Info{
	ID:   "bgg",
	Home: "https://boardgamegeek.com/",
	Env:  []string{"BGG_TOKEN"},
	New: func(s provider.Setup) provider.Source {
		return New(s.Client("bgg", Limits), s.Keys[0])
	},
	// Expansions too: boardgamegeek.com/boardgame/<id> finds any thing.
	Page:       func(_, id string) string { return "https://boardgamegeek.com/boardgame/" + id },
	ParseLink:  parseLink,
	Describe:   Describe,
	CoverHosts: []string{"cf.geekdo-images.com"},
}

// parseLink reads a boardgamegeek.com link. Without a BGG token the game
// is added by hand, with the ID kept.
func parseLink(u provider.SiteURL) (provider.LinkRef, bool) {
	if u.Host == "boardgamegeek.com" && (u.Seg(0) == "boardgame" || u.Seg(0) == "boardgameexpansion") && provider.IsNumericID(u.Seg(1)) {
		return provider.LinkRef{Kind: provider.RefID, Ref: u.Seg(1), Type: "board_game", Slug: u.Seg(2)}, true
	}
	return provider.LinkRef{}, false
}
