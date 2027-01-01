package provider

import (
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

// spaces, in a class, are the characters unicode.IsSpace takes: \s has only
// ASCII's, and a title can have a no-break space.
const spaces = `\s\v\x{85}\p{Z}`

// anyURL matches a URL of any scheme. Its group is cut's.
var anyURL = regexp.MustCompile(`()[\w+.-]*://[^` + spaces + `]*`)

// feedAddress matches the feed's address at host h in a title, with or
// without a scheme, and the rest of its word. The host alone can be the
// show's name, so it needs a path, a query, a fragment or a login. Its
// groups are cut's.
func feedAddress(h string) *regexp.Regexp {
	host := regexp.QuoteMeta(h)
	// address is the host and what follows it, which in a query or fragment
	// goes up to a letter or digit, or it's punctuation: "Who Owns
	// Example.com?". Brackets can be either's (cut).
	address := host + `\.?(?::\d*)?(?:/|[?#]([!#-/:;=?@\\^_|~\x60\[\]{}<>]*)[\pL\pN_])`
	// A login has a character that ends an email address, as the ":" of a
	// password; ScrubEmail takes out the others, but for those at a host
	// with no dot. A word set right against a login goes with it, as
	// nothing tells it from a user name.
	const word = `[^` + spaces + `]`
	login := word + `*[@:,;'")\]}>]` + word + `*@`
	if !strings.Contains(h, ".") {
		login = word + `+@`
	}
	// What's before it in the word doesn't end in a letter or digit, or it's
	// another host, but for the letters of scripts with no capitals, as some
	// are written without spaces. \b knows only A to Z.
	// A "-" or "." does go, though "not-example.com" is another host too: a
	// title can end in one, and what follows can be a token.
	return regexp.MustCompile(`(?i)(?:^|[` + spaces + `])(?:` + login + `()(?:www\.)?` + host + `|(?:` + word + `*?[^\p{Lu}\p{Ll}\pN` + spaces + `])??()` + address + `)` + word + `*`)
}

// ScrubTitle takes out of a title bound for a provider the email addresses
// and the URLs in it, and its feed's address without the "https://" too, as
// each can be a private feed's. It reports whether there were any.
func ScrubTitle(title, feedURL string) (string, bool) {
	out := lessURLs(title, feedURL)
	if out != title {
		// What set the address apart from the title goes with it.
		mark := func(marks string) func(rune) bool {
			return func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(marks, r) }
		}
		out = strings.TrimRightFunc(strings.TrimFunc(out, mark("-–—:|·,")), mark("-–—:|·,([{<"))
	}
	out, email := ScrubEmail(out)
	return out, email || out != title
}

// HoldsURL reports whether a title has a URL in it or its feed's address,
// which an email address alone isn't.
func HoldsURL(title, feedURL string) bool { return lessURLs(title, feedURL) != title }

// lessURLs takes the URLs and the feed's address out of a title.
func lessURLs(title, feedURL string) string {
	out := cut(title, anyURL)
	for _, h := range slices.Compact(FeedHosts(feedURL)) {
		// Most titles don't name it, and feedAddress is slow to compile.
		if regexp.MustCompile(`(?i)` + regexp.QuoteMeta(h)).MatchString(out) {
			out = cut(out, feedAddress(h))
		}
	}
	return out
}

// cut takes re's matches out of s, with the brackets around them if they're
// in some, and what's right after those when it can still be the address's.
// re's first group, or its second, is where the address starts. The third is
// the marks its query starts with: a bracket there whose other half is outside
// the address is the title's, as in "(Who Owns Example.com?)A Story", and then
// it's all the title's.
func cut(s string, re *regexp.Regexp) string {
	var cuts [][2]int
	pairs := bracketPairs(s)
	for pos := 0; ; {
		m := re.FindStringSubmatchIndex(s[pos:])
		if m == nil {
			break
		}
		for i := range m {
			if m[i] >= 0 {
				m[i] += pos
			}
		}
		from, to, at := m[0], m[1], m[2]
		if at < 0 {
			at = m[4]
			if slices.ContainsFunc(pairs, func(p [2]int) bool {
				return p[0] < at && m[6] < p[1] && p[1] <= m[7] || m[6] <= p[0] && p[0] < m[7] && m[1] < p[1]
			}) {
				pos = m[7]
				continue
			}
		}
		pos = to
		if i := slices.IndexFunc(pairs, func(p [2]int) bool { return p[0] < at && at < p[1] }); i >= 0 {
			from = min(from, pairs[i][0])
			if closed := pairs[i][1]; closed > to || !strings.ContainsFunc(s[closed:to], isWord) {
				to = closed
			}
		}
		cuts = append(cuts, [2]int{from, to})
	}
	if cuts == nil {
		return s
	}
	// The brackets around one can hold others.
	slices.SortFunc(cuts, func(a, b [2]int) int { return a[0] - b[0] })
	apart := cuts[:1]
	for _, c := range cuts[1:] {
		if last := &apart[len(apart)-1]; c[0] < last[1] {
			last[1] = max(last[1], c[1])
		} else {
			apart = append(apart, c)
		}
	}
	var out strings.Builder
	end := 0
	for _, c := range apart {
		out.WriteString(strings.TrimRightFunc(s[end:c[0]], unicode.IsSpace))
		end = c[1]
		// What's left on both sides stays apart, or it'd read as one word.
		if next, _ := utf8.DecodeRuneInString(s[end:]); !unicode.IsSpace(next) && !strings.ContainsRune(",.;:!?)]}>\uFFFD", next) {
			out.WriteByte(' ')
		}
	}
	return out.String() + s[end:]
}

func isWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }

// bracketPairs are where each pair of brackets starts and ends in s, the
// inner ones first. One that was never closed is left out ("I <3 this").
func bracketPairs(s string) [][2]int {
	const opens, closes = "([{<", ")]}>"
	var open []int
	var count [len(opens)]int // of each kind open
	var pairs [][2]int
	for i, r := range s {
		if k := strings.IndexRune(opens, r); k >= 0 {
			open = append(open, i)
			count[k]++
		} else if k := strings.IndexRune(closes, r); k >= 0 && count[k] > 0 {
			for closed := false; !closed; {
				last := open[len(open)-1]
				open = open[:len(open)-1]
				count[strings.IndexByte(opens, s[last])]--
				if closed = s[last] == opens[k]; closed {
					pairs = append(pairs, [2]int{last, i + 1})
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
