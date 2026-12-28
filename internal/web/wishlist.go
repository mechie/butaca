package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/titles"
)

// inboxWishlist is the games tab with the wishlist games that are out.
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
	search := titles.NewSearch(query)
	return slices.DeleteFunc(slices.Clone(games), func(g store.WishlistGame) bool { return !search.In(g.Name) })
}

// storeWishlistSave is steamWishlistSave for an account at another store.
func (s *server) storeWishlistSave(w http.ResponseWriter, r *http.Request) {
	service := r.PathValue("service")
	if s.Stores == nil || !s.Stores.CanWish(service) {
		s.notFound(w, r)
		return
	}
	if err := s.Stores.SetWishlist(r.Context(), userID(r), service, r.PostForm.Get("wishlist") == "1"); err != nil {
		s.fail(w, r, err)
		return
	}
	seeOther(w, r, storeURL(service))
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
	err := s.shared.Together(ctx, func(ctx context.Context) error {
		if err := s.store.SetSteamWishlist(ctx, u, on); err != nil || !on {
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

// wishTrack adds a wishlist game to the library, as gameTrack does an
// owned one.
func (s *server) wishTrack(w http.ResponseWriter, r *http.Request) {
	id, app, ok := s.gameIDs(r)
	then := r.PostForm.Get("then")
	if !ok || !slices.Contains([]string{afterStart, afterDone, afterBacklog}, then) {
		s.notFound(w, r)
		return
	}
	ctx, u := r.Context(), userID(r)
	g, err := s.store.Wish(ctx, u, id, app)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	entryID, ok := s.addGame(w, r, g.EntryID, func(ctx context.Context) (int64, error) {
		g, err := s.store.Wish(ctx, u, id, app)
		return g.EntryID, err
	}, g.IGDBID, g.CoverURL, store.NewEntry{Title: g.Name, ReleaseDate: g.Release, Backlog: then == afterBacklog, ExternalIDs: g.ExternalIDs})
	if !ok {
		return
	}
	switch then {
	case afterBacklog:
		s.gameBacklogged(w, r, entryID)
	case afterStart:
		// Probably on the store that has it wished for. Finished already,
		// it was played somewhere else, or it would be among the games
		// owned there.
		q := url.Values{"service": {g.Service}}
		if g.Service == store.ServiceSteam {
			q.Set("platform", store.SteamPlatform)
		}
		seeOther(w, r, s.sheetURL(entryID, then, q))
	default:
		s.inboxDone(w, r, entryID, g.EntryID == 0, url.Values{}, s.gamesTabURL(r.PostForm))
	}
}

// wishSkip hides a wishlist game from the inbox for good, or brings it
// back.
func (s *server) wishSkip(w http.ResponseWriter, r *http.Request) {
	id, app, ok := s.gameIDs(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, u := r.Context(), userID(r)
	g, err := s.store.Wish(ctx, u, id, app)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	skip := r.PostForm.Get("skip") != "0"
	if err := s.store.SkipWish(ctx, u, id, app, skip); err != nil {
		s.fail(w, r, err)
		return
	}
	if skip {
		s.setToast(w, toast{Msg: "toast.wish_skipped", Title: g.Name, Wish: wishRef{ID: id, AppID: app}})
	}
	redirect(w, r, s.gamesTabURL(r.PostForm))
}
