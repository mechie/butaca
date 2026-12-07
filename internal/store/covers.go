package store

import (
	"context"
	"database/sql"
	"errors"
)

// SetCover records a work's downloaded cover file, returning the one it
// replaces ("" if none) so the caller can delete it.
func (s *Store) SetCover(ctx context.Context, workID int64, file string) (string, error) {
	var old string
	err := s.tx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT coalesce(cover_path, '') FROM works WHERE id = ?`, workID).Scan(&old)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE works SET cover_path = ?, updated_at = `+nowSQL+` WHERE id = ?`, nullString(file), workID)
		return err
	})
	if old == file {
		old = ""
	}
	return old, err
}

// SetCustomCover sets the cover file of the user's entry's work, which
// must be one of their custom works ("" for none). It returns the file it
// replaces, if any, for the caller to delete.
func (s *Store) SetCustomCover(ctx context.Context, userID, entryID int64, file string) (string, error) {
	var old string
	var workID int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT w.id, coalesce(w.cover_path, '') FROM library_entries e JOIN works w ON w.id = e.work_id
			WHERE e.id = ? AND e.user_id = ? AND e.deleted_at IS NULL AND w.is_custom = 1`, entryID, userID).Scan(&workID, &old)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE works SET cover_path = ?, updated_at = `+nowSQL+` WHERE id = ?`, nullString(file), workID)
		return err
	})
	if old == file {
		old = ""
	}
	return old, err
}

// CoverVisible says whether the user may see a cover: it belongs to the
// work (or a season of the work) of one of their live entries, or to a
// work in a shared collection they can see (visibleCollection), whose
// works they're shown anyway. Every page that shows a cover shows one of
// those.
func (s *Store) CoverVisible(ctx context.Context, userID int64, file string) (bool, error) {
	var ok bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM works w
		WHERE w.cover_path = ?2 AND w.deleted_at IS NULL AND (
			EXISTS (SELECT 1 FROM library_entries e WHERE e.work_id = coalesce(w.parent_id, w.id) AND e.user_id = ?1 AND e.deleted_at IS NULL)
			OR EXISTS (SELECT 1 FROM collection_works cw JOIN collections c ON c.id = cw.collection_id
				WHERE cw.work_id = w.id AND c.user_id IS NULL AND c.deleted_at IS NULL AND `+visibleCollection+`)))`, userID, file).Scan(&ok)
	return ok, err
}
