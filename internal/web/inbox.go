package web

import (
	"net/http"
	"net/url"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/store"
)

// The inbox's filters: everything, what's new in shows and series (the
// value predates series), what's announced or dated in them, or Steam
// games (played, never played, ignored).
const inboxAll, inboxSeasons, inboxComing = "all", "seasons", "coming"

var steamFilters = []string{store.SteamPlayed, store.SteamUnplayed, store.SteamIgnored}

var inboxFilters = append([]string{inboxAll, inboxSeasons, inboxComing}, steamFilters...)

// inboxPreview is how many rows each section shows under All; the rest
// are a tap away on the section's own tab.
const inboxPreview = 3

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
	if !hasSteam && inList(filter, steamFilters) {
		filter = inboxAll
	}
	today := fuzzy.DayOf(s.today(r))
	shows, err := s.store.NewSeasons(ctx, u, today)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var out, coming []newSeasonsRow
	for _, n := range shows {
		if len(n.Out) > 0 {
			out = append(out, newSeasonsRow{NewSeasons: n, Next: n.Out[0], Last: n.Out[len(n.Out)-1]})
		} else {
			coming = append(coming, newSeasonsRow{NewSeasons: n, Next: n.Coming[0]})
		}
	}
	news, err := s.store.NewInSeries(ctx, u, today)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var series, seriesComing []seriesRow
	for _, n := range news {
		if len(n.Out) > 0 {
			series = append(series, seriesRow{SeriesNews: n, Next: n.Out[0], More: len(n.Out) - 1})
		} else {
			seriesComing = append(seriesComing, seriesRow{SeriesNews: n, Next: *n.Coming})
		}
	}
	var games []steamRow
	if hasSteam && (filter == inboxAll || inList(filter, steamFilters)) {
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
	counts := map[string]int{
		inboxSeasons: len(out) + len(series),
		inboxComing:  len(coming) + len(seriesComing),
		"steam":      st.Summary.Counts[store.SteamPlayed],
	}
	// Each tab shows its own; All shows the start of each section.
	all := map[string]int{"Out": len(out), "Series": len(series), "Games": len(games), "Coming": len(coming) + len(seriesComing)}
	switch {
	case filter == inboxAll:
		out, series, games = head(out, inboxPreview), head(series, inboxPreview), head(games, inboxPreview)
		coming = head(coming, inboxPreview)
		seriesComing = head(seriesComing, inboxPreview-len(coming))
	case filter == inboxSeasons:
		coming, seriesComing = nil, nil
	case filter == inboxComing:
		out, series = nil, nil
	default:
		out, series, coming, seriesComing = nil, nil, nil, nil
	}
	p := &page{Title: "inbox.title", Data: map[string]any{
		"Filter": filter, "Out": out, "Coming": coming, "Games": games, "Series": series, "SeriesComing": seriesComing,
		"HasSteam": hasSteam, "Steam": st, "Back": inboxURL(filter), "Counts": counts, "All": all,
		"IGDB": s.source("igdb") != nil, "SteamFilters": steamFilters,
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
		seeOther(w, r, s.sheetURL(entryID, then, nil))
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

// head is the first n of rows, or all of them when there are fewer.
func head[T any](rows []T, n int) []T {
	if len(rows) > n {
		return rows[:n]
	}
	return rows
}
