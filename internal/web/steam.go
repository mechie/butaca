package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/steamsync"
	"github.com/mechie/butaca/internal/store"
)

type steamSettings struct {
	Enabled  bool // the server has a Steam key
	SteamID  string
	Summary  store.SteamSummary
	LastSync fuzzy.Date
	Status   steamsync.Status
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
	if s.Steam != nil && st.SteamID != "" {
		st.Status, err = s.Steam.Status(ctx, u)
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
		s.renderSettings(w, r, http.StatusUnprocessableEntity, "steam.invalid_id", "steam_id")
		return
	}
	u := userID(r)
	if err := s.store.SetSteamID(r.Context(), u, id); err != nil {
		s.fail(w, r, err)
		return
	}
	if id != "" {
		if err := s.Steam.SyncNow(r.Context(), u); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	seeOther(w, r, "/settings#steam")
}

func (s *server) steamSyncNow(w http.ResponseWriter, r *http.Request) {
	if s.Steam == nil {
		s.notFound(w, r)
		return
	}
	u := userID(r)
	id, err := s.store.SteamID(r.Context(), u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if id != "" {
		if err := s.Steam.SyncNow(r.Context(), u); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	redirect(w, r, "/settings#steam")
}

type steamRow struct {
	store.SteamGame
	Played fuzzy.Date // last played, in the user's zone
}

// steamTrack adds a Steam game to the library: the IGDB game when there
// is one, else a custom game that remembers the app. Starting or
// finishing it goes on to the log sheet with the hours filled in, and a
// finish on the day last played; the backlog keeps the user in the inbox.
func (s *server) steamTrack(w http.ResponseWriter, r *http.Request) {
	app, ok := pathInt(r, "app")
	then := r.PostForm.Get("then")
	if !ok || !slices.Contains([]string{afterStart, afterDone, afterBacklog}, then) {
		s.notFound(w, r)
		return
	}
	ctx, u := r.Context(), userID(r)
	g, err := s.store.SteamGame(ctx, u, app)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	entryID := g.EntryID
	if entryID == 0 {
		backlog := then == afterBacklog
		if src := s.source("igdb"); src != nil && g.IGDBID != 0 {
			fctx, cancel := context.WithTimeout(ctx, searchTimeout)
			defer cancel()
			work, err := src.Fetch(fctx, "game", strconv.FormatInt(g.IGDBID, 10))
			if err != nil {
				s.Log.Warn("provider fetch failed", "provider", src.ID(), "err", err)
				s.renderInbox(w, r, http.StatusBadGateway, providerProblem(err))
				return
			}
			if work.ExternalIDs["steam"] == nil {
				work.ExternalIDs["steam"] = strconv.FormatInt(g.AppID, 10)
			}
			added, err := s.store.AddFromCatalog(ctx, u, store.CatalogFrom("game", src.ID(), work), backlog)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			if !added.Existed {
				s.fetchCovers(ctx, added, work)
			}
			entryID = added.EntryID
		} else {
			entryID, err = s.store.AddEntry(ctx, u, store.NewEntry{
				Type: "game", Title: g.Name, Backlog: backlog,
				ExternalIDs: map[string]any{"steam": strconv.FormatInt(g.AppID, 10)},
			})
			if err != nil {
				s.fail(w, r, err)
				return
			}
		}
	}
	if g.EntryID == 0 {
		s.queueAchievements(ctx, u, entryID)
	}
	switch then {
	case afterBacklog:
		redirect(w, r, s.steamTabURL(r.PostForm))
	default:
		q := url.Values{"service": {store.ServiceSteam}, "platform": {store.SteamPlatform}}
		if h, err := s.store.SteamHours(ctx, u, entryID); err == nil && h > 0 {
			q.Set("hours", strconv.FormatFloat(h, 'f', -1, 64))
		}
		if g.Progress.Unlocked > 0 {
			q.Set("steam", strconv.FormatInt(g.AppID, 10))
		}
		if then == afterDone {
			if d := s.localDay(r, g.LastPlayed); d != "" {
				q.Set("date", string(d))
			}
		}
		seeOther(w, r, s.sheetURL(entryID, then, q))
	}
}

// queueAchievements reads what a game just added has at Steam, instead
// of at the next sync.
func (s *server) queueAchievements(ctx context.Context, userID, entryID int64) {
	if s.Steam == nil {
		return
	}
	if err := s.Steam.QueueAchievements(ctx, userID, entryID); err != nil {
		s.Log.Error("queueing achievements", "user", userID, "err", err)
	}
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

// steamIgnore hides a game from the inbox for good, or brings it back.
func (s *server) steamIgnore(w http.ResponseWriter, r *http.Request) {
	app, ok := pathInt(r, "app")
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.store.SetSteamIgnored(r.Context(), userID(r), app, r.PostForm.Get("ignore") != "0"); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, s.steamTabURL(r.PostForm))
}

// steamTabURL is the inbox tab a Steam game's form was sent from, as
// long and searched as it was.
func (s *server) steamTabURL(form url.Values) string {
	q := url.Values{}
	if f := inboxFilter(form.Get("show")); f != inboxAll {
		q.Set("show", f)
	}
	return s.growURL("/inbox", q, form)
}
