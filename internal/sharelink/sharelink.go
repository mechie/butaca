// Package sharelink reads what another app shared with Butaca (a link,
// often wrapped in some text) and says which work it points at. It only
// parses: the link itself is never fetched.
package sharelink

import (
	"cmp"
	"net/url"
	"regexp"
	"strings"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/registry"
)

// KindID means Link.Ref is the source's own ID, ready for Fetch.
const KindID = provider.RefID

// Link is what a shared link says about a work.
type Link struct {
	URL    string // the link as shared; empty if there was none
	Site   string // a known site, e.g. "tmdb", "letterboxd", "bgg"; "" otherwise
	Source string // the provider that can look it up; "" for none
	Kind   string // KindID, or a provider.Ref* kind for a provider.Resolver
	Ref    string // the ID, slug or other reference
	Type   string // the work type, when the link tells; "" when the provider must (IMDb)
	Query  string // a title from the link's slug, for a search
}

// Recognized reports whether a provider can look the link up.
func (l Link) Recognized() bool { return l.Source != "" && l.Ref != "" }

var urlInText = regexp.MustCompile(`https?://[^\s<>"]+`)

// Find returns the shared link: the url field if it holds one, else the
// first link in the text (where many Android apps put it), else "".
func Find(rawURL, text string) string {
	if u := strings.TrimSpace(rawURL); webURL(u) != nil {
		return u
	}
	for _, m := range urlInText.FindAllString(text, -1) {
		m = strings.TrimRight(m, ".,;:!?)]}»”’'")
		if webURL(m) != nil {
			return m
		}
	}
	return ""
}

// webURL parses an absolute http(s) URL, or returns nil.
func webURL(s string) *url.URL {
	if len(s) > 2048 {
		return nil
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil
	}
	return u
}

var (
	digits     = regexp.MustCompile(`^[0-9]+$`)
	goodreads  = regexp.MustCompile(`^/(?:[a-z]{2}/)?book/show/[0-9]+(?:[.-]([^/]*))?`)
	yearSuffix = regexp.MustCompile(`(?:--[0-9]+|-(?:19|20)[0-9]{2})$`)
)

// Parse reads a shared link: a provider's site is read by that provider
// (its Info.ParseLink), other sites here. An empty or unknown link gives
// a Link with only URL set (and Type or Query where the site makes them
// obvious).
func Parse(raw string) Link {
	l := Link{URL: raw}
	u := webURL(raw)
	if u == nil {
		l.URL = ""
		return l
	}
	site := provider.SiteURL{Host: strings.ToLower(u.Hostname()), Path: u.EscapedPath()}
	for _, p := range []string{"www.", "m.", "mobile."} {
		site.Host = strings.TrimPrefix(site.Host, p)
	}
	if p, err := url.PathUnescape(site.Path); err == nil {
		site.Path = p
	}
	for _, p := range registry.Sources {
		if p.ParseLink == nil {
			continue
		}
		if r, ok := p.ParseLink(site); ok {
			l.Site, l.Kind, l.Ref, l.Type, l.Query = cmp.Or(r.Site, p.ID), r.Kind, r.Ref, r.Type, titleFromSlug(r.Slug)
			if r.Kind != "" {
				l.Source = p.ID
			}
			return l
		}
	}
	at := site.Seg
	set := func(site, typ, slug string) {
		l.Site, l.Type, l.Query = site, typ, titleFromSlug(slug)
	}
	switch host := site.Host; {
	case host == "myanimelist.net":
		switch at(0) {
		case "anime":
			set("myanimelist", "show", at(2))
		case "manga":
			set("myanimelist", "comic", at(2))
		}
	case host == "letterboxd.com":
		if at(0) == "film" || (at(1) == "film" && at(2) != "") {
			slug := at(1)
			if at(0) != "film" {
				slug = at(2) // letterboxd.com/<member>/film/<slug>/
			}
			set("letterboxd", "movie", slug)
		}
	case host == "boxd.it":
		set("letterboxd", "movie", "")
	case host == "goodreads.com":
		if m := goodreads.FindStringSubmatch(site.Path); m != nil {
			set("goodreads", "book", m[1])
		}
	case host == "trakt.tv":
		switch at(0) {
		case "movies":
			set("trakt", "movie", at(1))
		case "shows":
			set("trakt", "show", at(1))
		}
	case host == "podcasts.apple.com", host == "pca.st", host == "pocketcasts.com", host == "antennapod.org":
		set(host, "podcast", "")
	case host == "open.spotify.com":
		if at(0) == "show" || at(0) == "episode" {
			set("spotify", "podcast", "")
		}
	}
	return l
}

// BGGID returns the BoardGameGeek ID a link carries, or "".
func (l Link) BGGID() string {
	if l.Site == "bgg" {
		return l.Ref
	}
	return ""
}

// titleFromSlug turns "the-long-orbit-2019" or "The_Long_Orbit" into
// "the long orbit"; slugs that are only digits give "".
func titleFromSlug(s string) string {
	s = yearSuffix.ReplaceAllString(strings.TrimSpace(s), "")
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r == '-' || r == '_' || r == '+' }), " ")
	if digits.MatchString(strings.ReplaceAll(s, " ", "")) {
		return ""
	}
	return s
}

// Site names that pages put after their title ("Dune - IMDb").
var siteNames = []string{
	"youtube", "imdb", "goodreads", "letterboxd", "steam", "hardcover", "anilist",
	"myanimelist", "myanimelist.net", "boardgamegeek", "igdb", "igdb.com", "the movie database (tmdb)",
	"tmdb", "open library", "comic vine", "podcast index", "trakt", "trakt.tv", "wikipedia",
	"spotify", "apple podcasts", "netflix", "prime video", "rotten tomatoes", "metacritic",
	"filmaffinity", "amazon.com", "amazon",
	"board game", "board game expansion", // BoardGameGeek: "Name | Board Game | BoardGameGeek"
}

var (
	separators  = []string{" | ", " - ", " – ", " — ", " • ", " · ", " :: "}
	yearInParen = regexp.MustCompile(`\s*\([^()]*\b(?:1[89]|20)[0-9]{2}\b[^()]*\)\s*$`)
	steamTitle  = regexp.MustCompile(`^(?:Save [0-9]+% on )?(.+?) on Steam$`)
)

// Title guesses the work's title from what was shared: the title field,
// else the text without the link, else the link's slug. Site names after
// the title ("… - YouTube", "… | Goodreads") and a trailing year are
// dropped.
func Title(l Link, title, text string) string {
	cands := []string{title}
	if l.URL != "" {
		text = strings.ReplaceAll(text, l.URL, " ")
	}
	cands = append(cands, text)
	for _, c := range cands {
		c = strings.Join(strings.Fields(c), " ")
		if c == "" || webURL(c) != nil {
			continue
		}
		if t := cleanTitle(c, l); t != "" {
			return t
		}
	}
	return l.Query
}

func cleanTitle(s string, l Link) string {
	for range 2 {
		cut := false
		for _, sep := range separators {
			i := strings.LastIndex(s, sep)
			if i <= 0 {
				continue
			}
			if last := strings.ToLower(strings.TrimSpace(s[i+len(sep):])); isSiteName(last, l) {
				s, cut = strings.TrimSpace(s[:i]), true
				break
			}
		}
		if !cut {
			break
		}
	}
	if m := steamTitle.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	if l.Site == "goodreads" {
		if i := strings.LastIndex(s, " by "); i > 0 {
			s = s[:i]
		}
	}
	s = yearInParen.ReplaceAllString(s, "")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200])
	}
	return strings.TrimSpace(s)
}

func isSiteName(s string, l Link) bool {
	for _, n := range siteNames {
		if s == n {
			return true
		}
	}
	if u := webURL(l.URL); u != nil {
		host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
		if s == host || strings.HasPrefix(host, s+".") {
			return true
		}
	}
	return false
}
