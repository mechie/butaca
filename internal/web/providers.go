package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mechie/butaca/internal/provider/anilist"
	"github.com/mechie/butaca/internal/provider/bgg"
	"github.com/mechie/butaca/internal/provider/comicvine"
	"github.com/mechie/butaca/internal/provider/hardcover"
	"github.com/mechie/butaca/internal/provider/igdb"
	"github.com/mechie/butaca/internal/provider/openlibrary"
	"github.com/mechie/butaca/internal/provider/podcastindex"
	"github.com/mechie/butaca/internal/provider/tmdb"
	"github.com/mechie/butaca/internal/store"
)

// providerInfo is how a metadata provider is credited: its home page.
type providerInfo struct {
	Home string
}

// providers credits every metadata provider Butaca knows, by name and
// link. Only TMDB requires a logo (unmodified, less prominent than
// Butaca's own mark): the settings page shows it with TMDB's notice. No
// other logos: the rest ask for at most a link, and a lone icon would
// leave the list misaligned (docs/research/providers.md).
var providers = map[string]providerInfo{
	"tmdb":         {Home: "https://www.themoviedb.org/"},
	"hardcover":    {Home: "https://hardcover.app/"},
	"openlibrary":  {Home: "https://openlibrary.org/"},
	"igdb":         {Home: "https://www.igdb.com/"},
	"anilist":      {Home: "https://anilist.co/"},
	"comicvine":    {Home: "https://comicvine.gamespot.com/"},
	"podcastindex": {Home: "https://podcastindex.org/"},
	"bgg":          {Home: "https://boardgamegeek.com/"},
	"wikidata":     {Home: "https://www.wikidata.org/"}, // links anime to TMDB; CC0
}

type sourceLink struct {
	Provider string
	URL      string
}

// sourceFor is the work's page at the provider it came from: credit where
// a provider asks for it (ComicVine requires it, Open Library appreciates
// it), and handy everywhere else. ok is false for custom works and
// providers without stable public pages for an ID (IGDB's pages use slugs
// Butaca doesn't keep).
func sourceFor(w store.Work) (sourceLink, bool) {
	for _, l := range pagesFor(w) {
		if l.source {
			return l.sourceLink, true
		}
	}
	return sourceLink{}, false
}

// seriesURL is a shared collection's page at the provider it comes
// from, or "" (the user's own, or a Hardcover series without its slug).
func seriesURL(c store.Collection) string {
	id := url.PathEscape(c.SourceID)
	switch {
	case c.Source == "hardcover" && c.Slug != "":
		return "https://hardcover.app/series/" + url.PathEscape(c.Slug)
	case c.Source == "tmdb" && id != "":
		return "https://www.themoviedb.org/collection/" + id
	case c.Source == "anilist" && id != "":
		return "https://anilist.co/anime/" + id
	}
	return ""
}

// maxAlsoOn caps the "Also on" links: a short line, not a directory.
const maxAlsoOn = 4

// alsoOn are the work's pages at sites other than its source, in a fixed
// order: IDs the source reported (an IMDb ID from TMDB, a MyAnimeList ID
// from AniList, a Steam app from IGDB) or Wikidata found (works.links).
// Only sites with public pages a person would read; never Wikidata's own.
func alsoOn(w store.Work) []sourceLink {
	src, _ := sourceFor(w)
	var out []sourceLink
	for _, l := range pagesFor(w) {
		if l.Provider == src.Provider || len(out) == maxAlsoOn {
			continue
		}
		out = append(out, l.sourceLink)
	}
	return out
}

// fetchedFrom are the providers a work can come from, in the order that
// picks its source when it has IDs at several.
var fetchedFrom = []string{"tmdb", "hardcover", "openlibrary", "anilist", "comicvine", "podcastindex", "bgg", "igdb"}

// workSource is the provider the work came from, even one without a page
// for it (a Hardcover book not fetched yet has no slug), or "".
func workSource(w store.Work) string {
	for _, p := range fetchedFrom {
		if _, ok := w.ExternalIDs[p]; ok {
			return p
		}
	}
	return ""
}

type sitePage struct {
	sourceLink
	source bool // a provider Butaca fetches from: can be the work's source
}

var (
	imdbTitle = regexp.MustCompile(`^tt[0-9]{1,10}$`)
	numeric   = regexp.MustCompile(`^[0-9]{1,12}$`)
)

// pagesFor lists the work's pages it has IDs for: the providers Butaca
// fetches from first (the first is its source), then other sites.
func pagesFor(w store.Work) []sitePage {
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
	// linked is an ID from external_ids, else Wikidata's first.
	linked := func(k string) string {
		if v := id(k); v != "" {
			return v
		}
		if l := w.Links[k]; len(l) > 0 {
			switch v := l[0].(type) {
			case float64:
				return strconv.FormatInt(int64(v), 10)
			case string:
				return url.PathEscape(v)
			}
		}
		return ""
	}
	var out []sitePage
	add := func(source bool, provider, u string) {
		out = append(out, sitePage{sourceLink{provider, u}, source})
	}
	screen := w.Type == "show" || w.Type == "movie"
	for _, p := range fetchedFrom {
		switch v := id(p); {
		case p == "hardcover":
			if slug := id("hardcover_slug"); slug != "" {
				add(true, p, "https://hardcover.app/books/"+slug)
			}
		case v == "":
		case p == "comicvine" && strings.HasPrefix(fmt.Sprint(ids["comicvine_url"]), "https://"):
			add(true, p, fmt.Sprint(ids["comicvine_url"]))
		case p == "igdb":
			if u := fmt.Sprint(ids["igdb_url"]); strings.HasPrefix(u, "https://www.igdb.com/") {
				add(true, p, u)
			}
		default:
			add(true, p, sourcePage(p, w.Type, v))
		}
	}
	// Other sites, by IDs the source reported or Wikidata found.
	if v := linked("tmdb"); v != "" && id("tmdb") == "" && numeric.MatchString(v) && screen {
		add(false, "tmdb", tmdbURL(w.Type, v))
	}
	if v := linked("imdb"); imdbTitle.MatchString(v) {
		add(false, "imdb", "https://www.imdb.com/title/"+v+"/")
	}
	if v := id("mal"); numeric.MatchString(v) {
		kind := "manga"
		if screen {
			kind = "anime"
		}
		add(false, "mal", fmt.Sprintf("https://myanimelist.net/%s/%s", kind, v))
	}
	if v := id("steam"); numeric.MatchString(v) && w.Type == "game" {
		add(false, "steam", "https://store.steampowered.com/app/"+v+"/")
	}
	if v := id("itunes"); numeric.MatchString(v) && w.Type == "podcast" {
		add(false, "apple_podcasts", "https://podcasts.apple.com/podcast/id"+v)
	}
	return out
}

// sourcePage is a work's page at a provider Butaca fetches from, made
// from its ID (path-escaped), or "" for one whose pages need more than
// the ID (Hardcover's and IGDB's use slugs: provider.Candidate.URL).
func sourcePage(source, typ, id string) string {
	switch source {
	case "tmdb":
		return tmdbURL(typ, id)
	case "openlibrary":
		return "https://openlibrary.org/works/" + id
	case "anilist":
		kind := "manga"
		if typ == "show" || typ == "movie" {
			kind = "anime"
		}
		return fmt.Sprintf("https://anilist.co/%s/%s", kind, id)
	case "comicvine":
		return "https://comicvine.gamespot.com/volume/4050-" + id + "/"
	case "podcastindex":
		return "https://podcastindex.org/podcast/" + id
	case "bgg":
		// Expansions too: boardgamegeek.com/boardgame/<id> finds any thing.
		return "https://boardgamegeek.com/boardgame/" + id
	}
	return ""
}

// resultPage is a search result's page at its source: the URL the
// provider gave, else one made from its ID.
func resultPage(source, typ, id, given string) string {
	if strings.HasPrefix(given, "https://") {
		return given
	}
	return sourcePage(source, typ, url.PathEscape(id))
}

func tmdbURL(typ, id string) string {
	kind := "movie"
	if typ == "show" {
		kind = "tv"
	}
	return fmt.Sprintf("https://www.themoviedb.org/%s/%s", kind, id)
}

// describers read a work's description from the snapshot a provider's
// Fetch returned (works.metadata), no request made. Each package's
// Describe returns "" for a snapshot it doesn't recognise, such as another
// provider's. They don't depend on the provider being configured: the
// snapshot is stored either way, and goes when its data must.
var describers = []struct {
	source   string
	describe func(json.RawMessage) string
}{
	{"tmdb", tmdb.Describe}, {"hardcover", hardcover.Describe}, {"anilist", anilist.Describe},
	{"comicvine", comicvine.Describe}, {"podcastindex", podcastindex.Describe}, {"bgg", bgg.Describe},
	{"igdb", igdb.Describe}, {"openlibrary", openlibrary.Describe},
}

// describe returns the description of an entry's work from its stored
// snapshot: asked of each provider with an ID for the work, as a work can
// carry several (an anime's TMDB link) while its snapshot is one
// source's. "" when none has one.
func (s *server) describe(r *http.Request, e store.Entry) (string, error) {
	raw, err := s.store.EntryMetadata(r.Context(), userID(r), e.ID)
	return describeWork(e.Work, raw), err
}

// describeWork reads the work's description from its snapshot (raw);
// "" when there is none.
func describeWork(w store.Work, raw json.RawMessage) string {
	if raw == nil {
		return ""
	}
	for _, d := range describers {
		if w.ExternalIDs[d.source] == nil {
			continue
		}
		if text := d.describe(raw); text != "" {
			return text
		}
	}
	return ""
}

// longText reports whether a description may run past the three lines a
// phone shows before More: over 160 characters, or more than two lines.
func longText(s string) bool {
	return utf8.RuneCountInString(s) > 160 || strings.Count(s, "\n") > 1
}
