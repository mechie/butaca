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

type steamSettings struct {
	Enabled       bool // the server has a Steam key
	SteamID       string
	Summary       store.SteamSummary
	LastSync      fuzzy.Date
	Status        steamsync.Status
	WantsWishlist bool
	OnWishlist    int // games Steam listed on it
}

// State is how the account is doing, as a store's page has it.
func (st steamSettings) State() storesync.State { return steamState(st.Status) }

// NoWishlist says that Steam listed no wishlist, though it's wanted.
func (st steamSettings) NoWishlist() bool {
	return st.WantsWishlist && st.OnWishlist == 0 && st.State() == storesync.OK && st.LastSync != ""
}

func (s *server) steamSettings(ctx context.Context, r *http.Request) (steamSettings, error) {
	u := userID(r)
	st := steamSettings{Enabled: s.Steam != nil}
	var err error
	if st.SteamID, err = s.store.SteamID(ctx, u); err != nil {
		return st, err
	}
	if st.Summary, err = s.store.SteamSummary(ctx, u); err != nil {
		return st, err
	}
	st.LastSync = s.localDay(r, st.Summary.LastSync)
	if st.WantsWishlist, err = s.store.SteamWishlistOn(ctx, u); err != nil {
		return st, err
	}
	if st.OnWishlist, err = s.store.SteamWished(ctx, u); err != nil {
		return st, err
	}
	if s.Steam != nil && st.SteamID != "" {
		st.Status, err = s.Steam.Status(ctx, u)
		if st.LastSync == "" {
			// The account owns no games.
			st.LastSync = s.localDay(r, st.Status.Synced)
		}
	}
	return st, err
}

// localDay is t's date in the user's time zone; "" for the zero time.
func (s *server) localDay(r *http.Request, t time.Time) fuzzy.Date {
	if t.IsZero() {
		return ""
	}
	return fuzzy.DayOf(t.In(s.today(r).Location()))
}

// steamIDSave sets or clears the user's Steam ID, and syncs at once.
func (s *server) steamIDSave(w http.ResponseWriter, r *http.Request) {
	if s.Steam == nil {
		s.notFound(w, r)
		return
	}
	in := r.PostForm.Get("steam_id")
	id, ok := steam.ParseID(in)
	if in == "" || id == "" {
		id, ok = "", true
	}
	if !ok {
		s.renderStore(w, r, http.StatusUnprocessableEntity, store.ServiceSteam, reqCtx(r.Context()).printer.T("steam.invalid_id"), "steam_id", "")
		return
	}
	u := userID(r)
	err := s.shared.Together(r.Context(), func(ctx context.Context) error {
		if err := s.store.SetSteamID(ctx, u, id); err != nil {
			return err
		}
		return s.syncSteam(ctx, u)
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	seeOther(w, r, storeURL(store.ServiceSteam))
}

func (s *server) steamSyncNow(w http.ResponseWriter, r *http.Request) {
	if s.Steam == nil {
		s.notFound(w, r)
		return
	}
	if err := s.syncSteam(r.Context(), userID(r)); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, storeURL(store.ServiceSteam))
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

// stillFromSteam says again, on a sheet sent back, what in it is as Steam
// had it.
func (s *server) stillFromSteam(r *http.Request, d *passData) error {
	started, all, err := s.steamInfers(r, r.PostForm.Get("steam"), d)
	if err != nil {
		return err
	}
	if sent, err := formDate(r.PostForm, "started"); err == nil && started != "" {
		d.Inferred = sent == started
	}
	if r.PostForm.Get("completion") == "100%" && r.PostForm.Get("status") == "done" {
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
