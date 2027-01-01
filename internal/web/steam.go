package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/steamsync"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/storesync"
)

// steamStatus is how the user's Steam account is doing, as at other
// stores; the server has a key for it.
func (s *server) steamStatus(ctx context.Context, userID int64) (storesync.Status, error) {
	out := storesync.Status{Service: store.ServiceSteam, State: storesync.None}
	id, err := s.store.SteamID(ctx, userID)
	if err != nil || id == "" {
		return out, err
	}
	out.Account, out.Name, out.CanWish = true, id, true
	st, err := s.Steam.Status(ctx, userID)
	if err != nil {
		return out, err
	}
	out.State = steamState(st)
	out.Reading = out.State == storesync.Syncing
	if out.Synced, err = s.store.SteamSynced(ctx, userID); err != nil {
		return out, err
	}
	if !out.Synced.IsZero() { // or they're another account's
		counts, err := s.store.StoreCounts(ctx, userID)
		if err != nil {
			return out, err
		}
		out.StoreCounts = counts[store.ServiceSteam]
	} else if out.State == storesync.OK {
		out.Synced = st.Synced // the account owns no games
	}
	if out.Wishlist, err = s.store.SteamWishlistOn(ctx, userID); err != nil || !out.Wishlist {
		return out, err
	}
	wished, err := s.store.SteamWished(ctx, userID)
	out.NoWishlist = wished == 0 && out.State == storesync.OK && !out.Synced.IsZero()
	return out, err
}

// steamState is how the Steam account is doing, as at other stores. A sync
// that failed stays so while it waits to be tried again.
func steamState(st steamsync.Status) storesync.State {
	switch {
	case st.Problem == "steam.private":
		return storesync.Private
	case st.Problem != "":
		return storesync.Failed
	case st.Pending:
		return storesync.Syncing
	}
	return storesync.OK
}

// localDay is t's date in the user's time zone; "" for the zero time.
func (s *server) localDay(r *http.Request, t time.Time) fuzzy.Date {
	if t.IsZero() {
		return ""
	}
	return fuzzy.DayOf(t.In(s.today(r).Location()))
}

// connectSteam sets the user's Steam ID to what was typed, and syncs at
// once. storesync.ErrInput: it isn't one.
func (s *server) connectSteam(ctx context.Context, userID int64, input string) error {
	id, ok := steam.ParseID(input)
	if !ok {
		return storesync.ErrInput
	}
	return s.shared.Together(ctx, func(ctx context.Context) error {
		if err := s.store.SetSteamID(ctx, userID, id); err != nil {
			return err
		}
		return s.syncSteam(ctx, userID)
	})
}

// syncSteam queues a sync at once, if the user has set a Steam ID.
func (s *server) syncSteam(ctx context.Context, userID int64) error {
	id, err := s.store.SteamID(ctx, userID)
	if err != nil || id == "" {
		return err
	}
	return s.Steam.SyncNow(ctx, userID)
}

// queueAchievements reads what a game just added has at Steam, instead
// of at the next sync.
func (s *server) queueAchievements(ctx context.Context, userID, entryID int64) error {
	if s.Steam == nil {
		return nil
	}
	return s.Steam.QueueAchievements(ctx, userID, entryID)
}

// fromSteam fills the log sheet f, opened from the Steam inbox, with what
// a game's achievements say: started when the first was unlocked, and
// 100% once all are. The page notes both under their fields.
func (s *server) fromSteam(r *http.Request, f url.Values, d *passData, latest fuzzy.Date) error {
	started, all, err := s.steamInfers(r, r.URL.Query().Get("steam"), d)
	if err != nil {
		return err
	}
	if started != "" && !latest.Before(started) {
		f.Del("started_today")
		dateForm(f, "started", started)
		d.Inferred = true
	}
	if all > 0 && f.Get("status") == "done" {
		f.Set("completion", "100%")
		d.AllUnlocked = all
	}
	return nil
}

// stillFromSteam says again, on a sheet sent back with that start, for a
// playthrough done or not, what in it is as Steam had it.
func (s *server) stillFromSteam(r *http.Request, d *passData, sent fuzzy.Date, done bool) error {
	started, all, err := s.steamInfers(r, r.PostForm.Get("steam"), d)
	if err != nil {
		return err
	}
	d.Inferred = started != "" && sent == started
	if done && r.PostForm.Get("completion") == "100%" {
		d.AllUnlocked = all
	}
	return nil
}

// steamInfers is what the entry's Steam app says of its first
// playthrough: the day of the first achievement, if known, and how many
// there are if all of them are unlocked.
func (s *server) steamInfers(r *http.Request, app string, d *passData) (started fuzzy.Date, all int, err error) {
	id, err := strconv.ParseInt(app, 10, 64)
	if err != nil || d.Entry.Work.Type != "game" {
		return "", 0, nil
	}
	ctx, u := r.Context(), userID(r)
	g, err := s.store.SteamGame(ctx, u, id)
	if errors.Is(err, store.ErrNotFound) || err == nil && g.EntryID != d.Entry.ID {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	first, err := s.store.FirstUnlock(ctx, u, id)
	if err != nil {
		return "", 0, err
	}
	d.Steam = id
	if g.Progress.Complete() {
		all = g.Progress.Total
	}
	return s.localDay(r, first), all, nil
}
