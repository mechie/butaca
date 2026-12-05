package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/mechie/butaca/internal/rank"
)

// A year ranking ("my #1 book of 2024") orders some of what the user
// consumed in a year, per work type. It ranks entries, not passes: a
// rewatch in the same year is one item, and board games have no passes.
// Only rows whose entry is live and still in the year (v_entry_years)
// count; others stay in year_ranks, hidden, until that changes back.

// rankedSQL selects the visible ranked entries of a user's year, with
// their type and key, in rank order within each type.
const rankedSQL = `SELECT r.entry_id, w.type, r.rank FROM year_ranks r
	JOIN library_entries e ON e.id = r.entry_id AND e.user_id = r.user_id AND e.deleted_at IS NULL
	JOIN works w ON w.id = e.work_id
	WHERE r.user_id = ? AND r.year = ?
	  AND r.entry_id IN (SELECT entry_id FROM v_entry_years WHERE year = r.year)`

type rankItem struct {
	entry int64
	typ   string
	key   string
}

func scanRanked(r scanner) (rankItem, error) {
	var x rankItem
	return x, r.Scan(&x.entry, &x.typ, &x.key)
}

func rankedOf(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, userID int64, year int, typ string) ([]rankItem, error) {
	return queryList(ctx, q, scanRanked, rankedSQL+` AND w.type = ? ORDER BY r.rank, r.entry_id`, userID, year, typ)
}

// YearRanks returns the place (1, 2, …) of each ranked entry of a year
// within its type.
func (s *Store) YearRanks(ctx context.Context, userID int64, year int) (map[int64]int, error) {
	all, err := queryList(ctx, s.DB, scanRanked, rankedSQL+` ORDER BY w.type, r.rank, r.entry_id`, userID, year)
	if err != nil {
		return nil, err
	}
	out := map[int64]int{}
	n, typ := 0, ""
	for _, x := range all {
		if x.typ != typ {
			n, typ = 0, x.typ
		}
		n++
		out[x.entry] = n
	}
	return out, nil
}

// YearRanking returns what the user consumed in year of type typ: the
// ranked entries in order, then the others, best scored in that year
// first.
func (s *Store) YearRanking(ctx context.Context, userID int64, year int, typ string) (ranked, others []Row, err error) {
	if !oneOf(typ, WorkTypes) {
		return nil, nil, ErrNotFound
	}
	rows, err := queryList(ctx, s.DB, scanRow, `SELECT `+scoredColumns(ctx, "ys.score")+yearRows+`
		WHERE l.user_id = ? AND l.type = ? AND l.entry_id IN (SELECT entry_id FROM v_entry_years WHERE year = ?)
		ORDER BY ys.score DESC NULLS LAST, `+byTitle(ctx, "l")+`, l.entry_id`, year, userID, typ, year)
	if err != nil {
		return nil, nil, err
	}
	list, err := rankedOf(ctx, s.DB, userID, year, typ)
	if err != nil {
		return nil, nil, err
	}
	byID := map[int64]Row{}
	for _, r := range rows {
		byID[r.EntryID] = r
	}
	in := map[int64]bool{}
	for _, x := range list {
		if r, ok := byID[x.entry]; ok {
			ranked = append(ranked, r)
			in[x.entry] = true
		}
	}
	for _, r := range rows {
		if !in[r.EntryID] {
			others = append(others, r)
		}
	}
	return ranked, others, nil
}

// AddToRanking puts an entry consumed in year at the bottom of that
// year's ranking for its type. Ranking it again changes nothing.
func (s *Store) AddToRanking(ctx context.Context, userID int64, year int, typ string, entryID int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := inYear(ctx, tx, userID, year, typ, entryID); err != nil {
			return err
		}
		list, err := rankedOf(ctx, tx, userID, year, typ)
		if err != nil {
			return err
		}
		last := ""
		for _, x := range list {
			if x.entry == entryID {
				return nil
			}
			last = max(last, x.key)
		}
		key, err := rank.Between(last, "")
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO year_ranks (user_id, year, entry_id, rank) VALUES (?, ?, ?, ?)`,
			userID, year, entryID, key)
		return err
	})
}

// RemoveFromRanking takes an entry out of a year's ranking.
func (s *Store) RemoveFromRanking(ctx context.Context, userID int64, year int, typ string, entryID int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := inYear(ctx, tx, userID, year, typ, entryID); err != nil {
			return err
		}
		return mustAffect(tx.ExecContext(ctx, `DELETE FROM year_ranks WHERE user_id = ? AND year = ? AND entry_id = ?`,
			userID, year, entryID))
	})
}

// MoveInRanking moves a ranked entry one place up or down, or to the top
// or bottom (MoveTop, …).
func (s *Store) MoveInRanking(ctx context.Context, userID int64, year int, typ string, entryID int64, move string) error {
	switch move {
	case MoveTop, MoveUp, MoveDown, MoveBottom:
	default:
		return invalid("move", "error.move")
	}
	return s.placeInRanking(ctx, userID, year, typ, entryID, func(others []int64, pos int) (int, bool) {
		switch move {
		case MoveTop:
			return 0, true
		case MoveUp:
			return max(pos-1, 0), true
		case MoveDown:
			return min(pos+1, len(others)), true
		}
		return len(others), true
	})
}

// PlaceInRanking moves a ranked entry just above another ranked entry (a
// drag and drop), or to the bottom when before is 0.
func (s *Store) PlaceInRanking(ctx context.Context, userID int64, year int, typ string, entryID, before int64) error {
	return s.placeInRanking(ctx, userID, year, typ, entryID, func(others []int64, pos int) (int, bool) {
		if before == entryID {
			return pos, true
		}
		if before == 0 {
			return len(others), true
		}
		i := slices.Index(others, before)
		return i, i >= 0
	})
}

// placeInRanking moves a ranked entry. where receives the other ranked
// entries in order and the entry's position among them, and says before
// which of them it goes (len(others) for the end), or false when the
// target isn't there. Only the entry's key changes, unless two keys
// collide (rows from a hand-edited database): then the list is renumbered.
func (s *Store) placeInRanking(ctx context.Context, userID int64, year int, typ string, entryID int64,
	where func(others []int64, pos int) (int, bool)) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := inYear(ctx, tx, userID, year, typ, entryID); err != nil {
			return err
		}
		list, err := rankedOf(ctx, tx, userID, year, typ)
		if err != nil {
			return err
		}
		pos := slices.IndexFunc(list, func(x rankItem) bool { return x.entry == entryID })
		if pos < 0 {
			return ErrNotFound
		}
		list = slices.Delete(list, pos, pos+1)
		ids := make([]int64, len(list))
		for i, x := range list {
			ids[i] = x.entry
		}
		to, ok := where(ids, pos)
		if !ok {
			return ErrNotFound
		}
		if to == pos {
			return nil
		}
		set := func(entry int64, key string) error {
			_, err := tx.ExecContext(ctx, `UPDATE year_ranks SET rank = ?, updated_at = `+nowSQL+`
				WHERE user_id = ? AND year = ? AND entry_id = ?`, key, userID, year, entry)
			return err
		}
		bounds := func() (string, string) {
			a, b := "", ""
			if to > 0 {
				a = list[to-1].key
			}
			if to < len(list) {
				b = list[to].key
			}
			return a, b
		}
		a, b := bounds()
		if b != "" && a >= b {
			prev := ""
			for i := range list {
				if list[i].key, err = rank.Between(prev, ""); err != nil {
					return err
				}
				prev = list[i].key
				if err := set(list[i].entry, prev); err != nil {
					return err
				}
			}
			a, b = bounds()
		}
		key, err := rank.Between(a, b)
		if err != nil {
			return err
		}
		return set(entryID, key)
	})
}

// inYear checks that entryID is one of the user's live entries, of type
// typ, consumed in year.
func inYear(ctx context.Context, tx *sql.Tx, userID int64, year int, typ string, entryID int64) error {
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.id = ? AND e.user_id = ? AND e.deleted_at IS NULL AND w.type = ?
		  AND e.id IN (SELECT entry_id FROM v_entry_years WHERE year = ?)`, entryID, userID, typ, year).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
