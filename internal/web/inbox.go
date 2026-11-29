package web

import (
	"net/http"
	"net/url"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/store"
)

// The inbox's filters: everything, what's new in shows and series (the
// value predates series), or Steam games (played, never played, ignored).
const inboxAll, inboxSeasons = "all", "seasons"

var inboxFilters = []string{inboxAll, inboxSeasons, store.SteamPlayed, store.SteamUnplayed, store.SteamIgnored}

func inboxFilter(v string) string {
	if inList(v, inboxFilters) {
		return v
	}
	return inboxAll
}

func inboxURL(filter string) string {
	if filter == inboxAll {
		return "/inbox"
	}
	return "/inbox?show=" + url.QueryEscape(filter)
}

// steamRedirect sends the old Steam inbox's links to the inbox.
func (s *server) steamRedirect(w http.ResponseWriter, r *http.Request) {
	show := r.URL.Query().Get("show")
	if !inList(show, []string{store.SteamUnplayed, store.SteamIgnored}) {
		show = store.SteamPlayed
	}
	seeOther(w, r, inboxURL(show))
}

// newSeasonsRow is a show in the inbox.
type newSeasonsRow struct {
	store.NewSeasons
	Next store.NewSeason // the first one out, what Start logs; or the first announced
	Last store.NewSeason // the last one out
}

// seriesRow is a series in the inbox.
type seriesRow struct {
	store.SeriesNews
	Next store.SeriesEntry // the first one out, or the one announced
	More int               // out after Next
}

func (s *server) inbox(w http.ResponseWriter, r *http.Request) {
	s.renderInbox(w, r, http.StatusOK, "")
}

func (s *server) renderInbox(w http.ResponseWriter, r *http.Request, status int, problem string) {
	ctx, u := r.Context(), userID(r)
	filter := inboxFilter(r.URL.Query().Get("show"))
	if r.Method == http.MethodPost {
		filter = inboxFilter(r.PostForm.Get("show"))
	}
	st, err := s.steamSettings(ctx, r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	hasSteam := st.SteamID != ""
	if !hasSteam && filter != inboxSeasons {
		filter = inboxAll
	}
	var out, coming []newSeasonsRow
	if filter == inboxAll || filter == inboxSeasons {
		shows, err := s.store.NewSeasons(ctx, u, fuzzy.DayOf(s.today(r)))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		for _, n := range shows {
			if len(n.Out) > 0 {
				out = append(out, newSeasonsRow{NewSeasons: n, Next: n.Out[0], Last: n.Out[len(n.Out)-1]})
			} else {
				coming = append(coming, newSeasonsRow{NewSeasons: n, Next: n.Coming[0]})
			}
		}
	}
	var series, seriesComing []seriesRow
	if filter == inboxAll || filter == inboxSeasons {
		news, err := s.store.NewInSeries(ctx, u, fuzzy.DayOf(s.today(r)))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		for _, n := range news {
			if len(n.Out) > 0 {
				series = append(series, seriesRow{SeriesNews: n, Next: n.Out[0], More: len(n.Out) - 1})
			} else {
				seriesComing = append(seriesComing, seriesRow{SeriesNews: n, Next: *n.Coming})
			}
		}
	}
	var games []steamRow
	if hasSteam && filter != inboxSeasons {
		steamFilter := filter
		if filter == inboxAll {
			steamFilter = store.SteamPlayed
		}
		gs, err := s.store.SteamInbox(ctx, u, steamFilter)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		for _, g := range gs {
			games = append(games, steamRow{SteamGame: g, Played: s.localDay(r, g.LastPlayed)})
		}
	}
	p := &page{Title: "inbox.title", Data: map[string]any{
		"Filter": filter, "Out": out, "Coming": coming, "Games": games, "Series": series, "SeriesComing": seriesComing,
		"HasSteam": hasSteam, "Steam": st, "Back": inboxURL(filter),
		"IGDB": s.source("igdb") != nil, "SteamFilters": inboxFilters[2:],
	}}
	if problem != "" {
		p.Error = reqCtx(ctx).printer.T(problem)
	}
	s.renderPage(w, r, status, "inbox", p)
}

// inboxBacklog puts a show with new seasons on the backlog, which takes
// it out of the inbox.
func (s *server) inboxBacklog(w http.ResponseWriter, r *http.Request) {
	s.inboxChange(w, r, "toast.backlogged", func(u, id int64) error {
		return s.store.SetBacklog(r.Context(), u, id, true)
	})
}

// inboxSkip hides a show's new seasons until newer ones come.
func (s *server) inboxSkip(w http.ResponseWriter, r *http.Request) {
	s.inboxChange(w, r, "toast.skipped", func(u, id int64) error {
		return s.store.SkipNews(r.Context(), u, id)
	})
}

func (s *server) inboxChange(w http.ResponseWriter, r *http.Request, msg string, change func(u, id int64) error) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	u := userID(r)
	if err := s.withUndo(w, r, id, msg, func() error { return change(u, id) }); err != nil {
		s.fail(w, r, err)
		return
	}
	seeOther(w, r, inboxURL(inboxFilter(r.PostForm.Get("show"))))
}

// inboxSeriesTrack adds a series entry to the library. Starting or
// finishing it goes on to the log sheet; the backlog keeps the user in
// the inbox.
func (s *server) inboxSeriesTrack(w http.ResponseWriter, r *http.Request) {
	work, ok := s.pathID(r, "id")
	then := r.PostForm.Get("then")
	if !ok || !inList(then, []string{afterStart, afterDone, afterBacklog}) {
		s.notFound(w, r)
		return
	}
	ctx, u := r.Context(), userID(r)
	entryID, err := s.store.TrackSeriesEntry(ctx, u, work, then == afterBacklog)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if then != afterBacklog {
		status := "in_progress"
		if then == afterDone {
			status = "done"
		}
		seeOther(w, r, s.entryURL(entryID)+"/log?"+url.Values{"status": {status}}.Encode())
		return
	}
	e, err := s.store.Entry(ctx, u, entryID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.setToast(w, toast{Msg: "toast.backlogged", Title: e.Work.Shown()})
	seeOther(w, r, inboxURL(inboxFilter(r.PostForm.Get("show"))))
}

// inboxSeriesSkip hides a series' news until newer ones come.
func (s *server) inboxSeriesSkip(w http.ResponseWriter, r *http.Request) {
	s.seriesChange(w, r, "toast.series_skipped", func(u, id int64) error {
		return s.store.SkipSeriesNews(r.Context(), u, id)
	})
}

// inboxSeriesUnfollow stops following a series; its page follows it again.
func (s *server) inboxSeriesUnfollow(w http.ResponseWriter, r *http.Request) {
	s.seriesChange(w, r, "toast.unfollowed", func(u, id int64) error {
		return s.store.FollowSeries(r.Context(), u, id, false)
	})
}

func (s *server) seriesChange(w http.ResponseWriter, r *http.Request, msg string, change func(u, id int64) error) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, u := r.Context(), userID(r)
	if err := change(u, id); err != nil {
		s.fail(w, r, err)
		return
	}
	c, _, err := s.store.Collection(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.setToast(w, toast{Msg: msg, Title: c.Name})
	seeOther(w, r, inboxURL(inboxFilter(r.PostForm.Get("show"))))
}
