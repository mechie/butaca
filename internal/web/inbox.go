package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/titles"
)

// The inbox's filters: everything, what's new in shows and series (the
// value predates series), what's announced or dated in them, or games on
// Steam and other stores (played, the others, on the wishlist, ignored).
const inboxAll, inboxSeasons, inboxComing = "all", "seasons", "coming"

var gameFilters = []string{store.SteamPlayed, store.SteamUnplayed, inboxWishlist, store.SteamIgnored}

var inboxFilters = append([]string{inboxAll, inboxSeasons, inboxComing}, gameFilters...)

// inboxPreview is how many rows each section shows under All; the rest
// are a tap away on the section's own tab.
const inboxPreview = 3

func inboxFilter(v string) string {
	if slices.Contains(inboxFilters, v) {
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

type newSeasonsRow struct {
	store.NewSeasons
	Next store.NewSeason // the first one out, what Start logs; or the first announced
	Last store.NewSeason // the last one out
}

type seriesRow struct {
	store.SeriesNews
	Next store.SeriesEntry // the first one out, or the one announced
	More int               // out after Next
}

// inboxData is the inbox on one Filter: new seasons Out and Coming, new
// entries in followed Series, Wish(list) games, Steam play that waits and
// the untracked Games of every store, or Store's; Counts by tab, and All,
// how many of each the All tab shows the start of.
type inboxData struct {
	Filter, Here         string // Here: this tab's URL
	Out, Coming          []newSeasonsRow
	Series, SeriesComing []seriesRow
	Again                []playOffer // Steam play to place
	Unlogged             []playOffer // Steam play of games with no playthrough
	Games                []gameRow
	WishOut, WishComing  []wishRow // wishlist games out since they were first seen, and not out yet
	Wishes, WishSkipped  []wishRow
	Query                string // a games tab's search
	Grow                 growth // a games tab's rows
	Store                string // the one store whose games show; "": all
	StoreName            string
	NoStore              string // the same without Store
	SignedOut            []signedOutStore
	HasGames, GamesTab   bool // the user has a store; one of its tabs is open
	Searchable           bool // the tab has games
	GameTabs             []inboxTab
	Counts, All          map[string]int
	IGDB                 bool
}

// inboxTab is one of the games tabs.
type inboxTab struct {
	Show, URL string
	N         int
}

func (s *server) inbox(w http.ResponseWriter, r *http.Request) {
	s.renderInbox(w, r, http.StatusOK, "")
}

func (s *server) renderInbox(w http.ResponseWriter, r *http.Request, status int, problem string) {
	ctx, u := r.Context(), userID(r)
	form := r.URL.Query()
	if r.Method == http.MethodPost {
		form = r.PostForm
	}
	filter := inboxFilter(form.Get("show"))
	steamID, err := s.store.SteamID(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	steamWishes, err := s.store.SteamWishlistOn(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	accounts, err := s.store.StoreAccounts(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	hasGames := steamID != "" || len(accounts) > 0
	if !hasGames && slices.Contains(gameFilters, filter) {
		filter = inboxAll
	}
	filters := gameFilters
	if (!steamWishes || steamID == "") && !slices.ContainsFunc(accounts, func(a store.StoreAccount) bool { return a.Wishlist }) {
		filters = slices.DeleteFunc(slices.Clone(gameFilters), func(f string) bool { return f == inboxWishlist })
		if filter == inboxWishlist {
			filter = store.SteamPlayed
		}
	}
	gamesTab := slices.Contains(gameFilters, filter)
	today := fuzzy.DayOf(s.today(r))
	wishlist, err := s.store.Wishlist(ctx, u, today, s.today(r).Location())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	owned, err := s.store.UntrackedGames(ctx, u, "")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	allPlayed := store.CountUntracked(owned)[store.SteamPlayed]
	onStore := ""
	if gamesTab && filter != inboxWishlist {
		onStore = storeParam(form)
	}
	if onStore != "" {
		if owned, err = s.store.UntrackedGames(ctx, u, onStore); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	tabs := store.CountUntracked(owned)
	tabs[inboxWishlist] = len(wishlist.Offered)
	if onStore != "" {
		wishlist.Skipped = slices.DeleteFunc(wishlist.Skipped, func(g store.WishlistGame) bool { return !slices.Contains(g.Services, onStore) })
	}
	tabs[store.SteamIgnored] += len(wishlist.Skipped)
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
	var query string
	var grow growth
	show := filter
	if filter == inboxAll {
		show = store.SteamPlayed
	}
	owned = slices.DeleteFunc(owned, func(g store.UntrackedGame) bool { return g.Show() != show })
	if gamesTab {
		query = strings.TrimSpace(form.Get("q"))
		params := url.Values{"show": {filter}, "q": searchParams(query)["q"]}
		if onStore != "" {
			params.Set("store", onStore)
		}
		if filter == inboxWishlist {
			wishlist.Offered, grow = rowsOf(s, searchWishes(wishlist.Offered, query), s.growing(form), "/inbox", params)
		} else {
			if query != "" {
				search := titles.NewSearch(query)
				owned = slices.DeleteFunc(owned, func(g store.UntrackedGame) bool { return !search.In(g.Name) })
			}
			owned, grow = rowsOf(s, owned, s.growing(form), "/inbox", params)
		}
	}
	var games []gameRow
	for _, g := range owned {
		games = append(games, gameRow{UntrackedGame: g, Played: s.localDay(r, g.LastPlayed)})
	}
	var again, unlogged []playOffer
	offers, err := s.playOffers(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for _, o := range offers {
		if o.Kind == store.PlayNone {
			unlogged = append(unlogged, o)
		} else {
			again = append(again, o)
		}
	}
	counts := map[string]int{
		inboxSeasons: len(out) + len(series) + len(wishlist.Out),
		inboxComing:  len(coming) + len(seriesComing) + len(wishlist.Coming),
		"games":      allPlayed + len(offers) + tabs[inboxWishlist],
	}
	if onStore == "" || onStore == store.ServiceSteam {
		tabs[store.SteamPlayed] += len(offers)
	} else {
		again, unlogged = nil, nil
	}
	// Each tab shows its own; All shows the start of each section.
	all := map[string]int{"Out": len(out), "Series": len(series), "Again": len(again), "Games": allPlayed + len(unlogged),
		"Coming": counts[inboxComing], "WishOut": len(wishlist.Out), "Wishes": len(wishlist.Offered)}
	wishOut, wishes, wishComing, wishSkipped := wishlist.Out, wishlist.Offered, wishlist.Coming, []store.WishlistGame(nil)
	switch {
	case filter == inboxAll:
		out, series, again = head(out, inboxPreview), head(series, inboxPreview), head(again, inboxPreview)
		unlogged = head(unlogged, inboxPreview)
		games = head(games, inboxPreview-len(unlogged))
		coming = head(coming, inboxPreview)
		seriesComing = head(seriesComing, inboxPreview-len(coming))
		wishOut, wishes = head(wishOut, inboxPreview), head(wishes, inboxPreview)
		wishComing = head(wishComing, inboxPreview-len(coming)-len(seriesComing))
	case filter == inboxSeasons:
		coming, seriesComing, again, unlogged = nil, nil, nil, nil
		wishes, wishComing = nil, nil
	case filter == inboxComing:
		out, series, again, unlogged = nil, nil, nil, nil
		wishes, wishOut = nil, nil
	default:
		out, series, coming, seriesComing = nil, nil, nil, nil
		if query != "" {
			search := titles.NewSearch(query)
			other := func(o playOffer) bool { return !search.In(o.Title) }
			again, unlogged = slices.DeleteFunc(again, other), slices.DeleteFunc(unlogged, other)
		}
		if filter != store.SteamPlayed {
			again, unlogged = nil, nil
		}
		wishOut, wishComing = nil, nil
		if filter != inboxWishlist {
			wishes = nil
		}
		if filter == store.SteamIgnored {
			wishSkipped = searchWishes(wishlist.Skipped, query)
		}
	}
	noStore := searchParams(query)
	noStore.Set("show", filter)
	var gameTabs []inboxTab
	for _, f := range filters {
		t := inboxTab{Show: f, URL: gamesURL(f, onStore), N: tabs[f]}
		if f == inboxWishlist {
			t.URL = gamesURL(f, "")
		}
		gameTabs = append(gameTabs, t)
	}
	pr := reqCtx(ctx).printer
	p := &page{Title: "inbox.title", Data: inboxData{
		Filter: filter, Here: inboxURL(filter), Out: out, Coming: coming, Again: again, Unlogged: unlogged, Games: games, Query: query, Grow: grow, Series: series, SeriesComing: seriesComing,
		Store: onStore, StoreName: serviceName(pr, onStore), NoStore: "/inbox?" + noStore.Encode(), SignedOut: s.signedOutStores(pr, accounts),
		HasGames: hasGames, GamesTab: gamesTab, Searchable: tabs[filter] > 0, GameTabs: gameTabs, Counts: counts, All: all,
		WishOut: s.wishRows(r, wishOut), WishComing: s.wishRows(r, wishComing), Wishes: s.wishRows(r, wishes), WishSkipped: s.wishRows(r, wishSkipped),
		IGDB: s.source("igdb") != nil,
	}}
	if problem != "" {
		p.Error = pr.T(problem)
	}
	s.renderPage(w, r, status, "inbox", p)
}

// inboxBacklog puts a show with new seasons on the backlog, which takes
// it out of the inbox.
func (s *server) inboxBacklog(w http.ResponseWriter, r *http.Request) {
	s.inboxChange(w, r, "toast.backlogged", func(ctx context.Context, u, id int64) error {
		return s.store.SetBacklog(ctx, u, id, true)
	})
}

// inboxSkip hides a show's new seasons until newer ones come.
func (s *server) inboxSkip(w http.ResponseWriter, r *http.Request) {
	s.inboxChange(w, r, "toast.skipped", func(ctx context.Context, u, id int64) error {
		return s.store.SkipNews(ctx, u, id)
	})
}

func (s *server) inboxChange(w http.ResponseWriter, r *http.Request, msg string, change func(ctx context.Context, u, id int64) error) {
	if _, ok := s.act(w, r, func(_ context.Context, u, id int64) error {
		return s.withUndo(w, r, id, msg, func(ctx context.Context) error { return change(ctx, u, id) })
	}); ok {
		seeOther(w, r, inboxURL(inboxFilter(r.PostForm.Get("show"))))
	}
}

// inboxSeriesTrack adds a series entry to the library. Starting or
// finishing it goes on to its sheet, a finish coming back here; the
// backlog keeps the user in the inbox.
func (s *server) inboxSeriesTrack(w http.ResponseWriter, r *http.Request) {
	work, ok := s.pathID(r, "id")
	then := r.PostForm.Get("then")
	if !ok || !slices.Contains([]string{afterStart, afterDone, afterBacklog}, then) {
		s.notFound(w, r)
		return
	}
	ctx, u := r.Context(), userID(r)
	entryID, err := s.store.TrackSeriesEntry(ctx, u, work, then == afterBacklog)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	here := inboxURL(inboxFilter(r.PostForm.Get("show")))
	switch then {
	case afterStart:
		seeOther(w, r, s.sheetURL(entryID, then, nil))
	case afterDone:
		s.inboxDone(w, r, entryID, true, url.Values{}, here)
	default:
		e, err := s.store.Entry(ctx, u, entryID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.setToast(w, toast{Msg: "toast.backlogged", Title: e.Work.Shown()})
		seeOther(w, r, here)
	}
}

// inboxDone goes on to the done sheet of a row's work, with what the row
// knows (q), to come back here: it's a quick task over the list, while
// what's started is shown on its page. Added, its row goes even if the
// sheet is closed, so that says where to.
func (s *server) inboxDone(w http.ResponseWriter, r *http.Request, entryID int64, added bool, q url.Values, here string) {
	if added {
		e, err := s.store.Entry(r.Context(), userID(r), entryID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.setToast(w, toast{Msg: "toast.added", Title: e.Work.Shown(), Waits: true})
	}
	q.Set("back", here)
	seeOther(w, r, s.sheetURL(entryID, afterDone, q))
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
