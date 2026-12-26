package steamsync

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/store"
)

// Achievements come in steps: the sync counts what's unlocked in every
// played game, a hundred a call. A job per game whose count changed then
// reads which and when, and for games in a library one more reads what
// the achievements are (monthly), and another downloads their icons.
const (
	KindUnlocks      = "steam_unlocks"
	KindAchievements = "steam_achievements"
	KindIcons        = "steam_icons"
)

const (
	// describeAgain is how old a game's achievements may get: how rare
	// they are drifts.
	describeAgain = 30 * 24 * time.Hour
	// describeChanged is how long to wait when a game's count doesn't
	// match what was read, so one that never does isn't asked daily.
	describeChanged = 7 * 24 * time.Hour
	// undatedAgain is how long to wait before asking again for dates
	// Steam wouldn't give, unless more is unlocked.
	undatedAgain = 7 * 24 * time.Hour
	// iconBatch is how many icons one job downloads before it lets others
	// run.
	iconBatch = 50
)

type unlocksJob struct {
	UserID int64 `json:"user_id"`
	AppID  int64 `json:"app_id"`
}

type appJob struct {
	AppID int64 `json:"app_id"`
}

func appKey(app int64) string { return "app:" + strconv.FormatInt(app, 10) }

// countAchievements asks how many achievements are unlocked in the games
// played.
func (s *Syncer) countAchievements(ctx context.Context, userID int64, steamID string, owned []steam.Game) error {
	var apps []int64
	for _, g := range owned {
		if g.Minutes > 0 {
			apps = append(apps, g.AppID)
		}
	}
	for len(apps) > 0 {
		n := min(len(apps), steam.MaxProgressApps)
		got, err := s.Steam.Progress(ctx, steamID, apps[:n])
		if err != nil {
			return err
		}
		apps = apps[n:]
		list := make([]store.SteamProgress, len(got))
		for i, p := range got {
			list[i] = store.SteamProgress{AppID: p.AppID, Unlocked: len(p.Unlocked), Total: p.Total}
		}
		if err := s.Store.SaveSteamProgress(ctx, userID, steamID, list); err != nil {
			return err
		}
	}
	return nil
}

// QueueAchievements queues what's left to read of the user's
// achievements, as the last sync counted them: the daily sync for every
// game (entryID 0), and adding one to the library for that entry.
func (s *Syncer) QueueAchievements(ctx context.Context, userID, entryID int64) error {
	now := s.now()
	undated := now.Add(-undatedAgain)
	if entryID != 0 {
		undated = now // names to match may only now be read
	}
	apps, err := s.Store.SteamAppsToDescribe(ctx, userID, entryID, now.Add(-describeAgain), now.Add(-describeChanged))
	if err != nil {
		return err
	}
	for _, app := range apps {
		if err := s.Queue.Enqueue(ctx, KindAchievements, appKey(app), appJob{app}, now); err != nil {
			return err
		}
	}
	apps, err = s.Store.SteamUnlocksToFetch(ctx, userID, entryID, undated)
	if err != nil {
		return err
	}
	for _, app := range apps {
		if err := s.Queue.Enqueue(ctx, KindUnlocks, key(userID)+":"+appKey(app), unlocksJob{userID, app}, now); err != nil {
			return err
		}
	}
	return nil
}

// unlocks reads what the user has unlocked in a game, and when. Where
// Steam won't say when, it settles for which, and asks again in a week.
func (s *Syncer) unlocks(ctx context.Context, payload json.RawMessage) error {
	var j unlocksJob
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
	got, err := s.Steam.Unlocks(ctx, steamID, j.AppID)
	private := errors.Is(err, steam.ErrPrivate)
	if err != nil && !private && !errors.Is(err, steam.ErrNoAchievements) {
		return err
	}
	if private || len(got) == 0 {
		var undated []store.SteamUnlock
		if private {
			if undated, err = s.undatedUnlocks(ctx, j.AppID, steamID); err != nil {
				return err
			}
		}
		return gone(s.Store.AddSteamUnlocks(ctx, j.UserID, j.AppID, steamID, undated, s.now()))
	}
	list := make([]store.SteamUnlock, len(got))
	for i, u := range got {
		list[i] = store.SteamUnlock{Key: u.Key, At: u.At}
	}
	return gone(s.Store.SaveSteamUnlocks(ctx, j.UserID, j.AppID, steamID, list))
}

// undatedUnlocks is what's unlocked in a game, by the names Steam gives
// where it won't give dates.
func (s *Syncer) undatedUnlocks(ctx context.Context, app int64, steamID string) ([]store.SteamUnlock, error) {
	described, err := s.Shared.SteamAchievements(ctx, app)
	if err != nil || len(described) == 0 {
		return nil, err // not in a library: nothing shows them
	}
	got, err := s.Steam.Progress(ctx, steamID, []int64{app})
	if errors.Is(err, steam.ErrPrivate) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	keys := make(map[steam.Named]string, len(described))
	for _, a := range described {
		keys[steam.Named{Name: a.Name, Icon: a.Icon}] = a.Key
	}
	var list []store.SteamUnlock
	for _, p := range got {
		for _, n := range p.Unlocked {
			if k := keys[n]; k != "" && p.AppID == app {
				list = append(list, store.SteamUnlock{Key: k})
			}
		}
	}
	return list, nil
}

// gone makes a missing row a reason to give up, not to try again.
func gone(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return jobs.Permanent(err)
	}
	return err
}

// describe reads what a game's achievements are, then queues their icons.
func (s *Syncer) describe(ctx context.Context, payload json.RawMessage) error {
	var j appJob
	if err := json.Unmarshal(payload, &j); err != nil {
		return jobs.Permanent(err)
	}
	got, err := s.Steam.Achievements(ctx, j.AppID)
	if err != nil {
		return err
	}
	if len(got) == 0 {
		return nil // keep what's known
	}
	list := make([]store.SteamAchievement, len(got))
	for i, a := range got {
		list[i] = store.SteamAchievement{Key: a.Key, Name: a.Name, Description: a.Description, Hidden: a.Hidden, Rarity: a.Rarity, Icon: a.Icon}
	}
	unused, err := s.Shared.SaveSteamAchievements(ctx, j.AppID, list, s.now())
	if err != nil || s.Covers == nil {
		return err
	}
	for _, f := range unused {
		if err := s.Covers.Remove(f); err != nil {
			s.Log.Warn("steam sync: removing an icon", "file", f, "err", err)
		}
	}
	return s.Queue.Enqueue(ctx, KindIcons, appKey(j.AppID), j, s.now())
}

// icons downloads a batch of a game's icons, and runs again while there
// are more.
func (s *Syncer) icons(ctx context.Context, payload json.RawMessage) error {
	var j appJob
	if err := json.Unmarshal(payload, &j); err != nil {
		return jobs.Permanent(err)
	}
	if s.Covers == nil {
		return nil
	}
	todo, err := s.Shared.SteamIconsToFetch(ctx, j.AppID, iconBatch)
	if err != nil {
		return err
	}
	for _, icon := range todo {
		if err := s.icon(ctx, j.AppID, icon); err != nil {
			return err
		}
	}
	if len(todo) < iconBatch {
		return nil
	}
	return s.Queue.EnqueueNow(ctx, KindIcons, appKey(j.AppID), j)
}

func (s *Syncer) icon(ctx context.Context, app int64, icon string) error {
	var name string
	body, err := s.Steam.Icon(ctx, app, icon)
	if err == nil {
		name, err = covers.SavePhoto(s.Covers.Dir, body, nil)
	}
	switch {
	case errors.Is(err, provider.ErrNotFound) || errors.Is(err, covers.ErrImage) || errors.Is(err, provider.ErrTooLarge):
		s.Log.Warn("steam sync: icon unavailable", "app", app, "icon", icon, "err", err)
	case err != nil:
		return err
	}
	err = s.Shared.SetSteamIcon(ctx, app, icon, name)
	if err != nil && name != "" {
		err = errors.Join(err, s.Covers.Remove(name))
	}
	return gone(err)
}
