package antennapod

import (
	"net/url"
	"path"
	"slices"
	"strings"
	"unicode"

	"github.com/mechie/butaca/internal/provider"
)

// privateWords in a host's first label or a path mark a feed as private.
var privateWords = []string{
	"auth", "member", "members", "paid", "patron", "patrons", "premium", "private",
	"secret", "subscriber", "subscribers", "supporter", "supporters", "token",
}

// hexIDHosts publish public feeds under long hex IDs or UUIDs, which
// anywhere else are taken for tokens.
var hexIDHosts = []string{"feeds.acast.com", "omnycontent.com", "www.omnycontent.com"}

// ShareableURL reports whether a feed URL can be sent to a third party
// (Podcast Index). Refusing a public feed only costs a title search and
// sending a private one gives away a credential, so anything that might
// hold a secret is refused: see docs/decisions.md, "AntennaPod import".
func ShareableURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !(Feed{URL: raw}).Web() || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	label, _, _ := strings.Cut(host, ".")
	if slices.Contains(privateWords, label) {
		return false
	}
	if _, email := provider.ScrubEmail(u.Path); email {
		return false
	}
	hexIDs := slices.Contains(hexIDHosts, host)
	for seg := range strings.SplitSeq(u.Path, "/") {
		if secretSegment(seg, hexIDs) {
			return false
		}
	}
	return true
}

// secretSegment reports whether a path segment names privacy or looks
// like a random token rather than a slug or a short ID: 16 or more hex
// digits (UUIDs included), a run of 20 or more letters and digits with
// a digit in it, or a run of 32 or more of anything alphanumeric.
func secretSegment(seg string, hexIDs bool) bool {
	seg = strings.TrimSuffix(seg, path.Ext(seg))
	runs := strings.FieldsFunc(strings.ToLower(seg), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if slices.ContainsFunc(runs, func(r string) bool { return slices.Contains(privateWords, r) }) {
		return true
	}
	if joined := strings.Join(runs, ""); len(joined) >= 16 && strings.Trim(joined, "0123456789abcdef") == "" {
		return !hexIDs
	}
	return slices.ContainsFunc(runs, func(r string) bool {
		return len(r) >= 32 || (len(r) >= 20 && strings.ContainsAny(r, "0123456789"))
	})
}
