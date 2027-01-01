package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/titles"
)

// The library health page's checks: what in the user's library looks
// wrong and can be fixed by hand. Each only reads; the page links to
// where each item is fixed. Every check starts from the user's own rows
// (library_entries by user_id, people by user_id), so its cost follows
// their library, not the server's.
//
// A problem the user says isn't one is dismissed (health_dismissals),
// with a fingerprint of what made it one: each check lists its open
// problems or its dismissed ones, and a dismissal whose fingerprint no
// longer matches counts for nothing, so the problem shows again.

// The health checks, in the order the page shows them.
const (
	HealthDates  = "dates"  // passes dated in the future or in a year before the work came out
	HealthPeople = "people" // two people who are likely one
	HealthTwice  = "twice"  // two entries that are likely the same work
	HealthCovers = "covers" // works entered by hand with no cover
	// HealthUnmarked: games with every Steam achievement unlocked, and
	// passes, none marked 100%.
	HealthUnmarked = "unmarked"
	HealthUnlogged = "unlogged" // games played on Steam with no pass
	HealthPlaytime = "playtime" // games whose hours differ from Steam's
	// HealthSteamDates: games whose playthrough lacks a month Steam knows.
	HealthSteamDates = "steam_dates"
	HealthSplit      = "split" // playthroughs with a long break
	// HealthNoStore: playthroughs that don't say their store, of games
	// owned on one.
	HealthNoStore = "no_store"
)

// HealthChecks are the checks, in the page's order.
var HealthChecks = []string{HealthDates, HealthPeople, HealthTwice, HealthCovers, HealthUnmarked, HealthUnlogged, HealthPlaytime, HealthSteamDates, HealthSplit, HealthNoStore}

// HealthCount is how many problems a check found: Open, and Dismissed,
// those the user said aren't ones.
type HealthCount struct{ Open, Dismissed int }

// Of is the count of the open problems, or of the dismissed ones.
func (c HealthCount) Of(dismissed bool) int {
	if dismissed {
		return c.Dismissed
	}
	return c.Open
}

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
	Release           fuzzy.Date // the work's or season's
	// What's wrong with each date: after today, or in a year before
	// Release.
	StartedAhead, FinishedAhead bool
	StartedEarly, FinishedEarly bool
	fingerprint                 string
}

// oddSQL is the query naming the user's (?1) odd passes on today (?2),
// those matching where (a constant condition on p, e and w) only: odd,
// with each one's fingerprint and whether it's dismissed.
func oddSQL(ctx context.Context, where string) string {
	// first is the pass's earliest date: its start, else its finish.
	const first = `coalesce(nullif(started, ''), nullif(finished, ''))`
	const future = `(started_ahead OR finished_ahead)`
	ahead := func(date string) string {
		return `coalesce(p.` + date + ` > substr(?2, 1, length(p.` + date + `)), 0) AS ` + date + `_ahead`
	}
	early := func(date string) string {
		return date + ` <> '' AND released <> '' AND substr(` + date + `, 1, 4) < substr(released, 1, 4) AS ` + date + `_early`
	}
	return `WITH dated AS (
		SELECT p.id, e.id AS entry_id, w.type, ` + shownTitle(ctx, "w") + ` AS title, coalesce(w.cover_path, '') AS cover,
			coalesce(sw.sort_index, 0) AS season, coalesce(p.started, '') AS started, coalesce(p.finished, '') AS finished,
			coalesce(sw.release_date, w.release_date, '') AS released,
			` + ahead("started") + `, ` + ahead("finished") + `
		FROM library_entries e
		JOIN works w ON w.id = e.work_id
		JOIN passes p ON p.entry_id = e.id AND p.deleted_at IS NULL
		LEFT JOIN works sw ON sw.id = p.season_work_id
		WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND NOT ` + openMatch + ` AND ` + where + `),
	found AS (SELECT *, ` + early("started") + `, ` + early("finished") + `, CASE WHEN ` + future + ` THEN json_array('future', started, finished)
			ELSE json_array(substr(` + first + `, 1, 4), substr(released, 1, 4)) END AS fingerprint
		FROM dated WHERE ` + future + ` OR released <> '' AND substr(` + first + `, 1, 4) < substr(released, 1, 4)),
	odd AS (SELECT *, EXISTS (SELECT 1 FROM health_dismissals hd WHERE hd.user_id = ?1 AND hd.problem = 'dates'
			AND hd.pass_id = found.id AND hd.deleted_at IS NULL AND hd.fingerprint = found.fingerprint) AS dismissed FROM found)`
}

func scanOddPass(r scanner) (OddPass, error) {
	var p OddPass
	var started, finished, release string
	var dismissed bool
	err := r.Scan(&p.PassID, &p.EntryID, &p.Type, &p.Title, &p.Cover, &p.Season, &started, &finished, &release,
		&p.StartedAhead, &p.FinishedAhead, &p.StartedEarly, &p.FinishedEarly, &p.fingerprint, &dismissed)
	p.Started, p.Finished, p.Release = fuzzy.Date(started), fuzzy.Date(finished), fuzzy.Date(release)
	return p, err
}

// OddPasses lists the window w of the user's passes dated after today,
// or starting in a year before what they're of came out, by title: the
// open ones, or the dismissed. It counts both.
func (s *Store) OddPasses(ctx context.Context, userID int64, today fuzzy.Date, dismissed bool, w Window) ([]OddPass, HealthCount, error) {
	odd := oddSQL(ctx, "1")
	var n HealthCount
	if err := s.q(ctx).QueryRowContext(ctx, odd+` SELECT coalesce(sum(NOT dismissed), 0), coalesce(sum(dismissed), 0) FROM odd`,
		userID, string(today)).Scan(&n.Open, &n.Dismissed); err != nil {
		return nil, n, err
	}
	if n.Of(dismissed) == 0 {
		return nil, n, nil
	}
	limit, largs := w.sql()
	list, err := queryList(ctx, s.q(ctx), scanOddPass, odd+` SELECT * FROM odd WHERE dismissed = ?3 ORDER BY title COLLATE NOCASE, season, id`+limit,
		append([]any{userID, string(today), dismissed}, largs...)...)
	return list, n, err
}

// PeoplePair is two of the user's people who are likely one: their names
// fold alike (case, accents, punctuation), or Alias, one of AliasOf's
// aliases, is the other's name. Merging From into Into keeps the one the user
// has more with.
type PeoplePair struct {
	Into, From     PersonSummary
	Alias, AliasOf string // the alias, and whose it is
	fingerprint    string
}

// LikelySamePeople lists the window w of the pairs of the user's people
// who are likely one person, by Into's name: the open ones, or the
// dismissed. It counts both.
func (s *Store) LikelySamePeople(ctx context.Context, userID int64, dismissed bool, w Window) ([]PeoplePair, HealthCount, error) {
	pairs, err := s.samePeople(ctx, userID)
	if err != nil {
		return nil, HealthCount{}, err
	}
	return healthSplit(ctx, s, userID, HealthPeople, pairs, func(p PeoplePair) ([2]int64, string) {
		return pairKey(p.Into.ID, p.From.ID), p.fingerprint
	}, dismissed, w)
}

// samePeople is every pair of the user's people who are likely one.
func (s *Store) samePeople(ctx context.Context, userID int64) ([]PeoplePair, error) {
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
		key := pairKey(into.ID, from.ID)
		if seen[key] {
			return
		}
		seen[key] = true
		pair := PeoplePair{Into: into, From: from}
		if alias != "" {
			pair.Alias, pair.AliasOf = alias, people[a].Name
		}
		// What makes them alike: their names, and the alias.
		names := []string{titles.Plain(into.Name), titles.Plain(from.Name)}
		slices.Sort(names)
		pair.fingerprint = fingerprint(append(names, titles.Plain(alias))...)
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

// EntryPair is two of the user's entries that look like the same work,
// and the one a merge keeps unless the user says otherwise.
type EntryPair struct {
	A, B  Entry
	Keeps int64
}

// entryKey is what LikelySameEntries compares of an entry.
type entryKey struct {
	id                      int64
	typ, title, orig, shown string
	year                    string
	custom                  bool
}

// samePair is two entries that look alike, a and b as EntryPair has them.
type samePair struct {
	a, b        entryKey
	fingerprint string
}

// LikelySameEntries lists the window w of the pairs of the user's live
// entries that look like the same work, by title: the open ones, or the
// dismissed. It counts both. Two entries look alike when they have the
// same type, a title (or original title) that folds alike, and no two
// different release years. A custom work still waiting in the review
// queue is left to it. A pair has its custom entry first, then the one
// added later.
func (s *Store) LikelySameEntries(ctx context.Context, userID int64, dismissed bool, w Window) ([]EntryPair, HealthCount, error) {
	pairs, err := s.samePairs(ctx, userID)
	if err != nil {
		return nil, HealthCount{}, err
	}
	shown, n, err := healthSplit(ctx, s, userID, HealthTwice, pairs, func(p samePair) ([2]int64, string) {
		return pairKey(p.a.id, p.b.id), p.fingerprint
	}, dismissed, w)
	if err != nil {
		return nil, n, err
	}
	// Only the pairs shown are read whole.
	list := make([]EntryPair, 0, len(shown))
	for _, p := range shown {
		a, err := s.Entry(ctx, userID, p.a.id)
		if err != nil {
			return nil, n, err
		}
		b, err := s.Entry(ctx, userID, p.b.id)
		if err != nil {
			return nil, n, err
		}
		keeps, err := s.mergeKeeps(ctx, userID, a, b)
		if err != nil {
			return nil, n, err
		}
		list = append(list, EntryPair{a, b, keeps})
	}
	return list, n, nil
}

// samePairs is every pair of the user's live entries that look like the
// same work.
func (s *Store) samePairs(ctx context.Context, userID int64) ([]samePair, error) {
	entries, err := queryList(ctx, s.q(ctx), func(r scanner) (entryKey, error) {
		var k entryKey
		return k, r.Scan(&k.id, &k.typ, &k.title, &k.orig, &k.shown, &k.year, &k.custom)
	}, `SELECT e.id, w.type, w.title, coalesce(w.original_title, ''), `+shownTitle(ctx, "w")+`,
			substr(coalesce(w.release_date, ''), 1, 4), w.is_custom
		FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND NOT `+openMatch+` ORDER BY e.id`, userID)
	if err != nil {
		return nil, err
	}
	byKey := map[string][]int{}
	for i, e := range entries {
		keys := map[string]bool{}
		for _, t := range []string{e.title, e.orig} {
			if k := titles.Fold(t); k != "" && !keys[k] {
				keys[k] = true
				byKey[e.typ+"\x00"+k] = append(byKey[e.typ+"\x00"+k], i)
			}
		}
	}
	seen := map[[2]int]bool{}
	var pairs []samePair
	for _, same := range byKey {
		for i, a := range same {
			for _, b := range same[i+1:] {
				if seen[[2]int{a, b}] {
					continue
				}
				seen[[2]int{a, b}] = true
				x, y := entries[a], entries[b]
				if x.year != "" && y.year != "" && x.year != y.year {
					continue
				}
				if y.custom && !x.custom {
					x, y = y, x
				}
				// What makes them alike: their titles and years.
				sides := []string{
					fingerprint(titles.Fold(x.title), titles.Fold(x.orig), x.year),
					fingerprint(titles.Fold(y.title), titles.Fold(y.orig), y.year),
				}
				slices.Sort(sides)
				pairs = append(pairs, samePair{a: x, b: y, fingerprint: fingerprint(append([]string{x.typ}, sides...)...)})
			}
		}
	}
	slices.SortFunc(pairs, func(x, y samePair) int {
		return cmp.Or(strings.Compare(titles.Fold(x.a.shown), titles.Fold(y.a.shown)), cmp.Compare(x.a.id, y.a.id),
			cmp.Compare(x.b.id, y.b.id))
	})
	return pairs, nil
}

// CoverlessEntries lists the window w of the user's entries on works
// they entered by hand with no cover, by title: the open ones, or the
// dismissed. It counts both. Those of a type that usually has a cover
// (not live events or others) count, unless they wait in the review
// queue, whose match brings one. A provider work's cover comes with it.
func (s *Store) CoverlessEntries(ctx context.Context, userID int64, dismissed bool, w Window) ([]Entry, HealthCount, error) {
	from := ` WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND ` + coverless + ` AND ` + coverDismissed + ` = ?2`
	var n HealthCount
	if err := s.q(ctx).QueryRowContext(ctx, `SELECT coalesce(sum(NOT `+coverDismissed+`), 0), coalesce(sum(`+coverDismissed+`), 0)
		FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND `+coverless, userID).Scan(&n.Open, &n.Dismissed); err != nil {
		return nil, n, err
	}
	if n.Of(dismissed) == 0 {
		return nil, n, nil
	}
	limit, largs := w.sql()
	list, err := queryList(ctx, s.q(ctx), scanEntry, entrySelect(ctx)+from+` ORDER BY `+byTitle(ctx, "w")+`, e.id`+limit,
		append([]any{userID, dismissed}, largs...)...)
	return list, n, err
}

// coverless is the SQL for an entry (alias e, its work w) the covers
// check finds; coverDismissed for one the user dismissed (whose
// fingerprint is always empty: nothing but a cover changes it).
const (
	coverless      = `w.is_custom = 1 AND w.cover_path IS NULL AND w.type NOT IN ('live_event', 'other') AND NOT ` + openMatch
	coverDismissed = `EXISTS (SELECT 1 FROM health_dismissals hd WHERE hd.user_id = e.user_id AND hd.problem = 'covers'
		AND hd.pass_id IS NULL AND hd.entry_id = e.id AND hd.deleted_at IS NULL)`
)

// UnmarkedGame is a game with every Steam achievement unlocked whose
// passes don't say so.
type UnmarkedGame struct {
	Entry
	Achievements int
	Finished     int        // passes finished
	LastFinished fuzzy.Date // the latest's; "" with no date
	Status       string     // the entry's
	fingerprint  string
}

// UnmarkedGames lists the window w of the user's games with every Steam
// achievement unlocked that have passes, none marked 100%, by title: the
// open ones, or the dismissed. It counts both.
func (s *Store) UnmarkedGames(ctx context.Context, userID int64, dismissed bool, w Window) ([]UnmarkedGame, HealthCount, error) {
	all, err := s.unmarkedGames(ctx, userID, 0)
	if err != nil {
		return nil, HealthCount{}, err
	}
	list, n, err := healthSplit(ctx, s, userID, HealthUnmarked, all, func(g UnmarkedGame) ([2]int64, string) {
		return pairKey(g.ID, 0), g.fingerprint
	}, dismissed, w)
	if err != nil {
		return nil, n, err
	}
	for i := range list {
		if list[i].Entry, err = s.Entry(ctx, userID, list[i].ID); err != nil {
			return nil, n, err
		}
	}
	return list, n, nil
}

// unmarkedGames is every such game (entryID 0), or that entry if it is
// one, with only the entry's ID and title.
func (s *Store) unmarkedGames(ctx context.Context, userID, entryID int64) ([]UnmarkedGame, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (UnmarkedGame, error) {
		var g UnmarkedGame
		var last string
		err := r.Scan(&g.ID, &g.Work.Title, &g.Achievements, &g.Finished, &last, &g.Status)
		g.LastFinished = fuzzy.Date(last)
		g.fingerprint = fingerprint(strconv.Itoa(g.Achievements))
		return g, err
	}, `SELECT e.id, `+shownTitle(ctx, "w")+`, won.achievements, count(*) FILTER (WHERE p.status = 'done'),
			coalesce(max(p.finished) FILTER (WHERE p.status = 'done'), ''),
			(SELECT l.status FROM v_library l WHERE l.entry_id = e.id)
		FROM (SELECT entry_id, max(achievements) AS achievements FROM v_steam_progress WHERE user_id = ?1 AND complete GROUP BY entry_id) won
		JOIN library_entries e ON e.id = won.entry_id
		JOIN works w ON w.id = e.work_id
		JOIN passes p ON p.entry_id = e.id AND p.deleted_at IS NULL
		WHERE (?2 = 0 OR e.id = ?2) AND NOT EXISTS (SELECT 1 FROM passes m
			WHERE m.entry_id = e.id AND m.deleted_at IS NULL AND m.completion = '100%')
		GROUP BY e.id ORDER BY `+byTitle(ctx, "w")+`, e.id`, userID, entryID)
}

// UnloggedGame is a game played on Steam that the user has logged
// nothing of.
type UnloggedGame struct {
	Entry
	Minutes     int
	LastPlayed  time.Time // zero: unknown
	Progress    SteamProgress
	fingerprint string
}

// UnloggedGames lists the window w of the user's games played on Steam,
// or with an achievement unlocked there, that have no pass, by title: the
// open ones, or the dismissed. It counts both.
func (s *Store) UnloggedGames(ctx context.Context, userID int64, dismissed bool, w Window) ([]UnloggedGame, HealthCount, error) {
	all, err := s.unloggedGames(ctx, userID, 0)
	if err != nil {
		return nil, HealthCount{}, err
	}
	list, n, err := healthSplit(ctx, s, userID, HealthUnlogged, all, func(g UnloggedGame) ([2]int64, string) {
		return pairKey(g.ID, 0), g.fingerprint
	}, dismissed, w)
	if err != nil {
		return nil, n, err
	}
	for i := range list {
		if list[i].Entry, err = s.Entry(ctx, userID, list[i].ID); err != nil {
			return nil, n, err
		}
		if list[i].Progress, err = s.EntryProgress(ctx, userID, list[i].ID); err != nil {
			return nil, n, err
		}
	}
	return list, n, nil
}

// unloggedGames is every such game (entryID 0), or that entry if it is
// one, with only the entry's ID and title. One dismissed is a problem
// again once it's taken to 100%.
func (s *Store) unloggedGames(ctx context.Context, userID, entryID int64) ([]UnloggedGame, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (UnloggedGame, error) {
		var g UnloggedGame
		var last string
		var complete bool
		err := r.Scan(&g.ID, &g.Work.Title, &g.Minutes, &last, &complete)
		g.LastPlayed = parseTS(last)
		g.fingerprint = fingerprint(strconv.FormatBool(complete))
		return g, err
	}, `SELECT e.id, `+shownTitle(ctx, "w")+`, sum(g.minutes), coalesce(max(g.last_played), ''),
			max(g.achievements > 0 AND g.unlocked >= g.achievements)
		FROM v_steam_games g
		JOIN library_entries e ON e.id = g.entry_id
		JOIN works w ON w.id = e.work_id
		WHERE g.user_id = ?1 AND (?2 = 0 OR e.id = ?2) AND (g.minutes > 0 OR g.last_played IS NOT NULL OR g.unlocked > 0)
			AND NOT EXISTS (SELECT 1 FROM passes p WHERE p.entry_id = e.id AND p.deleted_at IS NULL)
		GROUP BY e.id ORDER BY `+byTitle(ctx, "w")+`, e.id`, userID, entryID)
}

// healthSplit is the window w of a check's problems made in Go, all
// (each one's subject and fingerprint from key): the open ones, or those
// the user dismissed. It counts both.
func healthSplit[T any](ctx context.Context, s *Store, userID int64, check string, all []T, key func(T) ([2]int64, string),
	dismissed bool, w Window) ([]T, HealthCount, error) {
	var n HealthCount
	if len(all) == 0 {
		return nil, n, nil
	}
	gone, err := s.healthDismissed(ctx, userID, check)
	if err != nil {
		return nil, n, err
	}
	var list []T
	for _, p := range all {
		k, fp := key(p)
		fpGone, ok := gone[k]
		is := ok && fpGone == fp
		if is {
			n.Dismissed++
		} else {
			n.Open++
		}
		if is == dismissed {
			list = append(list, p)
		}
	}
	return windowOf(list, w), n, nil
}

// windowOf is the window w of list.
func windowOf[T any](list []T, w Window) []T {
	list = list[min(w.Offset, len(list)):]
	if w.Limit > 0 {
		list = list[:min(w.Limit, len(list))]
	}
	return list
}

// healthDismissed is the user's live dismissals of check: the
// fingerprint by subject (pairKey).
func (s *Store) healthDismissed(ctx context.Context, userID int64, check string) (map[[2]int64]string, error) {
	type row struct {
		a, b int64
		fp   string
	}
	rows, err := queryList(ctx, s.q(ctx), func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.a, &x.b, &x.fp)
	}, `SELECT coalesce(pass_id, entry_id, person_id), coalesce(other_entry_id, other_person_id, 0), fingerprint
		FROM health_dismissals WHERE user_id = ? AND problem = ? AND deleted_at IS NULL`, userID, check)
	if err != nil {
		return nil, err
	}
	m := make(map[[2]int64]string, len(rows))
	for _, x := range rows {
		m[pairKey(x.a, x.b)] = x.fp
	}
	return m, nil
}

// pairKey names a problem's subject: a pair, lower ID first, or one (b
// 0).
func pairKey(a, b int64) [2]int64 { return [2]int64{min(a, b), max(a, b)} }

// fingerprint is what made a problem one, as health_dismissals keeps it.
func fingerprint(parts ...string) string {
	b, _ := json.Marshal(parts) // #nosec G104 -- strings always marshal
	return string(b)
}

// healthSubjects are the health_dismissals columns naming each check's
// subject: the one, or the pair's two.
var healthSubjects = map[string][2]string{
	HealthDates:    {"pass_id", ""},
	HealthNoStore:  {"pass_id", ""},
	HealthCovers:   {"entry_id", ""},
	HealthUnmarked: {"entry_id", ""},
	HealthUnlogged: {"entry_id", ""},
	HealthPlaytime: {"entry_id", ""}, HealthSteamDates: {"entry_id", ""}, HealthSplit: {"entry_id", ""},
	HealthTwice:  {"entry_id", "other_entry_id"},
	HealthPeople: {"person_id", "other_person_id"},
}

// DismissHealth records that the problem check finds in a (with b, for
// a pair) isn't one, until what made it one changes. It returns what the
// problem is about, for the toast: a title, or two people's names.
// ErrNotFound: check finds no such problem in the user's library, open or
// dismissed.
func (s *Store) DismissHealth(ctx context.Context, userID int64, today fuzzy.Date, check string, a, b int64) ([]string, error) {
	cols, ok := healthSubjects[check]
	if !ok || a == 0 || (cols[1] == "") != (b == 0) {
		return nil, ErrNotFound
	}
	var about []string
	err := withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		var fp string
		var err error
		about, fp, err = s.healthProblem(ctx, userID, today, check, a, b)
		if err != nil {
			return err
		}
		if err := s.undismiss(ctx, tx, userID, check, a, b); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		names, args := []string{cols[0]}, []any{userID, check, fp, a}
		if b != 0 {
			names, args = append(names, cols[1]), append(args, b)
		}
		// #nosec G202 -- column names from healthSubjects
		_, err = tx.ExecContext(ctx, `INSERT INTO health_dismissals (user_id, problem, fingerprint, `+strings.Join(names, ", ")+`)
			VALUES (?, ?, ?, ?`+strings.Repeat(", ?", len(names)-1)+`)`, args...)
		return err
	})
	return about, err
}

// RestoreHealth shows a problem the user dismissed again, returning what
// it's about as DismissHealth does (nothing if what made it a problem has
// changed since). ErrNotFound: they hadn't dismissed it.
func (s *Store) RestoreHealth(ctx context.Context, userID int64, today fuzzy.Date, check string, a, b int64) ([]string, error) {
	cols, ok := healthSubjects[check]
	if !ok || a == 0 || (cols[1] == "") != (b == 0) {
		return nil, ErrNotFound
	}
	var about []string
	err := withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		if err := s.undismiss(ctx, tx, userID, check, a, b); err != nil {
			return err
		}
		var err error
		if about, _, err = s.healthProblem(ctx, userID, today, check, a, b); errors.Is(err, ErrNotFound) {
			err = nil
		}
		return err
	})
	return about, err
}

// undismiss ends the user's live dismissals of check's problem in a
// (and b, in either order). ErrNotFound: there were none.
func (s *Store) undismiss(ctx context.Context, tx *sql.Tx, userID int64, check string, a, b int64) error {
	cols := healthSubjects[check]
	subject, args := cols[0]+` = ?3`, []any{userID, check, a}
	if cols[1] != "" {
		subject = `(` + cols[0] + ` = ?3 AND ` + cols[1] + ` = ?4 OR ` + cols[0] + ` = ?4 AND ` + cols[1] + ` = ?3)`
		args = append(args, b)
	}
	// #nosec G202 -- column names from healthSubjects
	return mustAffect(tx.ExecContext(ctx, `UPDATE health_dismissals SET deleted_at = `+nowSQL+`
		WHERE user_id = ?1 AND problem = ?2 AND deleted_at IS NULL AND `+subject, args...))
}

// healthProblem is what the problem check finds in a (and b) is about
// (a title, or two people's names) and its fingerprint, open or
// dismissed. ErrNotFound: it finds none.
func (s *Store) healthProblem(ctx context.Context, userID int64, today fuzzy.Date, check string, a, b int64) ([]string, string, error) {
	switch check {
	case HealthDates:
		p, err := scanOddPass(s.q(ctx).QueryRowContext(ctx, oddSQL(ctx, "p.id = ?3")+` SELECT * FROM odd`, userID, string(today), a))
		if err != nil {
			return nil, "", notFound(err)
		}
		return []string{p.Title}, p.fingerprint, nil
	case HealthCovers:
		var title string
		if err := s.q(ctx).QueryRowContext(ctx, `SELECT `+shownTitle(ctx, "w")+` FROM library_entries e JOIN works w ON w.id = e.work_id
			WHERE e.id = ? AND e.user_id = ? AND e.deleted_at IS NULL AND `+coverless, a, userID).Scan(&title); err != nil {
			return nil, "", notFound(err)
		}
		return []string{title}, fingerprint(), nil
	case HealthUnmarked:
		games, err := s.unmarkedGames(ctx, userID, a)
		if err != nil {
			return nil, "", err
		}
		if len(games) == 1 {
			return []string{games[0].Work.Title}, games[0].fingerprint, nil
		}
	case HealthUnlogged:
		games, err := s.unloggedGames(ctx, userID, a)
		if err != nil {
			return nil, "", err
		}
		if len(games) == 1 {
			return []string{games[0].Work.Title}, games[0].fingerprint, nil
		}
	case HealthPlaytime, HealthSteamDates, HealthSplit:
		games, err := s.playedOnSteam(ctx, userID)
		if err != nil {
			return nil, "", err
		}
		if g, ok := games[a]; ok && g.has(check) {
			e, err := s.Entry(ctx, userID, a)
			return []string{e.Work.Shown()}, fingerprint(), err
		}
	case HealthNoStore:
		all, err := s.storeless(ctx, userID)
		if err != nil {
			return nil, "", err
		}
		for _, p := range all {
			if p.PassID == a {
				return []string{p.Title}, fingerprint(), nil
			}
		}
	case HealthTwice:
		pairs, err := s.samePairs(ctx, userID)
		if err != nil {
			return nil, "", err
		}
		for _, p := range pairs {
			if pairKey(p.a.id, p.b.id) == pairKey(a, b) {
				return []string{p.a.shown}, p.fingerprint, nil
			}
		}
	case HealthPeople:
		pairs, err := s.samePeople(ctx, userID)
		if err != nil {
			return nil, "", err
		}
		for _, p := range pairs {
			if pairKey(p.Into.ID, p.From.ID) == pairKey(a, b) {
				return []string{p.Into.Name, p.From.Name}, p.fingerprint, nil
			}
		}
	}
	return nil, "", ErrNotFound
}
