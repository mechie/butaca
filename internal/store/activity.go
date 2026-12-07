package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/mechie/butaca/internal/fuzzy"
)

// Activity is a dated note that an entry was consumed in some period.
type Activity struct {
	ID      int64
	EntryID int64
	PassID  int64
	Date    fuzzy.Date
	Note    string
}

// passYears are the years (as ?1's entry) that a pass starts or finishes
// in, or a play is dated in: an activity row there adds nothing.
const passYears = `SELECT year FROM v_entry_years WHERE entry_id = ?1 AND via IN ('started', 'finished', 'play')`

// AddActivity records that the entry was consumed on date. With dedupe, an
// existing row for the same date is enough ("still on it this year"). A
// year a pass already gives needs a note to be worth a row.
func (s *Store) AddActivity(ctx context.Context, userID, entryID int64, date fuzzy.Date, note string, dedupe bool) error {
	if date == "" {
		return invalid("date", "error.required")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, _, err := entryWork(ctx, tx, userID, entryID); err != nil {
			return err
		}
		if dedupe {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM activity WHERE entry_id = ? AND date = ? AND deleted_at IS NULL`,
				entryID, string(date)).Scan(&n); err != nil || n > 0 {
				return err
			}
		}
		if note == "" {
			var counted bool
			if err := tx.QueryRowContext(ctx, `SELECT CAST(substr(?2, 1, 4) AS INTEGER) IN (`+passYears+`)`,
				entryID, string(date)).Scan(&counted); err != nil {
				return err
			}
			if counted && dedupe {
				return nil
			}
			if counted {
				return invalid("date", "error.activity_counted")
			}
		}
		// Attach it to the latest unfinished pass, if any.
		_, err := tx.ExecContext(ctx, `INSERT INTO activity (entry_id, pass_id, date, note) VALUES (?1,
			(SELECT id FROM passes WHERE entry_id = ?1 AND deleted_at IS NULL AND status IN ('in_progress', 'paused')
			 ORDER BY coalesce(started, '') DESC, id DESC LIMIT 1), ?2, ?3)`,
			entryID, string(date), nullString(note))
		return err
	})
}

// Activities returns what an entry's live activity rows add to its passes,
// newest first: the dates in years no pass or play gives, and any with a
// note, each once (an import writes a row per sighting, so most repeat a
// pass's own year, and a show's repeat per season).
func (s *Store) Activities(ctx context.Context, userID, entryID int64) ([]Activity, error) {
	return queryList(ctx, s.DB, func(r scanner) (Activity, error) {
		var a Activity
		var date string
		err := r.Scan(&a.ID, &a.EntryID, &a.PassID, &date, &a.Note)
		a.Date = fuzzy.Date(date)
		return a, err
	}, `SELECT min(a.id), a.entry_id, coalesce(min(a.pass_id), 0), a.date, coalesce(a.note, '')
		FROM activity a JOIN library_entries e ON e.id = a.entry_id
		WHERE a.entry_id = ?1 AND e.user_id = ?2 AND a.deleted_at IS NULL
		  AND (coalesce(a.note, '') <> '' OR a.year NOT IN (`+passYears+`))
		GROUP BY a.date, coalesce(a.note, '') ORDER BY a.date DESC, min(a.id) DESC`, entryID, userID)
}

// TrashActivity moves an activity row to the Trash, with the entry's other
// rows for the same date and note, which Activities shows as one.
func (s *Store) TrashActivity(ctx context.Context, userID, id int64) error {
	return mustAffect(s.DB.ExecContext(ctx, `UPDATE activity SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+`
		WHERE deleted_at IS NULL AND (entry_id, date, coalesce(note, '')) IN (
			SELECT entry_id, date, coalesce(note, '') FROM activity
			WHERE id = ? AND deleted_at IS NULL AND entry_id IN (SELECT id FROM library_entries WHERE user_id = ?))`, id, userID))
}

// entryChildren are the rows EntryOf looks up, by kind: each table has an
// entry_id and a deleted_at.
var entryChildren = map[string]string{
	"activity":       "activity",
	"recommendation": "recommendations",
	"play":           "plays",
}

// EntryOf returns the entry that one of the user's live activity rows,
// recommendations or plays (kind) belongs to.
func (s *Store) EntryOf(ctx context.Context, userID int64, kind string, id int64) (int64, error) {
	table, ok := entryChildren[kind]
	if !ok {
		return 0, fmt.Errorf("store: EntryOf: unknown kind %q", kind)
	}
	var entryID int64
	err := s.DB.QueryRowContext(ctx, `SELECT c.entry_id FROM `+table+` c JOIN library_entries e ON e.id = c.entry_id
		WHERE c.id = ? AND c.deleted_at IS NULL AND e.user_id = ? AND e.deleted_at IS NULL`, id, userID).Scan(&entryID) // #nosec G202 -- table is from entryChildren
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return entryID, err
}
