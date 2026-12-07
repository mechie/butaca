package hardcover

import "github.com/mechie/butaca/internal/provider"

// Info describes Hardcover to the app. Its pages are addressed by slug,
// which a fetched book keeps as hardcover_slug.
var Info = provider.Info{
	ID:   "hardcover",
	Home: "https://hardcover.app/",
	Env:  []string{"HARDCOVER_API_KEY"},
	New: func(s provider.Setup) provider.Source {
		return New(s.Client("hardcover", Limits), s.Keys[0])
	},
	StoredPage: func(_ string, ids map[string]any) string {
		if slug := provider.PathID(ids, "hardcover_slug"); slug != "" {
			return "https://hardcover.app/books/" + slug
		}
		return ""
	},
	SeriesPage: func(_, slug string) string {
		if slug == "" {
			return ""
		}
		return "https://hardcover.app/series/" + slug
	},
	Describe:   Describe,
	CoverHosts: []string{"assets.hardcover.app"},
}
