package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/mechie/butaca/internal/fuzzy"
)

// SplitPass turns one of the user's whole-show passes into a pass on each
// of the seasons it covered, picked by the user, and moves it to the
// Trash. Each season's pass copies the whole-show one (status, dates,
// score, notes, companions and where it was imported from); its hours
// are shared out, and a progress note, which was about the whole show, is
// dropped. The passes are added in the show's season order, so that
// those sharing a date list the later season as the more recent. It
// returns the entry.
func (s *Store) SplitPass(ctx context.Context, userID, id int64, seasonIDs []int64) (int64, error) {
	picked := map[int64]bool{}
	for _, sid := range seasonIDs {
		if sid != 0 {
			picked[sid] = true
		}
	}
	if len(picked) == 0 {
		return 0, invalid("season", "error.split_none")
	}
	var entryID int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var err error
		if entryID, err = passEntry(ctx, tx, userID, id); err != nil {
			return err
		}
		var season sql.NullInt64
		var isRepeat bool
		var started, finished sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT season_work_id, is_repeat, started, finished FROM passes WHERE id = ?`, id).
			Scan(&season, &isRepeat, &started, &finished); err != nil {
			return err
		}
		if season.Valid {
			return invalid("season", "error.split_season")
		}
		workID, _, err := entryWork(ctx, tx, userID, entryID)
		if err != nil {
			return err
		}
		all, err := queryList(ctx, tx, func(r scanner) (sid int64, err error) { return sid, r.Scan(&sid) },
			`SELECT id FROM works WHERE parent_id = ? AND deleted_at IS NULL ORDER BY sort_index, id`, workID)
		if err != nil {
			return err
		}
		seasons := slices.DeleteFunc(all, func(sid int64) bool { return !picked[sid] })
		if len(seasons) != len(picked) {
			return invalid("season", "error.season")
		}
		key := fuzzy.Date(started.String)
		if key == "" {
			key = fuzzy.Date(finished.String)
		}
		// Gone before its seasons are copied from it, so that it isn't the
		// pass they repeat.
		if _, err := tx.ExecContext(ctx, `UPDATE passes SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+` WHERE id = ?`, id); err != nil {
			return err
		}
		for _, sid := range seasons {
			// A repeat of a season already logged isn't one "whose earlier
			// time isn't recorded" (decision "passes.is_repeat").
			repeat := isRepeat
			if repeat {
				_, earlier, err := previousPass(ctx, tx, entryID, sid, newPassID, key)
				if err != nil {
					return err
				}
				repeat = !earlier
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO passes (entry_id, season_work_id, status, ongoing, started, finished,
				score, notes, format, platform, completion, hours, is_repeat, details, source_ref, source_order)
				SELECT entry_id, ?, status, ongoing, started, finished, score, notes, format, platform, completion,
					hours / ?, ?, details, source_ref, source_order
				FROM passes WHERE id = ?`, sid, len(seasons), boolInt(repeat), id)
			if err != nil {
				return err
			}
			newID, err := res.LastInsertId()
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO pass_people (pass_id, person_id)
				SELECT ?, person_id FROM pass_people WHERE pass_id = ?`, newID, id); err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return entryID, err
}

// SeasonProgress says whether a show's "n of N seasons" means something:
// it has seasons, and not only whole-show passes (whose seasons would
// count as none done).
func (x Row) SeasonProgress() bool {
	return x.SeasonsTotal > 0 && (x.SeasonsDone > 0 || !x.WholeShow)
}
