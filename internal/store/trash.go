package store

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
)

// TrashItem is something the user deleted, which can be restored.
type TrashItem struct {
	Kind      string // entry, pass, activity, recommendation, play, person, tag, view, collection
	ID        int64
	Label     string     // what it was: a title, a name
	Detail    string     // e.g. the pass's season, who recommended it
	From, To  fuzzy.Date // the days it covers: a pass's, or a play's one day in both
	EntryID   int64      // where it belonged, if anywhere
	DeletedAt string
}

// trashKinds maps a kind to its table and the query listing its deleted
// rows. Rows whose parent is itself in the Trash are left out: restoring
// the parent brings them back. {title} stands for the work's shown title
// (trashList).
var trashKinds = map[string]struct{ table, list string }{
	"entry": {"library_entries", `SELECT 'entry' AS kind, e.id AS id, {title} AS label, '' AS detail, '' AS date_from, '' AS date_to, e.id AS entry_id, e.deleted_at AS deleted_at
		FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ?1 AND e.deleted_at IS NOT NULL AND e.merged_into IS NULL`},
	"pass": {"passes", `SELECT 'pass' AS kind, p.id AS id, {title} AS label,
		coalesce(s.title, '') AS detail, coalesce(p.started, '') AS date_from, coalesce(p.finished, '') AS date_to,
		e.id AS entry_id, p.deleted_at AS deleted_at
		FROM passes p JOIN library_entries e ON e.id = p.entry_id JOIN works w ON w.id = e.work_id
		LEFT JOIN works s ON s.id = p.season_work_id AND s.parent_id = e.work_id AND s.deleted_at IS NULL
		WHERE e.user_id = ?1 AND p.deleted_at IS NOT NULL AND e.deleted_at IS NULL`},
	"activity": {"activity", `SELECT 'activity' AS kind, a.id AS id, {title} AS label, '' AS detail, a.date AS date_from, a.date AS date_to, e.id AS entry_id, a.deleted_at AS deleted_at
		FROM activity a JOIN library_entries e ON e.id = a.entry_id JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ?1 AND a.deleted_at IS NOT NULL AND e.deleted_at IS NULL`},
	"recommendation": {"recommendations", `SELECT 'recommendation' AS kind, r.id AS id, {title} AS label, coalesce(pe.name, r.free_text, '') AS detail, '' AS date_from, '' AS date_to,
		e.id AS entry_id, r.deleted_at AS deleted_at
		FROM recommendations r JOIN library_entries e ON e.id = r.entry_id JOIN works w ON w.id = e.work_id
		LEFT JOIN people pe ON pe.id = r.person_id
		WHERE e.user_id = ?1 AND r.deleted_at IS NOT NULL AND e.deleted_at IS NULL`},
	"play": {"plays", `SELECT 'play' AS kind, pl.id AS id, {title} AS label, '' AS detail, coalesce(pl.date, '') AS date_from, coalesce(pl.date, '') AS date_to,
		e.id AS entry_id, pl.deleted_at AS deleted_at
		FROM plays pl JOIN library_entries e ON e.id = pl.entry_id JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ?1 AND pl.deleted_at IS NOT NULL AND e.deleted_at IS NULL`},
	"person": {"people", `SELECT 'person' AS kind, p.id AS id, p.name AS label,
		coalesce((SELECT name FROM people m WHERE m.id = p.merged_into), '') AS detail, '' AS date_from, '' AS date_to, 0 AS entry_id, p.deleted_at AS deleted_at
		FROM people p WHERE p.user_id = ?1 AND p.deleted_at IS NOT NULL`},
	"collection": {"collections", `SELECT 'collection' AS kind, c.id AS id, c.name AS label, '' AS detail, '' AS date_from, '' AS date_to, 0 AS entry_id, c.deleted_at AS deleted_at
		FROM collections c WHERE c.user_id = ?1 AND c.deleted_at IS NOT NULL`},
	"view": {"saved_views", `SELECT 'view' AS kind, v.id AS id, v.name AS label, '' AS detail, '' AS date_from, '' AS date_to, 0 AS entry_id, v.deleted_at AS deleted_at
		FROM saved_views v WHERE v.user_id = ?1 AND v.deleted_at IS NOT NULL`},
	"tag": {"tags", `SELECT 'tag' AS kind, t.id AS id, t.name AS label, '' AS detail, '' AS date_from, '' AS date_to, 0 AS entry_id, t.deleted_at AS deleted_at FROM tags t WHERE t.user_id = ?1 AND t.deleted_at IS NOT NULL`},
}

// Trash lists the user's deleted rows, most recently deleted first.
// deleted_at is to the second, so rows deleted in the same one follow
// their last change in change_log; IDs repeat across kinds.
// It returns the window w of them, and how many there are.
func (s *Store) Trash(ctx context.Context, userID int64, w Window) ([]TrashItem, int, error) {
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(trashKinds)) {
		parts = append(parts, `SELECT t.*, (SELECT max(c.id) FROM change_log c WHERE c.table_name = '`+trashKinds[k].table+`' AND c.row_id = t.id) AS logged
			FROM (`+trashList(ctx, k)+`) t`)
	}
	all := strings.Join(parts, "\nUNION ALL\n")
	var total int
	if err := s.q(ctx).QueryRowContext(ctx, `SELECT count(*) FROM (`+all+`)`, userID).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit, args := w.sql()
	items, err := queryList(ctx, s.q(ctx), func(r scanner) (TrashItem, error) {
		var t TrashItem
		return t, r.Scan(&t.Kind, &t.ID, &t.Label, &t.Detail, &t.From, &t.To, &t.EntryID, &t.DeletedAt)
	}, `SELECT kind, id, label, detail, date_from, date_to, entry_id, deleted_at FROM (`+all+`)
		ORDER BY deleted_at DESC, logged DESC, kind, id`+limit, append([]any{userID}, args...)...)
	return items, total, err
}

// trashList is the listing query of a kind of trashed row.
func trashList(ctx context.Context, kind string) string {
	return strings.ReplaceAll(trashKinds[kind].list, "{title}", shownTitle(ctx, "w"))
}

func (s *Store) Restore(ctx context.Context, userID int64, kind string, id int64) error {
	k, ok := trashKinds[kind]
	if !ok {
		return ErrNotFound
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		// Reuse the listing query to check the row is the user's and in
		// the Trash.
		var n int
		// #nosec G202 -- the query is one of trashKinds'
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (`+trashList(ctx, kind)+`) WHERE id = ?2`, userID, id).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		_, err := tx.ExecContext(ctx, `UPDATE `+k.table+` SET deleted_at = NULL, updated_at = `+nowSQL+` WHERE id = ?`, id) // #nosec G202 -- k is from trashKinds
		if err != nil && kind == "entry" && strings.Contains(err.Error(), "UNIQUE") {
			return invalid("restore", "error.restore_duplicate")
		}
		if err != nil && (kind == "tag" || kind == "view") && strings.Contains(err.Error(), "UNIQUE") {
			return invalid("restore", "error.restore_duplicate")
		}
		if err != nil {
			return err
		}
		if err := backFromTrash(ctx, tx, k.table, id, invalid("restore", "error.restore_duplicate")); err != nil || kind != "pass" {
			return err
		}
		entryID, err := passEntry(ctx, tx, userID, id)
		if err != nil {
			return err
		}
		return s.playthroughChanged(ctx, tx, userID, entryID)
	})
}

// backFromTrash settles a row restored or undeleted: a pass whose season
// has gone since becomes a whole-show pass, and a recommender the entry
// lists again since (or took in a merge) is refused with refusal.
func backFromTrash(ctx context.Context, tx *sql.Tx, table string, id int64, refusal error) error {
	switch table {
	case "passes":
		return offGoneSeason(ctx, tx, id)
	case "recommendations":
		twice, err := recommendedTwice(ctx, tx, id)
		if err != nil {
			return err
		}
		if twice {
			return refusal
		}
	}
	return nil
}

// namedAgain is SQL saying whether another live recommendation on
// recommendation r's entry names r's recommender: bringing r back would
// list them twice.
const namedAgain = `EXISTS (SELECT 1 FROM recommendations o WHERE o.entry_id = r.entry_id AND o.id <> r.id AND o.deleted_at IS NULL
	AND (o.person_id = r.person_id OR nullif(o.free_text, '') = r.free_text COLLATE NOCASE))`

func recommendedTwice(ctx context.Context, tx *sql.Tx, id int64) (bool, error) {
	var twice bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM recommendations r WHERE r.id = ? AND `+namedAgain+`)`, id).Scan(&twice)
	return twice, err
}

// offGoneSeason makes a pass back from the Trash a whole-show pass if
// its season has gone meanwhile (removed, or left behind by a merge or
// a Fix match).
func offGoneSeason(ctx context.Context, tx *sql.Tx, passID int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE passes SET season_work_id = NULL, updated_at = `+nowSQL+`
		WHERE id = ? AND season_work_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM works sw JOIN library_entries e ON e.work_id = sw.parent_id
			WHERE sw.id = passes.season_work_id AND e.id = passes.entry_id AND sw.deleted_at IS NULL)`, passID)
	return err
}
