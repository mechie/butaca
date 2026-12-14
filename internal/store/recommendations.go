package store

import (
	"context"
	"database/sql"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
)

// Recommendation is a reason an entry is in the library: a person, or
// something else in FreeText.
type Recommendation struct {
	ID         int64
	PersonID   int64
	PersonName string
	FreeText   string
	Date       fuzzy.Date
	Note       string
}

// AddRecommendation records who (names, resolved through aliases) or what
// (freeText) recommended an entry. Several names make several rows; one
// the entry already has (the same person, or the same text in any case)
// is skipped.
func (s *Store) AddRecommendation(ctx context.Context, userID, entryID int64, names, freeText, note string, date fuzzy.Date) error {
	people := SplitNames(names)
	freeText = strings.TrimSpace(freeText)
	if len(people) == 0 && freeText == "" {
		return invalid("recommender", "error.recommender")
	}
	if err := checkPeople("recommender", people); err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, _, err := entryWork(ctx, tx, userID, entryID); err != nil {
			return err
		}
		ids, err := resolvePeople(ctx, tx, userID, people)
		if err != nil {
			return err
		}
		insert := func(person, text any) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO recommendations (entry_id, person_id, free_text, date, note)
				SELECT ?1, ?2, ?3, ?4, ?5 WHERE NOT EXISTS (SELECT 1 FROM recommendations WHERE entry_id = ?1 AND deleted_at IS NULL
					AND (person_id = ?2 OR free_text = ?3 COLLATE NOCASE))`,
				entryID, person, text, date.Null(), nullString(note))
			return err
		}
		for _, id := range ids {
			if err := insert(id, nil); err != nil {
				return err
			}
		}
		if freeText != "" {
			return insert(nil, freeText)
		}
		return nil
	})
}

// Recommendations returns an entry's live recommendations.
func (s *Store) Recommendations(ctx context.Context, userID, entryID int64) ([]Recommendation, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (Recommendation, error) {
		var rec Recommendation
		var date string
		err := r.Scan(&rec.ID, &rec.PersonID, &rec.PersonName, &rec.FreeText, &date, &rec.Note)
		rec.Date = fuzzy.Date(date)
		return rec, err
	}, `SELECT r.id, coalesce(r.person_id, 0), coalesce(pe.name, ''), coalesce(r.free_text, ''), coalesce(r.date, ''), coalesce(r.note, '')
		FROM recommendations r JOIN library_entries e ON e.id = r.entry_id
		LEFT JOIN people pe ON pe.id = r.person_id
		WHERE r.entry_id = ? AND e.user_id = ? AND r.deleted_at IS NULL AND (pe.id IS NULL OR pe.deleted_at IS NULL)
		ORDER BY r.id`, entryID, userID)
}

func (s *Store) TrashRecommendation(ctx context.Context, userID, id int64) error {
	return mustAffect(s.q(ctx).ExecContext(ctx, `UPDATE recommendations SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+`
		WHERE id = ? AND deleted_at IS NULL AND entry_id IN (SELECT id FROM library_entries WHERE user_id = ?)`, id, userID))
}
