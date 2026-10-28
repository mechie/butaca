// Package steamsync keeps each user's Steam library in step: a job pulls
// the owned games and lifetime playtime, asks IGDB which games the new
// apps are, and copies playtime onto the passes of tracked games. The
// daily chores queue it for every user with a Steam ID; Settings queues
// it on demand. See docs/decisions.md, "Steam import".
package steamsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/store"
)

// Kind is the sync's job kind.
const Kind = "steam_sync"

// recheck is how long an app IGDB didn't know waits before it's asked
// about again (IGDB keeps adding games).
const recheck = 30 * 24 * time.Hour

// Owned is the Steam API (steam.API in the app; a fake in tests).
type Owned interface {
	OwnedGames(ctx context.Context, steamID string) ([]steam.Game, error)
}

// Matcher maps Steam app IDs to IGDB games (igdb.Source).
type Matcher interface {
	SteamGames(ctx context.Context, appIDs []int64) (map[int64]int64, error)
}

// Syncer holds what the sync needs.
type Syncer struct {
	Store *store.Store
	Queue *jobs.Queue
	Steam Owned
	IGDB  Matcher // nil: games stay unmatched and are tracked as custom works
	Log   *slog.Logger
	Now   func() time.Time
}

func (s *Syncer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

type job struct {
	UserID int64 `json:"user_id"`
}

func key(userID int64) string { return "user:" + strconv.FormatInt(userID, 10) }

// Handlers returns the job handlers to register with a jobs.Runner.
func (s *Syncer) Handlers() map[string]jobs.Handler {
	return map[string]jobs.Handler{Kind: s.sync}
}

// Schedule queues a sync for every user with a Steam ID. Run it daily.
func (s *Syncer) Schedule(ctx context.Context) error {
	users, err := s.Store.SteamUserIDs(ctx)
	if err != nil {
		return err
	}
	for i, u := range users {
		at := s.now().Add(time.Duration(i) * 5 * time.Second)
		if err := s.Queue.Enqueue(ctx, Kind, key(u), job{u}, at); err != nil {
			return err
		}
	}
	return nil
}

// SyncNow queues a sync for the user at once.
func (s *Syncer) SyncNow(ctx context.Context, userID int64) error {
	return s.Queue.EnqueueNow(ctx, Kind, key(userID), job{userID})
}

// Status says how the user's latest sync went.
type Status struct {
	Pending bool
	// Problem is a message ID when the latest sync failed (or is waiting
	// to retry after failing); "" otherwise.
	Problem string
}

// Status reports the user's latest sync.
func (s *Syncer) Status(ctx context.Context, userID int64) (Status, error) {
	st, ok, err := s.Queue.Latest(ctx, Kind, key(userID))
	if err != nil || !ok {
		return Status{}, err
	}
	out := Status{Pending: st.Pending}
	if st.LastError != "" {
		out.Problem = "steam.sync_failed"
		if st.LastError == steam.ErrPrivate.Error() {
			out.Problem = "steam.private"
		}
	}
	return out, nil
}

func (s *Syncer) sync(ctx context.Context, payload json.RawMessage) error {
	var j job
	if err := json.Unmarshal(payload, &j); err != nil {
		return jobs.Permanent(err)
	}
	steamID, err := s.Store.SteamID(ctx, j.UserID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && steamID == "") {
		return nil // the user cleared their Steam ID meanwhile
	}
	if err != nil {
		return err
	}
	owned, err := s.Steam.OwnedGames(ctx, steamID)
	var se *provider.StatusError
	switch {
	case errors.Is(err, steam.ErrPrivate):
		return jobs.Permanent(err)
	case errors.As(err, &se) && (se.Status == http.StatusUnauthorized || se.Status == http.StatusForbidden):
		return jobs.Permanent(err) // a bad key or ID: retrying won't help
	case err != nil:
		return err
	}
	games := make([]store.SteamOwned, len(owned))
	for i, g := range owned {
		games[i] = store.SteamOwned{AppID: g.AppID, Name: g.Name, Minutes: g.Minutes, LastPlayed: g.LastPlayed}
	}
	now := s.now()
	if err := s.Store.SaveSteamGames(ctx, j.UserID, games, now); err != nil {
		return err
	}
	matched := 0
	if s.IGDB != nil {
		if matched, err = s.match(ctx, j.UserID, now); err != nil {
			// The library is saved; matching is tried again next sync.
			s.Log.Warn("steam sync: IGDB lookup failed", "user", j.UserID, "err", err)
		}
	}
	changed, err := s.Store.SyncSteamHours(ctx, j.UserID)
	if err != nil {
		return err
	}
	s.Log.Info("steam sync", "user", j.UserID, "games", len(games), "matched", matched, "passes_updated", changed)
	return nil
}

// match asks IGDB about the apps it hasn't been asked about (or didn't
// know a month ago), skipping the response cache: the answer may have
// changed.
func (s *Syncer) match(ctx context.Context, userID int64, now time.Time) (int, error) {
	apps, err := s.Store.SteamToMatch(ctx, userID, now.Add(-recheck))
	if err != nil || len(apps) == 0 {
		return 0, err
	}
	found, err := s.IGDB.SteamGames(provider.Fresh(ctx), apps)
	if err != nil {
		return 0, fmt.Errorf("matching %d apps: %w", len(apps), err)
	}
	return len(found), s.Store.SetSteamMatches(ctx, userID, apps, found, now)
}
