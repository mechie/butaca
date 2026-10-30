package match

import (
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/mechie/butaca/internal/store"
)

// Scoring. A candidate's score is its title similarity (0 to 1) adjusted
// by what else is known: year, when the user consumed it, and the
// creator. See docs/decisions.md, "Matching imported works".
const (
	// AutoAccept is the score a candidate needs to be accepted without
	// review: an identical title (1.0) with no evidence against it, or a
	// near-identical one backed by the year or creator.
	AutoAccept = 0.9
	// Margin is how far the best candidate must be ahead of the next one
	// from the same provider: two same-titled works (a film and its
	// remake) with nothing to tell them apart go to review.
	Margin = 0.1
	// subtitleFactor discounts a match on the part of a title before its
	// subtitle ("Dune" against "Dune: Part Two"), so that alone stays
	// under AutoAccept.
	subtitleFactor = 0.88

	yearExact   = 0.10 // same release year
	yearNear    = 0.05 // one year off (festival screenings, regional releases)
	yearFar     = -0.15
	yearTooLate = -0.30 // released over a year after the user consumed it
	creatorHit  = 0.10
	creatorMiss = -0.10
)

// Subject is what's known about the work being matched.
type Subject struct {
	Type      string
	Titles    []string // the work's title first, then other titles
	Year      int      // release year, if known
	FirstSeen int      // earliest year consumed, if any
	Creator   string
}

// SubjectOf builds the subject of a match row.
func SubjectOf(m store.Match) Subject {
	s := Subject{Type: m.Type, Titles: append([]string{m.Title}, m.Hints.AltTitles...), Year: m.Hints.Year,
		FirstSeen: m.FirstSeen, Creator: m.Hints.Creator}
	if s.Year == 0 {
		s.Year = m.Release.Year()
	}
	return s
}

// Score rates how well a candidate fits the subject.
func Score(s Subject, c store.MatchCandidate) float64 {
	best := 0.0
	for _, a := range s.Titles {
		for _, b := range []string{c.Title, c.OriginalTitle} {
			if a != "" && b != "" {
				best = max(best, TitleSimilarity(a, b))
			}
		}
	}
	score := best
	cy := c.ReleaseDate.Year()
	if s.Year > 0 && cy > 0 {
		switch d := abs(s.Year - cy); {
		case d == 0:
			score += yearExact
		case d == 1:
			score += yearNear
		case d > 2:
			score += yearFar
		}
	}
	if s.FirstSeen > 0 && cy > s.FirstSeen+1 {
		score += yearTooLate
	}
	if s.Creator != "" && c.Hint != "" && creatorTyped[s.Type] {
		if creatorMatches(s.Creator, c.Hint) {
			score += creatorHit
		} else {
			score += creatorMiss
		}
	}
	return math.Round(max(score, 0)*100) / 100
}

// creatorTyped are the types whose candidate hints name the creator
// (author, podcast host, board game designer); a game's hint is its
// platforms.
var creatorTyped = map[string]bool{"book": true, "comic": true, "podcast": true, "board_game": true}

// creatorMatches reports whether a surname of the creator (as the Keep
// line gave it, maybe several joined by "and" or commas) is in the hint.
func creatorMatches(creator, hint string) bool {
	in := tokens(normalize(hint, false))
	for _, name := range strings.FieldsFunc(normalize(creator, false), func(r rune) bool { return r == ',' }) {
		for part := range strings.SplitSeq(name, " and ") {
			ts := tokens(part)
			if len(ts) > 0 && slices.Contains(in, ts[len(ts)-1]) {
				return true
			}
		}
	}
	return false
}

// TitleSimilarity compares two titles from 0 (nothing alike) to 1 (the
// same once case, accents, punctuation and a leading article are set
// aside). It averages an edit-distance ratio of the sorted words with a
// word-set ratio, so word order matters little and an extra word costs
// less than a different one. A match on the part before a subtitle
// counts, discounted.
func TitleSimilarity(a, b string) float64 {
	na, nb := normalize(a, true), normalize(b, true)
	if na == "" || nb == "" {
		return 0
	}
	sim := similarity(na, nb)
	for _, pair := range [][2]string{{mainTitle(a), b}, {a, mainTitle(b)}} {
		if ma, mb := normalize(pair[0], true), normalize(pair[1], true); ma != "" && mb != "" && (ma != na || mb != nb) {
			sim = max(sim, subtitleFactor*similarity(ma, mb))
		}
	}
	return sim
}

func similarity(a, b string) float64 {
	if a == b {
		return 1
	}
	ta, tb := tokens(a), tokens(b)
	sorted := ratio(strings.Join(sortedCopy(ta), " "), strings.Join(sortedCopy(tb), " "))
	return (sorted + setRatio(ta, tb)) / 2
}

// mainTitle is the title before a subtitle separator, or "".
func mainTitle(s string) string {
	for _, sep := range []string{":", " - ", " – ", " — "} {
		if i := strings.Index(s, sep); i > 0 {
			return s[:i]
		}
	}
	return ""
}

// setRatio compares the words both titles share plus each one's own, the
// way token-set matching does: a title that adds words to the other
// scores well, one that swaps words doesn't.
func setRatio(a, b []string) float64 {
	var both, onlyA, onlyB []string
	inB := map[string]bool{}
	for _, t := range b {
		inB[t] = true
	}
	inA := map[string]bool{}
	for _, t := range a {
		inA[t] = true
		if inB[t] {
			both = append(both, t)
		} else {
			onlyA = append(onlyA, t)
		}
	}
	for _, t := range b {
		if !inA[t] {
			onlyB = append(onlyB, t)
		}
	}
	if len(both) == 0 {
		return ratio(strings.Join(sortedCopy(a), " "), strings.Join(sortedCopy(b), " "))
	}
	common := strings.Join(dedupSorted(both), " ")
	withA := strings.TrimSpace(common + " " + strings.Join(dedupSorted(onlyA), " "))
	withB := strings.TrimSpace(common + " " + strings.Join(dedupSorted(onlyB), " "))
	// Unlike plain token-set matching, the shared words alone don't count
	// as a full match: "Dune" is not "Dune Messiah".
	return max(ratio(withA, withB), (ratio(common, withA)+ratio(common, withB))/2)
}

func sortedCopy(s []string) []string {
	c := slices.Clone(s)
	slices.Sort(c)
	return c
}

func dedupSorted(s []string) []string {
	return slices.Compact(sortedCopy(s))
}

// ratio is 1 minus the edit distance over the longer length, in runes.
func ratio(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	n := max(len(ra), len(rb))
	if n == 0 {
		return 1
	}
	return 1 - float64(levenshtein(ra, rb))/float64(n)
}

func levenshtein(a, b []rune) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

func tokens(s string) []string { return strings.Fields(s) }

// articles are dropped from the start of a title (English, Spanish,
// Catalan, French, Italian, German).
var articles = map[string]bool{
	"the": true, "a": true, "an": true,
	"el": true, "la": true, "los": true, "las": true, "els": true, "les": true, "l": true,
	"le": true, "il": true, "lo": true, "der": true, "die": true, "das": true,
}

// roman numerals that are read as numbers (not I, V or X: words too).
var roman = map[string]string{"ii": "2", "iii": "3", "iv": "4", "vi": "6", "vii": "7", "viii": "8", "ix": "9"}

// normalize lowercases, folds accents, reads "&" as "and", turns
// punctuation into spaces (apostrophes vanish: "Ocean's" is "oceans"),
// and, for titles, reads roman numerals as numbers and drops a leading
// article. Commas are kept when title is false (names lists).
func normalize(s string, title bool) string {
	var b strings.Builder
	s = strings.ToLower(s)
	if title {
		// "L'Avenir": the elided article goes with its apostrophe.
		for _, p := range []string{"l'", "l’"} {
			if rest, ok := strings.CutPrefix(s, p); ok {
				s = rest
			}
		}
	}
	for _, r := range s {
		switch {
		case r == '\'' || r == '’' || r == '`' || r == '‘':
		case r == '&':
			b.WriteString(" and ")
		case r == ',' && !title:
			b.WriteRune(',')
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if f, ok := folds[r]; ok {
				b.WriteString(f)
			} else {
				b.WriteRune(r)
			}
		default:
			b.WriteByte(' ')
		}
	}
	ts := strings.Fields(b.String())
	if title {
		for i, t := range ts {
			if n, ok := roman[t]; ok {
				ts[i] = n
			}
		}
		if len(ts) > 1 && articles[ts[0]] {
			ts = ts[1:]
		}
	}
	return strings.Join(ts, " ")
}

// folds maps accented Latin letters to plain ones (the standard library
// has no Unicode normalization; these cover the languages the lists use).
var folds = func() map[rune]string {
	m := map[rune]string{'ß': "ss", 'æ': "ae", 'œ': "oe", 'ø': "o", 'ł': "l", 'đ': "d", 'þ': "th"}
	for plain, accented := range map[string]string{
		"a": "àáâãäåāăą", "c": "çćĉċč", "e": "èéêëēĕėęě", "i": "ìíîïĩīĭįı", "n": "ñńņňŉ",
		"o": "òóôõöōŏő", "u": "ùúûüũūŭůűų", "y": "ýÿŷ", "s": "śŝşšș", "z": "źżž", "g": "ĝğġģ",
		"d": "ď", "l": "ĺļľŀ", "r": "ŕŗř", "t": "ţťț", "h": "ĥħ", "j": "ĵ", "k": "ķ", "w": "ŵ",
	} {
		for _, r := range accented {
			m[r] = plain
		}
	}
	return m
}()

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
