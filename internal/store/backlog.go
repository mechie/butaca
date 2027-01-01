package store

import (
	"context"
	"database/sql"
	"slices"

	"github.com/mechie/butaca/internal/rank"
)

// SetBacklog puts an entry on the backlog (at the bottom) or takes it off.
func (s *Store) SetBacklog(ctx context.Context, userID, id int64, on bool) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var key any
		var already bool
		err := tx.QueryRowContext(ctx, `SELECT in_backlog FROM library_entries WHERE id = ? AND user_id = ?`, id, userID).Scan(&already)
		if err != nil {
			return notFound(err)
		}
		// One already there keeps its place, and the others theirs.
		if on && !already {
			k, err := backlogKeyAtEnd(ctx, tx, userID)
			if err != nil {
				return err
			}
			key = k
		}
		if on && !already {
			if err := playForLater(ctx, tx, userID, id); err != nil {
				return err
			}
		}
		return mustAffect(tx.ExecContext(ctx, `UPDATE library_entries
			SET in_backlog = ?, backlog_rank = CASE WHEN ? THEN coalesce(CASE WHEN in_backlog THEN backlog_rank END, ?) END,
			updated_at = `+nowSQL+`
			WHERE id = ? AND user_id = ? AND deleted_at IS NULL`, boolInt(on), on, key, id, userID))
	})
}

func backlogKeyAtEnd(ctx context.Context, tx *sql.Tx, userID int64) (string, error) {
	list, err := backlogOf(ctx, tx, userID)
	if err != nil {
		return "", err
	}
	return placeKey(list, len(list), setBacklogKey(ctx, tx))
}

func backlogOf(ctx context.Context, tx *sql.Tx, userID int64) ([]ordered, error) {
	return queryList(ctx, tx, scanOrdered, `SELECT e.id, w.type, e.backlog_rank FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND e.in_backlog = 1 AND e.deleted_at IS NULL ORDER BY e.backlog_rank, e.id`, userID)
}

func setBacklogKey(ctx context.Context, tx *sql.Tx) func(id int64, key string) error {
	return func(id int64, key string) error {
		_, err := tx.ExecContext(ctx, `UPDATE library_entries SET backlog_rank = ?, updated_at = `+nowSQL+` WHERE id = ?`, key, id)
		return err
	}
}

const (
	MoveTop    = "top"
	MoveUp     = "up"
	MoveDown   = "down"
	MoveBottom = "bottom"
)

// MoveBacklog moves an entry in the backlog: to the top or bottom, or one
// place up or down among the entries matching f, which are what a view
// filtered so shows. Only that entry's key changes.
func (s *Store) MoveBacklog(ctx context.Context, userID, id int64, f BacklogFilter, move string) error {
	switch move {
	case MoveTop, MoveUp, MoveDown, MoveBottom:
	default:
		return invalid("move", "error.move")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		all, err := backlogOf(ctx, tx, userID)
		if err != nil {
			return err
		}
		cond, args := f.where()
		shown, err := queryList(ctx, tx, scanOne[int64], `SELECT e.id FROM library_entries e JOIN works w ON w.id = e.work_id
			WHERE e.user_id = ? AND e.in_backlog = 1 AND e.deleted_at IS NULL AND `+cond, append([]any{userID}, args...)...)
		if err != nil {
			return err
		}
		return reorder(all, id, func(others []ordered, pos int) (int, bool) {
			switch move {
			case MoveTop:
				return 0, true
			case MoveUp:
				for i := pos - 1; i >= 0; i-- {
					if slices.Contains(shown, others[i].id) {
						return i, true
					}
				}
			case MoveDown:
				for i := pos; i < len(others); i++ {
					if slices.Contains(shown, others[i].id) {
						return i + 1, true
					}
				}
			case MoveBottom:
				return len(others), true
			}
			return pos, true
		}, setBacklogKey(ctx, tx))
	})
}

// PlaceBacklog moves an entry just above another backlog entry (a drag
// and drop), or to the bottom when before is 0.
func (s *Store) PlaceBacklog(ctx context.Context, userID, id, before int64) error {
	if before == id {
		return nil
	}
	return s.placeBacklog(ctx, userID, id, func(others []ordered, _ int) (int, bool) {
		if before == 0 {
			return len(others), true
		}
		i := slices.IndexFunc(others, func(x ordered) bool { return x.id == before })
		return i, i >= 0
	})
}

// PlaceBacklogAfter moves an entry just below another backlog entry: a
// drop under the last row of a backlog that shows only its first rows,
// where the bottom of the page isn't the bottom of the backlog.
func (s *Store) PlaceBacklogAfter(ctx context.Context, userID, id, after int64) error {
	if after == id {
		return nil
	}
	return s.placeBacklog(ctx, userID, id, func(others []ordered, _ int) (int, bool) {
		i := slices.IndexFunc(others, func(x ordered) bool { return x.id == after })
		return i + 1, i >= 0
	})
}

// placeBacklog moves entry id within the backlog (reorder).
func (s *Store) placeBacklog(ctx context.Context, userID, id int64, where func(others []ordered, pos int) (int, bool)) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		all, err := backlogOf(ctx, tx, userID)
		if err != nil {
			return err
		}
		return reorder(all, id, where, setBacklogKey(ctx, tx))
	})
}

// ordered is an item of a list kept in order by keys from internal/rank:
// an entry in the backlog or in a year's ranking.
type ordered struct {
	id  int64
	typ string // the entry's work type
	key string
}

func scanOrdered(r scanner) (ordered, error) {
	var x ordered
	return x, r.Scan(&x.id, &x.typ, &x.key)
}

// moved says where a move (MoveTop, …) takes an item of a list that shows
// whole, for reorder.
func moved(move string) (where func(others []ordered, pos int) (int, bool), err error) {
	switch move {
	case MoveTop:
		return func([]ordered, int) (int, bool) { return 0, true }, nil
	case MoveUp:
		return func(_ []ordered, pos int) (int, bool) { return max(pos-1, 0), true }, nil
	case MoveDown:
		return func(others []ordered, pos int) (int, bool) { return min(pos+1, len(others)), true }, nil
	case MoveBottom:
		return func(others []ordered, _ int) (int, bool) { return len(others), true }, nil
	}
	return nil, invalid("move", "error.move")
}

// above says where item id goes, for reorder, dropped just above another
// one, or at the bottom when before is 0.
func above(id, before int64) func(others []ordered, pos int) (int, bool) {
	return func(others []ordered, pos int) (int, bool) {
		if before == id {
			return pos, true
		}
		if before == 0 {
			return len(others), true
		}
		i := slices.IndexFunc(others, func(x ordered) bool { return x.id == before })
		return i, i >= 0
	}
}

// reorder moves item id within list, which is in key order. where
// receives the other items and id's position among them, and says before
// which of them it goes (len(others) for the end), or false when the
// target isn't there. set writes an item's new key: only id's, unless
// the others need renumbering first (placeKey).
func reorder(list []ordered, id int64, where func(others []ordered, pos int) (int, bool), set func(id int64, key string) error) error {
	pos := slices.IndexFunc(list, func(x ordered) bool { return x.id == id })
	if pos < 0 {
		return ErrNotFound
	}
	others := slices.Delete(slices.Clone(list), pos, pos+1)
	to, ok := where(others, pos)
	if !ok {
		return ErrNotFound
	}
	if to == pos {
		return nil
	}
	key, err := placeKey(others, to, set)
	if err != nil {
		return err
	}
	return set(id, key)
}

// longKey is the key length past which a list is renumbered: moving to
// the same end again and again adds a digit every few moves.
const longKey = 16

// placeKey returns a key for a new item before list[to] (len(list) for
// the end). When the keys either side collide (imported data, a
// hand-edited database) or the new key would be long, it first gives the
// whole list fresh keys through set.
func placeKey(list []ordered, to int, set func(id int64, key string) error) (string, error) {
	between := func() (string, error) {
		a, b := "", ""
		if to > 0 {
			a = list[to-1].key
		}
		if to < len(list) {
			b = list[to].key
		}
		return rank.Between(a, b)
	}
	if key, err := between(); err == nil && len(key) <= longKey {
		return key, nil
	}
	for i, key := range rank.Spread(len(list)) {
		if err := set(list[i].id, key); err != nil {
			return "", err
		}
		list[i].key = key
	}
	return between()
}
