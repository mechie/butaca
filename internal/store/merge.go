package store

import (
	"context"
	"database/sql"
)

// Catalog works merge in two places: an anime show whose season walk
// finds a show already in the catalog (anime.go), and a custom work from
// an import matched to a provider work someone already has (matches.go).
// The merged work is soft-deleted with merged_into; user data moves, and
// a user with entries on both ends up with one.

// mergeWork soft-deletes work from as merged into work into.
func mergeWork(ctx context.Context, tx *sql.Tx, into, from int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE works SET merged_into = ?, deleted_at = `+nowSQL+`, updated_at = `+nowSQL+` WHERE id = ?`, into, from)
	return err
}

// mergeWorks folds work from into work into (two top-level works of one
// type), once a show's seasons are sorted out: each user's entry moves
// over, or, if the user has one for both, everything hanging off it moves
// into the other; collections that held from hold into.
func mergeWorks(ctx context.Context, tx *sql.Tx, into, from int64) error {
	type entry struct{ id, user, other int64 }
	entries, err := queryList(ctx, tx, func(r scanner) (entry, error) {
		var e entry
		var other sql.NullInt64
		err := r.Scan(&e.id, &e.user, &other)
		e.other = other.Int64
		return e, err
	}, `SELECT f.id, f.user_id, (SELECT i.id FROM library_entries i WHERE i.user_id = f.user_id AND i.work_id = ?1 AND i.deleted_at IS NULL)
		FROM library_entries f WHERE f.work_id = ?2 AND f.deleted_at IS NULL`, into, from)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.other == 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE library_entries SET work_id = ?, updated_at = `+nowSQL+` WHERE id = ?`, into, e.id); err != nil {
				return err
			}
			continue
		}
		if err := mergeEntry(ctx, tx, e.other, e.id); err != nil {
			return err
		}
	}
	for _, q := range []string{
		// Entries in the Trash follow, so restoring one finds its work.
		`UPDATE library_entries SET work_id = :into, updated_at = ` + nowSQL + ` WHERE work_id = :from AND deleted_at IS NOT NULL AND merged_into IS NULL`,
		`INSERT OR IGNORE INTO collection_works (collection_id, work_id, position) SELECT collection_id, :into, position FROM collection_works WHERE work_id = :from`,
		`DELETE FROM collection_works WHERE work_id = :from`,
	} {
		if _, err := tx.ExecContext(ctx, q, sql.Named("into", into), sql.Named("from", from)); err != nil {
			return err
		}
	}
	return mergeWork(ctx, tx, into, from)
}

// mergeEntry moves everything hanging off entry from (one user's) into
// entry into, the way a person merge does: passes, activity,
// recommendations, plays and tags move; into keeps its own notes, score
// and backlog place, taking from's where it has none; from is
// soft-deleted with merged_into set.
func mergeEntry(ctx context.Context, tx *sql.Tx, into, from int64) error {
	for _, q := range []string{
		`UPDATE passes SET entry_id = :into, updated_at = ` + nowSQL + ` WHERE entry_id = :from`,
		`UPDATE activity SET entry_id = :into, updated_at = ` + nowSQL + ` WHERE entry_id = :from`,
		`UPDATE recommendations SET entry_id = :into, updated_at = ` + nowSQL + ` WHERE entry_id = :from`,
		`UPDATE plays SET entry_id = :into, updated_at = ` + nowSQL + ` WHERE entry_id = :from`,
		`INSERT OR IGNORE INTO entry_tags (entry_id, tag_id) SELECT :into, tag_id FROM entry_tags WHERE entry_id = :from`,
		`DELETE FROM entry_tags WHERE entry_id = :from`,
		`UPDATE library_entries AS i SET
			notes = CASE WHEN coalesce(i.notes, '') = '' THEN f.notes
				WHEN coalesce(f.notes, '') IN ('', i.notes) THEN i.notes ELSE i.notes || char(10) || char(10) || f.notes END,
			score = coalesce(i.score, f.score),
			backlog_rank = CASE WHEN i.in_backlog = 0 AND f.in_backlog = 1 THEN f.backlog_rank ELSE i.backlog_rank END,
			in_backlog = max(i.in_backlog, f.in_backlog),
			updated_at = ` + nowSQL + `
			FROM (SELECT notes, score, in_backlog, backlog_rank FROM library_entries WHERE id = :from) AS f
			WHERE i.id = :into`,
		`UPDATE library_entries SET merged_into = :into, deleted_at = ` + nowSQL + `, updated_at = ` + nowSQL + ` WHERE id = :from`,
	} {
		if _, err := tx.ExecContext(ctx, q, sql.Named("into", into), sql.Named("from", from)); err != nil {
			return err
		}
	}
	return nil
}

// mergeSeasonsByNumber moves custom show from's seasons into show into,
// matching them by number (sort_index): a season into already has takes
// the passes of from's and from's is merged into it; the others move over,
// numbered after into's last season, in their order.
func mergeSeasonsByNumber(ctx context.Context, tx *sql.Tx, into, from int64) error {
	type season struct {
		id      int64
		n       int
		counter int64
	}
	seasons, err := queryList(ctx, tx, func(r scanner) (season, error) {
		var x season
		var counter sql.NullInt64
		err := r.Scan(&x.id, &x.n, &counter)
		x.counter = counter.Int64
		return x, err
	}, `SELECT f.id, coalesce(f.sort_index, 0), (SELECT i.id FROM works i WHERE i.parent_id = ?1 AND i.deleted_at IS NULL
			AND i.sort_index = f.sort_index ORDER BY i.id LIMIT 1)
		FROM works f WHERE f.parent_id = ?2 AND f.deleted_at IS NULL ORDER BY f.sort_index, f.id`, into, from)
	if err != nil {
		return err
	}
	var last int
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(sort_index), 0) FROM works WHERE parent_id = ? AND deleted_at IS NULL`,
		into).Scan(&last); err != nil {
		return err
	}
	for _, x := range seasons {
		if x.counter != 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE passes SET season_work_id = ?, updated_at = `+nowSQL+` WHERE season_work_id = ?`,
				x.counter, x.id); err != nil {
				return err
			}
			if err := mergeWork(ctx, tx, x.counter, x.id); err != nil {
				return err
			}
			continue
		}
		last++
		if _, err := tx.ExecContext(ctx, `UPDATE works SET parent_id = ?, sort_index = ?, updated_at = `+nowSQL+` WHERE id = ?`,
			into, last, x.id); err != nil {
			return err
		}
	}
	return nil
}
