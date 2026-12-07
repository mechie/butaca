package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/registry"
	"github.com/mechie/butaca/internal/provider/tmdb"
	"github.com/mechie/butaca/internal/store"
)

type sourceLink struct {
	Provider string
	URL      string
}

// sourceFor is the work's page at the provider it came from: credit where
// a provider asks for it (ComicVine requires it, Open Library appreciates
// it), and handy everywhere else. ok is false for custom works and
// works whose provider has no page for what Butaca stored (an IGDB game
// has one only once fetched: its page uses a slug, igdb_url).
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
	if page := registry.Lookup(c.Source).SeriesPage; page != nil {
		return page(url.PathEscape(c.SourceID), url.PathEscape(c.Slug))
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

// workSource is the provider the work came from, even one without a page
// for it (a Hardcover book not fetched yet has no slug), or "".
func workSource(w store.Work) string {
	for _, p := range registry.Sources {
		if _, ok := w.ExternalIDs[p.ID]; ok {
			return p.ID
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
	id := func(k string) string { return provider.PathID(ids, k) }
	// linked is an ID from external_ids, else Wikidata's first.
	linked := func(k string) string {
		if v := id(k); v != "" {
			return v
		}
		if l := w.Links[k]; len(l) > 0 {
			return provider.PathValue(l[0])
		}
		return ""
	}
	var out []sitePage
	add := func(source bool, site, u string) {
		out = append(out, sitePage{sourceLink{site, u}, source})
	}
	screen := w.Type == "show" || w.Type == "movie"
	for _, p := range registry.Sources {
		if u := p.WorkPage(w.Type, ids); u != "" {
			add(true, p.ID, u)
		}
	}
	// Other sites, by IDs the source reported or Wikidata found.
	if v := linked("tmdb"); v != "" && id("tmdb") == "" && numeric.MatchString(v) && screen {
		add(false, "tmdb", tmdb.Info.Page(w.Type, v))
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

// resultPage is a search result's page at its source: the URL the
// provider gave, else one made from its ID.
func resultPage(source, typ, id, given string) string {
	if strings.HasPrefix(given, "https://") {
		return given
	}
	if page := registry.Lookup(source).Page; page != nil {
		return page(typ, url.PathEscape(id))
	}
	return ""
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
// "" when there is none. Describing needs no request, so it doesn't
// depend on the provider being configured: the snapshot is stored either
// way, and goes when its data must.
func describeWork(w store.Work, raw json.RawMessage) string {
	if raw == nil {
		return ""
	}
	for _, p := range registry.Sources {
		if w.ExternalIDs[p.ID] == nil {
			continue
		}
		if text := p.Describe(raw); text != "" {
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
