package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// An imported anime show is matched to an AniList entry, whose season
// chain is then walked; the show's seasons, numbered as the lists had
// them, are mapped onto the chain's (internal/match). Until that's
// accepted, the picked entry, the chain and the mapping wait on the match
// row as its proposal. Accepting converts the custom show into an AniList
// show and stores the chain the way a walk does (ApplyAnimeChain).

// AnimeProposal is an anime show's picked AniList entry and how its
// seasons map onto the entry's chain.
type AnimeProposal struct {
	Seed  int64   `json:"seed"`  // the picked entry
	Score float64 `json:"score"` // its candidate's score
	By    string  `json:"by"`    // who picked it: auto or user
	// Chain is the walked chain (internal/provider/anilist.Chain); empty
	// while the walk hasn't run.
	Chain   json.RawMessage `json:"chain,omitempty"`
	Seasons []SeasonMapping `json:"seasons,omitempty"`
	// Sure: the mapping is unambiguous, so it can be accepted unseen.
	Sure bool `json:"sure,omitempty"`
	// Error says why the walk failed for good.
	Error string `json:"error,omitempty"`
}

// SeasonMapping says which chain season one of the imported show's
// seasons is.
type SeasonMapping struct {
	WorkID  int64   `json:"work_id"`           // the imported show's season
	AniList int64   `json:"anilist,omitempty"` // the chain season's entry; 0: none
	How     string  `json:"how,omitempty"`     // "title", "number", or "" (none)
	Score   float64 `json:"score,omitempty"`   // title: the similarity
	Sure    bool    `json:"sure,omitempty"`
}

// KeepSeason is one season of an imported show, as the lists numbered it.
type KeepSeason struct {
	WorkID int64
	Number int
	Title  string // the season's own name from the lists, if any
	Passes []PassBrief
}

// PassBrief is a pass in a line: its status and years.
type PassBrief struct {
	Status   string
	Started  int // year; 0 if unknown
	Finished int
}

// KeepSeasons returns the seasons of the match's imported show, in
// order, with the user's passes on each.
func (s *Store) KeepSeasons(ctx context.Context, userID, matchID int64) ([]KeepSeason, error) {
	m, err := s.Match(ctx, userID, matchID)
	if err != nil {
		return nil, err
	}
	seasons, err := queryList(ctx, s.q(ctx), func(r scanner) (KeepSeason, error) {
		var k KeepSeason
		return k, r.Scan(&k.WorkID, &k.Number)
	}, `SELECT id, coalesce(sort_index, 0) FROM works WHERE parent_id = ? AND deleted_at IS NULL ORDER BY sort_index, id`, m.WorkID)
	if err != nil {
		return nil, err
	}
	type pass struct {
		season int64
		PassBrief
	}
	passes, err := queryList(ctx, s.q(ctx), func(r scanner) (pass, error) {
		var p pass
		return p, r.Scan(&p.season, &p.Status, &p.Started, &p.Finished)
	}, `SELECT p.season_work_id, p.status, coalesce(p.started_year, 0), coalesce(p.finished_year, 0)
		FROM passes p JOIN library_entries e ON e.id = p.entry_id
		JOIN works s ON s.id = p.season_work_id AND s.parent_id = ?
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND p.deleted_at IS NULL
		ORDER BY coalesce(p.started, p.finished), p.id`, m.WorkID, userID)
	if err != nil {
		return nil, err
	}
	for i := range seasons {
		seasons[i].Title = m.Hints.SeasonTitles[seasons[i].Number]
		for _, p := range passes {
			if p.season == seasons[i].WorkID {
				seasons[i].Passes = append(seasons[i].Passes, p.PassBrief)
			}
		}
	}
	return seasons, nil
}

// SetMatchCandidates stores a pending match's candidates (best first)
// while it stays pending: an anime show whose chain is still to walk.
func (s *Store) SetMatchCandidates(ctx context.Context, userID, matchID int64, cands []MatchCandidate) error {
	if cands == nil {
		cands = []MatchCandidate{}
	}
	b, err := json.Marshal(cands)
	if err != nil {
		return err
	}
	var best any
	if len(cands) > 0 {
		best = cands[0].Score
	}
	return mustAffect(s.q(ctx).ExecContext(ctx, `UPDATE matches SET candidates = ?, score = ?, updated_at = `+nowSQL+`
		WHERE user_id = ? AND id = ? AND status = 'pending'`, string(b), best, userID, matchID))
}

// PickAnime records the pick of an AniList entry for an open match's
// show, its walk still to run: by "user" replaces any pick, by "auto"
// any but the user's (ErrNotFound).
func (s *Store) PickAnime(ctx context.Context, userID, matchID, seed int64, score float64, by string) error {
	if seed == 0 {
		return errors.New("anime pick without an entry")
	}
	b, err := json.Marshal(AnimeProposal{Seed: seed, Score: score, By: by})
	if err != nil {
		return err
	}
	return mustAffect(s.q(ctx).ExecContext(ctx, `UPDATE matches SET proposal = ?, updated_at = `+nowSQL+`
		WHERE user_id = ? AND id = ? AND status IN ('pending', 'review', 'failed')
		AND (? = 'user' OR proposal IS NULL OR proposal ->> '$.by' IS NOT 'user')`, string(b), userID, matchID, by))
}

// SetAnimeWalk fills in the walk of w.Seed (its chain, seasons, Sure,
// Error) on an open match still picked on that entry, keeping who picked
// it and its score, and returns the proposal as stored. ErrNotFound if
// another entry is picked since, or the match was dealt with.
func (s *Store) SetAnimeWalk(ctx context.Context, userID, matchID int64, w AnimeProposal) (AnimeProposal, error) {
	b, err := json.Marshal(w)
	if err != nil {
		return AnimeProposal{}, err
	}
	var stored string
	err = s.q(ctx).QueryRowContext(ctx, `UPDATE matches
		SET proposal = json_set(?, '$.by', proposal ->> '$.by', '$.score', proposal ->> '$.score'), updated_at = `+nowSQL+`
		WHERE user_id = ? AND id = ? AND status IN ('pending', 'review', 'failed') AND proposal ->> '$.seed' = ?
		RETURNING proposal`, string(b), userID, matchID, w.Seed).Scan(&stored)
	if err != nil {
		return AnimeProposal{}, notFound(err)
	}
	var p AnimeProposal
	return p, json.Unmarshal([]byte(stored), &p)
}

// ChainEntry is the user's entry besides entryID (OtherEntry) for the show of
// chain ch, which accepting ch for entryID merges the two into; 0 if there's
// none.
func (s *Store) ChainEntry(ctx context.Context, userID, entryID int64, ch AnimeChain) (int64, error) {
	for _, se := range ch.Seasons {
		if id, err := s.OtherEntry(ctx, userID, entryID, "show", "anilist", fmt.Sprint(se.AniList)); err != nil || id != 0 {
			return id, err
		}
	}
	return 0, nil
}

// AcceptAnimeMatch makes the match's custom show the AniList show of
// chain ch: seasons maps each of its seasons (by work ID) to the chain
// season (AniList ID) it is; seasons left out or mapped to 0 stay as they
// are, numbered after the chain. The show is keyed by the chain's root
// and stored as a walk would store it (ApplyAnimeChain), so it merges
// into a show of the same chain already in the catalog, and seasons
// mapped to one entry become one season, their passes handed over. picked
// is the entry the match was made on: ErrNotFound if the match's
// proposal has another entry since, or, accepting by "auto", is the
// user's pick. by is "auto" or "user", as for
// AcceptMatch. A TMDB anime show being moved (anime_move.go) sheds TMDB
// first, and its TMDB seasons that map to no entry and have no passes go.
func (s *Store) AcceptAnimeMatch(ctx context.Context, userID, matchID int64, ch AnimeChain, seasons map[int64]int64, picked int64,
	by string, score float64) (AcceptResult, ChainApplied, error) {
	var res AcceptResult
	var applied ChainApplied
	if len(ch.Seasons) == 0 || ch.Root.AniList == 0 {
		return res, applied, errors.New("anime chain without seasons")
	}
	open, err := openStatuses(by)
	if err != nil {
		return res, applied, err
	}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		since, err := lastChange(ctx, tx)
		if err != nil {
			return err
		}
		var workID int64
		var typ string
		var moving, keepApart bool
		err = tx.QueryRowContext(ctx, `SELECT m.work_id, w.type, `+movingSQL+`, coalesce(m.hints ->> '$.keep_apart', 0) FROM matches m
			JOIN works w ON w.id = m.work_id AND w.deleted_at IS NULL AND (w.is_custom = 1 OR `+movingSQL+`)
			JOIN library_entries e ON e.work_id = w.id AND e.user_id = m.user_id AND e.deleted_at IS NULL
			WHERE m.user_id = ? AND m.id = ? AND m.status IN (SELECT value FROM json_each(?))
			AND coalesce(m.proposal ->> '$.seed', ?) = ?
			AND (? <> 'auto' OR m.proposal IS NULL OR m.proposal ->> '$.by' IS NOT 'user')`,
			userID, matchID, open, picked, picked, by).Scan(&workID, &typ, &moving, &keepApart)
		if err != nil {
			return notFound(err)
		}
		if typ != "show" {
			return fmt.Errorf("match %d: a %s isn't an anime show", matchID, typ)
		}
		if moving {
			if err := offTMDB(ctx, tx, workID); err != nil {
				return err
			}
		} else if res.DroppedCover, err = dropCover(ctx, tx, workID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE works SET is_custom = 0, custom_genres = NULL, external_ids = json_patch(external_ids, ?),
			updated_at = `+nowSQL+` WHERE id = ?`, ch.Root.ids(), workID); err != nil {
			return err
		}
		for season, entry := range seasons {
			if entry == 0 {
				continue
			}
			if !slices.ContainsFunc(ch.Seasons, func(e ChainEntry) bool { return e.AniList == entry }) {
				return fmt.Errorf("AniList entry %d isn't a season of the chain", entry)
			}
			ids, _ := json.Marshal(map[string]any{"anilist": entry})
			if err := mustAffect(tx.ExecContext(ctx, `UPDATE works SET is_custom = 0, external_ids = json_patch(external_ids, ?),
				updated_at = `+nowSQL+` WHERE id = ? AND parent_id = ? AND deleted_at IS NULL`, string(ids), season, workID)); err != nil {
				return fmt.Errorf("season %d: %w", season, err)
			}
		}
		if moving {
			// TMDB's seasons that map to no entry go, unless a pass
			// points at one.
			mapped, _ := json.Marshal(seasons)
			if _, err := tx.ExecContext(ctx, `UPDATE works SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+`
				WHERE parent_id = ? AND deleted_at IS NULL
				AND coalesce((SELECT value FROM json_each(?) WHERE key = CAST(works.id AS TEXT)), 0) = 0
				AND NOT EXISTS (SELECT 1 FROM passes p WHERE p.season_work_id = works.id)`, workID, string(mapped)); err != nil {
				return err
			}
		}
		// A show of the chain already in the catalog wins over this one.
		if applied, err = applyAnimeChain(ctx, tx, workID, ch, false); err != nil {
			return err
		}
		if err := keptApart(ctx, tx, by, keepApart, userID, since); err != nil {
			return err
		}
		res.WorkID = applied.ShowID
		res.Merged = applied.ShowID != workID
		res.NeedsCover = applied.NeedsCover
		if res.EntryID, err = liveEntry(ctx, tx, userID, applied.ShowID); err != nil {
			return err
		}
		if moving {
			if err := closeMoves(ctx, tx, workID, matchID, "anilist", fmt.Sprint(picked), by, applied.ShowID); err != nil {
				return err
			}
		}
		return mustAffect(tx.ExecContext(ctx, `UPDATE matches SET status = 'accepted', source = 'anilist', source_id = ?, score = ?,
			decided_by = ?, into_work_id = ?, error = NULL, updated_at = `+nowSQL+` WHERE id = ?`,
			fmt.Sprint(picked), score, by, applied.ShowID, matchID))
	})
	return res, applied, err
}
