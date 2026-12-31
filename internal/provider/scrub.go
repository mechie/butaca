package provider

import (
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/net/idna"
)

var (
	bracketedURL = regexp.MustCompile(bracketed(inBrackets + `://`))
	bareURL      = regexp.MustCompile(`()[\w+.-]*://\S*`)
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
// login. For an address not alone in its brackets, an empty group marks
// where the host starts.
func feedAddress(h string) *regexp.Regexp {
	host := regexp.QuoteMeta(h)
	// address is the host and what follows it, which in a query or fragment
	// goes up to a letter or digit, or it's punctuation: "Who Owns
	// Example.com?". Bare, that can have brackets too, opened and closed
	// again in it, as in "?[]=1". Others are the title's, as in "(Who Owns
	// Example.com?)A Story".
	address := func(brackets string) string {
		return host + `\.?(?::\d*)?(?:/|[?#][!#-'*-/:;=?@\\^_|~\x60]*(?:[\pL\pN_]` + brackets + `))`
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
	// A "-" or "." does go, though "not-example.com" is another host too: a
	// title can end in one, and what follows can be a token.
	bare := address(`|[(\[{<]\S*(?:[\pL\pN_]\S*[)\]}>]|[)\]}>]\S*[\pL\pN_])`)
	return regexp.MustCompile(`(?i)` +
		bracketed(`(?:(?:`+inBrackets+`[^\p{Lu}\p{Ll}\pN()\[\]{}<>])?`+address("")+`|`+inBrackets+login+`(?:www\.)?`+host+`)`) +
		`|(?:^|\s)(?:(?:\S*[^\p{Lu}\p{Ll}\pN\s])?()` + bare + `|` + bareLogin + `()(?:www\.)?` + host + `)\S*`)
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
	out := cutBare(bracketedURL.ReplaceAllString(title, ""), bareURL)
	for _, h := range slices.Compact(FeedHosts(feedURL)) {
		// Most titles don't name it, and feedAddress is slow to compile.
		if regexp.MustCompile(`(?i)` + regexp.QuoteMeta(h)).MatchString(out) {
			out = cutBare(out, feedAddress(h))
		}
	}
	return out
}

// cutBare takes re's matches out of s. One with an empty group can still be
// inside brackets that have others in them, as an address can: those around
// the group go too.
func cutBare(s string, re *regexp.Regexp) string {
	matches := re.FindAllStringSubmatchIndex(s, -1)
	if matches == nil {
		return s
	}
	pairs := bracketPairs(s)
	var out strings.Builder
	end := 0 // of what was cut last
	for _, m := range matches {
		from, to := m[0], m[1]
		if at := slices.Max(m[2:]); at >= 0 {
			if i := slices.IndexFunc(pairs, func(p [2]int) bool { return p[0] < at && at < p[1] }); i >= 0 {
				from, to = min(from, pairs[i][0]), max(to, pairs[i][1])
			}
		}
		if from > end {
			out.WriteString(strings.TrimRight(s[end:from], " "))
		}
		end = max(end, to)
	}
	return out.String() + s[end:]
}

// bracketPairs are where each pair of brackets starts and ends in s, the
// inner ones first. One that was never closed is left out ("I <3 this").
func bracketPairs(s string) [][2]int {
	const opens, closes = "([{<", ")]}>"
	var open []int
	var pairs [][2]int
	for i, r := range s {
		if strings.ContainsRune(opens, r) {
			open = append(open, i)
		} else if k := strings.IndexRune(closes, r); k >= 0 {
			for j := len(open) - 1; j >= 0; j-- {
				if s[open[j]] == opens[k] {
					pairs = append(pairs, [2]int{open[j], i + 1})
					open = open[:j]
					break
				}
			}
		}
	}
	return pairs
}

// FeedHosts are the feed URL's host with its port and without, as BareHost
// has them, and as "xn--…" and in its own letters when it has any beyond
// a to z; none for a feed that isn't on the web.
func FeedHosts(feedURL string) []string {
	u, err := url.Parse(feedURL)
	if err != nil || u.Hostname() == "" {
		return nil
	}
	// Not Hostname, which has an IPv6 address without its brackets.
	host := strings.TrimSuffix(u.Host, ":"+u.Port())
	port := u.Host[len(host):]
	hosts := []string{BareHost(u.Host), BareHost(host)}
	for _, spell := range []func(string) (string, error){idna.ToASCII, idna.ToUnicode} {
		if h, err := spell(hosts[1]); err == nil && h != hosts[1] {
			hosts = append(hosts, h+port, h)
		}
	}
	return hosts
}

// BareHost is a host in lower case, less "www." and a trailing dot.
func BareHost(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	if host, port, err := net.SplitHostPort(h); err == nil {
		return net.JoinHostPort(BareHost(host), port)
	}
	return strings.TrimPrefix(strings.TrimSuffix(h, "."), "www.")
}
