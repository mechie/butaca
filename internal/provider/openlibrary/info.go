package openlibrary

import (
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
	Page:     func(_, id string) string { return "https://openlibrary.org/works/" + id },
	Describe: Describe,
	// Covers are served through archive.org, which redirects again to a
	// mirror (ia800100.us.archive.org).
	CoverHosts:   []string{"covers.openlibrary.org"},
	CoverMirrors: []string{"archive.org"},
}
