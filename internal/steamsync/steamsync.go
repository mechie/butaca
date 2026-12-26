// Package steamsync keeps each user's Steam library in step: a job pulls
// the owned games and lifetime playtime, asks IGDB which games the new
// apps are (and their covers, or Steam's, which it then downloads), copies
// playtime onto the passes of tracked games, and reads achievements
// (achievements.go), past months' play (years.go) and the wishlist
// (wishlist.go). It's queued every few hours for every user with a Steam ID;
// Settings queues it on demand. See docs/decisions.md, "Steam import".
package steamsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/igdb"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/store"
)

// Every is how often libraries are synced: often enough to tell one
// day's play from the next's.
const Every = 6 * time.Hour

const (
	Kind      = "steam_sync"
	KindCover = "steam_cover"
)

// recheck is how long an app IGDB didn't know waits before it's asked
// about again (IGDB keeps adding games).
const recheck = 30 * 24 * time.Hour

// API is the Steam API (steam.API in the app; a fake in tests).
type API interface {
	OwnedGames(ctx context.Context, steamID string) ([]steam.Game, error)
	Progress(ctx context.Context, steamID string, apps []int64) ([]steam.Progress, error)
	Unlocks(ctx context.Context, steamID string, app int64) ([]steam.Unlock, error)
	Achievements(ctx context.Context, app int64) ([]steam.Achievement, error)
	Icon(ctx context.Context, app int64, icon string) ([]byte, error)
	Replay(ctx context.Context, steamID string, year int) (*steam.Year, error)
	Wishlist(ctx context.Context, steamID string) ([]steam.Wish, error)
	StoreItems(ctx context.Context, apps []int64) ([]steam.StoreItem, error)
}

// Matcher maps Steam app IDs to IGDB games (igdb.Source).
type Matcher interface {
	SteamGames(ctx context.Context, appIDs []int64) (map[int64]igdb.SteamGame, error)
}

type Syncer struct {
	Store  *store.Store
	Shared *store.Shared
	Queue  *jobs.Queue
	Steam  API
	IGDB   Matcher       // nil: games stay unmatched and are tracked as custom works
	Covers *covers.Store // nil: no covers
	Log    *slog.Logger
	Now    func() time.Time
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
	return map[string]jobs.Handler{
		Kind: s.sync, KindCover: s.cover,
		KindUnlocks: s.unlocks, KindAchievements: s.describe, KindIcons: s.icons, KindYear: s.year,
	}
}

// Schedule queues a sync for every user with a Steam ID. Run it every Every.
func (s *Syncer) Schedule(ctx context.Context) error {
	users, err := s.Shared.SteamUserIDs(ctx)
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

func (s *Syncer) SyncNow(ctx context.Context, userID int64) error {
	return s.Queue.EnqueueNow(ctx, Kind, key(userID), job{userID})
}

// Status says how the user's latest sync went.
type Status struct {
	Pending bool
	// Problem is a message ID when the latest sync failed (or is waiting
	// to retry after failing); "" otherwise.
	Problem string
	Synced  time.Time // when one last succeeded; zero: never
}

func (s *Syncer) Status(ctx context.Context, userID int64) (Status, error) {
	st, ok, err := s.Queue.Latest(ctx, Kind, key(userID))
	if err != nil || !ok {
		return Status{}, err
	}
	out := Status{Pending: st.Pending, Synced: st.Succeeded}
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
	another := false
	if err := s.Shared.Together(ctx, func(ctx context.Context) error {
		id, err := s.Store.SteamID(ctx, j.UserID)
		if another = id != steamID; err != nil || another {
			return err
		}
		return s.Store.SaveSteamGames(ctx, j.UserID, games, now)
	}); err != nil || another {
		return err // the user set another Steam ID meanwhile, which queued its own sync
	}
	matched := 0
	if s.IGDB != nil {
		if matched, err = s.match(ctx, j.UserID, now); err != nil {
			// The library is saved; matching is tried again next sync.
			s.Log.Warn("steam sync: IGDB lookup failed", "user", j.UserID, "err", err)
		}
		if err := s.queueCovers(ctx, j.UserID); err != nil {
			return err
		}
	}
	if err := s.countAchievements(ctx, j.UserID, steamID, owned); err != nil {
		// Undocumented calls: without them the rest of the sync still counts.
		s.Log.Warn("steam sync: counting achievements failed", "user", j.UserID, "err", err)
	}
	if err := s.QueueAchievements(ctx, j.UserID, 0); err != nil {
		return err
	}
	if err := s.queueYears(ctx, j.UserID); err != nil {
		return err
	}
	if err := s.wishlist(ctx, j.UserID, steamID, now); err != nil {
		// Undocumented calls too: what was read before stays.
		s.Log.Warn("steam sync: reading the wishlist failed", "user", j.UserID, "err", err)
	}
	changed, err := s.Store.SettleSteamPlay(ctx, j.UserID)
	if err != nil {
		return err
	}
	s.Log.Info("steam sync", "user", j.UserID, "games", len(games), "matched", matched, "passes_updated", changed)
	return nil
}

// match asks IGDB about the apps it hasn't been asked about (or didn't
// know a month ago), skipping the response cache: the answer may have
// changed. Those it has no cover for take Steam's.
func (s *Syncer) match(ctx context.Context, userID int64, now time.Time) (int, error) {
	apps, err := s.Store.SteamToMatch(ctx, userID, now.Add(-recheck))
	if err != nil || len(apps) == 0 {
		return 0, err
	}
	found, err := s.IGDB.SteamGames(provider.Fresh(ctx), apps)
	if err != nil {
		return 0, fmt.Errorf("matching %d apps: %w", len(apps), err)
	}
	matches := make(map[int64]store.SteamMatch, len(found))
	for app, g := range found {
		matches[app] = store.SteamMatch{Game: g.ID, CoverURL: g.CoverURL}
	}
	bare := slices.DeleteFunc(slices.Clone(apps), func(app int64) bool { return matches[app].CoverURL != "" })
	items, unasked, err := s.storeItems(ctx, bare)
	if err != nil {
		s.Log.Warn("steam sync: covers from Steam's store failed", "user", userID, "err", err)
	}
	for _, app := range bare {
		m := matches[app]
		m.CoverUnknown = slices.Contains(unasked, app)
		if i := slices.IndexFunc(items, func(it steam.StoreItem) bool { return it.AppID == app }); i >= 0 {
			m.CoverURL = items[i].Cover
		}
		matches[app] = m
	}
	urls := make(map[int64]string, len(matches))
	for app, m := range matches {
		urls[app] = m.CoverURL
	}
	return len(found), s.replaceCovers(ctx, userID, "", urls, func(ctx context.Context) error {
		return s.Store.SetSteamMatches(ctx, userID, apps, matches, now)
	})
}

type coverJob struct {
	UserID int64 `json:"user_id"`
	AppID  int64 `json:"app_id"`
	// Wishlist is the account on whose wishlist the game is; "" for an
	// owned one.
	Wishlist string `json:"wishlist,omitempty"`
}

// replaceCovers saves the games' new cover URLs, by app, with save, and
// deletes the covers downloaded from others.
func (s *Syncer) replaceCovers(ctx context.Context, userID int64, wishlist string, urls map[int64]string, save func(context.Context) error) error {
	if s.Covers == nil {
		return save(ctx)
	}
	var files []string
	err := s.Shared.Together(ctx, func(ctx context.Context) (err error) {
		if files, err = s.Store.DropSteamCovers(ctx, userID, wishlist, urls); err != nil {
			return err
		}
		return save(ctx)
	})
	if err != nil {
		return err
	}
	for _, f := range files {
		err = errors.Join(err, s.Covers.Remove(f))
	}
	return err
}

// queueCovers queues a download for each of the user's games whose IGDB
// cover isn't downloaded yet: one job each, so a slow image host holds up
// no other work.
func (s *Syncer) queueCovers(ctx context.Context, userID int64) error {
	if s.Covers == nil {
		return nil
	}
	todo, err := s.coversToFetch(ctx, userID, "")
	if err != nil {
		return err
	}
	for _, c := range todo {
		k := key(userID) + ":app:" + strconv.FormatInt(c.AppID, 10)
		if err := s.Queue.Enqueue(ctx, KindCover, k, coverJob{UserID: userID, AppID: c.AppID}, s.now()); err != nil {
			return err
		}
	}
	return nil
}

// cover downloads a game's cover from where it is now. One that can't be
// had counts as none until IGDB is next asked about the app.
func (s *Syncer) cover(ctx context.Context, payload json.RawMessage) error {
	var j coverJob
	if err := json.Unmarshal(payload, &j); err != nil {
		return jobs.Permanent(err)
	}
	if s.Covers == nil {
		return nil
	}
	todo, err := s.coversToFetch(ctx, j.UserID, j.Wishlist)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(todo, func(c store.SteamCover) bool { return c.AppID == j.AppID })
	if i < 0 {
		return nil
	}
	url := todo[i].URL
	name, err := s.Covers.Download(ctx, url, "igdb")
	if errors.Is(err, covers.ErrHost) || errors.Is(err, covers.ErrImage) || errors.Is(err, provider.ErrNotFound) {
		s.Log.Warn("steam sync: cover unavailable", "user", j.UserID, "app", j.AppID, "err", err)
		if _, err := s.setCover(ctx, j, url, ""); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		return nil
	}
	if err != nil {
		return err
	}
	old, err := s.setCover(ctx, j, url, name)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			err = jobs.Permanent(err)
		}
		return errors.Join(err, s.Covers.Remove(name))
	}
	if old != "" {
		return s.Covers.Remove(old)
	}
	return nil
}
