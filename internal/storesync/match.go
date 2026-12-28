package storesync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/igdb"
	"github.com/mechie/butaca/internal/store"
)

// match asks IGDB about the user's games it hasn't been asked about, or
// didn't know a month ago, skipping the response cache: the answer may
// have changed.
func (s *Syncer) match(ctx context.Context, payload json.RawMessage) error {
	var j job
	if err := json.Unmarshal(payload, &j); err != nil {
		return jobs.Permanent(err)
	}
	if s.IGDB == nil {
		return s.queueCovers(ctx, j.UserID)
	}
	now := s.now()
	games, err := s.Store.StoreToMatch(ctx, j.UserID, now.Add(-recheck), matchBatch)
	if err != nil {
		return err
	}
	if err := s.ask(ctx, j.UserID, games, now, s.Store.SetStoreMatches); err != nil {
		return err
	}
	wishes, err := s.Store.StoreWishesToAsk(ctx, j.UserID, now.Add(-recheck), now.Add(-daily), matchBatch)
	if err != nil {
		return err
	}
	if err := s.ask(ctx, j.UserID, wishes, now, s.Store.SetStoreWishMatches); err != nil {
		return err
	}
	if len(games) == matchBatch || len(wishes) == matchBatch {
		return s.Queue.EnqueueNow(ctx, KindMatch, userKey(j.UserID), j)
	}
	return s.queueCovers(ctx, j.UserID)
}

// ask asks IGDB about games and saves its answers.
func (s *Syncer) ask(ctx context.Context, userID int64, games []store.StoreUnmatched, now time.Time,
	save func(ctx context.Context, userID int64, matches []store.StoreMatch, at time.Time) error) error {
	if len(games) == 0 {
		return nil
	}
	found, err := s.lookup(provider.Fresh(ctx), games)
	if err != nil {
		return fmt.Errorf("matching %d games: %w", len(games), err)
	}
	matches := make([]store.StoreMatch, len(games))
	n := 0
	for i, g := range games {
		m := found[g.ID]
		matches[i] = store.StoreMatch{Asked: g, Game: m.ID, CoverURL: m.CoverURL, Release: m.Release, Quarter: m.Quarter}
		if m.ID != 0 {
			n++
		}
	}
	if err := save(ctx, userID, matches, now); err != nil {
		return err
	}
	s.Log.Info("store games matched", "user", userID, "asked", len(games), "matched", n)
	return nil
}

// lookup finds the games at IGDB, by row: known ones by ID, for what
// may have changed, the others by the store's IDs and those left by title.
func (s *Syncer) lookup(ctx context.Context, games []store.StoreUnmatched) (map[int64]igdb.StoreGame, error) {
	out := map[int64]igdb.StoreGame{}
	var known []int64
	byService := map[string][]store.StoreUnmatched{}
	for _, g := range games {
		if g.IGDBID != 0 {
			known = append(known, g.IGDBID)
		} else {
			byService[g.Service] = append(byService[g.Service], g)
		}
	}
	if len(known) > 0 {
		byID, err := s.IGDB.GamesByID(ctx, unique(known))
		if err != nil {
			return nil, err
		}
		for _, g := range games {
			if g.IGDBID != 0 {
				out[g.ID] = byID[g.IGDBID]
			}
		}
	}
	for service, list := range byService {
		source := igdb.StoreSources[service]
		var uids []string
		for _, g := range list {
			uids = append(uids, g.IGDBUIDs...)
		}
		if source != 0 && len(uids) > 0 {
			found, err := s.IGDB.StoreGames(ctx, source, unique(uids))
			if err != nil {
				return nil, err
			}
			for _, g := range list {
				if i := slices.IndexFunc(g.IGDBUIDs, func(uid string) bool { return found[uid].ID != 0 }); i >= 0 {
					out[g.ID] = found[g.IGDBUIDs[i]]
				}
			}
		}
		var names []string
		for _, g := range list {
			if out[g.ID].ID == 0 {
				names = append(names, g.Name)
			}
		}
		if len(names) == 0 || crowded[service] {
			continue
		}
		found, err := s.IGDB.GamesByTitle(ctx, unique(names), source)
		if err != nil {
			return nil, err
		}
		for _, g := range list {
			if m := found[g.Name]; out[g.ID].ID == 0 && m.ID != 0 {
				out[g.ID] = m
			}
		}
	}
	return out, nil
}

func unique[T int64 | string](list []T) []T {
	slices.Sort(list)
	return slices.Compact(list)
}

type coverJob struct {
	UserID int64 `json:"user_id"`
	Game   int64 `json:"game"` // its row
	Wish   bool  `json:"wish,omitempty"`
}

// queueCovers queues a download for each of the user's games whose cover
// isn't downloaded yet: one job each, so a slow image host holds up no
// other work.
func (s *Syncer) queueCovers(ctx context.Context, userID int64) error {
	if s.Covers == nil {
		return nil
	}
	todo, err := s.Store.StoreCoversToFetch(ctx, userID)
	if err != nil {
		return err
	}
	for i, c := range todo {
		kind := ":game:"
		if c.Wish {
			kind = ":wish:"
		}
		k := userKey(userID) + kind + strconv.FormatInt(c.ID, 10)
		if err := s.Queue.Enqueue(ctx, KindCover, k, coverJob{userID, c.ID, c.Wish}, s.now().Add(time.Duration(i)*coverEvery)); err != nil {
			return err
		}
	}
	return nil
}

// cover downloads a game's cover from where it is now. One that can't be
// had counts as none until IGDB is next asked about the game.
func (s *Syncer) cover(ctx context.Context, payload json.RawMessage) error {
	var j coverJob
	if err := json.Unmarshal(payload, &j); err != nil {
		return jobs.Permanent(err)
	}
	if s.Covers == nil {
		return nil
	}
	todo, err := s.Store.StoreCoversToFetch(ctx, j.UserID)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(todo, func(c store.StoreCover) bool { return c.ID == j.Game && c.Wish == j.Wish })
	if i < 0 {
		return nil
	}
	file, err := s.Covers.Download(ctx, todo[i].URL, "igdb")
	if errors.Is(err, covers.ErrHost) || errors.Is(err, covers.ErrImage) || errors.Is(err, provider.ErrNotFound) {
		s.Log.Warn("store sync: cover unavailable", "user", j.UserID, "game", j.Game, "err", err)
		file, err = "", nil
	}
	if err != nil {
		return err
	}
	old, err := s.Store.SetStoreCover(ctx, j.UserID, todo[i], file)
	if err != nil {
		old = file
	}
	if old != "" {
		err = errors.Join(err, s.Covers.Remove(old))
	}
	return err
}
