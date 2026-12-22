// Package markdown renders the subset of Markdown that notes may use:
// paragraphs whose newlines are line breaks, flat bullet and numbered
// lists, quotes, emphasis, strong, strikethrough, spoilers and links to
// http(s) URLs. Anything else, raw HTML included, is shown as typed.
//
// The output holds only the tags written in this file, and every piece of
// the note's text is escaped. Rendering is linear in the note's length.
package markdown

import (
	"html"
	"html/template"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

// Render turns a note into HTML.
func Render(src string) template.HTML {
	src = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(src)
	var r renderer
	for line := range strings.SplitSeq(src, "\n") {
		r.line(strings.TrimRightFunc(line, unicode.IsSpace))
	}
	r.endPara()
	r.endQuote()
	r.endList()
	return template.HTML(r.b.String()) // #nosec G203 -- escaped text and this package's own tags only
}

type renderer struct {
	b     strings.Builder
	para  []string
	quote []string // its lines; "" separates paragraphs
	list  byte     // 'u' or 'o' while a list is open
	start int
	items [][]string
	gap   bool // a blank line since the list's last item
}

func (r *renderer) line(s string) {
	body := strings.TrimLeft(s, " \t")
	if body == "" {
		r.endPara()
		r.endQuote()
		r.gap = r.list != 0
		return
	}
	if kind, n, rest, ok := listItem(body); ok {
		r.endPara()
		r.endQuote()
		if r.list != kind {
			r.endList()
			r.list, r.start = kind, n
		}
		r.items = append(r.items, []string{rest})
		r.gap = false
		return
	}
	if r.list != 0 && len(body) < len(s) && !r.gap {
		last := &r.items[len(r.items)-1]
		*last = append(*last, body)
		return
	}
	r.endList()
	if q, ok := strings.CutPrefix(body, ">"); ok {
		r.endPara()
		r.quote = append(r.quote, strings.TrimLeft(q, " \t"))
		return
	}
	r.endQuote()
	r.para = append(r.para, body)
}

// listItem reads "- x", "* x", "1. x" and "1) x".
func listItem(s string) (kind byte, start int, rest string, ok bool) {
	if len(s) > 2 && (s[0] == '-' || s[0] == '*') && (s[1] == ' ' || s[1] == '\t') {
		return 'u', 0, strings.TrimLeft(s[2:], " \t"), true
	}
	i := 0
	for i < len(s) && i < 9 && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 || len(s) < i+3 || (s[i] != '.' && s[i] != ')') || (s[i+1] != ' ' && s[i+1] != '\t') {
		return 0, 0, "", false
	}
	n, _ := strconv.Atoi(s[:i])
	return 'o', n, strings.TrimLeft(s[i+2:], " \t"), true
}

func (r *renderer) endPara() {
	if len(r.para) == 0 {
		return
	}
	r.paragraph(r.para)
	r.para = nil
}

func (r *renderer) paragraph(lines []string) {
	r.b.WriteString("<p>")
	inline(&r.b, strings.Join(lines, "\n"), 0, 0)
	r.b.WriteString("</p>")
}

func (r *renderer) endQuote() {
	if len(r.quote) == 0 {
		return
	}
	r.b.WriteString("<blockquote>")
	wrote, from := false, 0
	for i := 0; i <= len(r.quote); i++ {
		if i == len(r.quote) || r.quote[i] == "" {
			if i > from {
				r.paragraph(r.quote[from:i])
				wrote = true
			}
			from = i + 1
		}
	}
	if !wrote {
		r.b.WriteString("<p>&gt;</p>")
	}
	r.b.WriteString("</blockquote>")
	r.quote = nil
}

func (r *renderer) endList() {
	if r.list == 0 {
		return
	}
	switch {
	case r.list == 'u':
		r.b.WriteString("<ul>")
	case r.start == 1:
		r.b.WriteString("<ol>")
	default:
		r.b.WriteString(`<ol start="` + strconv.Itoa(r.start) + `">`)
	}
	for _, item := range r.items {
		r.b.WriteString("<li>")
		inline(&r.b, strings.Join(item, "\n"), 0, 0)
		r.b.WriteString("</li>")
	}
	if r.list == 'u' {
		r.b.WriteString("</ul>")
	} else {
		r.b.WriteString("</ol>")
	}
	r.list, r.items, r.gap = 0, nil, false
}

type flags uint8

const (
	inLink flags = 1 << iota
	inSpoiler
)

// maxDepth bounds how deeply inline markup nests.
const maxDepth = 8

var spans = map[string][2]string{
	"*":  {"<em>", "</em>"},
	"_":  {"<em>", "</em>"},
	"**": {"<strong>", "</strong>"},
	"~~": {"<del>", "</del>"},
	"||": {`<span class="spoiler" tabindex="0">`, "</span>"},
}

// inline writes s's text with its emphasis, spoilers and links. Each
// span is rendered from the text between its delimiters, so tags always
// close in order.
func inline(b *strings.Builder, s string, depth int, f flags) {
	text := 0
	flush := func(to int) {
		writeText(b, s[text:to])
	}
	noCloser := map[string]bool{} // a delimiter with no closer here has none further on either
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && strings.IndexByte(punctuation, s[i+1]) >= 0:
			flush(i)
			writeText(b, s[i+1:i+2])
			i += 2
			text = i
			continue
		case f&inLink == 0 && c == '[':
			if label, raw, end, ok := link(s, i); ok {
				flush(i)
				if href, ok := safeURL(raw); ok {
					anchor(b, href, func() { inline(b, label, depth+1, f|inLink) })
				} else {
					writeText(b, s[i:end])
				}
				i, text = end, end
				continue
			}
		case f&inLink == 0 && c == '<':
			if end := strings.IndexAny(s[i+1:], "<> \t\n"); end > 0 && s[i+1+end] == '>' {
				if href, ok := safeURL(s[i+1 : i+1+end]); ok {
					flush(i)
					anchor(b, href, func() { writeText(b, s[i+1:i+1+end]) })
					i = i + end + 2
					text = i
					continue
				}
			}
		case f&inLink == 0 && (c == 'h' || c == 'H') && (i == 0 || !wordByte(s[i-1])) && bareURLStart(s[i:]):
			end := i + bareURLEnd(s[i:])
			if href, ok := safeURL(s[i:end]); ok {
				flush(i)
				anchor(b, href, func() { writeText(b, s[i:end]) })
				text = end
			}
			i = end
			continue
		case c == '*' || c == '_' || c == '~' || c == '|':
			run := runLength(s, i)
			delim := s[i : i+run]
			tags, known := spans[delim]
			if !known || depth >= maxDepth || (c == '|' && f&inSpoiler != 0) || noCloser[delim] || !opens(s, i, run) {
				i += run
				continue
			}
			j := closer(s, i+run+1, delim)
			if j < 0 {
				noCloser[delim] = true
				i += run
				continue
			}
			flush(i)
			b.WriteString(tags[0])
			inner := f
			if c == '|' {
				inner |= inSpoiler
			}
			inline(b, s[i+run:j], depth+1, inner)
			b.WriteString(tags[1])
			i = j + run
			text = i
			continue
		}
		i++
	}
	flush(len(s))
}

const punctuation = "!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~"

func writeText(b *strings.Builder, s string) {
	b.WriteString(strings.ReplaceAll(html.EscapeString(s), "\n", "<br>"))
}

func anchor(b *strings.Builder, href string, label func()) {
	b.WriteString(`<a href="` + html.EscapeString(href) + `" target="_blank" rel="noreferrer">`)
	label()
	b.WriteString("</a>")
}

func runLength(s string, i int) int {
	n := 1
	for i+n < len(s) && s[i+n] == s[i] {
		n++
	}
	return n
}

func space(c byte) bool { return c == ' ' || c == '\t' || c == '\n' }

// wordByte is a letter or digit; any byte of a multi-byte character counts.
func wordByte(c byte) bool {
	return c >= 0x80 || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// opens says whether the run of delimiters at s[i:i+n] can open a span:
// something other than a space follows it, and an underscore doesn't sit
// inside a word.
func opens(s string, i, n int) bool {
	if i+n >= len(s) || space(s[i+n]) {
		return false
	}
	return s[i] != '_' || i == 0 || !wordByte(s[i-1])
}

// closer finds the run equal to delim, from s[from:], that closes a span:
// not escaped, after something other than a space, and an underscore not
// inside a word. Runs of other lengths are skipped whole.
func closer(s string, from int, delim string) int {
	for j := from; j < len(s); {
		switch {
		case s[j] == '\\':
			j += 2
		case s[j] == delim[0]:
			n := runLength(s, j)
			if n == len(delim) && !space(s[j-1]) && (delim != "_" || j+n == len(s) || !wordByte(s[j+n])) {
				return j
			}
			j += n
		default:
			j++
		}
	}
	return -1
}

// link reads "[label](url)" at s[i]. A label holds no brackets and a URL
// no spaces, brackets or angle brackets; parentheses in it must balance.
func link(s string, i int) (label, raw string, end int, ok bool) {
	j := i + 1
	for ; j < len(s) && s[j] != ']'; j++ {
		switch s[j] {
		case '\\':
			j++
		case '[':
			return "", "", 0, false
		}
	}
	if j == i+1 || j+1 >= len(s) || s[j+1] != '(' {
		return "", "", 0, false
	}
	open := 0
	for k := j + 2; k < len(s); k++ {
		switch s[k] {
		case ' ', '\t', '\n', '[', ']', '<', '>':
			return "", "", 0, false
		case '(':
			open++
		case ')':
			if open == 0 {
				return s[i+1 : j], s[j+2 : k], k + 1, true
			}
			open--
		}
	}
	return "", "", 0, false
}

func bareURLStart(s string) bool {
	for _, p := range []string{"http://", "https://"} {
		if len(s) > len(p) && strings.EqualFold(s[:len(p)], p) {
			return true
		}
	}
	return false
}

// bareURLEnd is where a bare URL at the start of s ends: at a space or
// an angle bracket, less any trailing punctuation and closing parentheses
// it didn't open.
func bareURLEnd(s string) int {
	end := strings.IndexAny(s, " \t\n<>")
	if end < 0 {
		end = len(s)
	}
	opened, closed := strings.Count(s[:end], "("), strings.Count(s[:end], ")")
	for ; end > 0; end-- {
		switch c := s[end-1]; {
		case c == ')' && closed > opened:
			closed--
		case c == ')' || strings.IndexByte(".,;:!?'\"*_~|", c) < 0:
			return end
		}
	}
	return end
}

// maxURL is far past any link worth keeping in a note.
const maxURL = 2048

// safeURL is raw as an href when it's an http(s) URL with a host and no
// credentials, written back from its parsed form; ok is false otherwise.
func safeURL(raw string) (href string, ok bool) {
	if len(raw) > maxURL {
		return "", false
	}
	for i := range len(raw) {
		if c := raw[i]; c <= ' ' || c == 0x7f || c == '\\' {
			return "", false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.Hostname() == "" {
		return "", false
	}
	if s := strings.ToLower(u.Scheme); s != "http" && s != "https" {
		return "", false
	}
	return u.String(), true
}
