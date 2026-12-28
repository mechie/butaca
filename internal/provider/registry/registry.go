// Package registry lists the providers Butaca knows. Each describes
// itself in its package's Info; the app builds, credits, links to and
// takes covers from them by going through these lists.
package registry

import (
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
	"github.com/mechie/butaca/internal/provider/bgg"
	"github.com/mechie/butaca/internal/provider/comicvine"
	"github.com/mechie/butaca/internal/provider/hardcover"
	"github.com/mechie/butaca/internal/provider/igdb"
	"github.com/mechie/butaca/internal/provider/openlibrary"
	"github.com/mechie/butaca/internal/provider/podcastindex"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/provider/tmdb"
	"github.com/mechie/butaca/internal/provider/wikidata"
)

// Sources are the providers works are searched for and fetched from, in
// the order that picks a work's source when it has IDs at several.
var Sources = []provider.Info{
	tmdb.Info, hardcover.Info, openlibrary.Info, anilist.Info,
	comicvine.Info, podcastindex.Info, bgg.Info, igdb.Info,
}

// All is Sources and Wikidata, which links works across them.
var All = append(Sources[:len(Sources):len(Sources)], wikidata.Info)

// StoreCoverHosts are the image hosts of game stores, whose covers stand
// in for IGDB's. The packages internal/storesync builds on can't import a
// store's connector, which imports it: a connector's host is written out,
// and its tests check it's here.
var StoreCoverHosts = []string{
	steam.CoverHost,
	"img.itch.zone",
	"images.gog-statics.com",
	"cdn1.epicgames.com",
	"cdn2.unrealengine.com",
}

// Lookup returns the provider with the ID, or the zero Info.
func Lookup(id string) provider.Info {
	for _, p := range All {
		if p.ID == id {
			return p
		}
	}
	return provider.Info{}
}
