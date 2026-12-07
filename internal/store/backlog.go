package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/mechie/butaca/internal/rank"
)

// SetBacklog puts an entry on the backlog (at the bottom) or takes it off.
func (s *Store) SetBacklog(ctx context.Context, userID, id int64, on bool) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var key any
		if on {
			k, err := backlogKeyAtEnd(ctx, tx, userID)
			if err != nil {
				return err
			}
			key = k
		}
		return mustAffect(tx.ExecContext(ctx, `UPDATE library_entries
			SET in_backlog = ?, backlog_rank = CASE WHEN ? THEN coalesce(CASE WHEN in_backlog THEN backlog_rank END, ?) END,
			updated_at = `+nowSQL+`
			WHERE id = ? AND user_id = ? AND deleted_at IS NULL`, boolInt(on), on, key, id, userID))
	})
}

func backlogKeyAtEnd(ctx context.Context, tx *sql.Tx, userID int64) (string, error) {
	var last string
	err := tx.QueryRowContext(ctx, `SELECT coalesce(max(backlog_rank), '') FROM library_entries
		WHERE user_id = ? AND in_backlog = 1 AND deleted_at IS NULL`, userID).Scan(&last)
	if err != nil {
		return "", err
	}
	return rank.Between(last, "")
}

const (
	MoveTop    = "top"
	MoveUp     = "up"
	MoveDown   = "down"
	MoveBottom = "bottom"
)

// MoveBacklog moves an entry in the backlog: to the top or bottom, or one
// place up or down among the entries of type typ ("" for all of them),
// which is what a view filtered by type shows. Only that entry's key
// changes.
func (s *Store) MoveBacklog(ctx context.Context, userID, id int64, typ, move string) error {
	switch move {
	case MoveTop, MoveUp, MoveDown, MoveBottom:
	default:
		return invalid("move", "error.move")
	}
	return s.placeBacklog(ctx, userID, id, func(others []backlogItem, pos int) (int, bool) {
		shown := func(i int) bool { return typ == "" || others[i].typ == typ }
		switch move {
		case MoveTop:
			return 0, true
		case MoveUp:
			for i := pos - 1; i >= 0; i-- {
				if shown(i) {
					return i, true
				}
			}
		case MoveDown:
			for i := pos; i < len(others); i++ {
				if shown(i) {
					return i + 1, true
				}
			}
		case MoveBottom:
			return len(others), true
		}
		return pos, true
	})
}

// PlaceBacklog moves an entry just above another backlog entry (a drag
// and drop), or to the bottom when before is 0.
func (s *Store) PlaceBacklog(ctx context.Context, userID, id, before int64) error {
	if before == id {
		return nil
	}
	return s.placeBacklog(ctx, userID, id, func(others []backlogItem, _ int) (int, bool) {
		if before == 0 {
			return len(others), true
		}
		i := slices.IndexFunc(others, func(it backlogItem) bool { return it.id == before })
		return i, i >= 0
	})
}

type backlogItem struct {
	id       int64
	key, typ string
}

// placeBacklog moves entry id within the backlog. where receives the
// other entries in order and the entry's position among them, and says
// before which of them it goes (len(others) for the end), or false when
// the target isn't there. Only the entry's key changes.
func (s *Store) placeBacklog(ctx context.Context, userID, id int64, where func(others []backlogItem, pos int) (int, bool)) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		all, err := queryList(ctx, tx, func(r scanner) (backlogItem, error) {
			var it backlogItem
			return it, r.Scan(&it.id, &it.key, &it.typ)
		}, `SELECT e.id, e.backlog_rank, w.type FROM library_entries e JOIN works w ON w.id = e.work_id
			WHERE e.user_id = ? AND e.in_backlog = 1 AND e.deleted_at IS NULL ORDER BY e.backlog_rank, e.id`, userID)
		if err != nil {
			return err
		}
		pos := slices.IndexFunc(all, func(it backlogItem) bool { return it.id == id })
		if pos < 0 {
			return ErrNotFound
		}
		others := slices.Delete(slices.Clone(all), pos, pos+1)
		to, ok := where(others, pos)
		if !ok {
			return ErrNotFound
		}
		if to == pos {
			return nil
		}
		a, b := "", ""
		if to > 0 {
			a = others[to-1].key
		}
		if to < len(others) {
			b = others[to].key
		}
		if a == b && a != "" {
			// Two items share a key (e.g. imported data); nothing fits between.
			return errors.New("backlog keys collide; reorder with distinct keys")
		}
		key, err := rank.Between(a, b)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE library_entries SET backlog_rank = ?, updated_at = `+nowSQL+` WHERE id = ?`, key, id)
		return err
	})
}
