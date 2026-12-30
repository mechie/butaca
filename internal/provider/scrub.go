package provider

import (
	"net"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

var (
	bracketedURL = regexp.MustCompile(bracketed(inBrackets + `://`))
	bareURL      = regexp.MustCompile(`[\w+.-]*://\S*`)
)

// inBrackets is a pattern for text with no bracket in it.
const inBrackets = `[^()\[\]{}<>]*`

// bracketed is a pattern for text in brackets, them included, that starts
// with the pattern start.
func bracketed(start string) string {
	return `\s*[(\[{<]` + start + inBrackets + `[)\]}>]`
}

// feedAddress matches the feed's address at host h in a title, with or
// without a scheme, and the rest of its word or brackets. The host alone
// can be the show's name, so it needs a path, a query, a fragment or a
// login.
func feedAddress(h string) *regexp.Regexp {
	host := regexp.QuoteMeta(h)
	// address is the host and what follows it. A query or fragment is what
	// a URL can hold up to a letter or digit, or it's punctuation: "Who
	// Owns Example.com?". open are the brackets it can have too.
	address := func(open string) string {
		return host + `\.?(?::\d*)?(?:/|[?#][!#-'*-/:;=?@\\^_|~\x60` + open + `]*[\pL\pN_])`
	}
	// A login has a character that ends an email address, as the ":" of a
	// password; ScrubEmail takes out the others, but for those at a host
	// with no dot. A word set right against a login goes with it, as
	// nothing tells it from a user name.
	not := `[@:,;'"]`
	login, bareLogin := not+`[^\s()\[\]{}<>]*@`, `\S*(?:`+not+`|[)\]}>])\S*@`
	if !strings.Contains(h, ".") {
		login, bareLogin = `[^\s()\[\]{}<>]@`, `\S+@`
	}
	// What's before it in the word or brackets doesn't end in a letter or
	// digit, or it's another host, but for the letters of scripts with no
	// capitals, as some are written without spaces. \b knows only A to Z.
	return regexp.MustCompile(`(?i)` +
		bracketed(`(?:(?:`+inBrackets+`[^\p{Lu}\p{Ll}\pN()\[\]{}<>])?`+address("")+`|`+inBrackets+login+`(?:www\.)?`+host+`)`) +
		`|(?:^|\s)(?:(?:\S*[^\p{Lu}\p{Ll}\pN\s])?` + address(`(\[{<`) + `|` + bareLogin + `(?:www\.)?` + host + `)\S*`)
}

// ScrubTitle takes out of a title bound for a provider the email addresses
// and the URLs in it, and its feed's address without the "https://" too, as
// each can be a private feed's. It reports whether there were any.
func ScrubTitle(title, feedURL string) (string, bool) {
	out := lessURLs(title, feedURL)
	if out != title {
		// What set the address apart from the title goes with it.
		out = strings.TrimRight(strings.TrimFunc(out, func(r rune) bool {
			return unicode.IsSpace(r) || strings.ContainsRune("-–—:|·,", r)
		}), " -–—:|·,([{<")
	}
	out, email := ScrubEmail(out)
	return out, email || out != title
}

// HoldsURL reports whether a title has a URL in it or its feed's address,
// which an email address alone isn't.
func HoldsURL(title, feedURL string) bool { return lessURLs(title, feedURL) != title }

// lessURLs takes the URLs and the feed's address out of a title.
func lessURLs(title, feedURL string) string {
	out := bareURL.ReplaceAllString(bracketedURL.ReplaceAllString(title, ""), "")
	for _, h := range FeedHosts(feedURL) {
		out = feedAddress(h).ReplaceAllString(out, "")
	}
	return out
}

// FeedHosts are the feed URL's host with its port and without, as BareHost
// has them; none for a feed that isn't on the web.
func FeedHosts(feedURL string) []string {
	u, err := url.Parse(feedURL)
	if err != nil || u.Hostname() == "" {
		return nil
	}
	// Not Hostname, which has an IPv6 address without its brackets.
	return []string{BareHost(u.Host), BareHost(strings.TrimSuffix(u.Host, ":"+u.Port()))}
}

// BareHost is a host in lower case, less "www." and a trailing dot.
func BareHost(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	if host, port, err := net.SplitHostPort(h); err == nil {
		return net.JoinHostPort(BareHost(host), port)
	}
	return strings.TrimPrefix(strings.TrimSuffix(h, "."), "www.")
}
