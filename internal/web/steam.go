package web

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/steamsync"
	"github.com/mechie/butaca/internal/store"
)

// steamSettings is the Steam section of the settings page.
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
	http.Redirect(w, r, "/settings#steam", http.StatusSeeOther)
}

// steamSyncNow queues a sync of the user's Steam library.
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

// steamRow is a game in the inbox.
type steamRow struct {
	store.SteamGame
	Played fuzzy.Date // last played, in the user's zone
}

var steamFilters = []string{store.SteamPlayed, store.SteamUnplayed, store.SteamIgnored}

func steamFilter(v string) string {
	if inList(v, steamFilters) {
		return v
	}
	return store.SteamPlayed
}

func steamInboxURL(filter string) string {
	if filter == store.SteamPlayed {
		return "/steam"
	}
	return "/steam?show=" + url.QueryEscape(filter)
}

// steamInbox lists the Steam games the user hasn't tracked yet.
func (s *server) steamInbox(w http.ResponseWriter, r *http.Request) {
	s.renderSteamInbox(w, r, http.StatusOK, "")
}

func (s *server) renderSteamInbox(w http.ResponseWriter, r *http.Request, status int, problem string) {
	ctx, u := r.Context(), userID(r)
	filter := steamFilter(r.URL.Query().Get("show"))
	if r.Method == http.MethodPost {
		filter = steamFilter(r.PostForm.Get("show"))
	}
	games, err := s.store.SteamInbox(ctx, u, filter)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	st, err := s.steamSettings(ctx, r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rows := make([]steamRow, len(games))
	for i, g := range games {
		rows[i] = steamRow{SteamGame: g, Played: s.localDay(r, g.LastPlayed)}
	}
	p := &page{Nav: "", Title: "steam.title", Data: map[string]any{
		"Filter": filter, "Filters": steamFilters, "Games": rows, "Steam": st,
		"Back": steamInboxURL(filter), "IGDB": s.source("igdb") != nil,
	}}
	if problem != "" {
		p.Error = reqCtx(ctx).printer.T(problem)
	}
	s.renderPage(w, r, status, "steam", p)
}

// steamTrack adds a Steam game to the library: the IGDB game when there
// is one, else a custom game that remembers the app. Starting or
// finishing it goes on to the log sheet with the hours filled in; the
// backlog keeps the user in the inbox.
func (s *server) steamTrack(w http.ResponseWriter, r *http.Request) {
	app, ok := pathID(r, "app")
	then := r.PostForm.Get("then")
	if !ok || !inList(then, []string{afterStart, afterDone, afterBacklog}) {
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
				s.renderSteamInbox(w, r, http.StatusBadGateway, providerProblem(err))
				return
			}
			ids := work.ExternalIDs
			if ids["steam"] == nil {
				ids["steam"] = strconv.FormatInt(g.AppID, 10)
			}
			added, err := s.store.AddFromCatalog(ctx, u, store.CatalogWork{
				Type: "game", Title: work.Title, OriginalTitle: work.OriginalTitle, ReleaseDate: work.ReleaseDate,
				Source: src.ID(), ExternalIDs: ids, Metadata: work.Raw,
			}, backlog)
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
	switch then {
	case afterBacklog:
		redirect(w, r, steamInboxURL(steamFilter(r.PostForm.Get("show"))))
	default:
		status := "in_progress"
		if then == afterDone {
			status = "done"
		}
		q := url.Values{"status": {status}, "platform": {store.SteamPlatform}}
		if h, err := s.store.SteamHours(ctx, u, entryID); err == nil && h > 0 {
			q.Set("hours", strconv.FormatFloat(h, 'f', -1, 64))
		}
		http.Redirect(w, r, entryURL(entryID)+"/log?"+q.Encode(), http.StatusSeeOther)
	}
}

// steamIgnore hides a game from the inbox for good, or brings it back.
func (s *server) steamIgnore(w http.ResponseWriter, r *http.Request) {
	app, ok := pathID(r, "app")
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.store.SetSteamIgnored(r.Context(), userID(r), app, r.PostForm.Get("ignore") != "0"); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, steamInboxURL(steamFilter(r.PostForm.Get("show"))))
}
