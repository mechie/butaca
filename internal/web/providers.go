package web

import (
	"fmt"
	"net/url"
	"strconv"

	"github.com/mechie/butaca/internal/store"
)

// providerInfo is how a metadata provider is credited: its home page, and
// the logo it asks for (in static/brands/), if any.
type providerInfo struct {
	Home string
	Logo string
}

// providers credits every metadata provider Butaca knows. Only TMDB
// requires a logo (unmodified, less prominent than Butaca's own mark): the
// settings page shows it with TMDB's notice, so it has none here.
// Podcast Index licenses its brand for showing that its API is used, so
// its icon sits by its name. The others ask for at most a link: see
// docs/research/providers.md. (BoardGameGeek's logo rule is unread until
// its applications page can be: name and link only.)
var providers = map[string]providerInfo{
	"tmdb":         {Home: "https://www.themoviedb.org/"},
	"hardcover":    {Home: "https://hardcover.app/"},
	"openlibrary":  {Home: "https://openlibrary.org/"},
	"igdb":         {Home: "https://www.igdb.com/"},
	"anilist":      {Home: "https://anilist.co/"},
	"comicvine":    {Home: "https://comicvine.gamespot.com/"},
	"podcastindex": {Home: "https://podcastindex.org/", Logo: "brands/podcastindex.svg"},
	"bgg":          {Home: "https://boardgamegeek.com/"},
}

// sourceLink is a work's page at the provider it came from: credit where
// a provider asks for it (ComicVine requires it, Open Library appreciates
// it), and handy everywhere else.
type sourceLink struct {
	Provider string
	URL      string
}

// sourceFor builds the link from a work's external IDs; ok is false for
// custom works and providers without stable public pages for an ID
// (IGDB's pages use slugs Butaca doesn't keep).
func sourceFor(w store.Work) (sourceLink, bool) {
	ids := w.ExternalIDs
	id := func(k string) string {
		switch v := ids[k].(type) {
		case float64:
			return strconv.FormatInt(int64(v), 10)
		case string:
			return url.PathEscape(v)
		}
		return ""
	}
	switch {
	case id("tmdb") != "":
		kind := "movie"
		if w.Type == "show" {
			kind = "tv"
		}
		return sourceLink{"tmdb", fmt.Sprintf("https://www.themoviedb.org/%s/%s", kind, id("tmdb"))}, true
	case id("hardcover_slug") != "":
		return sourceLink{"hardcover", "https://hardcover.app/books/" + id("hardcover_slug")}, true
	case id("openlibrary") != "":
		return sourceLink{"openlibrary", "https://openlibrary.org/works/" + id("openlibrary")}, true
	case id("anilist") != "":
		kind := "manga"
		if w.Type == "show" || w.Type == "movie" {
			kind = "anime"
		}
		return sourceLink{"anilist", fmt.Sprintf("https://anilist.co/%s/%s", kind, id("anilist"))}, true
	case id("comicvine") != "":
		if u, ok := ids["comicvine_url"].(string); ok && len(u) > 8 && u[:8] == "https://" {
			return sourceLink{"comicvine", u}, true
		}
		return sourceLink{"comicvine", "https://comicvine.gamespot.com/volume/4050-" + id("comicvine") + "/"}, true
	case id("podcastindex") != "":
		return sourceLink{"podcastindex", "https://podcastindex.org/podcast/" + id("podcastindex")}, true
	case id("bgg") != "":
		// Expansions too: boardgamegeek.com/boardgame/<id> finds any thing.
		return sourceLink{"bgg", "https://boardgamegeek.com/boardgame/" + id("bgg")}, true
	}
	return sourceLink{}, false
}
