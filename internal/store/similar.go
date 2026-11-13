package store

import (
	"context"
	"slices"
	"strings"
	"unicode"
)

// Similar returns the user's live entries whose title looks like title:
// the same once case, accents, punctuation and a leading article are set
// aside; one starting with the other (a subtitle added or left out, or a
// title still being typed); or the same up to a subtitle (":", " - ").
// Then those with a word starting with it. Of type typ unless "", best
// first, at most limit. It looks at every title a work has (original,
// the viewer's language), and asks no provider.
func (s *Store) Similar(ctx context.Context, userID int64, typ, title string, limit int) ([]Entry, error) {
	q := foldTitle(title)
	if len([]rune(q)) < 3 {
		return nil, nil
	}
	entries, err := queryList(ctx, s.DB, scanEntry, entrySelect(ctx)+`
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND (? = '' OR w.type = ?)`, userID, typ, typ)
	if err != nil {
		return nil, err
	}
	type hit struct {
		e    Entry
		rank int
	}
	var hits []hit
	for _, e := range entries {
		best := -1
		for _, t := range []string{e.Work.Title, e.Work.OriginalTitle, e.Work.LocalTitle} {
			if r := titleMatch(q, title, t); r >= 0 && (best < 0 || r < best) {
				best = r
			}
		}
		if best >= 0 {
			hits = append(hits, hit{e, best})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int {
		if a.rank != b.rank {
			return a.rank - b.rank
		}
		return strings.Compare(foldTitle(a.e.Work.Shown()), foldTitle(b.e.Work.Shown()))
	})
	var out []Entry
	for _, h := range hits[:min(len(hits), limit)] {
		out = append(out, h.e)
	}
	return out, nil
}

// titleMatch ranks how well a work's title t matches the query (folded
// q, raw raw): 0 the same, 1 one starts the other, 2 the same up to a
// subtitle, 3 a word of t starts with q; -1 no match.
func titleMatch(q, raw, t string) int {
	c := foldTitle(t)
	switch {
	case c == "":
		return -1
	case c == q:
		return 0
	case strings.HasPrefix(c, q) || strings.HasPrefix(q, c+" "):
		return 1
	case foldTitle(mainTitle(t)) == foldTitle(mainTitle(raw)):
		return 2
	case strings.Contains(" "+c, " "+q):
		return 3
	}
	return -1
}

// mainTitle is a title without its subtitle.
func mainTitle(t string) string {
	for _, sep := range []string{":", " - ", " – ", " — "} {
		if i := strings.Index(t, sep); i > 0 {
			t = t[:i]
		}
	}
	return t
}

// articles are the leading words set aside: English, Catalan, Spanish.
var articles = []string{"the", "a", "an", "el", "la", "els", "les", "un", "una", "los", "las"}

// foldTitle lowers a title, takes the accents off its letters, turns
// punctuation into spaces and drops a leading article.
func foldTitle(t string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(t) {
		if f, ok := accents[r]; ok {
			b.WriteString(f)
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else if r == '\'' || r == '’' {
			b.WriteRune('\'')
		} else {
			b.WriteRune(' ')
		}
	}
	words := strings.Fields(b.String())
	if len(words) > 1 && slices.Contains(articles, words[0]) {
		words = words[1:]
	}
	if len(words) > 0 && strings.HasPrefix(words[0], "l'") && len(words[0]) > 2 {
		words[0] = words[0][2:]
	}
	return strings.ReplaceAll(strings.Join(words, " "), "'", "")
}

var accents = map[rune]string{}

func init() {
	for base, marked := range map[string]string{
		"a": "àáâãäåā", "c": "çćč", "e": "èéêëēė", "i": "ìíîïī", "n": "ñń", "o": "òóôõöøō",
		"u": "ùúûüū", "y": "ýÿ", "s": "śšß", "z": "źżž", "l": "ł", "ae": "æ", "oe": "œ",
	} {
		for _, r := range marked {
			accents[r] = base
		}
	}
	accents['ß'] = "ss"
	accents['·'] = "" // Catalan l·l
}
