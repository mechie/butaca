// Package titles folds titles and names into the form they are compared
// in: matching imported works to providers and finding what is already in
// a library both rely on it.
package titles

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Fold is Plain, then reads roman numerals as numbers and drops a
// leading article, elided ("L'Hivern") or not, unless it is the whole
// title: two titles that fold alike are the same title.
func Fold(s string) string {
	s = lower(s)
	for _, p := range []string{"l'", "l’"} {
		if rest, ok := strings.CutPrefix(s, p); ok && strings.TrimSpace(fold(rest, false)) != "" {
			s = rest
			break
		}
	}
	ts := numbered(s)
	if len(ts) > 1 && articles[ts[0]] {
		ts = ts[1:]
	}
	return strings.Join(ts, " ")
}

// Numbered is Plain, then reads roman numerals as numbers. It keeps a
// leading article, which can be all that tells two games apart.
func Numbered(s string) string { return strings.Join(numbered(lower(s)), " ") }

// Roman is a title from Numbered with its numbers, 2 to 20, as roman
// numerals.
func Roman(s string) string {
	ts := strings.Fields(s)
	for i, t := range ts {
		if r, ok := toRoman[t]; ok {
			ts[i] = r
		}
	}
	return strings.Join(ts, " ")
}

func numbered(s string) []string {
	ts := strings.Fields(fold(s, false))
	for i, t := range ts {
		if n, ok := roman[t]; ok {
			ts[i] = n
		}
	}
	return ts
}

// Plain lowercases a title, takes the accents off its letters, reads "&"
// as "and" and turns punctuation into spaces (apostrophes and the
// Catalan "·" vanish: "Ocean's" is "oceans", "Cel·la" is "cella"). It
// keeps every word, as someone typing the title would.
func Plain(s string) string {
	return strings.Join(strings.Fields(fold(lower(s), false)), " ")
}

// Search is what someone typed to find titles or names in a list.
type Search struct {
	words []string // each folded, what's inside it kept together ("x-men" is "x men")
	raw   string
}

// NewSearch reads a search as typed. Its words are what stands between
// spaces, each folded as a title is (plainTyped), but for a space at an end
// where it has punctuation: "C++" ends a word there, as it does in a title.
func NewSearch(q string) Search { return search(q, strings.Fields(q)) }

// NewPhrase is a search for all of q together, its words in the order
// typed, for a lookup that takes the one title found as the one meant:
// "The Thing" isn't "Something in the Water".
func NewPhrase(q string) Search { return search(q, []string{strings.TrimSpace(q)}) }

func search(q string, words []string) Search {
	s := Search{raw: strings.TrimSpace(q)}
	for _, w := range words {
		f := fold(typed(w), false)
		p := strings.Join(strings.Fields(f), " ")
		if p == "" {
			continue
		}
		if strings.HasPrefix(f, " ") {
			p = " " + p
		}
		if strings.HasSuffix(f, " ") {
			p += " "
		}
		s.words = append(s.words, p)
	}
	return s
}

// In reports whether title holds every word of s, in any order, each
// anywhere in it ("anima" is in "L'Ànima"). A search of only punctuation
// is in the titles that have it as typed.
func (s Search) In(title string) bool {
	if len(s.words) == 0 {
		return strings.Contains(title, s.raw)
	}
	title = " " + plainTyped(title) + " "
	return !slices.ContainsFunc(s.words, func(w string) bool { return !strings.Contains(title, w) })
}

// Caseless is the one form a title or a name has whatever its capitals,
// those of any alphabet, and spaces. Accents stay. It isn't always lower
// case: a Greek word ends in another σ there.
func Caseless(s string) string {
	return strings.Map(func(r rune) rune {
		first := r
		for o := unicode.SimpleFold(r); o != r; o = unicode.SimpleFold(o) {
			first = min(first, o)
		}
		return first
	}, norm.NFD.String(strings.Join(strings.Fields(s), " "))) // some letters are one character only in lower case
}

// Same reports, for each title, whether it's q but for case, accents and
// punctuation (plainTyped). Nothing is the same as only punctuation.
func Same(q string) func(title string) bool {
	q = plainTyped(q)
	return func(title string) bool { return q != "" && plainTyped(title) == q }
}

// typed is lower, with letters that have one capital made one: "ΛΌΓΟΣ" is
// "λόγος", whose last σ is another, and "SHADOW" is "ſhadow". lower leaves
// them, as what Library health was told is no problem is kept by Plain's
// form.
func typed(s string) string {
	return lower(strings.Map(func(r rune) rune {
		if unicode.IsMark(r) {
			return r // the iota under a Greek letter has the letter's capital
		}
		return unicode.ToLower(unicode.ToUpper(r))
	}, s))
}

// plainTyped is Plain, from typed.
func plainTyped(s string) string { return strings.Join(strings.Fields(fold(typed(s), false)), " ") }

// Names folds a list of people's names ("Ana Ruiz, Kim and Lee Ortega")
// and splits it into one name each.
func Names(s string) []string {
	var out []string
	for _, part := range strings.Split(fold(lower(s), true), ",") {
		for name := range strings.SplitSeq(" "+strings.Join(strings.Fields(part), " ")+" ", " and ") {
			if name = strings.TrimSpace(name); name != "" {
				out = append(out, name)
			}
		}
	}
	return out
}

func fold(s string, commas bool) string {
	var b strings.Builder
	var prev rune
	for _, r := range s {
		// "·" and "`" join a word only after a Latin letter ("cel·la"):
		// Greek's ano teleia and varia are the same characters once
		// normalized, and part words.
		join := (r != '·' && r != '`') || !unicode.IsLetter(prev) || unicode.Is(unicode.Latin, prev)
		if !unicode.IsMark(r) {
			prev = r
		}
		switch {
		case join && (r == '\'' || r == '’' || r == '`' || r == '‘' || r == '·'):
		case r == '&':
			b.WriteString(" and ")
		case r == ',' && commas:
			b.WriteRune(',')
		case unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r):
			if f, ok := folds[r]; ok {
				b.WriteString(f)
			} else {
				b.WriteRune(r)
			}
		default:
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// lower lowercases s and takes the accents off its Latin letters, however
// they were written: as one letter ("é") or as a letter and a mark after
// it (Unicode's decomposed form, as some sources send titles). Marks on
// other scripts' letters stay, as part of the word, composed as one
// letter where Unicode has one: there a mark can be what tells two words
// apart ("мой", "мои").
func lower(s string) string {
	s = strings.ToLower(s)
	ascii := true
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf { //nomutant:conditionals-boundary after ToLower the first non-ASCII byte starts a rune: 0xC2 or above, never 0x80
			ascii = false
			break
		}
	}
	if ascii {
		return s
	}
	var b strings.Builder
	var base rune
	for _, r := range norm.NFD.String(s) {
		if !unicode.IsMark(r) {
			base = r
		} else if unicode.Is(unicode.Mn, r) && unicode.Is(unicode.Latin, base) {
			continue
		}
		b.WriteRune(r)
	}
	return norm.NFC.String(b.String())
}

var separators = []string{":", " - ", " – ", " — "}

// cut finds the earliest subtitle separator past the start of s.
func cut(s string) (at, width int) {
	at = -1
	for _, sep := range separators {
		if i := strings.Index(s, sep); i > 0 && (at < 0 || i < at) {
			at, width = i, len(sep)
		}
	}
	return at, width
}

// Main is a title without its subtitle: the part before the first ":"
// or dash, or the whole title when it has none.
func Main(s string) string {
	if at, _ := cut(s); at > 0 {
		return s[:at]
	}
	return s
}

// Subtitle is the part of a title after the first ":" or dash, or "".
func Subtitle(s string) string {
	if at, width := cut(s); at > 0 {
		return strings.TrimLeft(s[at+width:], ":-–— ")
	}
	return ""
}

// articles are dropped from the start of a title (English, Catalan,
// Spanish, French, Italian). German's are left out: "die" is an English
// word ("Die Hard").
var articles = map[string]bool{
	"the": true, "a": true, "an": true,
	"el": true, "la": true, "els": true, "les": true, "l": true, "un": true, "una": true,
	"los": true, "las": true, "le": true, "il": true, "lo": true,
}

// roman numerals that are read as numbers, II to XX (not I, V or X:
// words too).
var roman = map[string]string{
	"ii": "2", "iii": "3", "iv": "4", "vi": "6", "vii": "7", "viii": "8", "ix": "9",
	"xi": "11", "xii": "12", "xiii": "13", "xiv": "14", "xv": "15", "xvi": "16", "xvii": "17",
	"xviii": "18", "xix": "19", "xx": "20",
}

var toRoman = func() map[string]string {
	m := make(map[string]string, len(roman))
	for r, n := range roman {
		m[n] = r
	}
	return m
}()

// folds maps the Latin letters that Unicode doesn't write as a letter and
// an accent to plain ones (lower takes the accents off the others).
var folds = map[rune]string{
	'ß': "ss", 'æ': "ae", 'œ': "oe", 'ø': "o", 'ł': "l", 'đ': "d", 'þ': "th",
	'ı': "i", 'ŉ': "n", 'ŀ': "l", 'ħ': "h",
}
