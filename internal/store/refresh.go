package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// WorkRef names a provider work for background jobs.
type WorkRef struct {
	ID       int64
	Type     string
	SourceID string // the work's ID at the provider
	Cover    string // current cover file, if any
}

// workRefCols selects a WorkRef from works, with the work's ID at the
// source whose JSON path is path (a quoted literal or a placeholder).
func workRefCols(path string) string {
	return `id, type, coalesce(CAST(external_ids ->> ` + path + ` AS TEXT), ''), coalesce(cover_path, '')`
}

func scanWorkRef(r scanner) (WorkRef, error) {
	var w WorkRef
	return w, r.Scan(&w.ID, &w.Type, &w.SourceID, &w.Cover)
}

// ProviderWorks returns the live, top-level works from source whose
// metadata was fetched before cutoff, or which have none (dropped at the
// age limit): those to fetch again.
func (s *Shared) ProviderWorks(ctx context.Context, source string, cutoff time.Time) ([]WorkRef, error) {
	return queryList(ctx, s.q(ctx), scanWorkRef, `SELECT `+workRefCols("?")+` FROM works
		WHERE parent_id IS NULL AND deleted_at IS NULL AND external_ids ->> ? IS NOT NULL
		AND (metadata IS NULL OR metadata_at IS NULL OR metadata_at < ?)
		ORDER BY metadata_at, id`, "$."+source, "$."+source, cutoff.UTC().Format(tsLayout))
}

// ExpiredWorks returns the live, top-level works from source with
// metadata fetched before cutoff: those to drop.
func (s *Shared) ExpiredWorks(ctx context.Context, source string, cutoff time.Time) ([]WorkRef, error) {
	return queryList(ctx, s.q(ctx), scanWorkRef, `SELECT `+workRefCols("?")+` FROM works
		WHERE parent_id IS NULL AND deleted_at IS NULL AND external_ids ->> ? IS NOT NULL
		AND metadata IS NOT NULL AND (metadata_at IS NULL OR metadata_at < ?)
		ORDER BY metadata_at, id`, "$."+source, "$."+source, cutoff.UTC().Format(tsLayout))
}

// TMDBShowsToRefresh returns the TMDB shows due a fetch for new seasons,
// stalest first: those still in production whose snapshot is older than
// airing, and ended ones in someone's library older than ended (a
// cancelled show can be revived).
func (s *Shared) TMDBShowsToRefresh(ctx context.Context, airing, ended time.Time) ([]WorkRef, error) {
	return queryList(ctx, s.q(ctx), scanWorkRef, `SELECT `+workRefCols("'$.tmdb'")+` FROM works w
		WHERE type = 'show' AND parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0
		AND external_ids ->> '$.tmdb' IS NOT NULL AND metadata IS NOT NULL
		AND CASE WHEN metadata ->> '$.in_production' = 1
				OR metadata ->> '$.status' IN ('Returning Series', 'In Production', 'Planned', 'Pilot')
			THEN metadata_at IS NULL OR metadata_at < ?
			ELSE (metadata_at IS NULL OR metadata_at < ?) AND EXISTS (SELECT 1 FROM library_entries e
				WHERE e.work_id = w.id AND e.deleted_at IS NULL) END
		ORDER BY metadata_at, id`, airing.UTC().Format(tsLayout), ended.UTC().Format(tsLayout))
}

// GamesToCome returns the IGDB games in someone's library with a snapshot
// older than cutoff that aren't out by today or IGDB has no date for (theirs
// is the user's, from before a match), or whose stored date may be
// only the end of the month, quarter or year IGDB meant: one fetched before
// release_dates was asked for. Stalest first.
func (s *Shared) GamesToCome(ctx context.Context, today fuzzy.Date, cutoff time.Time) ([]WorkRef, error) {
	return queryList(ctx, s.q(ctx), scanWorkRef, `SELECT `+workRefCols("'$.igdb'")+` FROM works w
		WHERE type = 'game' AND parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0
		AND external_ids ->> '$.igdb' IS NOT NULL AND metadata IS NOT NULL AND (metadata_at IS NULL OR metadata_at < ?2)
		AND (release_date IS NULL OR metadata ->> '$[0].first_release_date' IS NULL OR release_date >= substr(?1, 1, length(release_date))
			OR json_type(metadata, '$[0].release_dates') IS NULL AND length(release_date) = 10
				AND release_date = date(release_date, 'start of month', '+1 month', '-1 day'))
		AND EXISTS (SELECT 1 FROM library_entries e WHERE e.work_id = w.id AND e.deleted_at IS NULL)
		ORDER BY metadata_at, id`, string(today), cutoff.UTC().Format(tsLayout))
}

func (s *Shared) Work(ctx context.Context, id int64, source string) (WorkRef, error) {
	w, err := scanWorkRef(s.q(ctx).QueryRowContext(ctx, `SELECT `+workRefCols("?")+`
		FROM works WHERE id = ? AND deleted_at IS NULL`, "$."+source, id))
	return w, notFound(err)
}

// RefreshWork stores newly fetched provider data for a work: titles
// (other languages' too, when w has them), release date, IDs (merged),
// the snapshot, new seasons and its seasons' dates. What the provider sent empty or
// left out keeps the stored value (keepMerge), down to each language's
// title and each field of the snapshot. Seasons that went away are kept:
// passes may point at them. A work no longer w.Source's (moved to AniList
// while the fetch was out) is ErrNotFound.
func (s *Shared) RefreshWork(ctx context.Context, workID int64, w CatalogWork) error {
	if w.Title == "" {
		return fmt.Errorf("%w: refresh of work %d with no title", ErrIncomplete, workID)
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
		var old, date sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT metadata, release_date FROM works WHERE id = ? AND is_custom = 0 AND external_ids ->> ? IS NOT NULL`,
			workID, "$."+w.Source).Scan(&old, &date)
		if err != nil {
			return notFound(err)
		}
		metadata := keepMerge(json.RawMessage(old.String), w.Metadata)
		if err := mustAffect(tx.ExecContext(ctx, `UPDATE works SET title = ?1, original_title = coalesce(?2, original_title),
			release_date = CASE WHEN ?8 THEN release_date ELSE coalesce(?3, release_date) END, external_ids = json_patch(external_ids, ?4),
			metadata = ?5, metadata_at = `+nowSQL+`,
			titles = CASE WHEN ?6 IS NULL THEN titles ELSE json_patch(coalesce(titles, '{}'), ?6) END, updated_at = `+nowSQL+`
			WHERE id = ?7 AND is_custom = 0`,
			w.Title, nullString(w.OriginalTitle), w.ReleaseDate.Null(), string(ids), nullJSON(metadata), titles, workID,
			daySettled(w.Source, date.String, w.ReleaseDate))); err != nil {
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

// DropProviderData forgets what source sent for a work before cutoff:
// its snapshot, its seasons', cover and titles in other languages (when
// it can't be refreshed in time, under TMDB's terms, or source deleted
// it). Its title, IDs and every bit of user data stay. A work refreshed
// since cutoff or moved off source is ErrNotFound, and keeps it all.
func (s *Shared) DropProviderData(ctx context.Context, workID int64, source string, cutoff time.Time) error {
	at := cutoff.UTC().Format(tsLayout)
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := mustAffect(tx.ExecContext(ctx, `UPDATE works SET metadata = NULL, metadata_at = NULL, cover_path = NULL,
			titles = NULL, updated_at = `+nowSQL+` WHERE id = ? AND external_ids ->> ? IS NOT NULL
			AND (metadata_at IS NULL OR metadata_at < ?)`, workID, "$."+source, at)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE works SET metadata = NULL, metadata_at = NULL, updated_at = `+nowSQL+`
			WHERE parent_id = ? AND metadata IS NOT NULL AND is_custom = 0 AND (metadata_at IS NULL OR metadata_at < ?)`, workID, at)
		return err
	})
}

// UntitledTMDBWorks returns live, top-level TMDB works with a snapshot
// but no titles in other languages yet (added before they were fetched),
// oldest first, at most limit: for the refresh's backfill. It doesn't
// select by age, unlike ProviderWorks, whose works past the age limit
// are dropped.
func (s *Shared) UntitledTMDBWorks(ctx context.Context, limit int) ([]WorkRef, error) {
	return queryList(ctx, s.q(ctx), scanWorkRef, `SELECT `+workRefCols("'$.tmdb'")+` FROM works
		WHERE parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0
		AND external_ids ->> '$.tmdb' IS NOT NULL AND metadata IS NOT NULL AND titles IS NULL
		ORDER BY id LIMIT ?`, limit)
}
