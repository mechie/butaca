package store

import (
	"context"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
)

// UndatedWork is a film or show TMDB dates to a 1 January, which is how it
// writes a year it knows no day of, and no other source has dated since.
type UndatedWork struct {
	ID   int64
	Type string // movie or show
	TMDB string
	Year string
}

const tmdbDate = `coalesce(metadata ->> '$.release_date', metadata ->> '$.first_air_date')`

// undated is a work of TMDB's with that date, still stored as its year or
// the 1 January: any other date is one found since, a collection's say.
const undated = `is_custom = 0 AND external_ids ->> '$.tmdb' IS NOT NULL AND ` + tmdbDate + ` LIKE '____-01-01'
	AND coalesce(release_date, '') IN ('', substr(` + tmdbDate + `, 1, 4), ` + tmdbDate + `)`

// UndatedTMDBWorks returns the live works whose day is still to be found.
func (s *Shared) UndatedTMDBWorks(ctx context.Context) ([]UndatedWork, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (UndatedWork, error) {
		var w UndatedWork
		return w, r.Scan(&w.ID, &w.Type, &w.TMDB, &w.Year)
	}, `SELECT id, type, CAST(external_ids ->> '$.tmdb' AS TEXT), substr(`+tmdbDate+`, 1, 4) FROM works
		WHERE type IN ('movie', 'show') AND parent_id IS NULL AND deleted_at IS NULL AND `+undated+` ORDER BY id`)
}

// SetUndatedRelease dates a work of UndatedTMDBWorks to date, a day of
// its year found elsewhere or the year alone. A work dated otherwise since
// is left as it is.
func (s *Shared) SetUndatedRelease(ctx context.Context, w UndatedWork, date fuzzy.Date) error {
	_, err := s.q(ctx).ExecContext(ctx, `UPDATE works SET release_date = ?1, updated_at = `+nowSQL+`
		WHERE id = ?2 AND `+undated+` AND substr(`+tmdbDate+`, 1, 4) = ?3 AND release_date IS NOT ?1`, string(date), w.ID, w.Year)
	return err
}

// daySettled reports whether a stored release date is a day of the year
// that is all TMDB now sends: it was found elsewhere (SetUndatedRelease)
// and stays.
func daySettled(source, stored string, sent fuzzy.Date) bool {
	return source == "tmdb" && sent.Precision() == fuzzy.Year && strings.HasPrefix(stored, string(sent)+"-")
}
