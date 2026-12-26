package store

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
)

// Quick-rating mode shows one card at a time: a pass that is done or
// given up, or a played board game (scored on the entry). Cards come
// newest first, by a key that stays put while scores change, so the
// screen can step through them with a cursor.

// RateKey identifies a card and its place in the order: the card's date
// (a pass's finish, else start; a board game's latest play), then its
// kind ("p" pass, "e" board-game entry), then its ID. Cards sort by it,
// descending.
type RateKey struct {
	Date fuzzy.Date
	Kind string
	ID   int64
}

// String is the key as text: "2024-03_p17". Pages show it with the ID
// opaque (the web package's rateKey).
func (k RateKey) String() string {
	if k.ID == 0 {
		return ""
	}
	return string(k.Date) + "_" + k.Kind + strconv.FormatInt(k.ID, 10)
}

// ParseRateKey reads a key written by String.
func ParseRateKey(s string) (RateKey, bool) {
	date, rest, ok := strings.Cut(s, "_")
	if !ok || len(rest) < 2 || (rest[0] != 'p' && rest[0] != 'e') {
		return RateKey{}, false
	}
	id, err := strconv.ParseInt(rest[1:], 10, 64)
	if err != nil || id <= 0 {
		return RateKey{}, false
	}
	if date != "" {
		if _, err := fuzzy.Parse(date); err != nil {
			return RateKey{}, false
		}
	}
	return RateKey{Date: fuzzy.Date(date), Kind: rest[:1], ID: id}, true
}

// IsPass says whether the card is a pass (else a board game's entry).
func (k RateKey) IsPass() bool { return k.Kind == "p" }

// RateFilter narrows the cards. Zero values don't filter.
type RateFilter struct {
	Type   string // a work type
	Year   int    // consumed in, as v_entry_years says (by pass for passes)
	Scores ScoreFilter
	After  RateKey // only cards after this one
}

// RateCard is one thing to score.
type RateCard struct {
	Key           RateKey
	EntryID       int64
	Type          string
	Title         string
	ReleaseYear   int
	CoverPath     string
	SeasonTitle   string
	Status        string // passes: done or dropped
	IsRepeat      bool   // as Pass.IsRepeat
	Started       fuzzy.Date
	Finished      fuzzy.Date
	Score         int // 0 = none
	ScoreDeclined bool
	PassNotes     string
	EntryNotes    string
	Format        string
	Service       string
	Platform      string
	Completion    string
	Companions    []Person
	Plays         int // board games
	Medal         bool
}

// Asks is what the card asks for besides a score: "completion" for a
// game's pass, "format" for a book's, else "". Keep never said either
// for most of them, and only memory can fill them in.
func (c RateCard) Asks() string {
	switch {
	case !c.Key.IsPass():
		return ""
	case c.Type == "game":
		return "completion"
	case c.Type == "book":
		return "format"
	}
	return ""
}

// RateQueue is the card to show and how many there are.
type RateQueue struct {
	Card  *RateCard // nil when no card is left after the cursor
	Left  int       // cards from Card on
	Total int       // cards matching the filter, wherever the cursor is
}

// rateCards is two CTEs: keys, the d, kind and id of the user's cards
// matching f, cursor aside; and cards, every card of the user's with the
// columns scanRateCard reads, d, kind and id first. Cards' columns cost
// far more than keys', so a query counts and picks from keys and looks
// up the cards it picked.
func rateCards(ctx context.Context, userID int64, f RateFilter) (string, []any) {
	var passWhere, gameWhere []string
	var passArgs, gameArgs []any
	if f.Type != "" {
		passWhere = append(passWhere, "w.type = ?")
		passArgs = append(passArgs, f.Type)
		gameWhere = append(gameWhere, "w.type = ?")
		gameArgs = append(gameArgs, f.Type)
	}
	if f.Year != 0 {
		passWhere = append(passWhere, "EXISTS (SELECT 1 FROM v_entry_years y WHERE y.user_id = ? AND y.pass_id = p.id AND y.year = ?)")
		passArgs = append(passArgs, userID, f.Year)
		gameWhere = append(gameWhere, "e.id IN (SELECT entry_id FROM v_entry_years WHERE user_id = ? AND year = ?)")
		gameArgs = append(gameArgs, userID, f.Year)
	}
	if f.Scores != "" {
		passWhere = append(passWhere, "p.score IS NULL")
		gameWhere = append(gameWhere, "e.score IS NULL")
	}
	if f.Scores == PendingRating {
		passWhere = append(passWhere, "p.score_declined = 0")
		gameWhere = append(gameWhere, "e.score_declined = 0")
	}
	and := func(conds []string) string {
		if len(conds) == 0 {
			return ""
		}
		return " AND " + strings.Join(conds, " AND ")
	}
	const passes = `
		FROM passes p
		JOIN library_entries e ON e.id = p.entry_id
		JOIN works w ON w.id = e.work_id
		LEFT JOIN works s ON s.id = p.season_work_id
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND p.deleted_at IS NULL
			AND p.status IN ('done', 'dropped') AND w.type <> 'board_game'`
	const games = `
		FROM library_entries e
		JOIN works w ON w.id = e.work_id
		JOIN plays pl ON pl.entry_id = e.id AND pl.deleted_at IS NULL
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND w.type = 'board_game'`
	q := `WITH keys AS (
		SELECT coalesce(p.finished, p.started, '') AS d, 'p' AS kind, p.id AS id` + passes + and(passWhere) + `
		UNION ALL
		SELECT coalesce(max(pl.date), ''), 'e', e.id` + games + and(gameWhere) + ` GROUP BY e.id),
	cards AS (
		SELECT coalesce(p.finished, p.started, '') AS d, 'p' AS kind, p.id AS id,
			p.entry_id AS entry_id, w.type AS type, ` + shownTitle(ctx, "w") + `, coalesce(w.release_year, 0), coalesce(s.cover_path, w.cover_path, ''),
			coalesce(s.title, ''), p.status, ` + unloggedRepeat + `, coalesce(p.started, ''), coalesce(p.finished, ''),
			coalesce(p.score, 0), p.score_declined, coalesce(p.notes, ''), coalesce(e.notes, ''),
			coalesce(p.format, ''), coalesce(p.service, ''), coalesce(p.platform, ''), coalesce(p.completion, ''), 0` + passes + `
		UNION ALL
		SELECT coalesce(max(pl.date), ''), 'e', e.id,
			e.id, w.type, ` + shownTitle(ctx, "w") + `, coalesce(w.release_year, 0), coalesce(w.cover_path, ''),
			'', '', 0, '', '', coalesce(e.score, 0), e.score_declined, '', coalesce(e.notes, ''), '', '', '', '', count(*)` + games + ` GROUP BY e.id)`
	args := append([]any{userID}, passArgs...)
	args = append(args, userID)
	args = append(args, gameArgs...)
	return q, append(args, userID, userID)
}

func scanRateCard(r scanner) (RateCard, error) {
	var c RateCard
	var d, started, finished string
	err := r.Scan(&d, &c.Key.Kind, &c.Key.ID, &c.EntryID, &c.Type, &c.Title, &c.ReleaseYear, &c.CoverPath,
		&c.SeasonTitle, &c.Status, &c.IsRepeat, &started, &finished, &c.Score, &c.ScoreDeclined, &c.PassNotes, &c.EntryNotes,
		&c.Format, &c.Service, &c.Platform, &c.Completion, &c.Plays, &c.Medal)
	c.Key.Date, c.Started, c.Finished = fuzzy.Date(d), fuzzy.Date(started), fuzzy.Date(finished)
	return c, err
}

// RateQueue returns the next card for quick-rating mode after f.After,
// with counts.
func (s *Store) RateQueue(ctx context.Context, userID int64, f RateFilter) (RateQueue, error) {
	var out RateQueue
	cte, args := rateCards(ctx, userID, f)
	after, afterArgs := "1", []any(nil)
	if f.After.ID != 0 {
		after = "(d, kind, id) < (?, ?, ?)"
		afterArgs = []any{string(f.After.Date), f.After.Kind, f.After.ID}
	}
	err := s.q(ctx).QueryRowContext(ctx, cte+` SELECT count(*), count(*) FILTER (WHERE `+after+`) FROM keys`,
		append(args, afterArgs...)...).Scan(&out.Total, &out.Left)
	if err != nil || out.Left == 0 {
		return out, err
	}
	c, err := scanRateCard(s.q(ctx).QueryRowContext(ctx, cte+`, pick AS MATERIALIZED (SELECT kind, id FROM keys WHERE `+after+`
		ORDER BY d DESC, kind DESC, id DESC LIMIT 1) SELECT *, `+medalSQL("cards.entry_id", "cards.type")+` FROM cards WHERE (kind, id) IN pick`, append(args, afterArgs...)...))
	if err != nil {
		return out, err
	}
	if err := s.loadCardCompanions(ctx, &c); err != nil {
		return out, err
	}
	out.Card = &c
	return out, nil
}

// RateCard returns one of the user's cards by kind and ID, whatever its
// score or the filter (to confirm what was just scored).
func (s *Store) RateCard(ctx context.Context, userID int64, kind string, id int64) (RateCard, error) {
	cte, args := rateCards(ctx, userID, RateFilter{})
	c, err := scanRateCard(s.q(ctx).QueryRowContext(ctx, cte+` SELECT *, `+medalSQL("cards.entry_id", "cards.type")+` FROM cards WHERE kind = ? AND id = ?`,
		append(args, kind, id)...))
	if err != nil {
		return c, notFound(err)
	}
	return c, s.loadCardCompanions(ctx, &c)
}

func (s *Store) loadCardCompanions(ctx context.Context, c *RateCard) error {
	if !c.Key.IsPass() {
		return nil
	}
	ps := []Pass{{ID: c.Key.ID}}
	if err := s.loadCompanions(ctx, ps); err != nil {
		return err
	}
	c.Companions = ps[0].Companions
	return nil
}

// RatePass saves a quick-rating card for one of the user's live passes,
// as one change: the rating (zero leaves it as it is), and the completion and
// format the card asks for ("" leaves them).
func (s *Store) RatePass(ctx context.Context, userID, id int64, r Rating, completion, format string) error {
	if err := r.validate(); err != nil {
		return err
	}
	if completion != "" && !slices.Contains(Completions, completion) {
		return invalid("completion", "error.completion")
	}
	return mustAffect(s.q(ctx).ExecContext(ctx, `UPDATE passes SET score = iif(?1, NULL, coalesce(?2, score)),
		score_declined = iif(?2 IS NULL, max(score_declined, ?1), 0),
		completion = coalesce(?3, completion), format = coalesce(?4, format), updated_at = `+nowSQL+`
		WHERE id = ?5 AND deleted_at IS NULL
		AND entry_id IN (SELECT id FROM library_entries WHERE user_id = ?6 AND deleted_at IS NULL)`,
		boolInt(r.Declined), nullInt(r.Score), nullString(completion), nullString(format), id, userID))
}
