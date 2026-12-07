package tmdb

import (
	"fmt"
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
	SeriesPage: func(id, _ string) string {
		if id == "" {
			return ""
		}
		return "https://www.themoviedb.org/collection/" + id
	},
	Describe:   Describe,
	CoverHosts: []string{"image.tmdb.org"},
}
