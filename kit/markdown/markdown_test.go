package markdown

import (
	"html"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

func TestRender(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"", ""},
		{"Plain.", "<p>Plain.</p>"},
		{"One\nTwo\n\nThree", "<p>One<br>Two</p><p>Three</p>"},
		{"  indented\r\nwith CRLF  ", "<p>indented<br>with CRLF</p>"},
		{"*em* _em_ **strong** ~~gone~~", "<p><em>em</em> <em>em</em> <strong>strong</strong> <del>gone</del></p>"},
		{"**bold *and em* inside**", "<p><strong>bold <em>and em</em> inside</strong></p>"},
		{"*em with **strong** in it*", "<p><em>em with <strong>strong</strong> in it</em></p>"},
		{"*across\nlines*", "<p><em>across<br>lines</em></p>"},
		{"the twist: ||he was the ghost||", `<p>the twist: <span class="spoiler" tabindex="0">he was the ghost</span></p>`},
		{"||*nested* and ||no|| inside||", `<p><span class="spoiler" tabindex="0"><em>nested</em> and ||no</span> inside||</p>`},
		// What isn't markup stays as typed.
		{"snake_case_title and 2*3*4", "<p>snake_case_title and 2<em>3</em>4</p>"},
		{"a * b * c, ~one~, |pipe|, ***three***", "<p>a * b * c, ~one~, |pipe|, ***three***</p>"},
		{"**unclosed and *also", "<p>**unclosed and *also</p>"},
		{`\*not em\* and \- \[x\]`, `<p>*not em* and - [x]</p>`},
		{"# Not a heading\n```\ncode\n```\n`inline`", "<p># Not a heading<br>```<br>code<br>```<br>`inline`</p>"},
		{"![image](https://example.com/a.png)", `<p>!<a href="https://example.com/a.png" target="_blank" rel="noreferrer">image</a></p>`},
		// Lists.
		{"- one\n* two\n- three", "<ul><li>one</li><li>two</li><li>three</li></ul>"},
		{"Watched:\n1. first\n2) second", "<p>Watched:</p><ol><li>first</li><li>second</li></ol>"},
		{"3. third\n4. fourth", `<ol start="3"><li>third</li><li>fourth</li></ol>`},
		{"- a\n\n- b", "<ul><li>a</li><li>b</li></ul>"},
		{"- a\n  more of a\n    - flat\nafter", "<ul><li>a<br>more of a</li><li>flat</li></ul><p>after</p>"},
		{"- a\n1. b", "<ul><li>a</li></ul><ol><li>b</li></ol>"},
		{"-not a list\n1.not either\n-", "<p>-not a list<br>1.not either<br>-</p>"},
		// Quotes.
		{"> said\n> twice\n>\n> again\nafter", "<blockquote><p>said<br>twice</p><p>again</p></blockquote><p>after</p>"},
		{"> > not nested", "<blockquote><p>&gt; not nested</p></blockquote>"},
		{">", "<blockquote><p>&gt;</p></blockquote>"},
		// Links.
		{"[the review](https://example.com/r?a=1&b=2)", `<p><a href="https://example.com/r?a=1&amp;b=2" target="_blank" rel="noreferrer">the review</a></p>`},
		{"[**bold** label](http://example.com)", `<p><a href="http://example.com" target="_blank" rel="noreferrer"><strong>bold</strong> label</a></p>`},
		{"[https://a.example](https://b.example)", `<p><a href="https://b.example" target="_blank" rel="noreferrer">https://a.example</a></p>`},
		{"[wiki](https://en.wikipedia.org/wiki/Heat_(1995_film))", `<p><a href="https://en.wikipedia.org/wiki/Heat_(1995_film)" target="_blank" rel="noreferrer">wiki</a></p>`},
		{"<https://example.com/x>", `<p><a href="https://example.com/x" target="_blank" rel="noreferrer">https://example.com/x</a></p>`},
		{"see https://example.com/a_b.", `<p>see <a href="https://example.com/a_b" target="_blank" rel="noreferrer">https://example.com/a_b</a>.</p>`},
		{"(see https://example.com/a)", `<p>(see <a href="https://example.com/a" target="_blank" rel="noreferrer">https://example.com/a</a>)</p>`},
		{"**HTTPS://EXAMPLE.COM**", `<p><strong><a href="https://EXAMPLE.COM" target="_blank" rel="noreferrer">HTTPS://EXAMPLE.COM</a></strong></p>`},
		{"xhttps://example.com", "<p>xhttps://example.com</p>"},
	} {
		if got := string(Render(c.in)); got != c.want {
			t.Errorf("Render(%q)\n got %s\nwant %s", c.in, got, c.want)
		}
	}
}

// Hostile notes come out as text: no tag but this package's own, no
// link but an http(s) one, and nothing of the note dropped.
func TestHostile(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"<script>alert(1)</script>", "<p>&lt;script&gt;alert(1)&lt;/script&gt;</p>"},
		{`<img src=x onerror="alert(1)">`, "<p>&lt;img src=x onerror=&#34;alert(1)&#34;&gt;</p>"},
		{"<b>bold</b> &amp; &lt;", "<p>&lt;b&gt;bold&lt;/b&gt; &amp;amp; &amp;lt;</p>"},
		{"[x](javascript:alert(1))", "<p>[x](javascript:alert(1))</p>"},
		{"[x](JaVaScRiPt:alert(1))", "<p>[x](JaVaScRiPt:alert(1))</p>"},
		{"[x](data:text/html;base64,PHNjcmlwdD4=)", "<p>[x](data:text/html;base64,PHNjcmlwdD4=)</p>"},
		{"<javascript:alert(1)>", "<p>&lt;javascript:alert(1)&gt;</p>"},
		{"[x](/../../etc/passwd) [y](../up) [z](//evil.example/a) [w](/\\evil.example)", "<p>[x](/../../etc/passwd) [y](../up) [z](//evil.example/a) [w](/\\evil.example)</p>"},
		{"[x](https:evil.example) [y](https:///path) [z](https://user:pw@evil.example)", "<p>[x](https:evil.example) [y](https:///path) [z](https://user:pw@evil.example)</p>"},
		{"[x](https://evil.example\\@good.example)", "<p>[x](https://evil.example\\@good.example)</p>"},
		{"[x](https://ok.example/\"onmouseover=\"alert(1))", `<p><a href="https://ok.example/%22onmouseover=%22alert%281%29" target="_blank" rel="noreferrer">x</a></p>`},
		{"[x](https://ok.example/?q=\"><script>)", `<p>[x](<a href="https://ok.example/?q=" target="_blank" rel="noreferrer">https://ok.example/?q=</a>&#34;&gt;&lt;script&gt;)</p>`},
		{"https://ok.example/?q=\"onfocus=alert(1)", `<p><a href="https://ok.example/?q=&#34;onfocus=alert(1)" target="_blank" rel="noreferrer">https://ok.example/?q=&#34;onfocus=alert(1)</a></p>`},
		{"[x](ftp://files.example) mailto:a@b.example", "<p>[x](ftp://files.example) mailto:a@b.example</p>"},
		{"[x](https://ok.example/\x00)", "<p>[x](https://ok.example/\x00)</p>"},
		{"[**x](https://ok.example)**", `<p><a href="https://ok.example" target="_blank" rel="noreferrer">**x</a>**</p>`},
		{"*a [b* c](https://ok.example)", `<p><em>a [b</em> c](<a href="https://ok.example" target="_blank" rel="noreferrer">https://ok.example</a>)</p>`},
	} {
		got := string(Render(c.in))
		if got != c.want {
			t.Errorf("Render(%q)\n got %s\nwant %s", c.in, got, c.want)
		}
		if err := wellFormed(got); err != "" {
			t.Errorf("Render(%q): %s", c.in, err)
		}
	}
	long := "https://example.com/" + strings.Repeat("a", maxURL)
	if got := string(Render(long)); strings.Contains(got, "<a ") {
		t.Errorf("a URL past %d bytes is a link", maxURL)
	}
}

// Notes far past the form's cap, built to make a careless parser
// backtrack, still render in a moment.
func TestLinear(t *testing.T) {
	n := 200_000
	for name, in := range map[string]string{
		"openers":     strings.Repeat("*a _b ~~c ||d **e ", n/16),
		"brackets":    strings.Repeat("[", n),
		"bad links":   strings.Repeat("[a](", n/4),
		"parens":      "[a](" + strings.Repeat("(", n),
		"angles":      strings.Repeat("<a", n/2),
		"bare urls":   strings.Repeat("https://", n/8),
		"close paren": "https://example.com/" + strings.Repeat(")", n),
		"nesting":     strings.Repeat("*_**~~||", n/8) + "x" + strings.Repeat("||~~**_*", n/8),
		"escapes":     strings.Repeat(`\*`, n/2),
		"list lines":  strings.Repeat("- a\n  b\n\n", n/8),
		"quote lines": strings.Repeat("> a\n>\n", n/4),
	} {
		start := time.Now()
		out := Render(in)
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("%s: %v", name, d)
		}
		if err := wellFormed(string(out)); err != "" {
			t.Errorf("%s: %s", name, err)
		}
	}
}

func FuzzRender(f *testing.F) {
	for _, s := range []string{
		"*a* **b** ~~c~~ ||d|| _e_", "- a\n- b\n\n1. c\n> d", "[a](https://x.example/(b))",
		"<https://x.example>", "https://x.example/a).", "<script>", "[x](javascript:alert(1))",
		"||[**a||](https://x.example)**", `\\*a\*`, "*_**~~||a||~~**_*",
		"[x](https://x.example/\u212a)", // a Kelvin sign: the link encodes it, and it's no ASCII k
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		out := string(Render(in))
		if err := wellFormed(out); err != "" {
			t.Fatalf("Render(%q): %s", in, err)
		}
		if len(out) > 64*len(in)+64 {
			t.Fatalf("Render(%q): %d bytes", in, len(out))
		}
		// Markup is punctuation, so every letter typed is shown, in
		// order (a link's URL after its label), and none is made up.
		text, links := shown(out)
		if !subsequence(letters(in), letters(links)) {
			t.Fatalf("Render(%q) = %q drops letters", in, out)
		}
		if !subsequence(allLetters(text), allLetters(in)) {
			t.Fatalf("Render(%q) = %q makes up letters", in, out)
		}
	})
}

// FuzzEscaped checks that a line with every punctuation mark escaped
// shows as typed, with no markup.
func FuzzEscaped(f *testing.F) {
	for _, s := range []string{"*a* [b](https://x.example) <https://y.example>", "- item", "1. first", "> quote", "||spoiler||", `\*`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, line string) {
		if strings.ContainsAny(line, "\r\n") {
			return
		}
		var esc strings.Builder
		for i := range len(line) {
			if strings.IndexByte(punctuation, line[i]) >= 0 {
				esc.WriteByte('\\')
			}
			esc.WriteByte(line[i])
		}
		want := ""
		if text := strings.TrimLeft(strings.TrimRightFunc(line, unicode.IsSpace), " \t"); text != "" {
			want = "<p>" + html.EscapeString(text) + "</p>"
		}
		if got := string(Render(esc.String())); got != want {
			t.Fatalf("Render(%q) = %q, want %q", esc.String(), got, want)
		}
	})
}

var linkRE = regexp.MustCompile(`(?s)<a href="([^"]*)"[^>]*>(.*?)</a>`)

// shown is out's text, and its text with each link's URL after its label;
// a tag parts the bytes on either side, as in a browser.
func shown(out string) (text, links string) {
	text = html.UnescapeString(tagRE.ReplaceAllString(linkRE.ReplaceAllString(out, " $2 "), " "))
	links = html.UnescapeString(tagRE.ReplaceAllString(linkRE.ReplaceAllString(out, " $2 $1 "), " "))
	return text, links
}

// letters is s's ASCII letters, lowercased: a URL's scheme and host may
// come back in lower case, and anything else in it percent-encoded.
func letters(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c >= 'a' && c <= 'z' {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// allLetters is s's letters in any script, lowercased.
func allLetters(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

func subsequence(sub, s string) bool {
	for _, r := range sub {
		j := strings.IndexRune(s, r)
		if j < 0 {
			return false
		}
		s = s[j+utf8.RuneLen(r):]
	}
	return true
}

var (
	tagRE    = regexp.MustCompile(`<[^<>]*>`)
	anchorRE = regexp.MustCompile(`^<a href="([^"<>]*)" target="_blank" rel="noreferrer">$`)
	startRE  = regexp.MustCompile(`^<ol start="[0-9]{1,9}">$`)
)

// wellFormed checks out holds only the tags Render writes, balanced and
// nested as HTML allows, with no stray markup in its text and only
// http(s) links. It returns what's wrong, or "".
func wellFormed(out string) string {
	var stack []string
	in := func(names ...string) bool {
		if len(stack) == 0 {
			return names[0] == ""
		}
		for _, n := range names {
			if stack[len(stack)-1] == n {
				return true
			}
		}
		return false
	}
	inlineOK := func() bool { return len(stack) > 0 && !in("ul", "ol", "blockquote") }
	text := 0
	for _, loc := range tagRE.FindAllStringIndex(out, -1) {
		if strings.ContainsAny(out[text:loc[0]], `<>"`) {
			return "markup in text: " + out[text:loc[0]]
		}
		text = loc[1]
		tag := out[loc[0]:loc[1]]
		name := strings.Trim(strings.Fields(tag)[0], "</>")
		switch {
		case tag == "<br>":
			if !inlineOK() {
				return "<br> outside a paragraph"
			}
			continue
		case strings.HasPrefix(tag, "</"):
			if len(stack) == 0 || stack[len(stack)-1] != name || tag != "</"+name+">" {
				return "unbalanced " + tag
			}
			stack = stack[:len(stack)-1]
			continue
		case tag == "<p>":
			if !in("", "blockquote") {
				return "<p> nested"
			}
		case tag == "<ul>" || tag == "<ol>" || startRE.MatchString(tag) || tag == "<blockquote>":
			if !in("") {
				return tag + " nested"
			}
		case tag == "<li>":
			if !in("ul", "ol") {
				return "<li> outside a list"
			}
		case tag == "<em>" || tag == "<strong>" || tag == "<del>" || tag == `<span class="spoiler" tabindex="0">`:
			if !inlineOK() || name == "span" && slices.Contains(stack, "span") {
				return tag + " misplaced"
			}
		case anchorRE.MatchString(tag):
			if !inlineOK() || slices.Contains(stack, "a") {
				return "<a> misplaced"
			}
			u, err := url.Parse(html.UnescapeString(anchorRE.FindStringSubmatch(tag)[1]))
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
				return "bad link " + tag
			}
		default:
			return "unexpected tag " + tag
		}
		stack = append(stack, name)
	}
	if strings.ContainsAny(out[text:], `<>"`) {
		return "markup in text: " + out[text:]
	}
	if len(stack) > 0 {
		return "unclosed " + strings.Join(stack, " ")
	}
	return ""
}

func TestListItem(t *testing.T) {
	for _, c := range []struct {
		in    string
		kind  byte
		start int
		rest  string
	}{
		{"- x", 'u', 0, "x"},
		{"*\tx", 'u', 0, "x"},
		{"-  \t x", 'u', 0, "x"},
		{"- ", 0, 0, ""},
		{"-", 0, 0, ""},
		{"1. x", 'o', 1, "x"},
		{"1) x", 'o', 1, "x"},
		{"12.\tx", 'o', 12, "x"},
		{"1. ", 0, 0, ""},
		{"1.", 0, 0, ""},
		{"1.x", 0, 0, ""},
		{"1- x", 0, 0, ""},
		{"x. y", 0, 0, ""},
		{". y", 0, 0, ""},
		{"0. x", 'o', 0, "x"},
		{"9. x", 'o', 9, "x"},
		{"123456789. x", 'o', 123456789, "x"},
		{"1234567890. x", 0, 0, ""},
		{"/. x", 0, 0, ""},
		{":. x", 0, 0, ""},
	} {
		kind, start, rest, ok := listItem(c.in)
		if kind != c.kind || start != c.start || rest != c.rest || ok != (c.kind != 0) {
			t.Errorf("listItem(%q) = %q, %d, %q, %v", c.in, kind, start, rest, ok)
		}
	}
}

func TestWordByte(t *testing.T) {
	in := "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	for i := range 256 {
		c := byte(i)
		want := c >= 0x80 || strings.IndexByte(in, c) >= 0
		if got := wordByte(c); got != want {
			t.Errorf("wordByte(%q) = %v", c, got)
		}
	}
}

func TestBareURL(t *testing.T) {
	for _, c := range []struct {
		in    string
		start bool
		end   int
	}{
		{"http://a", true, 8},
		{"https://a", true, 9},
		{"HtTpS://a", true, 9},
		{"http://", false, 7},
		{"https://", false, 8},
		{"http:/", false, 6},
		{"https://a.b/c.", true, 13},
		{"https://a.b/c?!", true, 13},
		{"https://a.b/c,;:'\"*_~|", true, 13},
		{"https://a.b/c) x", true, 13},
		{"https://a.b/(c)) x", true, 15},
		{"https://a.b/(c))) x", true, 15},
		{"https://a.b/c)>", true, 13},
		{"https://a.b/c\td", true, 13},
		{"https://a.b/c\nd", true, 13},
		{"https://a.b/c<d", true, 13},
		{"https://a.b/c", true, 13},
		{"http://...", true, 7},
	} {
		if got := bareURLStart(c.in); got != c.start {
			t.Errorf("bareURLStart(%q) = %v", c.in, got)
		}
		if !c.start {
			continue
		}
		if got := bareURLEnd(c.in); got != c.end {
			t.Errorf("bareURLEnd(%q) = %d, want %d", c.in, got, c.end)
		}
	}
}

func TestSafeURL(t *testing.T) {
	pad := func(n int) string { return "https://example.com/" + strings.Repeat("a", n-len("https://example.com/")) }
	for _, c := range []struct {
		in string
		ok bool
	}{
		{pad(maxURL), true},
		{pad(maxURL + 1), false},
		{"https://example.com/a", true},
		{"https://example.com/\x1f", false},
		{"https://example.com/\x20", false},
		{"https://example.com/\x21", true},
		{"https://example.com/\x7e", true},
		{"https://example.com/\x7f", false},
		{"https://example.com/\x80", true},
		{"https://example.com/\\", false},
		{"https://example.com/\t", false},
		{"https://example.com/\n", false},
		{"\x00https://example.com", false},
		{"https://example.com", true},
		{"HTTP://example.com", true},
		{"ftp://example.com", false},
		{"https://", false},
		{"https:example.com", false},
		{"https://u@example.com", false},
		{"https://u:p@example.com", false},
		{"example.com", false},
		{"%zz", false},
		{"", false},
	} {
		href, ok := safeURL(c.in)
		if ok != c.ok || (!ok && href != "") {
			t.Errorf("safeURL(%q) = %q, %v", c.in, href, ok)
		}
	}
	if href, _ := safeURL("HTTP://example.com/a b"); href != "" {
		t.Errorf("space accepted: %q", href)
	}
}

func TestInlineEdges(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"[a](https://x.example)", `<p><a href="https://x.example" target="_blank" rel="noreferrer">a</a></p>`},
		{"[a]()", "<p>[a]()</p>"},
		{"[a]", "<p>[a]</p>"},
		{"[a](", "<p>[a](</p>"},
		{"[a](b", "<p>[a](b</p>"},
		{"[](https://x.example)", `<p>[](<a href="https://x.example" target="_blank" rel="noreferrer">https://x.example</a>)</p>`},
		{"[a\\]b](https://x.example)", `<p><a href="https://x.example" target="_blank" rel="noreferrer">a]b</a></p>`},
		{"[a(https://x.example)", `<p>[a(<a href="https://x.example" target="_blank" rel="noreferrer">https://x.example</a>)</p>`},
		{"<https://x.example", `<p>&lt;<a href="https://x.example" target="_blank" rel="noreferrer">https://x.example</a></p>`},
		{"<>", "<p>&lt;&gt;</p>"},
		{"<a>", "<p>&lt;a&gt;</p>"},
		{"<https://x.example>", `<p><a href="https://x.example" target="_blank" rel="noreferrer">https://x.example</a></p>`},
		{"a <https://x.example> b", `<p>a <a href="https://x.example" target="_blank" rel="noreferrer">https://x.example</a> b</p>`},
		{"x <https://x.example>y", `<p>x <a href="https://x.example" target="_blank" rel="noreferrer">https://x.example</a>y</p>`},
		{"https://x.example", `<p><a href="https://x.example" target="_blank" rel="noreferrer">https://x.example</a></p>`},
		{"a https://x.example b", `<p>a <a href="https://x.example" target="_blank" rel="noreferrer">https://x.example</a> b</p>`},
		{"-https://x.example", `<p>-<a href="https://x.example" target="_blank" rel="noreferrer">https://x.example</a></p>`},
		{"0https://x.example 9https://x.example Zhttps://x.example", "<p>0https://x.example 9https://x.example Zhttps://x.example</p>"},
		{"éhttps://x.example", "<p>éhttps://x.example</p>"},
		{"http:// x", "<p>http:// x</p>"},
		{"a https://u@x.example b", "<p>a https://u@x.example b</p>"},
		{"*a*b", "<p><em>a</em>b</p>"},
		{"a_b_", "<p>a_b_</p>"},
		{"_a_b", "<p>_a_b</p>"},
		{"_a_ b", "<p><em>a</em> b</p>"},
		{"_a_", "<p><em>a</em></p>"},
		{"0_a_ 9_a_ z_a_ Z_a_", "<p>0_a_ 9_a_ z_a_ Z_a_</p>"},
		{"_a_0 _a_9 _a_z _a_Z _a_é", "<p>_a_0 _a_9 _a_z _a_Z _a_é</p>"},
		{"*a *b*", "<p><em>a *b</em></p>"},
		{"*a\\*b*", "<p><em>a*b</em></p>"},
		{"*a\\", "<p>*a\\</p>"},
		{"\\", "<p>\\</p>"},
		{"a\\b", "<p>a\\b</p>"},
		{"*a* **b** ***c***", "<p><em>a</em> <strong>b</strong> ***c***</p>"},
		{"*", "<p>*</p>"},
		{"**", "<p>**</p>"},
		{"*a *", "<p>*a *</p>"},
		{"*a*", "<p><em>a</em></p>"},
		{"||a||", `<p><span class="spoiler" tabindex="0">a</span></p>`},
		{"|a||", "<p>|a||</p>"},
		{"||a|", "<p>||a|</p>"},
		{`\!x`, "<p>!x</p>"},
		{"- a\n\n  b", "<ul><li>a</li></ul><p>b</p>"},
		{"1", "<p>1</p>"},
		{"123", "<p>123</p>"},
		{"*a ||b|| c*", `<p><em>a <span class="spoiler" tabindex="0">b</span> c</em></p>`},
		{"||a ||b|| c||", `<p><span class="spoiler" tabindex="0">a ||b</span> c||</p>`},
	} {
		got := string(Render(c.in))
		if got != c.want {
			t.Errorf("Render(%q)\n got %s\nwant %s", c.in, got, c.want)
		}
		if err := wellFormed(got); err != "" {
			t.Errorf("Render(%q): %s", c.in, err)
		}
	}
}
