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
	Describe:   Describe,
	CoverHosts: []string{"cf.geekdo-images.com"},
}
