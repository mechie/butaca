package comicvine

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/mechie/butaca/internal/provider"
)

// Info describes ComicVine to the app, which must link back to it.
var Info = provider.Info{
	ID:   "comicvine",
	Home: "https://comicvine.gamespot.com/",
	Env:  []string{"COMICVINE_API_KEY"},
	New: func(s provider.Setup) provider.Source {
		// One client per API resource, each with its own budget. The key
		// is in the URL; the cache keys leave it out.
		return New(func(name string) *provider.Client { return s.Client(name, Limits) }, s.Keys[0])
	},
	Page:      page,
	ParseLink: parseLink,
	// The page ComicVine gave (comicvine_url), else one made from the ID.
	StoredPage: func(typ string, ids map[string]any) string {
		id := provider.PathID(ids, "comicvine")
		if id == "" {
			return ""
		}
		if u := fmt.Sprint(ids["comicvine_url"]); strings.HasPrefix(u, "https://") {
			return u
		}
		return page(typ, id)
	},
	Describe:   Describe,
	CoverHosts: []string{"comicvine.gamespot.com"},
}

func page(_, id string) string { return "https://comicvine.gamespot.com/volume/4050-" + id + "/" }

var (
	volumePath = regexp.MustCompile(`^/([^/]+)/4050-([0-9]{1,12})(?:/|$)`)
	otherPath  = regexp.MustCompile(`^/([^/]+)/40[0-9]{2}-[0-9]+(?:/|$)`)
)

// parseLink reads a link to a volume, or to an issue or other page whose
// slug can be searched for.
func parseLink(u provider.SiteURL) (provider.LinkRef, bool) {
	if u.Host != "comicvine.gamespot.com" {
		return provider.LinkRef{}, false
	}
	if m := volumePath.FindStringSubmatch(u.Path); m != nil {
		return provider.LinkRef{Kind: provider.RefID, Ref: m[2], Type: "comic", Slug: m[1]}, true
	}
	if m := otherPath.FindStringSubmatch(u.Path); m != nil {
		return provider.LinkRef{Type: "comic", Slug: m[1]}, true
	}
	return provider.LinkRef{}, false
}
