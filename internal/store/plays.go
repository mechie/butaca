package store

import (
	"cmp"
	"context"
	"database/sql"
	"maps"
	"slices"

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
	// Other players known by their IDs, and which of them won.
	People, PeopleWon []int64
	Notes             string
}

func (in PlayInput) check() error {
	if !slices.Contains(Outcomes, in.Outcome) {
		return invalid("outcome", "error.outcome")
	}
	if err := checkNotes(in.Notes); err != nil {
		return err
	}
	if len(in.People)+len(in.Others) > MaxPeople || len(in.PeopleWon)+len(in.Winners) > MaxPeople {
		return invalid("players", "error.people_many")
	}
	return nil
}

func (s *Store) AddPlay(ctx context.Context, userID, entryID int64, in PlayInput) (int64, error) {
	if err := in.check(); err != nil {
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
		seats, err := seatsOf(ctx, tx, userID, in)
		if err != nil {
			return err
		}
		for _, x := range seats {
			if err := x.insert(ctx, tx, id); err != nil {
				return err
			}
		}
		return nil
	})
	return id, err
}

// UpdatePlay makes a live play what in says. A player who stays keeps the
// score recorded for them, which in only has for the user, and so does one
// in the Trash, whom no page shows.
//
// Whoever changes is taken off the play and put back as they are now, and
// after the play's own row: undo knows link rows that come and go, and an
// entry's history tells one save by that order (tellPlays).
func (s *Store) UpdatePlay(ctx context.Context, userID, id int64, in PlayInput) error {
	if err := in.check(); err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := mustAffect(tx.ExecContext(ctx, `UPDATE plays SET date = ?, outcome = ?, notes = ?, updated_at = `+nowSQL+`
			WHERE id = ? AND deleted_at IS NULL AND entry_id IN (SELECT id FROM library_entries WHERE user_id = ? AND deleted_at IS NULL)`,
			in.Date.Null(), in.Outcome, nullString(in.Notes), id, userID)); err != nil {
			return err
		}
		now, err := seatsAt(ctx, tx, id)
		if err != nil {
			return err
		}
		seats, err := seatsOf(ctx, tx, userID, in)
		if err != nil {
			return err
		}
		for i, x := range seats {
			// 0 reads as no score, so the form can't say it either.
			if was := now[x.person].score; x.person != 0 || !x.score.Valid && was.Int64 == 0 {
				seats[i].score = was
			}
		}
		for _, person := range slices.Sorted(maps.Keys(now)) {
			if x := now[person]; x.trashed && !slices.ContainsFunc(seats, x.same) {
				x.won = x.won && in.Outcome == "competitive"
				seats = append(seats, x)
			}
		}
		for _, person := range slices.Sorted(maps.Keys(now)) {
			if slices.ContainsFunc(seats, now[person].equal) {
				continue
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM play_players WHERE play_id = ? AND coalesce(person_id, 0) = ?`, id, person); err != nil {
				return err
			}
		}
		for _, x := range seats {
			if was, ok := now[x.person]; ok && was.equal(x) {
				continue
			}
			if err := x.insert(ctx, tx, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// seat is a player's row on a play.
type seat struct {
	person  int64 // 0: the user
	name    string
	won     bool
	score   sql.NullInt64
	trashed bool // the person is in the Trash
}

func (x seat) same(y seat) bool  { return x.person == y.person }
func (x seat) equal(y seat) bool { return x.same(y) && x.won == y.won && x.score == y.score }

func (x seat) insert(ctx context.Context, tx *sql.Tx, play int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO play_players (play_id, person_id, is_self, is_winner, score) VALUES (?1, nullif(?2, 0), ?2 = 0, ?3, ?4)`,
		play, x.person, boolInt(x.won), x.score)
	return err
}

// seatsOf is who in says was at the table, the user first.
func seatsOf(ctx context.Context, tx *sql.Tx, userID int64, in PlayInput) ([]seat, error) {
	competitive := in.Outcome == "competitive"
	var seats []seat
	if in.Played {
		seats = append(seats, seat{won: competitive && in.IWon, score: sql.NullInt64{Int64: int64(in.MyScore), Valid: in.MyScore != 0}})
	}
	// Winners not listed as players still played.
	people, err := knownPeople(ctx, tx, userID, slices.Concat(in.People, in.PeopleWon), slices.Concat(in.Others, in.Winners))
	if err != nil {
		return nil, err
	}
	var winners []int64
	if competitive {
		if winners, err = knownPeople(ctx, tx, userID, in.PeopleWon, in.Winners); err != nil {
			return nil, err
		}
	}
	for _, p := range people {
		if x := (seat{person: p, won: containsID(winners, p)}); !slices.ContainsFunc(seats, x.same) {
			seats = append(seats, x)
		}
	}
	return seats, nil
}

// knownPeople are the user's people with these IDs, and those the names
// say. Someone merged away since they were picked is who they were merged
// into; someone in the Trash since still is themselves.
func knownPeople(ctx context.Context, tx *sql.Tx, userID int64, ids []int64, names []string) ([]int64, error) {
	known, err := peopleNow(ctx, tx, userID, ids)
	if err != nil {
		return nil, err
	}
	out := make([]int64, len(known))
	for i, p := range known {
		out[i] = p.ID
	}
	named, err := resolvePeople(ctx, tx, userID, names)
	return append(out, named...), err
}

// PeopleNow are the user's people with these IDs, each once: someone
// merged away since is who they were merged into.
func (s *Store) PeopleNow(ctx context.Context, userID int64, ids []int64) ([]PersonRef, error) {
	return peopleNow(ctx, s.q(ctx), userID, ids)
}

// mergedAway is SQL saying whether person p is someone else by now: one
// brought back from the Trash since is themselves again.
const mergedAway = `(p.merged_into IS NOT NULL AND p.deleted_at IS NOT NULL)`

func peopleNow(ctx context.Context, q querier, userID int64, ids []int64) ([]PersonRef, error) {
	var out []PersonRef
	for _, id := range ids {
		var p PersonRef
		// Two merged into each other, each brought back in between, end
		// at one of them.
		err := q.QueryRowContext(ctx, `WITH RECURSIVE became(id) AS (
				SELECT ?1 UNION SELECT p.merged_into FROM became b JOIN people p ON p.id = b.id WHERE `+mergedAway+`)
			SELECT p.id, p.name FROM became b JOIN people p ON p.id = b.id WHERE p.user_id = ?2 ORDER BY `+mergedAway+` LIMIT 1`, id, userID).Scan(&p.ID, &p.Name)
		if err != nil {
			return nil, notFound(err)
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out, nil
}

// seatsAt is who a play has at the table, by person, those in the Trash too.
func seatsAt(ctx context.Context, q querier, play int64) (map[int64]seat, error) {
	rows, err := queryList(ctx, q, func(r scanner) (seat, error) {
		var x seat
		return x, r.Scan(&x.person, &x.name, &x.won, &x.score, &x.trashed)
	}, `SELECT coalesce(pp.person_id, 0), coalesce(pe.name, ''), pp.is_winner, pp.score, pe.deleted_at IS NOT NULL
		FROM play_players pp LEFT JOIN people pe ON pe.id = pp.person_id WHERE pp.play_id = ?`, play)
	out := make(map[int64]seat, len(rows))
	for _, x := range rows {
		out[x.person] = x
	}
	return out, err
}

const livePlays = `SELECT pl.id, pl.entry_id, coalesce(pl.date, ''), coalesce(pl.outcome, ''), coalesce(pl.notes, '')
	FROM plays pl JOIN library_entries e ON e.id = pl.entry_id
	WHERE e.user_id = ? AND pl.deleted_at IS NULL AND `

// Play is one of the user's live plays, with its players.
func (s *Store) Play(ctx context.Context, userID, id int64) (Play, error) {
	plays, err := s.playsBy(ctx, livePlays+`e.deleted_at IS NULL AND pl.id = ?`, userID, id)
	if err == nil && len(plays) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return Play{}, err
	}
	return plays[0], nil
}

// Plays returns a board game's live plays, newest first, with players.
func (s *Store) Plays(ctx context.Context, userID, entryID int64) ([]Play, error) {
	return s.playsBy(ctx, livePlays+`pl.entry_id = ? ORDER BY coalesce(pl.date, '') DESC, pl.id DESC`, userID, entryID)
}

func (s *Store) playsBy(ctx context.Context, query string, args ...any) ([]Play, error) {
	plays, err := queryList(ctx, s.q(ctx), func(r scanner) (Play, error) {
		var p Play
		var date string
		err := r.Scan(&p.ID, &p.EntryID, &date, &p.Outcome, &p.Notes)
		p.Date = fuzzy.Date(date)
		return p, err
	}, query, args...)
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
