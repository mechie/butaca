// Package sharelink reads what another app shared with Butaca (a link,
// often wrapped in some text) and says which work it points at. It only
// parses: the link itself is never fetched.
package sharelink

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/mechie/butaca/internal/provider"
)

// KindID means Link.Ref is the source's own ID, ready for Fetch.
const KindID = "id"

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
	digits      = regexp.MustCompile(`^[0-9]{1,12}$`)
	tmdbPath    = regexp.MustCompile(`^/(movie|tv)/([0-9]{1,12})(?:-([^/]*))?`)
	imdbPath    = regexp.MustCompile(`^/(?:[a-z]{2}/)?title/(tt[0-9]{1,10})(?:/|$)`)
	olWork      = regexp.MustCompile(`^/works/(OL[0-9]+W)(?:/([^/]*))?`)
	olEdition   = regexp.MustCompile(`^/books/OL[0-9]+M(?:/([^/]*))?`)
	comicvineID = regexp.MustCompile(`^/([^/]+)/4050-([0-9]{1,12})(?:/|$)`)
	comicvineAt = regexp.MustCompile(`^/([^/]+)/40[0-9]{2}-[0-9]+(?:/|$)`)
	slugPart    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,200}$`)
	goodreads   = regexp.MustCompile(`^/(?:[a-z]{2}/)?book/show/[0-9]+(?:[.-]([^/]*))?`)
	yearSuffix  = regexp.MustCompile(`(?:--[0-9]+|-(?:19|20)[0-9]{2})$`)
)

// Parse reads a shared link. An empty or unknown link gives a Link with
// only URL set (and Type or Query where the site makes them obvious).
func Parse(raw string) Link {
	l := Link{URL: raw}
	u := webURL(raw)
	if u == nil {
		l.URL = ""
		return l
	}
	host := strings.ToLower(u.Hostname())
	for _, p := range []string{"www.", "m.", "mobile."} {
		host = strings.TrimPrefix(host, p)
	}
	path := u.EscapedPath()
	if p, err := url.PathUnescape(path); err == nil {
		path = p
	}
	seg := strings.Split(strings.Trim(path, "/"), "/")
	at := func(i int) string {
		if i < len(seg) {
			return seg[i]
		}
		return ""
	}
	set := func(site, source, kind, ref, typ, slug string) {
		l.Site, l.Source, l.Kind, l.Ref, l.Type = site, source, kind, ref, typ
		l.Query = titleFromSlug(slug)
	}
	switch {
	case host == "themoviedb.org":
		if m := tmdbPath.FindStringSubmatch(path); m != nil {
			typ := "movie"
			if m[1] == "tv" {
				typ = "show"
			}
			set("tmdb", "tmdb", KindID, m[2], typ, m[3])
		}
	case host == "imdb.com":
		if m := imdbPath.FindStringSubmatch(path); m != nil {
			set("imdb", "tmdb", provider.RefIMDb, m[1], "", "")
		}
	case host == "anilist.co":
		switch {
		case at(0) == "manga" && digits.MatchString(at(1)):
			set("anilist", "anilist", KindID, at(1), "comic", at(2))
		case at(0) == "anime" && digits.MatchString(at(1)):
			// Resolve tells whether it's a show or a film.
			set("anilist", "anilist", provider.RefAnime, at(1), "", at(2))
		}
	case host == "myanimelist.net":
		switch at(0) {
		case "anime":
			set("myanimelist", "", "", "", "show", at(2))
		case "manga":
			set("myanimelist", "", "", "", "comic", at(2))
		}
	case host == "igdb.com":
		if at(0) == "games" && slugPart.MatchString(at(1)) {
			set("igdb", "igdb", provider.RefSlug, at(1), "game", at(1))
		}
	case host == "store.steampowered.com", host == "steamcommunity.com":
		if at(0) == "app" && digits.MatchString(at(1)) {
			set("steam", "igdb", provider.RefSteam, at(1), "game", at(2))
		}
	case host == "hardcover.app":
		if at(0) == "books" && slugPart.MatchString(at(1)) {
			set("hardcover", "hardcover", provider.RefSlug, at(1), "book", at(1))
		}
	case host == "openlibrary.org":
		if m := olWork.FindStringSubmatch(path); m != nil {
			set("openlibrary", "openlibrary", KindID, m[1], "book", m[2])
		} else if m := olEdition.FindStringSubmatch(path); m != nil {
			set("openlibrary", "", "", "", "book", m[1])
		}
	case host == "comicvine.gamespot.com":
		if m := comicvineID.FindStringSubmatch(path); m != nil {
			set("comicvine", "comicvine", KindID, m[2], "comic", m[1])
		} else if m := comicvineAt.FindStringSubmatch(path); m != nil {
			set("comicvine", "", "", "", "comic", m[1])
		}
	case host == "podcastindex.org":
		if at(0) == "podcast" && digits.MatchString(at(1)) {
			set("podcastindex", "podcastindex", KindID, at(1), "podcast", "")
		}
	case host == "boardgamegeek.com":
		if (at(0) == "boardgame" || at(0) == "boardgameexpansion") && digits.MatchString(at(1)) {
			// Without a BGG token it's added by hand, with the ID kept.
			set("bgg", "bgg", KindID, at(1), "board_game", at(2))
		}
	case host == "letterboxd.com":
		if at(0) == "film" || (at(1) == "film" && at(2) != "") {
			slug := at(1)
			if at(0) != "film" {
				slug = at(2) // letterboxd.com/<member>/film/<slug>/
			}
			set("letterboxd", "", "", "", "movie", slug)
		}
	case host == "boxd.it":
		set("letterboxd", "", "", "", "movie", "")
	case host == "goodreads.com":
		if m := goodreads.FindStringSubmatch(path); m != nil {
			set("goodreads", "", "", "", "book", m[1])
		}
	case host == "trakt.tv":
		switch at(0) {
		case "movies":
			set("trakt", "", "", "", "movie", at(1))
		case "shows":
			set("trakt", "", "", "", "show", at(1))
		}
	case host == "podcasts.apple.com", host == "pca.st", host == "pocketcasts.com", host == "antennapod.org":
		set(host, "", "", "", "podcast", "")
	case host == "open.spotify.com":
		if at(0) == "show" || at(0) == "episode" {
			set("spotify", "", "", "", "podcast", "")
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
