package podcastindex

import "github.com/mechie/butaca/internal/provider"

// Info describes Podcast Index to the app.
var Info = provider.Info{
	ID:   "podcastindex",
	Home: "https://podcastindex.org/",
	Env:  []string{"PODCASTINDEX_API_KEY", "PODCASTINDEX_API_SECRET"},
	New: func(s provider.Setup) provider.Source {
		return New(s.Client("podcastindex", Limits), s.Keys[0], s.Keys[1])
	},
	Page:      func(_, id string) string { return "https://podcastindex.org/podcast/" + id },
	ParseLink: parseLink,
	Describe:  Describe,
	// A podcast's artwork is wherever its feed says.
	AnyCoverHost: true,
}

func parseLink(u provider.SiteURL) (provider.LinkRef, bool) {
	if u.Host == "podcastindex.org" && u.Seg(0) == "podcast" && provider.IsNumericID(u.Seg(1)) {
		return provider.LinkRef{Kind: provider.RefID, Ref: u.Seg(1), Type: "podcast"}, true
	}
	return provider.LinkRef{}, false
}
