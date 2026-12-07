package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// WorkRef names a provider work for background jobs.
type WorkRef struct {
	ID       int64
	Type     string
	SourceID string // the work's ID at the provider
	Cover    string // current cover file, if any
}

// ProviderWorks returns the live, top-level works from source whose
// metadata was fetched before cutoff (or never).
func (s *Store) ProviderWorks(ctx context.Context, source string, cutoff time.Time) ([]WorkRef, error) {
	return queryList(ctx, s.DB, func(r scanner) (WorkRef, error) {
		var w WorkRef
		return w, r.Scan(&w.ID, &w.Type, &w.SourceID, &w.Cover)
	}, `SELECT id, type, CAST(external_ids ->> ? AS TEXT), coalesce(cover_path, '') FROM works
		WHERE parent_id IS NULL AND deleted_at IS NULL AND external_ids ->> ? IS NOT NULL
		AND metadata IS NOT NULL AND (metadata_at IS NULL OR metadata_at < ?)
		ORDER BY metadata_at, id`, "$."+source, "$."+source, cutoff.UTC().Format(tsLayout))
}

// TMDBShowsToRefresh returns the TMDB shows due a fetch for new seasons,
// stalest first: those still in production whose snapshot is older than
// airing, and ended ones in someone's library older than ended (a
// cancelled show can be revived).
func (s *Store) TMDBShowsToRefresh(ctx context.Context, airing, ended time.Time) ([]WorkRef, error) {
	return queryList(ctx, s.DB, func(r scanner) (WorkRef, error) {
		var w WorkRef
		return w, r.Scan(&w.ID, &w.Type, &w.SourceID, &w.Cover)
	}, `SELECT id, type, CAST(external_ids ->> '$.tmdb' AS TEXT), coalesce(cover_path, '') FROM works w
		WHERE type = 'show' AND parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0
		AND external_ids ->> '$.tmdb' IS NOT NULL AND metadata IS NOT NULL
		AND CASE WHEN metadata ->> '$.in_production' = 1
				OR metadata ->> '$.status' IN ('Returning Series', 'In Production', 'Planned', 'Pilot')
			THEN metadata_at IS NULL OR metadata_at < ?
			ELSE (metadata_at IS NULL OR metadata_at < ?) AND EXISTS (SELECT 1 FROM library_entries e
				WHERE e.work_id = w.id AND e.deleted_at IS NULL) END
		ORDER BY metadata_at, id`, airing.UTC().Format(tsLayout), ended.UTC().Format(tsLayout))
}

func (s *Store) Work(ctx context.Context, id int64, source string) (WorkRef, error) {
	var w WorkRef
	err := s.DB.QueryRowContext(ctx, `SELECT id, type, coalesce(CAST(external_ids ->> ? AS TEXT), ''), coalesce(cover_path, '')
		FROM works WHERE id = ? AND deleted_at IS NULL`, "$."+source, id).Scan(&w.ID, &w.Type, &w.SourceID, &w.Cover)
	if errors.Is(err, sql.ErrNoRows) {
		return w, ErrNotFound
	}
	return w, err
}

// RefreshWork stores newly fetched provider data for a work: titles
// (other languages' too, when w has them), release date, IDs (merged),
// the snapshot, new seasons and its seasons' dates. What the provider sent empty or
// left out keeps the stored value (keepMerge), down to each language's
// title and each field of the snapshot. Seasons that went away are kept:
// passes may point at them.
func (s *Store) RefreshWork(ctx context.Context, workID int64, w CatalogWork) error {
	if w.Title == "" {
		return fmt.Errorf("refresh of work %d: no title", workID)
	}
	ids, err := json.Marshal(w.ExternalIDs)
	if err != nil {
		return err
	}
	titles, err := w.titlesPatch()
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var old sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT metadata FROM works WHERE id = ? AND is_custom = 0`, workID).Scan(&old)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		metadata := keepMerge(json.RawMessage(old.String), w.Metadata)
		if err := mustAffect(tx.ExecContext(ctx, `UPDATE works SET title = ?, original_title = coalesce(?, original_title),
			release_date = coalesce(?, release_date), external_ids = json_patch(external_ids, ?),
			metadata = ?, metadata_at = `+nowSQL+`,
			titles = CASE WHEN ?6 IS NULL THEN titles ELSE json_patch(coalesce(titles, '{}'), ?6) END, updated_at = `+nowSQL+`
			WHERE id = ? AND is_custom = 0`,
			w.Title, nullString(w.OriginalTitle), w.ReleaseDate.Null(), string(ids), nullJSON(metadata), titles, workID)); err != nil {
			return err
		}
		for _, se := range w.Seasons {
			id, err := ensureSeason(ctx, tx, workID, se)
			if err != nil {
				return err
			}
			srcID, ok := se.ExternalIDs[w.Source]
			if !ok || se.ReleaseDate == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE works SET release_date = ?1, updated_at = `+nowSQL+`
				WHERE id = ?2 AND is_custom = 0 AND CAST(external_ids ->> ?3 AS TEXT) = ?4 AND release_date IS NOT ?1`,
				string(se.ReleaseDate), id, "$."+w.Source, fmt.Sprint(srcID)); err != nil {
				return err
			}
		}
		return nil
	})
}

// DropProviderData forgets a work's provider snapshot, cover and titles
// in other languages (when it can't be refreshed in time, under TMDB's
// terms). Its title, IDs and every bit of user data stay.
func (s *Store) DropProviderData(ctx context.Context, workID int64) error {
	return mustAffect(s.DB.ExecContext(ctx, `UPDATE works SET metadata = NULL, metadata_at = NULL, cover_path = NULL,
		titles = NULL, updated_at = `+nowSQL+` WHERE id = ?`, workID))
}

// UnrecordedOpenLibraryWorks returns live, top-level Open Library works
// whose snapshot is only the search (fetched before Fetch kept the work's
// record, which holds the description), oldest first, at most limit: for
// the refresh's backfill.
func (s *Store) UnrecordedOpenLibraryWorks(ctx context.Context, limit int) ([]WorkRef, error) {
	return queryList(ctx, s.DB, func(r scanner) (WorkRef, error) {
		var w WorkRef
		return w, r.Scan(&w.ID, &w.Type, &w.SourceID, &w.Cover)
	}, `SELECT id, type, external_ids ->> '$.openlibrary', coalesce(cover_path, '') FROM works
		WHERE parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0
		AND external_ids ->> '$.openlibrary' IS NOT NULL AND metadata IS NOT NULL AND metadata -> '$.work' IS NULL
		ORDER BY id LIMIT ?`, limit)
}

// UntitledTMDBWorks returns live, top-level TMDB works with a snapshot
// but no titles in other languages yet (added before they were fetched),
// oldest first, at most limit: for the refresh's backfill. It doesn't
// select by age, unlike ProviderWorks, whose works past the age limit
// are dropped.
func (s *Store) UntitledTMDBWorks(ctx context.Context, limit int) ([]WorkRef, error) {
	return queryList(ctx, s.DB, func(r scanner) (WorkRef, error) {
		var w WorkRef
		return w, r.Scan(&w.ID, &w.Type, &w.SourceID, &w.Cover)
	}, `SELECT id, type, CAST(external_ids ->> '$.tmdb' AS TEXT), coalesce(cover_path, '') FROM works
		WHERE parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0
		AND external_ids ->> '$.tmdb' IS NOT NULL AND metadata IS NOT NULL AND titles IS NULL
		ORDER BY id LIMIT ?`, limit)
}
