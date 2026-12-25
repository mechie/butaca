package store

import (
	"context"
	"sync"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/fuzzy"
)

// Waiting counts what waits on the user, for the More menu's badges.
type Waiting struct {
	Review int // import matches to review
	Inbox  int // Steam play to place, played Steam games not in the library yet, wishlist games that are out, shows with seasons out since, and series with entries out since
	ToRate int // finished passes and played board games left to rate
}

func (w Waiting) Any() bool { return w.Review+w.Inbox+w.ToRate > 0 }

// Waiting counts what waits on the user as of today in loc. Every page shows
// the counts, and counting reads most of the library, so with s.Changes
// set they're kept until the database, the day or the time zone changes.
func (s *Store) Waiting(ctx context.Context, userID int64, today fuzzy.Date, loc *time.Location) (Waiting, error) {
	if s.Changes == nil || ctx.Value(txKey{}) != nil {
		// In a transaction, what's counted may still roll back.
		return s.countWaiting(ctx, userID, today, loc)
	}
	v, err := s.Changes.Version(ctx)
	if err != nil {
		return s.countWaiting(ctx, userID, today, loc)
	}
	asOf := waitingAsOf{v, today, loc.String()}
	if w, ok := s.waiting.get(userID, asOf); ok {
		return w, nil
	}
	w, err := s.countWaiting(ctx, userID, today, loc)
	if err == nil {
		s.waiting.put(userID, asOf, w)
	}
	return w, err
}

// waitingCache keeps each user's last counts with the version of the
// database, the day and the zone they were counted for. The version is read before
// counting, so a commit while counting leaves the counts behind it.
type waitingCache struct {
	mu     sync.Mutex
	byUser map[int64]keptWaiting
}

type keptWaiting struct {
	asOf   waitingAsOf
	counts Waiting
}

type waitingAsOf struct {
	version db.Version
	today   fuzzy.Date
	zone    string
}

func (c *waitingCache) get(userID int64, asOf waitingAsOf) (Waiting, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k, ok := c.byUser[userID]
	if !ok || k.asOf != asOf {
		return Waiting{}, false
	}
	return k.counts, true
}

func (c *waitingCache) put(userID int64, asOf waitingAsOf, w Waiting) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byUser == nil {
		c.byUser = map[int64]keptWaiting{}
	}
	c.byUser[userID] = keptWaiting{asOf: asOf, counts: w}
}

func (s *Store) countWaiting(ctx context.Context, userID int64, today fuzzy.Date, loc *time.Location) (Waiting, error) {
	var w Waiting
	if err := s.q(ctx).QueryRowContext(ctx, `SELECT count(*) FROM matches WHERE user_id = ? AND status = ?`,
		userID, MatchReview).Scan(&w.Review); err != nil {
		return w, err
	}
	cte, args := rateCards(ctx, userID, RateFilter{Scores: PendingRating})
	if err := s.q(ctx).QueryRowContext(ctx, cte+` SELECT count(*) FROM keys`, args...).Scan(&w.ToRate); err != nil {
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
	offers, err := s.SteamPlayOffers(ctx, userID)
	if err != nil {
		return w, err
	}
	w.Inbox += len(offers)
	shows, err := s.seasonNews(ctx, userID, today)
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
	wishes, err := s.SteamWishlist(ctx, userID, today, loc)
	if err != nil {
		return w, err
	}
	w.Inbox += len(wishes.Out) + len(wishes.Offered)
	return w, nil
}
