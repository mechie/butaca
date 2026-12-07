package anilist

import (
	"fmt"

	"github.com/mechie/butaca/internal/provider"
)

// Info describes AniList to the app. It needs no key, so it is always
// on.
var Info = provider.Info{
	ID:      "anilist",
	Home:    "https://anilist.co/",
	BaseEnv: "BUTACA_ANILIST_API_BASE",
	New: func(s provider.Setup) provider.Source {
		a := New(s.Client("anilist", Limits))
		if s.Base != "" {
			a.Endpoint = s.Base
		}
		return a
	},
	Page: func(typ, id string) string {
		kind := "manga"
		if typ == "show" || typ == "movie" {
			kind = "anime"
		}
		return fmt.Sprintf("https://anilist.co/%s/%s", kind, id)
	},
	SeriesPage: func(id, _ string) string {
		if id == "" {
			return ""
		}
		return "https://anilist.co/anime/" + id
	},
	Describe:   Describe,
	CoverHosts: []string{"s4.anilist.co"},
}
