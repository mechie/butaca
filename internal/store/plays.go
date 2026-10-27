package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
)

// Play outcomes, as stored.
var Outcomes = []string{"competitive", "coop_win", "coop_loss", "unfinished"}

// Play is one board game session.
type Play struct {
	ID      int64
	EntryID int64
	Date    fuzzy.Date
	Outcome string
	Notes   string
	Players []Player
}

// Player is someone at the table; Self is the user.
type Player struct {
	PersonID int64
	Name     string
	Self     bool
	Winner   bool
	Score    int // 0 = not recorded
}

// Won reports whether the user won: their own win in a competitive game,
// or the table's in a co-op one. An unfinished play has no winner.
func (p Play) Won() bool {
	switch p.Outcome {
	case "coop_win":
		return true
	case "coop_loss", "unfinished":
		return false
	}
	for _, pl := range p.Players {
		if pl.Self {
			return pl.Winner
		}
	}
	return false
}

// PlayInput is what the play form collects.
type PlayInput struct {
	Date    fuzzy.Date
	Outcome string
	Played  bool     // the user was at the table
	IWon    bool     // competitive games
	MyScore int      // 0 = none
	Others  []string // other players, resolved through aliases
	Winners []string // which of them won (competitive)
	Notes   string
}

// AddPlay logs a play of a board game.
func (s *Store) AddPlay(ctx context.Context, userID, entryID int64, in PlayInput) (int64, error) {
	if !oneOf(in.Outcome, Outcomes) {
		return 0, invalid("outcome", "error.outcome")
	}
	var id int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		_, typ, err := entryWork(ctx, tx, userID, entryID)
		if err != nil {
			return err
		}
		if typ != "board_game" {
			return invalid("play", "error.plays_board_games")
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO plays (entry_id, date, outcome, notes) VALUES (?, ?, ?, ?)`,
			entryID, in.Date.Null(), in.Outcome, nullString(in.Notes))
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		competitive := in.Outcome == "competitive"
		if in.Played {
			if _, err := tx.ExecContext(ctx, `INSERT INTO play_players (play_id, person_id, is_self, is_winner, score) VALUES (?, NULL, 1, ?, ?)`,
				id, boolInt(competitive && in.IWon), nullInt(in.MyScore)); err != nil {
				return err
			}
		}
		// Winners named but not listed as players still played.
		names := slices.Clone(in.Others)
		for _, w := range in.Winners {
			if !slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, w) }) {
				names = append(names, w)
			}
		}
		people, err := resolvePeople(ctx, tx, userID, names)
		if err != nil {
			return err
		}
		winners := map[int64]bool{}
		if competitive && len(in.Winners) > 0 {
			ids, err := resolvePeople(ctx, tx, userID, in.Winners)
			if err != nil {
				return err
			}
			for _, w := range ids {
				winners[w] = true
			}
		}
		for _, p := range people {
			if _, err := tx.ExecContext(ctx, `INSERT INTO play_players (play_id, person_id, is_self, is_winner) VALUES (?, ?, 0, ?)`,
				id, p, boolInt(winners[p])); err != nil {
				return err
			}
		}
		return nil
	})
	return id, err
}

// Plays returns a board game's live plays, newest first, with players.
func (s *Store) Plays(ctx context.Context, userID, entryID int64) ([]Play, error) {
	plays, err := queryList(ctx, s.DB, func(r scanner) (Play, error) {
		var p Play
		var date string
		err := r.Scan(&p.ID, &p.EntryID, &date, &p.Outcome, &p.Notes)
		p.Date = fuzzy.Date(date)
		return p, err
	}, `SELECT pl.id, pl.entry_id, coalesce(pl.date, ''), coalesce(pl.outcome, ''), coalesce(pl.notes, '')
		FROM plays pl JOIN library_entries e ON e.id = pl.entry_id
		WHERE pl.entry_id = ? AND e.user_id = ? AND pl.deleted_at IS NULL
		ORDER BY coalesce(pl.date, '') DESC, pl.id DESC`, entryID, userID)
	if err != nil {
		return nil, err
	}
	for i := range plays {
		plays[i].Players, err = queryList(ctx, s.DB, func(r scanner) (Player, error) {
			var p Player
			return p, r.Scan(&p.PersonID, &p.Name, &p.Self, &p.Winner, &p.Score)
		}, `SELECT coalesce(pp.person_id, 0), coalesce(pe.name, ''), pp.is_self, pp.is_winner, coalesce(pp.score, 0)
			FROM play_players pp LEFT JOIN people pe ON pe.id = pp.person_id
			WHERE pp.play_id = ? AND (pe.id IS NULL OR pe.deleted_at IS NULL)
			ORDER BY pp.is_self DESC, pe.name COLLATE NOCASE`, plays[i].ID)
		if err != nil {
			return nil, err
		}
	}
	return plays, nil
}

// TrashPlay moves a play to the Trash.
func (s *Store) TrashPlay(ctx context.Context, userID, id int64) (entryID int64, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT pl.entry_id FROM plays pl JOIN library_entries e ON e.id = pl.entry_id
		WHERE pl.id = ? AND e.user_id = ? AND pl.deleted_at IS NULL`, id, userID).Scan(&entryID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	return entryID, mustAffect(s.DB.ExecContext(ctx, `UPDATE plays SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+` WHERE id = ?`, id))
}

// PlayStats is a board game's record in one year.
type PlayStats struct {
	EntryID int64
	Plays   int
	Decided int // plays that were won or lost (not unfinished)
	Wins    int
}

// YearPlays returns each board game's plays and wins in a year.
func (s *Store) YearPlays(ctx context.Context, userID int64, year int) (map[int64]PlayStats, error) {
	rows, err := queryList(ctx, s.DB, func(r scanner) (PlayStats, error) {
		var p PlayStats
		return p, r.Scan(&p.EntryID, &p.Plays, &p.Decided, &p.Wins)
	}, `SELECT pl.entry_id, count(*), count(*) FILTER (WHERE pl.outcome IS NOT 'unfinished'),
		sum(CASE pl.outcome WHEN 'coop_win' THEN 1 WHEN 'coop_loss' THEN 0 WHEN 'unfinished' THEN 0
			ELSE coalesce((SELECT is_winner FROM play_players pp WHERE pp.play_id = pl.id AND pp.is_self), 0) END)
		FROM plays pl JOIN library_entries e ON e.id = pl.entry_id AND e.deleted_at IS NULL
		WHERE e.user_id = ? AND pl.deleted_at IS NULL AND pl.year = ?
		GROUP BY pl.entry_id`, userID, year)
	if err != nil {
		return nil, err
	}
	out := map[int64]PlayStats{}
	for _, r := range rows {
		out[r.EntryID] = r
	}
	return out, nil
}
