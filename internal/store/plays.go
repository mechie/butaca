package store

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
)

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

func (s *Store) AddPlay(ctx context.Context, userID, entryID int64, in PlayInput) (int64, error) {
	if !slices.Contains(Outcomes, in.Outcome) {
		return 0, invalid("outcome", "error.outcome")
	}
	if err := checkNotes(in.Notes); err != nil {
		return 0, err
	}
	in.Others, in.Winners = cleanNames(in.Others), cleanNames(in.Winners)
	if err := checkPeople("players", in.Others); err != nil {
		return 0, err
	}
	if err := checkPeople("players", in.Winners); err != nil {
		return 0, err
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
		listed := map[string]bool{}
		for _, n := range names {
			listed[strings.ToLower(n)] = true
		}
		for _, w := range in.Winners {
			if !listed[strings.ToLower(w)] {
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
	plays, err := queryList(ctx, s.q(ctx), func(r scanner) (Play, error) {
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
		plays[i].Players, err = queryList(ctx, s.q(ctx), func(r scanner) (Player, error) {
			var p Player
			return p, r.Scan(&p.PersonID, &p.Name, &p.Self, &p.Winner, &p.Score)
		}, `SELECT coalesce(pp.person_id, 0), coalesce(pe.name, ''), pp.is_self, pp.is_winner, coalesce(pp.score, 0)
			FROM play_players pp LEFT JOIN people pe ON pe.id = pp.person_id
			WHERE pp.play_id = ? AND (pe.id IS NULL OR pe.deleted_at IS NULL)
			ORDER BY pp.is_self DESC, pe.name COLLATE NOCASE, pe.id`, plays[i].ID)
		if err != nil {
			return nil, err
		}
	}
	return plays, nil
}

func (s *Store) TrashPlay(ctx context.Context, userID, id int64) (entryID int64, err error) {
	err = s.q(ctx).QueryRowContext(ctx, `SELECT pl.entry_id FROM plays pl JOIN library_entries e ON e.id = pl.entry_id
		WHERE pl.id = ? AND e.user_id = ? AND pl.deleted_at IS NULL`, id, userID).Scan(&entryID)
	if err != nil {
		return 0, notFound(err)
	}
	return entryID, mustAffect(s.q(ctx).ExecContext(ctx, `UPDATE plays SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+` WHERE id = ?`, id))
}

// WinRate is the user's record in one kind of board game play.
type WinRate struct {
	Plays   int
	Decided int // won or lost: not unfinished
	Wins    int
}

// GamePlays is one board game's plays.
type GamePlays struct {
	EntryID int64
	Title   string
	WinRate
}

// PlayYear is the number of plays in a year.
type PlayYear struct {
	Year  int
	Plays int
}

// BoardGames sums up board game plays. Co-op and competitive plays are
// kept apart: winning together and beating the table aren't the same
// record. Unfinished plays count as plays, never as wins or losses.
type BoardGames struct {
	Plays       int
	Years       []PlayYear // newest first; undated plays are in Plays only
	Competitive WinRate
	Coop        WinRate
	Unfinished  int
	Games       []GamePlays // most played first
}

// BoardGames returns the user's plays, in year (0 = all).
func (s *Store) BoardGames(ctx context.Context, userID int64, year int) (BoardGames, error) {
	type play struct {
		entry   int64
		title   string
		year    int
		outcome string
		won     bool
	}
	q := `SELECT pl.entry_id, ` + shownTitle(ctx, "w") + `, coalesce(pl.year, 0), coalesce(pl.outcome, 'competitive'),
		coalesce((SELECT is_winner FROM play_players pp WHERE pp.play_id = pl.id AND pp.is_self), 0)
		FROM plays pl
		JOIN library_entries e ON e.id = pl.entry_id AND e.deleted_at IS NULL
		JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND pl.deleted_at IS NULL`
	args := []any{userID}
	if year != 0 {
		q += ` AND pl.year = ?`
		args = append(args, year)
	}
	plays, err := queryList(ctx, s.q(ctx), func(r scanner) (play, error) {
		var p play
		return p, r.Scan(&p.entry, &p.title, &p.year, &p.outcome, &p.won)
	}, q, args...)
	if err != nil {
		return BoardGames{}, err
	}
	var b BoardGames
	games := map[int64]*GamePlays{}
	var order []*GamePlays
	perYear := map[int]int{}
	for _, p := range plays {
		b.Plays++
		if p.year != 0 {
			perYear[p.year]++
		}
		g := games[p.entry]
		if g == nil {
			g = &GamePlays{EntryID: p.entry, Title: p.title}
			games[p.entry] = g
			order = append(order, g)
		}
		g.Plays++
		var mode *WinRate
		won := p.won
		switch p.outcome {
		case "unfinished":
			b.Unfinished++
			continue
		case "coop_win", "coop_loss":
			mode, won = &b.Coop, p.outcome == "coop_win"
		default:
			mode = &b.Competitive
		}
		mode.Plays++
		mode.Decided++
		g.Decided++
		if won {
			mode.Wins++
			g.Wins++
		}
	}
	for y, n := range perYear {
		b.Years = append(b.Years, PlayYear{Year: y, Plays: n})
	}
	slices.SortFunc(b.Years, func(a, c PlayYear) int { return cmp.Compare(c.Year, a.Year) })
	slices.SortFunc(order, func(a, c *GamePlays) int {
		return cmp.Or(cmp.Compare(c.Plays, a.Plays), cmp.Compare(a.Title, c.Title), cmp.Compare(a.EntryID, c.EntryID))
	})
	for _, g := range order {
		b.Games = append(b.Games, *g)
	}
	return b, nil
}
