package store

import (
	"context"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
)

// UndatedWork is a TMDB film or show TMDB dates to a 1 January, which is
// how it writes a year it knows no day of.
type UndatedWork struct {
	ID   int64
	Type string // movie or show
	TMDB string
	Year string
}

const tmdbDate = `coalesce(metadata ->> '$.release_date', metadata ->> '$.first_air_date')`

// UndatedTMDBWorks returns the live works TMDB dates to a 1 January.
func (s *Shared) UndatedTMDBWorks(ctx context.Context) ([]UndatedWork, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (UndatedWork, error) {
		var w UndatedWork
		return w, r.Scan(&w.ID, &w.Type, &w.TMDB, &w.Year)
	}, `SELECT id, type, CAST(external_ids ->> '$.tmdb' AS TEXT), substr(`+tmdbDate+`, 1, 4) FROM works
		WHERE type IN ('movie', 'show') AND parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0
		AND external_ids ->> '$.tmdb' IS NOT NULL AND `+tmdbDate+` LIKE '____-01-01' ORDER BY id`)
}

// SetUndatedRelease dates a work of UndatedTMDBWorks to date, a day of
// its year found elsewhere or the year alone. A work TMDB has since dated
// otherwise is left as it is.
func (s *Shared) SetUndatedRelease(ctx context.Context, w UndatedWork, date fuzzy.Date) error {
	_, err := s.q(ctx).ExecContext(ctx, `UPDATE works SET release_date = ?1, updated_at = `+nowSQL+`
		WHERE id = ?2 AND is_custom = 0 AND external_ids ->> '$.tmdb' IS NOT NULL
		AND `+tmdbDate+` = ?3 || '-01-01' AND release_date IS NOT ?1`, string(date), w.ID, w.Year)
	return err
}

// daySettled reports whether a stored release date is a day of the year
// that is all TMDB now sends: it was found elsewhere (SetUndatedRelease)
// and stays.
func daySettled(source, stored string, sent fuzzy.Date) bool {
	return source == "tmdb" && sent.Precision() == fuzzy.Year && strings.HasPrefix(stored, string(sent)+"-")
}
