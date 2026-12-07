package openlibrary

import (
	"regexp"
	"strings"

	"github.com/mechie/butaca/internal/provider"
)

// Info describes Open Library to the app. It needs no key, so it is
// always on.
var Info = provider.Info{
	ID:      "openlibrary",
	Home:    "https://openlibrary.org/",
	BaseEnv: "BUTACA_OPENLIBRARY_API_BASE",
	New: func(s provider.Setup) provider.Source {
		ol := New(s.Client("openlibrary", Limits(s.Contact)))
		if s.Base != "" {
			ol.Base = strings.TrimSuffix(s.Base, "/")
		}
		return ol
	},
	Page:      func(_, id string) string { return "https://openlibrary.org/works/" + id },
	ParseLink: parseLink,
	Describe:  Describe,
	// Covers are served through archive.org, which redirects again to a
	// mirror (ia800100.us.archive.org).
	CoverHosts:   []string{"covers.openlibrary.org"},
	CoverMirrors: []string{"archive.org"},
}

var (
	workPath    = regexp.MustCompile(`^/works/(OL[0-9]+W)(?:/([^/]*))?`)
	editionPath = regexp.MustCompile(`^/books/OL[0-9]+M(?:/([^/]*))?`)
)

// parseLink reads a link to a work, or to an edition, whose title can be
// searched for.
func parseLink(u provider.SiteURL) (provider.LinkRef, bool) {
	if u.Host != "openlibrary.org" {
		return provider.LinkRef{}, false
	}
	if m := workPath.FindStringSubmatch(u.Path); m != nil {
		return provider.LinkRef{Kind: provider.RefID, Ref: m[1], Type: "book", Slug: m[2]}, true
	}
	if m := editionPath.FindStringSubmatch(u.Path); m != nil {
		return provider.LinkRef{Type: "book", Slug: m[1]}, true
	}
	return provider.LinkRef{}, false
}
