package store

import (
	"context"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/titles"
)

// Similar returns the user's live entries whose title looks like title:
// the same once case, accents, punctuation and a leading article are set
// aside; one starting with the other (a subtitle added or left out, or a
// title still being typed); or the same up to a subtitle (":", " - ").
// Then those with a word starting with it. Of type typ unless "", best
// first, at most limit. It looks at every title a work has (original,
// the viewer's language), and asks no provider.
func (s *Store) Similar(ctx context.Context, userID int64, typ, title string, limit int) ([]Entry, error) {
	q := titles.Fold(title)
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
		return strings.Compare(titles.Fold(a.e.Work.Shown()), titles.Fold(b.e.Work.Shown()))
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
	c := titles.Fold(t)
	switch {
	case c == "":
		return -1
	case c == q:
		return 0
	case strings.HasPrefix(c, q) || strings.HasPrefix(q, c+" "):
		return 1
	case titles.Fold(titles.Main(t)) == titles.Fold(titles.Main(raw)):
		return 2
	case strings.Contains(" "+c, " "+q):
		return 3
	}
	return -1
}
