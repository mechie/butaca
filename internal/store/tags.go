package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Tag is a user's label for entries.
type Tag struct {
	ID   int64
	Name string
}

// AddTag tags an entry with the tag of that name in any case, creating
// it if there's none.
func (s *Store) AddTag(ctx context.Context, userID, entryID int64, name string) error {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return invalid("tag", "error.required")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, _, err := entryWork(ctx, tx, userID, entryID); err != nil {
			return err
		}
		var tagID int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM tags WHERE user_id = ? AND name = ? COLLATE NOCASE AND deleted_at IS NULL
			ORDER BY name = ? DESC, id LIMIT 1`, userID, name, name).Scan(&tagID)
		if errors.Is(err, sql.ErrNoRows) {
			tagID, err = first(sameNamed(ctx, tx, userID, name, `SELECT id, name FROM tags WHERE user_id = ? AND deleted_at IS NULL ORDER BY id`))
		}
		if errors.Is(err, sql.ErrNoRows) {
			res, err := tx.ExecContext(ctx, `INSERT INTO tags (user_id, name) VALUES (?, ?)`, userID, name)
			if err != nil {
				return err
			}
			tagID, err = res.LastInsertId()
			if err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO entry_tags (entry_id, tag_id) VALUES (?, ?)`, entryID, tagID)
		return err
	})
}

func (s *Store) RemoveTag(ctx context.Context, userID, entryID, tagID int64) error {
	return mustAffect(s.q(ctx).ExecContext(ctx, `DELETE FROM entry_tags WHERE entry_id = ? AND tag_id = ?
		AND entry_id IN (SELECT id FROM library_entries WHERE user_id = ?)`, entryID, tagID, userID))
}

// EntryTags returns an entry's tags by name.
func (s *Store) EntryTags(ctx context.Context, userID, entryID int64) ([]Tag, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (Tag, error) {
		var t Tag
		return t, r.Scan(&t.ID, &t.Name)
	}, `SELECT t.id, t.name FROM entry_tags et JOIN tags t ON t.id = et.tag_id JOIN library_entries e ON e.id = et.entry_id
		WHERE et.entry_id = ? AND e.user_id = ? AND t.deleted_at IS NULL ORDER BY t.name`, entryID, userID)
}

// Tags returns all the user's live tags.
func (s *Store) Tags(ctx context.Context, userID int64) ([]Tag, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (Tag, error) {
		var t Tag
		return t, r.Scan(&t.ID, &t.Name)
	}, `SELECT id, name FROM tags WHERE user_id = ? AND deleted_at IS NULL ORDER BY name`, userID)
}
