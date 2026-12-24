package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// SeasonRef is a show's season, by number, for fetching its episodes.
type SeasonRef struct {
	WorkID int64
	Number int
}

// Seasons returns a TMDB show's live, numbered seasons, in order.
func (s *Shared) Seasons(ctx context.Context, showID int64) ([]SeasonRef, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (SeasonRef, error) {
		var se SeasonRef
		return se, r.Scan(&se.WorkID, &se.Number)
	}, `SELECT id, sort_index FROM works WHERE parent_id = ? AND deleted_at IS NULL AND is_custom = 0
		AND sort_index >= 1 AND external_ids ->> '$.tmdb' IS NOT NULL ORDER BY sort_index, id`, showID)
}

// SetSeasonEpisodes stores a TMDB season's episodes as fetched (its
// snapshot); works.minutes and friends follow by trigger. ErrNotFound
// once the season is no longer TMDB's (its show moved to AniList).
func (s *Shared) SetSeasonEpisodes(ctx context.Context, seasonID int64, episodes json.RawMessage) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var old sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT metadata FROM works
			WHERE id = ? AND parent_id IS NOT NULL AND is_custom = 0 AND external_ids ->> '$.tmdb' IS NOT NULL`, seasonID).Scan(&old); err != nil {
			return notFound(err)
		}
		_, err := tx.ExecContext(ctx, `UPDATE works SET metadata = ?, metadata_at = `+nowSQL+`, updated_at = `+nowSQL+` WHERE id = ?`,
			string(keepRuntimes(json.RawMessage(old.String), episodes)), seasonID)
		return err
	})
}

// TMDBShowsWithoutEpisodes returns live TMDB shows with a live season
// whose episodes were never fetched, at most limit, oldest first: the
// backfill for shows added before episodes were fetched, or whose fetch
// failed.
func (s *Shared) TMDBShowsWithoutEpisodes(ctx context.Context, limit int) ([]WorkRef, error) {
	return queryList(ctx, s.q(ctx), scanWorkRef, `SELECT `+workRefCols("'$.tmdb'")+` FROM works w
		WHERE type = 'show' AND parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0
		AND external_ids ->> '$.tmdb' IS NOT NULL AND metadata IS NOT NULL
		AND EXISTS (SELECT 1 FROM works se WHERE se.parent_id = w.id AND se.deleted_at IS NULL
			AND se.is_custom = 0 AND se.sort_index >= 1 AND se.external_ids ->> '$.tmdb' IS NOT NULL
			AND se.metadata IS NULL)
		ORDER BY id LIMIT ?`, limit)
}

// AniListFilmsWithoutDuration returns live AniList films fetched before
// durations were, at most limit, oldest first.
func (s *Shared) AniListFilmsWithoutDuration(ctx context.Context, limit int) ([]WorkRef, error) {
	return queryList(ctx, s.q(ctx), scanWorkRef, `SELECT `+workRefCols("'$.anilist'")+` FROM works
		WHERE type = 'movie' AND parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0
		AND external_ids ->> '$.anilist' IS NOT NULL AND metadata IS NOT NULL
		AND json_type(metadata, '$.Media') = 'object' AND json_type(metadata, '$.Media.duration') IS NULL
		ORDER BY id LIMIT ?`, limit)
}

// DropExpiredSeasons forgets the episodes of source's seasons fetched
// before cutoff, as DropProviderData does for their shows, and reports
// how many.
func (s *Shared) DropExpiredSeasons(ctx context.Context, source string, cutoff time.Time) (int64, error) {
	res, err := s.q(ctx).ExecContext(ctx, `UPDATE works SET metadata = NULL, metadata_at = NULL, updated_at = `+nowSQL+`
		WHERE parent_id IS NOT NULL AND metadata IS NOT NULL AND external_ids ->> ? IS NOT NULL
		AND (metadata_at IS NULL OR metadata_at < ?)`, "$."+source, cutoff.UTC().Format(tsLayout))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Length is how long a work is (works.minutes and friends): a film's
// runtime, a season's or a show's aired minutes and its episodes. Zero
// is unknown.
type Length struct {
	Minutes  int
	Episodes int // listed, aired or not
	Aired    int // episodes out
}

// lengthCols selects a Length from works alias.
func lengthCols(alias string) string {
	return `coalesce(` + alias + `.minutes, 0), coalesce(` + alias + `.episodes, 0), coalesce(` + alias + `.aired_episodes, 0)`
}

// lengthOf selects the Length of the work whose ID is the SQL id.
func lengthOf(id string) string {
	return `coalesce((SELECT minutes FROM works lw WHERE lw.id = ` + id + `), 0),
	coalesce((SELECT episodes FROM works lw WHERE lw.id = ` + id + `), 0),
	coalesce((SELECT aired_episodes FROM works lw WHERE lw.id = ` + id + `), 0)`
}

// Watched is the time spent on films and shows: done passes, each with
// its film's runtime or its season's (the whole show's for a pass on all
// of it), rewatches again. What has no known length adds nothing.
// Episodes counts aired episodes, known even where runtimes aren't.
type Watched struct {
	Movies, Shows int // minutes
	Episodes      int
	// Longest is the longest film finished; EntryID 0 for none.
	Longest struct {
		EntryID int64
		Title   string
		Minutes int
	}
}

// Minutes is the time on films and shows together.
func (w Watched) Minutes() int { return w.Movies + w.Shows }

// Watched sums the time on films and shows finished in year, or ever
// (year 0).
func (s *Store) Watched(ctx context.Context, userID int64, year int) (Watched, error) {
	var w Watched
	const done = ` FROM v_passes p JOIN works ew ON ew.id = p.work_id
		JOIN works lw ON lw.id = coalesce(p.season_work_id, p.work_id)
		WHERE p.user_id = ?1 AND p.status = 'done' AND (?2 = 0 OR p.finished_year = ?2)`
	err := s.q(ctx).QueryRowContext(ctx, `SELECT
		coalesce(sum(lw.minutes) FILTER (WHERE ew.type = 'movie'), 0),
		coalesce(sum(lw.minutes) FILTER (WHERE ew.type = 'show'), 0),
		coalesce(sum(lw.aired_episodes) FILTER (WHERE ew.type = 'show'), 0)`+done, userID, year).
		Scan(&w.Movies, &w.Shows, &w.Episodes)
	if err != nil {
		return w, err
	}
	l := &w.Longest
	err = s.q(ctx).QueryRowContext(ctx, `SELECT p.entry_id, coalesce(`+localTitle(ctx, "ew")+`, ew.title), lw.minutes`+done+`
		AND ew.type = 'movie' AND lw.minutes > 0 ORDER BY lw.minutes DESC, p.entry_id LIMIT 1`, userID, year).
		Scan(&l.EntryID, &l.Title, &l.Minutes)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return w, err
}
