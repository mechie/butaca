package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// SavedView is a named library query.
type SavedView struct {
	ID    int64
	Name  string
	Query string // the library page's query string, without the "?"
}

// SavedViews lists the user's saved views by name.
func (s *Store) SavedViews(ctx context.Context, userID int64) ([]SavedView, error) {
	return queryList(ctx, s.DB, func(r scanner) (SavedView, error) {
		var v SavedView
		return v, r.Scan(&v.ID, &v.Name, &v.Query)
	}, `SELECT id, name, query FROM saved_views WHERE user_id = ? AND deleted_at IS NULL ORDER BY name, id`, userID)
}

// SaveView saves a library query under a name. Saving under a name that's
// already taken replaces that view's query.
func (s *Store) SaveView(ctx context.Context, userID int64, name, query string) (int64, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return 0, invalid("name", "error.required")
	}
	var id int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT id FROM saved_views WHERE user_id = ? AND name = ? AND deleted_at IS NULL`,
			userID, name).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			res, err := tx.ExecContext(ctx, `INSERT INTO saved_views (user_id, name, query) VALUES (?, ?, ?)`, userID, name, query)
			if err != nil {
				return err
			}
			id, err = res.LastInsertId()
			return err
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE saved_views SET query = ?, updated_at = `+nowSQL+` WHERE id = ?`, query, id)
		return err
	})
	return id, err
}

// SavedView returns one of the user's saved views.
func (s *Store) SavedView(ctx context.Context, userID, id int64) (SavedView, error) {
	var v SavedView
	err := s.DB.QueryRowContext(ctx, `SELECT id, name, query FROM saved_views WHERE id = ? AND user_id = ? AND deleted_at IS NULL`,
		id, userID).Scan(&v.ID, &v.Name, &v.Query)
	if errors.Is(err, sql.ErrNoRows) {
		return v, ErrNotFound
	}
	return v, err
}

// DeleteView moves a saved view to the Trash.
func (s *Store) DeleteView(ctx context.Context, userID, id int64) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE saved_views SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+`
		WHERE id = ? AND user_id = ? AND deleted_at IS NULL`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
