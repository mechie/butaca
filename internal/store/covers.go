package store

import (
	"context"
	"database/sql"
)

// SetCover records a work's downloaded cover file, returning the one it
// replaces ("" if none) so the caller can delete it.
func (s *Shared) SetCover(ctx context.Context, workID int64, file string) (string, error) {
	var old string
	err := s.tx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT coalesce(cover_path, '') FROM works WHERE id = ? AND deleted_at IS NULL`, workID).Scan(&old)
		if err != nil {
			return notFound(err)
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
		if err != nil {
			return notFound(err)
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
// works they're shown anyway, or to a game they own on a store or
// wish for. Achievements' icons are served the same way. Every page that shows a
// cover shows one of those.
func (s *Store) CoverVisible(ctx context.Context, userID int64, file string) (bool, error) {
	var ok bool
	err := s.q(ctx).QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM works w
		WHERE w.cover_path = ?2 AND w.deleted_at IS NULL AND (
			EXISTS (SELECT 1 FROM library_entries e WHERE e.work_id = coalesce(w.parent_id, w.id) AND e.user_id = ?1 AND e.deleted_at IS NULL)
			OR EXISTS (SELECT 1 FROM collection_works cw JOIN collections c ON c.id = cw.collection_id
				WHERE cw.work_id = w.id AND c.user_id IS NULL AND c.deleted_at IS NULL AND `+visibleCollection+`)))
		OR EXISTS (SELECT 1 FROM steam_games WHERE user_id = ?1 AND cover_path = ?2)
		OR EXISTS (SELECT 1 FROM steam_wishlist WHERE user_id = ?1 AND cover_path = ?2)
		OR EXISTS (SELECT 1 FROM store_games WHERE user_id = ?1 AND cover_path = ?2)
		OR EXISTS (SELECT 1 FROM store_wishes WHERE user_id = ?1 AND cover_path = ?2)
		OR EXISTS (SELECT 1 FROM steam_achievements a JOIN steam_games g ON g.app_id = a.app_id AND g.user_id = ?1 WHERE a.icon_path = ?2 AND a.icon_path <> '')`, userID, file).Scan(&ok)
	return ok, err
}

// SetPersonPhoto sets a person's photo file ("" for none). It returns the
// file it replaces when nothing else uses it any more (a merged person
// can share one), so the caller can delete it.
func (s *Store) SetPersonPhoto(ctx context.Context, userID, id int64, file string) (string, error) {
	var old string
	err := s.tx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT coalesce(photo_path, '') FROM people WHERE id = ? AND user_id = ? AND deleted_at IS NULL`,
			id, userID).Scan(&old)
		if err != nil {
			return notFound(err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE people SET photo_path = ?, updated_at = `+nowSQL+` WHERE id = ?`, nullString(file), id); err != nil {
			return err
		}
		if old == "" || old == file {
			old = ""
			return nil
		}
		var used bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM people WHERE photo_path = ?)`, old).Scan(&used); err != nil {
			return err
		}
		if used {
			old = ""
		}
		return nil
	})
	return old, err
}

// PeoplePhotos maps each of the user's live people who has a photo to
// its file: one query for every avatar on a page.
func (s *Store) PeoplePhotos(ctx context.Context, userID int64) (map[int64]string, error) {
	out := map[int64]string{}
	rows, err := s.q(ctx).QueryContext(ctx, `SELECT id, photo_path FROM people WHERE user_id = ? AND deleted_at IS NULL AND photo_path IS NOT NULL`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var file string
		if err := rows.Scan(&id, &file); err != nil {
			return nil, err
		}
		out[id] = file
	}
	return out, rows.Err()
}

// PhotoVisible says whether a photo file is one of the user's people's.
func (s *Store) PhotoVisible(ctx context.Context, userID int64, file string) (bool, error) {
	var ok bool
	err := s.q(ctx).QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM people WHERE user_id = ? AND photo_path = ? AND deleted_at IS NULL)`,
		userID, file).Scan(&ok)
	return ok, err
}
