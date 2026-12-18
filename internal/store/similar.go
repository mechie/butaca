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
	q := [2]string{titles.Fold(title), titles.Plain(title)}
	short := len([]rune(q[1])) < 3 // only the same title, then
	entries, err := queryList(ctx, s.q(ctx), scanEntry, entrySelect(ctx)+`
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND (? = '' OR w.type = ?)`, userID, typ, typ)
	if err != nil {
		return nil, err
	}
	type hit struct {
		e    Entry
		rank int
		key  string // the shown title, folded once for the sort
	}
	var hits []hit
	for _, e := range entries {
		best := -1
		for _, t := range []string{e.Work.Title, e.Work.OriginalTitle, e.Work.LocalTitle} {
			if r := titleMatch(q, title, t); r >= 0 && (best < 0 || r < best) {
				best = r
			}
		}
		if best == 0 || best > 0 && !short {
			hits = append(hits, hit{e, best, titles.Fold(e.Work.Shown())})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int {
		if a.rank != b.rank {
			return a.rank - b.rank
		}
		return strings.Compare(a.key, b.key)
	})
	var out []Entry
	for _, h := range hits[:min(len(hits), limit)] {
		out = append(out, h.e)
	}
	return out, nil
}

// titleMatch ranks how well a work's title t matches the query (q folded
// and plain, raw as typed): 0 the same, 1 one starts the other, 2 the
// same up to a subtitle, 3 a word of t starts with q; -1 no match. Folded
// titles find "Final Fantasy VII" from "final fantasy 7"; plain ones find
// it from "VII", and "The Lighthouse" from "the li", as they're typed.
// A query of only punctuation ("!") matches only itself.
func titleMatch(q [2]string, raw, t string) int {
	if q[1] == "" {
		if raw = strings.TrimSpace(raw); raw != "" && strings.TrimSpace(t) == raw {
			return 0
		}
		return -1
	}
	best := -1
	for i, c := range [2]string{titles.Fold(t), titles.Plain(t)} {
		r := -1
		switch {
		case c == "" || q[i] == "":
		case c == q[i]:
			r = 0
		case strings.HasPrefix(c, q[i]) || strings.HasPrefix(q[i], c+" "):
			r = 1
		case titles.Fold(titles.Main(t)) == titles.Fold(titles.Main(raw)):
			r = 2
		case strings.Contains(" "+c, " "+q[i]):
			r = 3
		}
		if r >= 0 && (best < 0 || r < best) {
			best = r
		}
	}
	return best
}
