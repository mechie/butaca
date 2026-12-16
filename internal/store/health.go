package store

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/titles"
)

// The library health page's checks: what in the user's library looks
// wrong and can be fixed by hand. Each only reads; the page links to
// where each item is fixed. Every check starts from the user's own rows
// (library_entries by user_id, people by user_id), so its cost follows
// their library, not the server's.

// The health checks, in the order the page shows them.
const (
	HealthDates  = "dates"  // passes dated in the future or in a year before the work came out
	HealthPeople = "people" // two people who are likely one
	HealthTwice  = "twice"  // two entries that are likely the same work
	HealthCovers = "covers" // works entered by hand with no cover
)

// HealthChecks are the checks, in the page's order.
var HealthChecks = []string{HealthDates, HealthPeople, HealthTwice, HealthCovers}

// openMatch is the SQL for "the work (alias w) is one of the user's
// (alias e) imports still waiting on its match": the review queue has it,
// so the health page leaves it there.
const openMatch = `EXISTS (SELECT 1 FROM matches m WHERE m.user_id = e.user_id AND m.work_id = w.id
	AND m.status IN ('pending', 'review'))`

// OddPass is a pass with a date that can't be right: in the future, or
// in a year before the work (or the pass's season) came out. Within its
// release year a pass may be early (a festival, a preview), so only the
// year counts.
type OddPass struct {
	PassID, EntryID   int64
	Type, Title       string // the title in the viewer's language
	Cover             string
	Season            int // the season's number, for a season's pass
	Started, Finished fuzzy.Date
	Release           fuzzy.Date // the work's or season's, when the pass is before it
	Future            bool       // a date is after today
}

// OddPasses lists the window w of the user's passes dated after today,
// or starting in a year before what they're of came out, by title, and
// counts them.
func (s *Store) OddPasses(ctx context.Context, userID int64, today fuzzy.Date, w Window) ([]OddPass, int, error) {
	// first is the pass's earliest date: its start, else its finish.
	const first = `coalesce(nullif(started, ''), nullif(finished, ''))`
	odd := `WITH dated AS (
		SELECT p.id, e.id AS entry_id, w.type, ` + shownTitle(ctx, "w") + ` AS title, coalesce(w.cover_path, '') AS cover,
			coalesce(sw.sort_index, 0) AS season, coalesce(p.started, '') AS started, coalesce(p.finished, '') AS finished,
			coalesce(sw.release_date, w.release_date, '') AS released,
			coalesce(p.started > substr(?2, 1, length(p.started)), 0) OR coalesce(p.finished > substr(?2, 1, length(p.finished)), 0) AS future
		FROM library_entries e
		JOIN works w ON w.id = e.work_id
		JOIN passes p ON p.entry_id = e.id AND p.deleted_at IS NULL
		LEFT JOIN works sw ON sw.id = p.season_work_id
		WHERE e.user_id = ?1 AND e.deleted_at IS NULL),
	odd AS (SELECT * FROM dated WHERE future OR released <> '' AND substr(` + first + `, 1, 4) < substr(released, 1, 4))`
	var total int
	if err := s.q(ctx).QueryRowContext(ctx, odd+` SELECT count(*) FROM odd`, userID, string(today)).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return nil, 0, nil
	}
	limit, largs := w.sql()
	list, err := queryList(ctx, s.q(ctx), func(r scanner) (OddPass, error) {
		var p OddPass
		var started, finished, release string
		err := r.Scan(&p.PassID, &p.EntryID, &p.Type, &p.Title, &p.Cover, &p.Season, &started, &finished, &release, &p.Future)
		p.Started, p.Finished = fuzzy.Date(started), fuzzy.Date(finished)
		if !p.Future {
			p.Release = fuzzy.Date(release)
		}
		return p, err
	}, odd+` SELECT * FROM odd ORDER BY title COLLATE NOCASE, season, id`+limit, append([]any{userID, string(today)}, largs...)...)
	return list, total, err
}

// PeoplePair is two of the user's people who are likely one: their names
// fold alike (case, accents, punctuation), or Alias, one of AliasOf's
// aliases, is the other's name. Merging From into Into keeps the one the user
// has more with.
type PeoplePair struct {
	Into, From     PersonSummary
	Alias, AliasOf string // the alias, and whose it is
}

// LikelySamePeople lists pairs of the user's people who are likely one
// person, Into's name first.
func (s *Store) LikelySamePeople(ctx context.Context, userID int64) ([]PeoplePair, error) {
	people, err := s.People(ctx, userID)
	if err != nil {
		return nil, err
	}
	byName := map[string][]int{}
	for i, p := range people {
		k := titles.Plain(p.Name)
		byName[k] = append(byName[k], i)
	}
	seen := map[[2]int64]bool{}
	var pairs []PeoplePair
	add := func(a, b int, alias string) {
		if a == b {
			return
		}
		into, from := people[a], people[b]
		if used(from) > used(into) || used(from) == used(into) && from.ID < into.ID {
			into, from = from, into
		}
		key := [2]int64{min(into.ID, from.ID), max(into.ID, from.ID)}
		if seen[key] {
			return
		}
		seen[key] = true
		pair := PeoplePair{Into: into, From: from}
		if alias != "" {
			pair.Alias, pair.AliasOf = alias, people[a].Name
		}
		pairs = append(pairs, pair)
	}
	for _, same := range byName {
		for i, a := range same {
			for _, b := range same[i+1:] {
				add(a, b, "")
			}
		}
	}
	for a, p := range people {
		for _, al := range p.Aliases {
			for _, b := range byName[titles.Plain(al)] {
				add(a, b, al)
			}
		}
	}
	slices.SortFunc(pairs, func(x, y PeoplePair) int {
		return cmp.Or(strings.Compare(titles.Plain(x.Into.Name), titles.Plain(y.Into.Name)), cmp.Compare(x.Into.ID, y.Into.ID),
			cmp.Compare(x.From.ID, y.From.ID))
	})
	return pairs, nil
}

// used is how much the user has logged with a person.
func used(p PersonSummary) int { return p.Together + p.Recommended }

// EntryPair is two of the user's entries that look like the same work.
type EntryPair struct{ A, B Entry }

// LikelySameEntries lists pairs of the user's live entries that look
// like the same work: the same type, a title (or original title) that
// folds alike, and no two different release years. A custom work still
// waiting in the review queue is left to it. A pair has its custom entry
// first, then the one added later.
func (s *Store) LikelySameEntries(ctx context.Context, userID int64) ([]EntryPair, error) {
	entries, err := queryList(ctx, s.q(ctx), scanEntry, entrySelect(ctx)+`
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND NOT `+openMatch+` ORDER BY e.id`, userID)
	if err != nil {
		return nil, err
	}
	byKey := map[string][]int{}
	for i, e := range entries {
		keys := map[string]bool{}
		for _, t := range []string{e.Work.Title, e.Work.OriginalTitle} {
			if k := titles.Fold(t); k != "" && !keys[k] {
				keys[k] = true
				byKey[e.Work.Type+"\x00"+k] = append(byKey[e.Work.Type+"\x00"+k], i)
			}
		}
	}
	seen := map[[2]int]bool{}
	var pairs []EntryPair
	for _, same := range byKey {
		for i, a := range same {
			for _, b := range same[i+1:] {
				if seen[[2]int{a, b}] {
					continue
				}
				seen[[2]int{a, b}] = true
				x, y := entries[a], entries[b]
				if xy, yy := x.Work.ReleaseDate.Year(), y.Work.ReleaseDate.Year(); xy != 0 && yy != 0 && xy != yy {
					continue
				}
				if y.Work.IsCustom && !x.Work.IsCustom {
					x, y = y, x
				}
				pairs = append(pairs, EntryPair{x, y})
			}
		}
	}
	slices.SortFunc(pairs, func(x, y EntryPair) int {
		return cmp.Or(strings.Compare(titles.Fold(x.A.Work.Shown()), titles.Fold(y.A.Work.Shown())), cmp.Compare(x.A.ID, y.A.ID),
			cmp.Compare(x.B.ID, y.B.ID))
	})
	return pairs, nil
}

// CoverlessEntries lists the window w of the user's entries on works
// they entered by hand with no cover, by title, and counts them: those of
// a type that usually has one (not live events or others), unless they
// wait in the review queue, whose match brings one. A provider work's
// cover comes with it.
func (s *Store) CoverlessEntries(ctx context.Context, userID int64, w Window) ([]Entry, int, error) {
	return s.healthEntries(ctx, userID, `w.is_custom = 1 AND w.cover_path IS NULL
		AND w.type NOT IN ('live_event', 'other') AND NOT `+openMatch, w)
}

// healthEntries lists the window w of the user's live entries matching
// where (an SQL condition on e and w, a constant), by title, and counts
// them all.
func (s *Store) healthEntries(ctx context.Context, userID int64, where string, w Window) ([]Entry, int, error) {
	from := ` WHERE e.user_id = ? AND e.deleted_at IS NULL AND ` + where
	var total int
	if err := s.q(ctx).QueryRowContext(ctx, `SELECT count(*) FROM library_entries e JOIN works w ON w.id = e.work_id`+from, userID).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return nil, 0, nil
	}
	limit, largs := w.sql()
	list, err := queryList(ctx, s.q(ctx), scanEntry, entrySelect(ctx)+from+` ORDER BY `+byTitle(ctx, "w")+`, e.id`+limit,
		append([]any{userID}, largs...)...)
	return list, total, err
}
