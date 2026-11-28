package store

import (
	"context"

	"github.com/mechie/butaca/internal/fuzzy"
)

// Waiting counts what waits on the user, for the More menu's badges.
type Waiting struct {
	Review   int // import matches to review
	Inbox    int // played Steam games not in the library yet, shows with seasons out since, and series with entries out since
	Unscored int // finished passes and plays without a score
}

// Any reports whether anything waits.
func (w Waiting) Any() bool { return w.Review+w.Inbox+w.Unscored > 0 }

// Waiting returns the user's counts.
func (s *Store) Waiting(ctx context.Context, userID int64, today fuzzy.Date) (Waiting, error) {
	var w Waiting
	if err := s.DB.QueryRowContext(ctx, `SELECT count(*) FROM matches WHERE user_id = ? AND status = ?`,
		userID, MatchReview).Scan(&w.Review); err != nil {
		return w, err
	}
	cte, args := rateCards(ctx, userID, RateFilter{Unscored: true})
	if err := s.DB.QueryRowContext(ctx, cte+` SELECT count(*) FROM cards`, args...).Scan(&w.Unscored); err != nil {
		return w, err
	}
	games, err := s.steamGames(ctx, userID)
	if err != nil {
		return w, err
	}
	for _, g := range games {
		if g.EntryID == 0 && steamFilter(g) == SteamPlayed {
			w.Inbox++
		}
	}
	shows, err := s.NewSeasons(ctx, userID, today)
	if err != nil {
		return w, err
	}
	for _, n := range shows {
		if len(n.Out) > 0 {
			w.Inbox++
		}
	}
	series, err := s.NewInSeries(ctx, userID, today)
	if err != nil {
		return w, err
	}
	for _, n := range series {
		if len(n.Out) > 0 {
			w.Inbox++
		}
	}
	return w, nil
}
