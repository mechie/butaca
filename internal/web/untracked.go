package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// gameRow is an untracked game in the inbox, on Steam or any other store.
type gameRow struct {
	store.UntrackedGame
	Played fuzzy.Date // last played, in the user's zone
}

// gameIDs reads which game a path names: by its Steam app, or by one of
// its other copies.
func (s *server) gameIDs(r *http.Request) (id, app int64, ok bool) {
	if r.PathValue("app") != "" {
		app, ok = pathInt(r, "app")
		return 0, app, ok
	}
	id, ok = s.pathID(r, "id")
	return id, 0, ok
}

// gameTrack adds a game owned on a store to the library: the IGDB game
// when there is one, else a custom game that remembers the stores'.
// Starting or finishing it goes on to its sheet with the store and hours
// filled in, and a finish on the day last played, which comes back here;
// the backlog keeps the user in the inbox.
func (s *server) gameTrack(w http.ResponseWriter, r *http.Request) {
	id, app, ok := s.gameIDs(r)
	then := r.PostForm.Get("then")
	if !ok || !slices.Contains([]string{afterStart, afterDone, afterBacklog}, then) {
		s.notFound(w, r)
		return
	}
	ctx, u := r.Context(), userID(r)
	g, err := s.store.UntrackedGame(ctx, u, id, app)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	entryID, ok := s.addGame(w, r, g.EntryID, func(ctx context.Context) (int64, error) {
		g, err := s.store.UntrackedGame(ctx, u, id, app)
		return g.EntryID, err
	}, g.IGDBID, g.CoverURL, store.NewEntry{Title: g.Name, Backlog: then == afterBacklog, ExternalIDs: g.ExternalIDs()})
	if !ok {
		return
	}
	if then == afterBacklog {
		s.gameBacklogged(w, r, entryID)
		return
	}
	q := s.playedOn(r, g, entryID, then == afterDone)
	if then == afterDone && r.PostForm.Get("show") != "" { // else from the game's own page
		s.inboxDone(w, r, entryID, g.EntryID == 0, q, s.gamesTabURL(r.PostForm))
		return
	}
	seeOther(w, r, s.sheetURL(entryID, then, q))
}

// playedOn is what that sheet is filled in with for a game just
// tracked.
func (s *server) playedOn(r *http.Request, g store.UntrackedGame, entryID int64, done bool) url.Values {
	q, play := url.Values{}, g.Play()
	if play.Service == "" {
		return q
	}
	q.Set("service", play.Service)
	if play.Service == store.ServiceSteam {
		q.Set("platform", store.SteamPlatform)
		// All of the entry's apps.
		if h, err := s.store.SteamHours(r.Context(), userID(r), entryID); err == nil {
			play.Hours = h
		}
		if g.Progress.Unlocked > 0 {
			q.Set("steam", strconv.FormatInt(g.AppID, 10))
		}
	}
	if play.Hours > 0 {
		q.Set("hours", strconv.FormatFloat(play.Hours, 'f', -1, 64))
	}
	if d := s.localDay(r, play.LastPlayed); done && d != "" {
		q.Set("date", string(d))
	}
	return q
}

// gameBacklogged ends a tap on Backlog.
func (s *server) gameBacklogged(w http.ResponseWriter, r *http.Request, entryID int64) {
	e, err := s.store.Entry(r.Context(), userID(r), entryID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.setToast(w, toast{Msg: "toast.backlogged", Title: e.Work.Shown()})
	redirect(w, r, s.gamesTabURL(r.PostForm))
}

// addGame adds a game owned or wished for to the library: the IGDB game
// when there is one, else a custom game like own, whose IDs are the
// stores', and IGDB's if it's known but can't be asked. Its achievements
// are read too. A game in the library already, as entry, only goes on the
// backlog, if own does; so does one that got there since entry was read,
// as tracked says (0: it isn't there). Not ok, it has answered the request.
func (s *server) addGame(w http.ResponseWriter, r *http.Request, entry int64, tracked func(context.Context) (int64, error),
	igdbID int64, cover string, own store.NewEntry) (entryID int64, ok bool) {
	ctx, u := r.Context(), userID(r)
	backlog := func(ctx context.Context, entry int64) error {
		if !own.Backlog {
			return nil
		}
		return s.store.SetBacklog(ctx, u, entry, true)
	}
	if entry != 0 {
		if err := backlog(ctx, entry); err != nil {
			s.fail(w, r, err)
			return 0, false
		}
		return entry, true
	}
	src := s.source("igdb")
	var work *provider.Work // IGDB's
	if src != nil && igdbID != 0 {
		fctx, cancel := context.WithTimeout(ctx, searchTimeout)
		defer cancel()
		var err error
		if work, err = src.Fetch(fctx, "game", strconv.FormatInt(igdbID, 10)); err != nil {
			s.Log.Warn("provider fetch failed", "provider", src.ID(), "err", err)
			s.renderInbox(w, r, http.StatusBadGateway, providerProblem(err))
			return 0, false
		}
		if app := own.ExternalIDs[store.ServiceSteam]; app != nil && work.ExternalIDs[store.ServiceSteam] == nil {
			work.ExternalIDs[store.ServiceSteam] = app
		}
	}
	var added store.Added
	err := s.shared.Together(ctx, func(ctx context.Context) error {
		// Two taps at once both found it untracked.
		id, err := tracked(ctx)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if id != 0 {
			added = store.Added{EntryID: id, Existed: true}
			return backlog(ctx, id)
		}
		if work != nil {
			added, err = s.store.AddFromCatalog(ctx, u, store.CatalogFrom("game", src.ID(), work), own.Backlog)
		} else {
			added, err = s.addOwnGame(ctx, u, igdbID, own)
		}
		if err != nil {
			return err
		}
		if added.Existed {
			if err := backlog(ctx, added.EntryID); err != nil {
				return err
			}
		}
		return s.queueAchievements(ctx, u, added.EntryID)
	})
	if err != nil {
		s.fail(w, r, err)
		return 0, false
	}
	if !added.Existed {
		if work == nil {
			work = &provider.Work{Candidate: provider.Candidate{Source: "steam"}}
		}
		work.CoverURL = cmp.Or(work.CoverURL, cover)
		s.fetchCovers(ctx, added, work)
	}
	return added.EntryID, true
}

// addOwnGame adds a custom game like own.
func (s *server) addOwnGame(ctx context.Context, userID, igdbID int64, own store.NewEntry) (store.Added, error) {
	own.Type = "game"
	if igdbID != 0 {
		own.ExternalIDs["igdb"] = igdbID
	}
	id, err := s.store.AddEntry(ctx, userID, own)
	if err != nil {
		return store.Added{}, err
	}
	e, err := s.store.Entry(ctx, userID, id)
	return store.Added{EntryID: id, WorkID: e.Work.ID}, err
}

// gameIgnore hides a game from the inbox for good, or brings it back, on
// every store it's owned on.
func (s *server) gameIgnore(w http.ResponseWriter, r *http.Request) {
	id, app, ok := s.gameIDs(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.store.SetUntrackedIgnored(r.Context(), userID(r), id, app, r.PostForm.Get("ignore") != "0"); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, s.gamesTabURL(r.PostForm))
}

// gamesTabURL is the inbox tab a game's form was sent from, as long and
// searched as it was.
func (s *server) gamesTabURL(form url.Values) string {
	q := url.Values{}
	if f := inboxFilter(form.Get("show")); f != inboxAll {
		q.Set("show", f)
	}
	if v := storeParam(form); v != "" {
		q.Set("store", v)
	}
	return s.growURL("/inbox", q, form)
}

// storeParam is the store whose games alone show; "" for all.
func storeParam(form url.Values) string {
	if v := form.Get("store"); slices.Contains(store.Services, v) {
		return v
	}
	return ""
}
