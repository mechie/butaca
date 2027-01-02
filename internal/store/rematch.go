package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrSeasonMissing refuses a rematch that would leave a pass on a season
// the new work doesn't have.
var ErrSeasonMissing = errors.New("the new work lacks a season passes are on")

// Rematched says what RematchEntry did.
type Rematched struct {
	WorkID     int64
	Created    bool // the work is new to the catalog
	Same       bool // the entry was already on that work: nothing changed
	NeedsCover bool // the work has no cover yet
	// DroppedCover is the cover file uploaded for a work entered by hand,
	// which the provider work doesn't keep: the caller deletes it.
	DroppedCover string
}

// EntryMatch is what MatchEntry finds: Into is the user's other entry for
// the work picked, 0 for none, and Ask says to ask which season is which
// (EntriesMerge.Ask) before moving anything. Created: the work is new to
// the catalog.
type EntryMatch struct {
	WorkID     int64
	Into       int64
	Ask        bool
	Created    bool
	NeedsCover bool
}

// Asks says that the user is asked something before the entry moves.
func (m EntryMatch) Asks() bool { return m.Into != 0 || m.Ask }

// MatchEntry is what matching the user's entry to w takes. Another entry
// they have for it (OtherEntry) takes this one in, once they say so
// (MergeMatchedPreview). Else, for a show, it puts w in the catalog, whose
// seasons the user is asked about; but not for one entered by hand, which
// becomes w instead, its seasons the ones of their number (RematchEntry).
func (s *Store) MatchEntry(ctx context.Context, userID, entryID int64, w CatalogWork) (EntryMatch, error) {
	var res EntryMatch
	if err := w.complete(); err != nil {
		return res, err
	}
	err := withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		e, err := s.Entry(ctx, userID, entryID)
		if err != nil {
			return err
		}
		if w.Type != e.Work.Type {
			return errOtherType(e.Work.Type, w.Type)
		}
		if res.Into, err = s.OtherEntry(ctx, userID, entryID, w.Type, w.Source, w.sourceID()); err != nil {
			return err
		}
		switch {
		case res.Into != 0:
			had, err := s.Entry(ctx, userID, res.Into)
			if err != nil {
				return err
			}
			work, err := foundWork(ctx, tx, w.Type, w.Source, w.sourceID())
			if err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
			if had.Work.ID != work { // another source's, linked to w, whose details aren't its own
				res.WorkID = had.Work.ID
				return nil
			}
		case e.Work.IsCustom || w.Type != "show":
			return nil
		}
		if res.WorkID, res.Created, err = catalogWork(ctx, tx, w); err != nil || res.WorkID == e.Work.ID {
			return err
		}
		if err := ensureSeasons(ctx, tx, res.WorkID, w.Seasons); err != nil {
			return err
		}
		if err := needsCover(ctx, tx, res.WorkID, &res.NeedsCover); err != nil {
			return err
		}
		m, err := s.rematchPreview(ctx, tx, userID, e, res.WorkID, nil)
		res.Ask = m.Ask
		return err
	})
	return res, err
}

// OtherEntry is the user's entry besides entryID that source's sourceID, of
// type typ, goes into when it's picked for entryID: one for that very work,
// else one for another source's that is linked to it. One entered by hand
// that keeps the ID isn't one; 0 if there's none.
func (s *Store) OtherEntry(ctx context.Context, userID, entryID int64, typ, source, sourceID string) (int64, error) {
	var id int64
	work, err := foundWork(ctx, s.q(ctx), typ, source, sourceID)
	if err == nil {
		id, err = liveEntry(ctx, s.q(ctx), userID, work)
	}
	if errors.Is(err, ErrNotFound) {
		id, err = s.CatalogEntry(ctx, userID, typ, source, sourceID)
	}
	if err != nil || id == 0 || id == entryID {
		return 0, err
	}
	e, err := s.Entry(ctx, userID, id)
	if err != nil || e.Work.IsCustom {
		return 0, err
	}
	return id, nil
}

// foundWork is source's work sourceID in the catalog, as catalogWork finds
// it: the show sourceID is a season of, where seasons have IDs of their own.
func foundWork(ctx context.Context, q querier, typ, source, sourceID string) (int64, error) {
	id, err := providerWork(ctx, q, typ, source, sourceID)
	if errors.Is(err, sql.ErrNoRows) && seasonKeyed[source] {
		id, err = showOfSeason(ctx, q, typ, source, sourceID)
	}
	return id, notFound(err)
}

func errOtherType(is, picked string) error {
	return fmt.Errorf("a %s can't become a %s", is, picked)
}

// errInLibrary refuses a rematch onto a work the user has another entry
// for: the two merge instead, which MatchEntry says.
var errInLibrary = errors.New("the user has an entry for the new work")

// RematchEntry moves the user's entry off the provider work it was
// matched to and onto w, for a match that was wrong; a work the user
// entered by hand becomes w instead (rematchCustom). Only the user's own
// data moves: the old work stays in the catalog as it is (others may
// have it), and so do shared collections. An imported entry's match records
// the new pick as the user's. Only where MatchEntry asks nothing: a show's
// passes go to the new work's seasons by number (ErrSeasonMissing if that
// leaves one behind), and an entry the user has for w is an error.
func (s *Store) RematchEntry(ctx context.Context, userID, entryID int64, w CatalogWork) (Rematched, error) {
	var res Rematched
	if err := w.complete(); err != nil {
		return res, err
	}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var old int64
		var typ string
		var custom bool
		err := tx.QueryRowContext(ctx, `SELECT w.id, w.type, w.is_custom FROM library_entries e
			JOIN works w ON w.id = e.work_id AND w.parent_id IS NULL AND (w.is_custom = 0 OR w.created_by = e.user_id)
			WHERE e.id = ? AND e.user_id = ? AND e.deleted_at IS NULL`, entryID, userID).Scan(&old, &typ, &custom)
		if err != nil {
			return notFound(err)
		}
		if w.Type != typ {
			return errOtherType(typ, w.Type)
		}
		if custom {
			return rematchCustom(ctx, tx, userID, old, w, &res)
		}
		if res.WorkID, res.Created, err = catalogWork(ctx, tx, w); err != nil {
			return err
		}
		if res.WorkID == old {
			// Picking the same work again still fetches a cover it lacks.
			res.Same = true
			return needsCover(ctx, tx, res.WorkID, &res.NeedsCover)
		}
		if err := notInLibrary(ctx, tx, userID, res.WorkID); err != nil {
			return err
		}
		if err := ensureSeasons(ctx, tx, res.WorkID, w.Seasons); err != nil {
			return err
		}
		var aniList bool
		if err := tx.QueryRowContext(ctx, `SELECT external_ids ->> '$.anilist' IS NOT NULL FROM works WHERE id = ?`, old).Scan(&aniList); err != nil {
			return err
		}
		if err := moveSeasonPasses(ctx, tx, entryID, old, res.WorkID, aniList != (w.Source == "anilist")); err != nil {
			return err
		}
		if err := entryOnto(ctx, tx, entryID, res.WorkID); err != nil {
			return err
		}
		if err := workMoved(ctx, tx, userID, old, res.WorkID, w.Source, w.sourceID()); err != nil {
			return err
		}
		return needsCover(ctx, tx, res.WorkID, &res.NeedsCover)
	})
	return res, err
}

// notInLibrary refuses a work the user has an entry for.
func notInLibrary(ctx context.Context, tx *sql.Tx, userID, workID int64) error {
	_, err := liveEntry(ctx, tx, userID, workID)
	switch {
	case err == nil:
		return errInLibrary
	case errors.Is(err, ErrNotFound):
		return nil
	}
	return err
}

// entryOnto moves an entry, and its games on stores, onto another work.
func entryOnto(ctx context.Context, tx *sql.Tx, entryID, workID int64) error {
	var were string
	if err := tx.QueryRowContext(ctx, `SELECT json_group_array(json_array(g.id, g.igdb_id, g.igdb_picked))
		FROM v_store_copies c JOIN store_games g USING (user_id, service, game_id) WHERE c.entry_id = ?`, entryID).Scan(&were); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, storeGamesFollowSQL(`?1`, `?2`), entryID, workID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE library_entries SET work_id = ?, updated_at = `+nowSQL+` WHERE id = ?`,
		workID, entryID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO store_game_moves (change_id, store_game_id, was_igdb_id, was_picked, igdb_id)
		SELECT `+lastEntryChangeSQL+`, g.id, j.value ->> 1, j.value ->> 2, g.igdb_id
		FROM json_each(?2) j JOIN store_games g ON g.id = j.value ->> 0
		WHERE g.igdb_id IS NOT j.value ->> 1 OR g.igdb_picked <> j.value ->> 2`, entryID, were)
	return err
}

// workMoved has the user's collections and match for work from follow
// their entry onto provider work into, which is source's sourceID.
func workMoved(ctx context.Context, tx *sql.Tx, userID, from, into int64, source, sourceID string) error {
	for _, q := range []string{
		`INSERT OR IGNORE INTO collection_works (collection_id, work_id, position)
			SELECT collection_id, :to, position FROM collection_works
			WHERE work_id = :from AND collection_id IN (SELECT id FROM collections WHERE user_id = :user)`,
		`DELETE FROM collection_works WHERE work_id = :from AND collection_id IN (SELECT id FROM collections WHERE user_id = :user)`,
		// The user's pick decides their match for the old work: one
		// accepted follows the entry, and one still open (an anime
		// on its way off TMDB) is accepted onto the pick rather
		// than failing as if the entry were trashed.
		`UPDATE matches SET status = 'accepted', source = :source, source_id = :source_id, decided_by = 'user', into_work_id = :to,
			error = NULL, updated_at = ` + nowSQL + `
			WHERE user_id = :user AND status <> 'kept_custom' AND coalesce(into_work_id, work_id) = :from`,
	} {
		if _, err := tx.ExecContext(ctx, q, sql.Named("to", into), sql.Named("from", from), sql.Named("user", userID),
			sql.Named("source", source), sql.Named("source_id", sourceID)); err != nil {
			return err
		}
	}
	return nil
}

// matchAccepted records provider work into, source's sourceID, as the
// user's pick for custom work old, if that was imported.
func matchAccepted(ctx context.Context, tx *sql.Tx, userID, old, into int64, source, sourceID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE matches SET status = 'accepted', source = ?, source_id = ?, decided_by = 'user',
		into_work_id = ?, error = NULL, updated_at = `+nowSQL+` WHERE user_id = ? AND work_id = ?`,
		source, sourceID, into, userID, old)
	return err
}

// lastEntryChangeSQL is the latest change of the entry ?1's own row.
const lastEntryChangeSQL = `(SELECT max(id) FROM change_log WHERE table_name = 'library_entries' AND row_id = ?1)`

// storeGamesFollowed lists the games on stores that followed the entry in a
// change of work, as a JSON array: those that haven't changed game since and
// aren't another entry's by now. It's asked before the entry moves back,
// which can make one look like another's.
func storeGamesFollowed(ctx context.Context, tx *sql.Tx, entryID, changeID int64) (list string, err error) {
	err = tx.QueryRowContext(ctx, `SELECT json_group_array(g.id) FROM store_game_moves m
		JOIN store_games g ON g.id = m.store_game_id AND g.igdb_id IS m.igdb_id
		WHERE m.change_id = ? AND NOT EXISTS (SELECT 1 FROM v_store_copies c
			WHERE c.user_id = g.user_id AND c.service = g.service AND c.game_id = g.game_id AND c.entry_id <> ?)`, changeID, entryID).Scan(&list)
	return list, err
}

// storeGamesGoBack puts games as they were before a change of work, now
// undone by the entry's latest change. Undoing that one moves them again.
func storeGamesGoBack(ctx context.Context, tx *sql.Tx, entryID, changeID int64, games string) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO store_game_moves (change_id, store_game_id, was_igdb_id, was_picked, igdb_id)
		SELECT `+lastEntryChangeSQL+`, g.id, g.igdb_id, g.igdb_picked, m.was_igdb_id
		FROM store_game_moves m JOIN store_games g ON g.id = m.store_game_id
		WHERE m.change_id = ?2 AND g.id IN (SELECT value FROM json_each(?3))`, entryID, changeID, games); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE store_games SET matched_at = iif(m.was_igdb_id IS NULL, NULL, `+nowSQL+`),
			igdb_cover = iif(store_games.igdb_id IS m.was_igdb_id, igdb_cover, NULL), igdb_id = m.was_igdb_id, igdb_picked = m.was_picked
		FROM store_game_moves m WHERE m.change_id = ? AND store_games.id = m.store_game_id
			AND store_games.id IN (SELECT value FROM json_each(?))`, changeID, games)
	return err
}

// storeGamesFollowSQL makes an entry's games on stores the IGDB game of the
// work it's about to move to, so that it still owns them: those that left
// the account too, for when they're back. The expressions give the entry
// and the work.
func storeGamesFollowSQL(entry, work string) string {
	return `UPDATE store_games SET matched_at = ` + nowSQL + `, igdb_cover = iif(igdb_id IS w.igdb, igdb_cover, NULL), igdb_id = w.igdb, igdb_picked = 1
		FROM (SELECT CAST(external_ids ->> '$.igdb' AS INTEGER) AS igdb FROM works WHERE id = ` + work + ` AND type = 'game') AS w
		WHERE w.igdb IS NOT NULL AND (user_id, service, game_id) IN (SELECT user_id, service, game_id FROM v_store_copies WHERE entry_id = ` + entry + `)`
}

// rematchCustom makes the user's custom work old the provider work w, as
// accepting a match does (becomeProvider): it is converted in place, or
// merged into w when the catalog has it; their entry stays. Its match, if it
// was imported, records the pick as the user's.
func rematchCustom(ctx context.Context, tx *sql.Tx, userID, old int64, w CatalogWork, res *Rematched) error {
	target, err := providerWork(ctx, tx, w.Type, w.Source, w.sourceID())
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if target != 0 {
		if err := notInLibrary(ctx, tx, userID, target); err != nil {
			return err
		}
	}
	var merged bool
	if res.WorkID, merged, res.DroppedCover, err = becomeProvider(ctx, tx, old, w.Type, w); err != nil {
		return err
	}
	res.Created = !merged
	if err := matchAccepted(ctx, tx, userID, old, res.WorkID, w.Source, w.sourceID()); err != nil {
		return err
	}
	return needsCover(ctx, tx, res.WorkID, &res.NeedsCover)
}

func needsCover(ctx context.Context, tx *sql.Tx, workID int64, needs *bool) error {
	var cover sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT cover_path FROM works WHERE id = ?`, workID).Scan(&cover)
	*needs = cover.String == ""
	return err
}

// moveSeasonPasses points the entry's passes on live seasons of show
// from at the seasons of show to with the same numbers (the provider's
// before a custom one), unless one of the two is AniList's (across), whose
// numbers are its own: ErrSeasonMissing if a live pass is left on from.
// A trashed pass whose season doesn't map stays where it is, to be a
// whole-show pass if restored (offGoneSeason).
func moveSeasonPasses(ctx context.Context, tx *sql.Tx, entryID, from, to int64, across bool) error {
	if across {
		to = 0 // which has no seasons
	}
	if _, err := tx.ExecContext(ctx, `UPDATE passes SET season_work_id = m.to_id, updated_at = `+nowSQL+`
		FROM (SELECT s.id AS from_id, (SELECT n.id FROM works n WHERE n.parent_id = ?3 AND n.sort_index = s.sort_index AND n.deleted_at IS NULL
			ORDER BY n.is_custom, n.id LIMIT 1) AS to_id FROM works s WHERE s.parent_id = ?2 AND s.deleted_at IS NULL) AS m
		WHERE passes.entry_id = ?1 AND passes.season_work_id = m.from_id AND m.to_id IS NOT NULL`, entryID, from, to); err != nil {
		return err
	}
	var left bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM passes p JOIN works s ON s.id = p.season_work_id
		WHERE p.entry_id = ? AND p.deleted_at IS NULL AND s.parent_id = ?)`, entryID, from).Scan(&left); err != nil {
		return err
	}
	if left {
		return ErrSeasonMissing
	}
	return nil
}
