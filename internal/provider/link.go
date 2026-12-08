package provider

import (
	"regexp"
	"strings"
)

// A SiteURL is a link to a provider's site, as Info.ParseLink reads it:
// the host without "www.", "m." or "mobile.", and the path unescaped.
type SiteURL struct {
	Host, Path string
}

// Seg is the path's i-th segment, or "".
func (u SiteURL) Seg(i int) string {
	if seg := strings.Split(strings.Trim(u.Path, "/"), "/"); i < len(seg) {
		return seg[i]
	}
	return ""
}

// A LinkRef is what a link to a provider's site says about a work.
type LinkRef struct {
	Site string // the site, when it isn't the provider's own (IMDb, Steam)
	Kind string // RefID or a kind for its Resolver; "" when it can't look the work up
	Ref  string // the ID, slug or other reference
	Type string // the work type, when the link tells
	Slug string // the title the link spells, for a search
}

var (
	numericID = regexp.MustCompile(`^[0-9]{1,12}$`)
	slug      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,200}$`)
	imdbID    = regexp.MustCompile(`^tt[0-9]{1,10}$`)
)

// IsNumericID reports whether s is a numeric ID, as most providers use.
func IsNumericID(s string) bool { return numericID.MatchString(s) }

// IsSlug reports whether s is a web page slug (Hardcover, IGDB).
func IsSlug(s string) bool { return slug.MatchString(s) }

// IsIMDbID reports whether s is an IMDb title ID.
func IsIMDbID(s string) bool { return imdbID.MatchString(s) }
