package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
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
	// The store IDs a custom game goes by stay with it: its users' copies,
	// those that left their account too, are from now on of into's IGDB
	// game.
	users := make([]int64, len(entries))
	for i, e := range entries {
		users[i] = e.user
	}
	list, err := json.Marshal(users)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE store_games SET matched_at = `+nowSQL+`, igdb_cover = NULL, igdb_picked = 1,
			igdb_id = (SELECT CAST(external_ids ->> '$.igdb' AS INTEGER) FROM works WHERE id = ?1)
		WHERE NOT igdb_picked AND (service, game_id) IN (SELECT service, game_id FROM work_store_ids WHERE work_id = ?2)
			AND user_id IN (SELECT value FROM json_each(?3))
			AND EXISTS (SELECT 1 FROM works WHERE id = ?1 AND type = 'game' AND external_ids ->> '$.igdb' IS NOT NULL)`, into, from, string(list)); err != nil {
		return err
	}
	for _, q := range []string{
		// Entries in the Trash follow, so restoring one finds its work.
		`UPDATE library_entries SET work_id = :into, updated_at = ` + nowSQL + ` WHERE work_id = :from AND deleted_at IS NOT NULL AND merged_into IS NULL`,
		`INSERT OR IGNORE INTO collection_works (collection_id, work_id, position) SELECT collection_id, :into, position FROM collection_works WHERE work_id = :from`,
		`DELETE FROM collection_works WHERE work_id = :from`,
		// Matches accepted onto from were accepted onto into.
		`UPDATE matches SET into_work_id = :into, updated_at = ` + nowSQL + ` WHERE into_work_id = :from`,
	} {
		if _, err := tx.ExecContext(ctx, q, sql.Named("into", into), sql.Named("from", from)); err != nil {
			return err
		}
	}
	return mergeWork(ctx, tx, into, from)
}

// mergeEntry moves everything hanging off entry from (one user's) into
// entry into, the way a person merge does: passes, activity,
// recommendations (each recommender once), plays, tags, where it's
// owned and year ranks move (into keeps its own rank in a year both are ranked in, unless
// its own is hidden there and from's shown); both notes join (past the
// limit, the entry's form asks to shorten them); into keeps its own score
// and backlog place, taking from's where it has none; from is
// soft-deleted with merged_into set.
func mergeEntry(ctx context.Context, tx *sql.Tx, into, from int64) error {
	for _, q := range []string{
		// Ranks first, while each entry's years are its own: into's
		// rank hidden (into isn't in that year) gives way to from's
		// shown one.
		`DELETE FROM year_ranks WHERE entry_id = :into
			AND year IN (SELECT r.year FROM year_ranks r WHERE r.entry_id = :from
				AND r.year IN (SELECT year FROM v_entry_years WHERE entry_id = :from))
			AND year NOT IN (SELECT year FROM v_entry_years WHERE entry_id = :into)`,
		`UPDATE OR IGNORE year_ranks SET entry_id = :into, updated_at = ` + nowSQL + ` WHERE entry_id = :from`,
		`DELETE FROM year_ranks WHERE entry_id = :from`,
		// Where it's owned, while each entry's playthroughs are its own:
		// owned on a service by either is owned, with the console either
		// says.
		`DELETE FROM entry_owned WHERE entry_id = :into AND (state = 'not_owned' AND service IN (SELECT service FROM v_owned WHERE entry_id = :from)
			OR state = 'owned' AND platform IS NULL AND service IN (SELECT service FROM entry_owned WHERE entry_id = :from AND platform IS NOT NULL))`,
		`INSERT OR IGNORE INTO entry_owned (entry_id, service, state, platform) SELECT :into, service, state, platform FROM entry_owned
			WHERE entry_id = :from AND (state <> 'not_owned' OR service NOT IN (SELECT service FROM v_owned WHERE entry_id = :into))`,
		`DELETE FROM entry_owned WHERE entry_id = :from`,
		storeGamesFollowSQL(`:from`, `(SELECT work_id FROM library_entries WHERE id = :into)`),
		`UPDATE passes SET entry_id = :into, updated_at = ` + nowSQL + ` WHERE entry_id = :from`,
		`UPDATE steam_playtime SET entry_id = :into, updated_at = ` + nowSQL + ` WHERE entry_id = :from`,
		`UPDATE health_dismissals SET entry_id = :into WHERE entry_id = :from AND problem IN ('playtime', 'steam_dates', 'split')`,
		`UPDATE activity SET entry_id = :into, updated_at = ` + nowSQL + ` WHERE entry_id = :from`,
		// A recommender both entries name is kept once, with the earliest
		// date and every note (as MergePeople does), however many times
		// from names them; from's rows stay behind with it, out of sight.
		`WITH same AS (SELECT i.id, f.id AS f, f.date, f.note FROM recommendations i JOIN recommendations f
				ON f.entry_id = :from AND f.deleted_at IS NULL
				AND (f.person_id = i.person_id OR nullif(f.free_text, '') = i.free_text COLLATE NOCASE)
			WHERE i.entry_id = :into AND i.deleted_at IS NULL
			UNION ALL SELECT id, 0, date, note FROM recommendations WHERE entry_id = :into AND deleted_at IS NULL),
		notes AS (SELECT id, note, min(f) AS first FROM same WHERE coalesce(note, '') <> '' GROUP BY id, note),
		merged AS (SELECT s.id, min(s.date) AS date,
				(SELECT group_concat(n.note, char(10) ORDER BY n.first) FROM notes n WHERE n.id = s.id) AS note
			FROM same s GROUP BY s.id HAVING count(*) > 1)
		UPDATE recommendations SET date = m.date, note = m.note, updated_at = ` + nowSQL + `
			FROM merged m WHERE recommendations.id = m.id
			AND (coalesce(m.date, '') <> coalesce(recommendations.date, '') OR coalesce(m.note, '') <> coalesce(recommendations.note, ''))`,
		`UPDATE recommendations SET entry_id = :into, updated_at = ` + nowSQL + ` WHERE entry_id = :from
			AND NOT (deleted_at IS NULL AND EXISTS (SELECT 1 FROM recommendations i WHERE i.entry_id = :into AND i.deleted_at IS NULL
				AND (i.person_id = recommendations.person_id OR nullif(i.free_text, '') = recommendations.free_text COLLATE NOCASE)))`,
		`UPDATE plays SET entry_id = :into, updated_at = ` + nowSQL + ` WHERE entry_id = :from`,
		`INSERT OR IGNORE INTO entry_tags (entry_id, tag_id) SELECT :into, tag_id FROM entry_tags WHERE entry_id = :from`,
		`DELETE FROM entry_tags WHERE entry_id = :from`,
		`UPDATE library_entries AS i SET
			notes = CASE WHEN coalesce(i.notes, '') = '' THEN f.notes
				WHEN coalesce(f.notes, '') IN ('', i.notes) THEN i.notes ELSE i.notes || char(10) || char(10) || f.notes END,
			score = coalesce(i.score, f.score),
			score_declined = CASE WHEN coalesce(i.score, f.score) IS NULL THEN max(i.score_declined, f.score_declined) ELSE 0 END,
			backlog_rank = CASE WHEN i.in_backlog = 0 AND f.in_backlog = 1 THEN f.backlog_rank ELSE i.backlog_rank END,
			in_backlog = max(i.in_backlog, f.in_backlog),
			updated_at = ` + nowSQL + `
			FROM (SELECT notes, score, score_declined, in_backlog, backlog_rank FROM library_entries WHERE id = :from) AS f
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
// the passes of from's and from's is merged into it; the others move over
// in their order, keeping their number where into has none (so the
// provider's season of that number, once sent, is theirs); an unnumbered
// one, or one whose number another took, is numbered after the last.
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
			AND i.sort_index = f.sort_index ORDER BY i.is_custom, i.id LIMIT 1)
		FROM works f WHERE f.parent_id = ?2 AND f.deleted_at IS NULL ORDER BY f.sort_index IS NULL, f.sort_index, f.id`, into, from)
	if err != nil {
		return err
	}
	held, err := queryList(ctx, tx, scanOne[int],
		`SELECT coalesce(sort_index, 0) FROM works WHERE parent_id = ? AND deleted_at IS NULL`, into)
	if err != nil {
		return err
	}
	used := map[int]bool{}
	last := 0
	for _, n := range held {
		used[n], last = true, max(last, n)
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
		n := x.n
		if n <= 0 || used[n] {
			if last == math.MaxInt {
				return errors.New("no season number left")
			}
			n = last + 1
		}
		used[n], last = true, max(last, n)
		if _, err := tx.ExecContext(ctx, `UPDATE works SET parent_id = ?, sort_index = ?, updated_at = `+nowSQL+` WHERE id = ?`,
			into, n, x.id); err != nil {
			return err
		}
	}
	return nil
}
