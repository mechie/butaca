package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
)

// Anime come from AniList, but one can still end up a TMDB work: picked
// from TMDB in search or review, or a film the lists didn't mark as
// anime, accepted on its own. A TMDB show or film whose snapshot says
// Japanese animation is moved to AniList: each user with an entry for it
// gets a match row marked from_tmdb (internal/match matches it as it
// would an imported anime work), and accepting one moves the work, for
// everyone who has it (AcceptMatch, AcceptAnimeMatch; offTMDB). See
// docs/decisions.md, "Moving anime off TMDB".

// tmdbAnimeSQL holds for a work w whose TMDB snapshot says Japanese
// animation: TMDB's Animation genre, and Japanese or from Japan.
// internal/web's tmdbAnime asks the same of a fetched snapshot.
const tmdbAnimeSQL = `EXISTS (SELECT 1 FROM json_each(w.metadata, '$.genres') g WHERE g.value ->> '$.id' = 16)
	AND (w.metadata ->> '$.original_language' = 'ja'
		OR EXISTS (SELECT 1 FROM json_each(w.metadata, '$.origin_country') c WHERE c.value = 'JP'))`

// AnimeMove is a TMDB anime work to move to AniList.
type AnimeMove struct {
	WorkID  int64
	Type    string // show or movie
	TMDB    string // its TMDB ID
	Matches []UserMatch
}

type UserMatch struct{ UserID, MatchID int64 }

// genericSeason is a season name that says only its number (TMDB's
// default), so it can't help map the season.
var genericSeason = regexp.MustCompile(`^(?i:season|series|part) [0-9]+$`)

// QueueAnimeMoves finds up to limit live TMDB shows and films that are
// anime and not moved yet (nor kept on TMDB, nor being moved), gives
// each user with an entry for one a pending match row marked from_tmdb,
// and returns them. A user's row from an import that was accepted onto
// the TMDB work is reopened, keeping what the lists said, and so is one
// a Fix match decided whose entry is back on the work (its Undo).
func (s *Shared) QueueAnimeMoves(ctx context.Context, limit int) ([]AnimeMove, error) {
	var moves []AnimeMove
	err := s.tx(ctx, func(tx *sql.Tx) error {
		type found struct {
			AnimeMove
			title, original string
		}
		works, err := queryList(ctx, tx, func(r scanner) (found, error) {
			var f found
			return f, r.Scan(&f.WorkID, &f.Type, &f.TMDB, &f.title, &f.original)
		}, `SELECT w.id, w.type, CAST(w.external_ids ->> '$.tmdb' AS TEXT), w.title, coalesce(w.original_title, '') FROM works w
			WHERE w.type IN ('show', 'movie') AND w.parent_id IS NULL AND w.deleted_at IS NULL AND w.is_custom = 0
			AND w.external_ids ->> '$.tmdb' IS NOT NULL AND `+tmdbAnimeSQL+`
			AND EXISTS (SELECT 1 FROM library_entries e WHERE e.work_id = w.id AND e.deleted_at IS NULL)
			AND NOT EXISTS (SELECT 1 FROM matches m WHERE m.work_id = w.id AND m.hints ->> '$.from_tmdb' = 1
				-- Not a row a Fix match decided onto another work: it settles
				-- nothing for those still on this one (its user's entry back
				-- after Undo is reopened).
				AND NOT (m.status = 'accepted' AND coalesce(m.into_work_id, m.work_id) <> w.id))
			ORDER BY w.id LIMIT ?`, limit)
		if err != nil {
			return err
		}
		for _, f := range works {
			hints := ImportHints{Anime: true, FromTMDB: true}
			if f.original != "" && f.original != f.title {
				hints.AltTitles = []string{f.original}
			}
			if f.Type == "show" {
				type season struct {
					n     int
					title string
				}
				seasons, err := queryList(ctx, tx, func(r scanner) (season, error) {
					var se season
					return se, r.Scan(&se.n, &se.title)
				}, `SELECT sort_index, title FROM works WHERE parent_id = ? AND deleted_at IS NULL AND sort_index IS NOT NULL`, f.WorkID)
				if err != nil {
					return err
				}
				for _, se := range seasons {
					if se.title != "" && !genericSeason.MatchString(se.title) {
						if hints.SeasonTitles == nil {
							hints.SeasonTitles = map[int]string{}
						}
						hints.SeasonTitles[se.n] = se.title
					}
				}
			}
			b, err := json.Marshal(hints)
			if err != nil {
				return err
			}
			// The lists' hints win over TMDB's, but it's anime now.
			if _, err := tx.ExecContext(ctx, `INSERT INTO matches (user_id, work_id, hints)
				SELECT user_id, work_id, ? FROM library_entries WHERE work_id = ? AND deleted_at IS NULL ORDER BY id
				ON CONFLICT (user_id, work_id) DO UPDATE SET status = 'pending',
					hints = json_patch(json_patch(excluded.hints, matches.hints), '{"anime": true, "from_tmdb": true}'),
					candidates = '[]', score = NULL, source = NULL, source_id = NULL, decided_by = NULL,
					into_work_id = NULL, error = NULL, proposal = NULL, updated_at = `+nowSQL+`
				WHERE matches.status = 'accepted'`, string(b), f.WorkID); err != nil {
				return err
			}
			f.Matches, err = queryList(ctx, tx, func(r scanner) (UserMatch, error) {
				var um UserMatch
				return um, r.Scan(&um.UserID, &um.MatchID)
			}, `SELECT user_id, id FROM matches WHERE work_id = ? AND status = 'pending' AND hints ->> '$.from_tmdb' = 1 ORDER BY id`, f.WorkID)
			if err != nil {
				return err
			}
			moves = append(moves, f.AnimeMove)
		}
		return nil
	})
	return moves, err
}

// movingSQL holds when match row m's work w is a TMDB work being moved
// to AniList (else it is an import's custom work).
const movingSQL = `(w.is_custom = 0 AND m.hints ->> '$.from_tmdb' = 1 AND w.external_ids ->> '$.tmdb' IS NOT NULL)`

// offTMDB strips TMDB from a work being moved to AniList, before it
// becomes AniList's: its TMDB ID becomes a link (works.links), and its
// TMDB data (snapshot, titles, covers; under TMDB's age limit) goes, so
// nothing refreshes it from TMDB again. Its seasons lose their TMDB IDs,
// episodes and covers too.
func offTMDB(ctx context.Context, tx *sql.Tx, workID int64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE works SET
		links = json_set(coalesce(links, '{}'), '$.tmdb', json_array(external_ids ->> '$.tmdb')),
		external_ids = json_remove(external_ids, '$.tmdb', '$.tmdb_collection'),
		metadata = NULL, metadata_at = NULL, titles = NULL, cover_path = NULL, updated_at = `+nowSQL+`
		WHERE id = ?`, workID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE works SET external_ids = json_remove(external_ids, '$.tmdb'), cover_path = NULL,
		metadata = NULL, metadata_at = NULL, updated_at = `+nowSQL+` WHERE parent_id = ? AND deleted_at IS NULL`, workID)
	return err
}

// closeMoves marks the other users' open rows for a moved work accepted
// too: the work they were about is AniList's now.
func closeMoves(ctx context.Context, tx *sql.Tx, workID, matchID int64, source, sourceID, by string, into int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE matches SET status = 'accepted', source = ?, source_id = ?, decided_by = ?,
		into_work_id = ?, error = NULL, updated_at = `+nowSQL+`
		WHERE work_id = ? AND id <> ? AND status IN ('pending', 'review', 'failed')`,
		source, sourceID, by, into, workID, matchID)
	return err
}
