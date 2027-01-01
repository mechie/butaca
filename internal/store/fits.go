package store

import (
	"cmp"
	"context"
	"math/bits"
	"slices"

	"github.com/mechie/butaca/internal/fuzzy"
)

// BacklogFilter narrows the backlog. The zero value is all of it.
type BacklogFilter struct {
	Type string
	// Fits is what can be started on Today and takes this many minutes or
	// fewer at a sitting: out by then, and of known length.
	Fits  int
	Today fuzzy.Date // where the user is; needed with Fits, and to pick
}

// SittingSQL is the minutes one sitting of the work whose works row has
// the SQL alias w takes, or NULL when that isn't known: a film's runtime,
// a show's usual episode (those out whose runtimes are known, on
// average), a board game's playing time as BoardGameGeek has it.
func SittingSQL(w string) string {
	return `CASE ` + w + `.type
		WHEN 'movie' THEN ` + w + `.minutes
		WHEN 'show' THEN (SELECT CAST(round(1.0 * sum(se.minutes) / sum(
				CASE json_type(se.metadata, '$.episodes') WHEN 'array' THEN
					(SELECT count(*) FROM json_each(se.metadata, '$.episodes') ep WHERE ep.value ->> '$.runtime' > 0
						AND ep.value ->> '$.air_date' <= coalesce(substr(se.metadata_at, 1, 10), date('now')))
				ELSE se.aired_episodes END)) AS INTEGER)
			FROM works se WHERE se.parent_id = ` + w + `.id AND se.deleted_at IS NULL AND se.minutes > 0)
		WHEN 'board_game' THEN nullif(CAST(` + w + `.metadata ->> '$.playingtime' AS INTEGER), 0)
	END`
}

// OutSQL is whether the work whose works row has the SQL alias w is out by
// the day the SQL day gives. A provider's film, show or game with no date
// isn't yet, and one known by its year or month alone is once that's over,
// as a wishlist game is; any other work is from the start of its date, and
// with none just lacks it.
func OutSQL(w, day string) string {
	lax := `(` + w + `.is_custom OR ` + w + `.type NOT IN ('movie', 'show', 'game'))`
	return `coalesce(` + w + `.release_date || iif(` + lax + `, '', substr('-99-99', length(` + w + `.release_date) - 3)) <= ` + day + `, ` + lax + `)`
}

// where is the condition on works w, a backlog entry's work, that f
// makes, and its arguments.
func (f BacklogFilter) where() (string, []any) {
	cond, args := "1", []any{}
	if f.Type != "" {
		cond, args = "w.type = ?", append(args, f.Type)
	}
	if f.Fits > 0 {
		cond, args = cond+" AND "+SittingSQL("w")+" <= ? AND "+OutSQL("w", "?"), append(args, f.Fits, string(f.Today))
	}
	return cond, args
}

// BacklogRow is a row of the backlog and the minutes one sitting of it
// takes (SittingSQL), 0 when that isn't known.
type BacklogRow struct {
	Row
	Sitting int
}

// BacklogNoLength returns how many backlog entries of type typ ("" for
// all) have no known sitting, out yet or not, which Fits never finds.
func (s *Store) BacklogNoLength(ctx context.Context, userID int64, typ string) (n int, err error) {
	cond, args := BacklogFilter{Type: typ}.where()
	err = s.q(ctx).QueryRowContext(ctx, `SELECT count(*) FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND e.in_backlog = 1 AND e.deleted_at IS NULL AND `+cond+` AND `+SittingSQL("w")+` IS NULL`,
		append([]any{userID}, args...)...).Scan(&n)
	return n, err
}

// PickBacklog picks an entry of the backlog that matches f and can be
// started: one that's out by f.Today (OutSQL), and no live event, which
// has its own day. Every one is as likely. The picks of a seed follow one
// another from n = 0 without repeating until all have come up; an entry
// that leaves the backlog meanwhile moves those after it one place up. of
// is how many there are to pick from: 0, and there's no pick.
func (s *Store) PickBacklog(ctx context.Context, userID int64, f BacklogFilter, seed uint64, n int) (pick BacklogRow, of int, err error) {
	cond, args := f.where()
	ids, err := queryList(ctx, s.q(ctx), scanOne[int64], `SELECT e.id FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND e.in_backlog = 1 AND e.deleted_at IS NULL AND w.type <> 'live_event'
			AND `+OutSQL("w", "?")+` AND `+cond, append([]any{userID, string(f.Today)}, args...)...)
	if err != nil || len(ids) == 0 {
		return BacklogRow{}, 0, err
	}
	slices.SortFunc(ids, func(a, b int64) int {
		return cmp.Or(cmp.Compare(shuffled(seed, a), shuffled(seed, b)), cmp.Compare(a, b))
	})
	rows, err := s.backlogRows(ctx, userID, `l.entry_id = ?`, ids[n%len(ids)])
	if err != nil || len(rows) == 0 { // none: taken off since
		return BacklogRow{}, 0, err
	}
	return rows[0], len(ids), nil
}

// shuffled is where id falls in seed's order: SplitMix64's mixing, which
// spreads neighbouring IDs apart.
func shuffled(seed uint64, id int64) uint64 {
	x := seed ^ bits.ReverseBytes64(uint64(id)) // #nosec G115 -- an ID's bits, not its value
	x = (x ^ x>>30) * 0xbf58476d1ce4e5b9
	x = (x ^ x>>27) * 0x94d049bb133111eb
	return x ^ x>>31
}
