package web

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// inboxWishlist is the Steam tab with the wishlist games that are out.
const inboxWishlist = "wishlist"

// wishRow is a wishlist game in the inbox.
type wishRow struct {
	store.WishlistGame
	Since fuzzy.Date // on the wishlist, in the user's zone
	When  string     // when it is or was out, as precisely as is known; "": no date
}

func (s *server) wishRows(r *http.Request, games []store.WishlistGame) []wishRow {
	p := reqCtx(r.Context()).printer
	out := make([]wishRow, len(games))
	for i, g := range games {
		out[i] = wishRow{WishlistGame: g, Since: s.localDay(r, g.Added), When: releaseText(p, g.Release, g.Quarter)}
	}
	return out
}

func releaseText(p *i18n.Printer, d fuzzy.Date, quarter int) string {
	if quarter != 0 {
		return p.T("wish.quarter."+strconv.Itoa(quarter), d.Year())
	}
	return p.Date(d)
}

// searchWishes keeps the games whose name holds the query, if there's one.
func searchWishes(games []store.WishlistGame, query string) []store.WishlistGame {
	if query == "" {
		return games
	}
	return slices.DeleteFunc(slices.Clone(games), func(g store.WishlistGame) bool { return !nameHolds(g.Name, query) })
}

// steamWishlistSave turns reading the Steam wishlist on or off, and reads
// it at once.
func (s *server) steamWishlistSave(w http.ResponseWriter, r *http.Request) {
	if s.Steam == nil {
		s.notFound(w, r)
		return
	}
	ctx, u := r.Context(), userID(r)
	on := r.PostForm.Get("wishlist") == "1"
	if err := s.store.SetSteamWishlist(ctx, u, on); err != nil {
		s.fail(w, r, err)
		return
	}
	if on {
		s.steamSyncNow(w, r)
		return
	}
	seeOther(w, r, "/settings#steam")
}

// wishTrack adds a wishlist game to the library, as steamTrack does an
// owned one.
func (s *server) wishTrack(w http.ResponseWriter, r *http.Request) {
	app, ok := pathInt(r, "app")
	then := r.PostForm.Get("then")
	if !ok || !slices.Contains([]string{afterStart, afterDone, afterBacklog}, then) {
		s.notFound(w, r)
		return
	}
	ctx, u := r.Context(), userID(r)
	g, err := s.store.SteamWish(ctx, u, app)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	backlog := then == afterBacklog
	entryID := g.EntryID
	if entryID == 0 {
		if entryID, ok = s.addSteamGame(w, r, app, g.IGDBID, g.CoverURL, store.NewEntry{Title: g.Name, ReleaseDate: g.Release, Backlog: backlog}); !ok {
			return
		}
	}
	if !backlog {
		seeOther(w, r, s.sheetURL(entryID, then, url.Values{"service": {store.ServiceSteam}, "platform": {store.SteamPlatform}}))
		return
	}
	// One that was in the library already isn't on the backlog for it.
	if err := s.store.SetBacklog(ctx, u, entryID, true); err != nil {
		s.fail(w, r, err)
		return
	}
	e, err := s.store.Entry(ctx, u, entryID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.setToast(w, toast{Msg: "toast.backlogged", Title: e.Work.Shown()})
	redirect(w, r, s.steamTabURL(r.PostForm))
}

// addSteamGame adds a Steam app to the library: the IGDB game when there
// is one, else a custom game like own that remembers the app. Not ok, it
// has answered the request.
func (s *server) addSteamGame(w http.ResponseWriter, r *http.Request, app, igdbID int64, cover string, own store.NewEntry) (entryID int64, ok bool) {
	ctx, u := r.Context(), userID(r)
	appID := strconv.FormatInt(app, 10)
	src := s.source("igdb")
	if src == nil || igdbID == 0 {
		own.Type, own.ExternalIDs = "game", map[string]any{"steam": appID}
		entryID, err := s.store.AddEntry(ctx, u, own)
		if err != nil {
			s.fail(w, r, err)
			return 0, false
		}
		e, err := s.store.Entry(ctx, u, entryID)
		if err != nil {
			s.fail(w, r, err)
			return 0, false
		}
		s.fetchCovers(ctx, store.Added{WorkID: e.Work.ID}, &provider.Work{Source: "steam", CoverURL: cover})
		return entryID, true
	}
	fctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	work, err := src.Fetch(fctx, "game", strconv.FormatInt(igdbID, 10))
	if err != nil {
		s.Log.Warn("provider fetch failed", "provider", src.ID(), "err", err)
		s.renderInbox(w, r, http.StatusBadGateway, providerProblem(err))
		return 0, false
	}
	if work.ExternalIDs["steam"] == nil {
		work.ExternalIDs["steam"] = appID
	}
	added, err := s.store.AddFromCatalog(ctx, u, store.CatalogFrom("game", src.ID(), work), own.Backlog)
	if err != nil {
		s.fail(w, r, err)
		return 0, false
	}
	if !added.Existed {
		work.CoverURL = cmp.Or(work.CoverURL, cover)
		s.fetchCovers(ctx, added, work)
	}
	return added.EntryID, true
}

// wishSkip hides a wishlist game from the inbox for good, or brings it
// back.
func (s *server) wishSkip(w http.ResponseWriter, r *http.Request) {
	app, ok := pathInt(r, "app")
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, u := r.Context(), userID(r)
	g, err := s.store.SteamWish(ctx, u, app)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	skip := r.PostForm.Get("skip") != "0"
	if err := s.store.SkipSteamWish(ctx, u, app, skip); err != nil {
		s.fail(w, r, err)
		return
	}
	if skip {
		s.setToast(w, toast{Msg: "toast.wish_skipped", Title: g.Name, Wish: app})
	}
	redirect(w, r, s.steamTabURL(r.PostForm))
}
