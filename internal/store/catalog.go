package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mechie/butaca/internal/fuzzy"
)

// CatalogWork is a work from a metadata provider, ready to store.
type CatalogWork struct {
	Type          string
	Title         string
	OriginalTitle string
	ReleaseDate   fuzzy.Date
	Source        string         // the provider whose ID identifies it, e.g. "tmdb"
	ExternalIDs   map[string]any // must include ExternalIDs[Source]
	Metadata      json.RawMessage
	Seasons       []CatalogSeason
}

// CatalogSeason is one season of a provider show.
type CatalogSeason struct {
	Number      int
	Title       string
	ReleaseDate fuzzy.Date
	ExternalIDs map[string]any
}

// Added says what AddFromCatalog did.
type Added struct {
	EntryID int64
	WorkID  int64
	Seasons []int64 // the show's season works, by number
	Existed bool    // the user already had this work
}

// AddFromCatalog adds a provider work to the user's library. The work
// itself is shared: if any user already added the same provider ID, that
// work is reused (and seasons missing from it are added).
func (s *Store) AddFromCatalog(ctx context.Context, userID int64, w CatalogWork, backlog bool) (Added, error) {
	var a Added
	if !oneOf(w.Type, WorkTypes) || w.Title == "" || w.Source == "" || w.ExternalIDs[w.Source] == nil {
		return a, fmt.Errorf("catalog work incomplete: %+v", w)
	}
	ids, err := json.Marshal(w.ExternalIDs)
	if err != nil {
		return a, err
	}
	srcID := fmt.Sprint(w.ExternalIDs[w.Source])
	err = s.tx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT id FROM works
			WHERE type = ? AND parent_id IS NULL AND deleted_at IS NULL AND CAST(external_ids ->> ? AS TEXT) = ?
			ORDER BY id LIMIT 1`, w.Type, "$."+w.Source, srcID).Scan(&a.WorkID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			res, err := tx.ExecContext(ctx, `INSERT INTO works (type, title, original_title, release_date, external_ids, metadata, is_custom)
				VALUES (?, ?, ?, ?, ?, ?, 0)`,
				w.Type, w.Title, nullString(w.OriginalTitle), w.ReleaseDate.Null(), string(ids), nullJSON(w.Metadata))
			if err != nil {
				return err
			}
			if a.WorkID, err = res.LastInsertId(); err != nil {
				return err
			}
		case err != nil:
			return err
		}
		for _, se := range w.Seasons {
			id, err := ensureSeason(ctx, tx, a.WorkID, se)
			if err != nil {
				return err
			}
			a.Seasons = append(a.Seasons, id)
		}
		err = tx.QueryRowContext(ctx, `SELECT id FROM library_entries WHERE user_id = ? AND work_id = ? AND deleted_at IS NULL`,
			userID, a.WorkID).Scan(&a.EntryID)
		if err == nil {
			a.Existed = true
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var key any
		if backlog {
			k, err := backlogKeyAtEnd(ctx, tx, userID)
			if err != nil {
				return err
			}
			key = k
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO library_entries (user_id, work_id, in_backlog, backlog_rank) VALUES (?, ?, ?, ?)`,
			userID, a.WorkID, boolInt(backlog), key)
		if err != nil {
			return err
		}
		a.EntryID, err = res.LastInsertId()
		return err
	})
	return a, err
}

// ensureSeason returns the show's season with this number, creating it.
func ensureSeason(ctx context.Context, tx *sql.Tx, showID int64, se CatalogSeason) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM works WHERE parent_id = ? AND sort_index = ? AND deleted_at IS NULL ORDER BY id LIMIT 1`,
		showID, se.Number).Scan(&id)
	if err == nil || !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	ids := []byte("{}")
	if se.ExternalIDs != nil {
		if ids, err = json.Marshal(se.ExternalIDs); err != nil {
			return 0, err
		}
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO works (type, title, parent_id, sort_index, release_date, external_ids, is_custom)
		VALUES ('show', ?, ?, ?, ?, ?, 0)`, se.Title, showID, se.Number, se.ReleaseDate.Null(), string(ids))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func nullJSON(b json.RawMessage) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}

// SetCover records a work's downloaded cover file.
func (s *Store) SetCover(ctx context.Context, workID int64, file string) error {
	return mustAffect(s.DB.ExecContext(ctx, `UPDATE works SET cover_path = ?, updated_at = `+nowSQL+` WHERE id = ?`, nullString(file), workID))
}

// CatalogEntry returns the user's live entry for a provider work, if any:
// to mark search results already in the library.
func (s *Store) CatalogEntry(ctx context.Context, userID int64, typ, source, id string) (int64, error) {
	var entryID int64
	err := s.DB.QueryRowContext(ctx, `SELECT e.id FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND w.type = ? AND w.parent_id IS NULL
		AND CAST(w.external_ids ->> ? AS TEXT) = ?`, userID, typ, "$."+source, id).Scan(&entryID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return entryID, err
}
