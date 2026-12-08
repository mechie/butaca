package tmdb

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/mechie/butaca/internal/provider"
)

// Info describes TMDB to the app.
var Info = provider.Info{
	ID:      "tmdb",
	Home:    "https://www.themoviedb.org/",
	Env:     []string{"TMDB_READ_ACCESS_TOKEN"},
	BaseEnv: "BUTACA_TMDB_API_BASE",
	New: func(s provider.Setup) provider.Source {
		t := New(s.Client("tmdb", Limits), s.Keys[0])
		if s.Base != "" {
			t.Base = strings.TrimSuffix(s.Base, "/")
		}
		return t
	},
	Page: func(typ, id string) string {
		kind := "movie"
		if typ == "show" {
			kind = "tv"
		}
		return fmt.Sprintf("https://www.themoviedb.org/%s/%s", kind, id)
	},
	ParseLink: parseLink,
	SeriesPage: func(id, _ string) string {
		if id == "" {
			return ""
		}
		return "https://www.themoviedb.org/collection/" + id
	},
	Describe:   Describe,
	CoverHosts: []string{"image.tmdb.org"},
}

var (
	tmdbPath = regexp.MustCompile(`^/(movie|tv)/([0-9]{1,12})(?:-([^/]*))?`)
	imdbPath = regexp.MustCompile(`^/(?:[a-z]{2}/)?title/([^/]*)`)
)

// parseLink reads TMDB's links, and IMDb's, which it finds by their ID.
func parseLink(u provider.SiteURL) (provider.LinkRef, bool) {
	switch u.Host {
	case "themoviedb.org":
		if m := tmdbPath.FindStringSubmatch(u.Path); m != nil {
			typ := "movie"
			if m[1] == "tv" {
				typ = "show"
			}
			return provider.LinkRef{Kind: provider.RefID, Ref: m[2], Type: typ, Slug: m[3]}, true
		}
	case "imdb.com":
		if m := imdbPath.FindStringSubmatch(u.Path); m != nil && provider.IsIMDbID(m[1]) {
			return provider.LinkRef{Site: "imdb", Kind: provider.RefIMDb, Ref: m[1]}, true
		}
	}
	return provider.LinkRef{}, false
}
