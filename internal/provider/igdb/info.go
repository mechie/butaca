package igdb

import (
	"fmt"
	"strings"

	"github.com/mechie/butaca/internal/provider"
)

// Info describes IGDB to the app. Its pages are addressed by slug, so
// only a fetched game (igdb_url) has one.
var Info = provider.Info{
	ID:   "igdb",
	Home: "https://www.igdb.com/",
	Env:  []string{"IGDB_CLIENT_ID", "IGDB_CLIENT_SECRET"},
	New: func(s provider.Setup) provider.Source {
		// The token client has no cache: its URL carries the secret.
		return New(s.Client("igdb", Limits), s.Uncached("twitch", TokenLimits), s.State, s.Keys[0], s.Keys[1])
	},
	StoredPage: func(_ string, ids map[string]any) string {
		if u := fmt.Sprint(ids["igdb_url"]); provider.PathID(ids, "igdb") != "" && strings.HasPrefix(u, "https://www.igdb.com/") {
			return u
		}
		return ""
	},
	ParseLink:  parseLink,
	Describe:   Describe,
	CoverHosts: []string{"images.igdb.com"},
}

// parseLink reads IGDB's links, and Steam's, which it finds by app ID.
func parseLink(u provider.SiteURL) (provider.LinkRef, bool) {
	switch u.Host {
	case "igdb.com":
		if u.Seg(0) == "games" && provider.IsSlug(u.Seg(1)) {
			return provider.LinkRef{Kind: provider.RefSlug, Ref: u.Seg(1), Type: "game", Slug: u.Seg(1)}, true
		}
	case "store.steampowered.com", "steamcommunity.com":
		if u.Seg(0) == "app" && provider.IsNumericID(u.Seg(1)) {
			return provider.LinkRef{Site: "steam", Kind: provider.RefSteam, Ref: u.Seg(1), Type: "game", Slug: u.Seg(2)}, true
		}
	}
	return provider.LinkRef{}, false
}
