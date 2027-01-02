package web

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/sharelink"
	"github.com/mechie/butaca/internal/store"
)

// Fix match: an entry on the wrong provider work (a duplicate record, a
// namesake) is moved onto the right one, picked from a search or named
// by a pasted link. Only this user's entry moves (store.RematchEntry).
// A work entered by hand becomes the work picked, as a match from the
// review queue does. A show whose seasons the numbers don't place asks
// which is which first (rematchSeasons), and one the user also has as
// picked merges on a page of its own (entry_merge.go).

func (s *server) rematchForm(w http.ResponseWriter, r *http.Request) {
	s.renderRematch(w, r, http.StatusOK, "")
}

func (s *server) renderRematch(w http.ResponseWriter, r *http.Request, code int, problem string) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	e, err := s.store.Entry(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	sources := s.rematchSources(e.Work)
	if !s.canRematch(e.Work) {
		s.notFound(w, r)
		return
	}
	typ := e.Work.Type
	q := r.URL.Query()
	feed, err := s.store.EntryFeedURL(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The title, but for what never goes to a provider (decision
	// "AntennaPod import"); "" if that's all of it.
	title := match.SearchTitle(store.Match{Title: e.Work.Title, Hints: store.ImportHints{FeedURL: feed}})
	query, picked, wait := strings.TrimSpace(q.Get("q")), q["src"], searchFirstWait
	if !q.Has("q") && len(sources) > 0 && code != http.StatusBadGateway {
		// Just opened: the title is searched, where the match came from.
		// Not when fetching the pick failed: a provider that's down isn't
		// asked again at once.
		query, wait = title, searchOpenWait
		if len(picked) == 0 {
			picked = []string{s.matchedSource(e.Work, sources)}
		}
	}
	data := rematchData{Entry: e, Query: query, Problem: problem, Link: r.PostForm.Get("link")}
	if l, ok := sourceFor(e.Work); ok {
		data.Source = &l
	}
	if query == "" {
		data.Query = title
	}
	data.Sources = sources
	if query != "" && len(sources) > 0 {
		res := s.search(r, typ, query, picked, wait)
		for i := range res.Results {
			c := &res.Results[i]
			if c.EntryID == e.ID {
				c.EntryID = 0
				data.Current = c.Source + ":" + c.ID
			}
		}
		data.Results, data.Failed, data.Picked = res.Results, res.Failed, res.picked()
		data.Pending, data.Again, data.SearchProblem = res.Pending, searchAgainURL(r), res.Problem
		if r.Method == http.MethodPost {
			// The page would look for them at its address, which can be
			// another search's.
			data.Pending = nil
		}
	} else if len(sources) > 0 {
		data.Picked = map[string]bool{s.matchedSource(e.Work, sources): true}
	}
	s.render(w, r, code, "rematch", "", "rematch.title", data)
}

// canRematch says whether Fix match can move an entry on work: a
// provider work, or one entered by hand that a source can look up.
func (s *server) canRematch(w store.Work) bool {
	return w.ParentID == 0 && (!w.IsCustom || len(s.rematchSources(w)) > 0)
}

// rematchSources are the sources Fix match can pick work's match from:
// its type's, but AniList for a show entered by hand, whose seasons are
// mapped onto AniList's in the review queue (match.AnimeShow).
func (s *server) rematchSources(w store.Work) []provider.Source {
	sources := s.sourcesFor(w.Type)
	if w.IsCustom {
		sources = slices.DeleteFunc(sources, func(src provider.Source) bool { return match.AnimeShow(w.Type, src.ID()) })
	}
	return sources
}

// rematchData is the page that matches an entry to another work: by a
// search of its type's Sources, or by a link. Problem is why the last
// pick failed; Current the result the entry is matched to now.
type rematchData struct {
	Entry                store.Entry
	Source               *sourceLink
	Sources              []provider.Source
	Picked               map[string]bool
	Query, Problem, Link string
	Results              []result
	Current              string
	SearchProblem, Again string
	Failed, Pending      []string
}

// matchedSource is the source the work came from, if it can be searched,
// else the type's first: the one a fresh search starts on.
func (s *server) matchedSource(w store.Work, sources []provider.Source) string {
	for _, src := range sources {
		if _, ok := w.ExternalIDs[src.ID()]; ok {
			return src.ID()
		}
	}
	return sources[0].ID()
}

// rematch moves the entry onto the provider work picked (source and work)
// or named by a pasted link.
func (s *server) rematch(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, u := r.Context(), userID(r)
	e, err := s.store.Entry(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !s.canRematch(e.Work) {
		s.notFound(w, r)
		return
	}
	typ := e.Work.Type
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	f := r.PostForm
	sources := s.rematchSources(e.Work)
	src, workID := s.source(f.Get("source")), f.Get("work")
	if link := strings.TrimSpace(f.Get("link")); link != "" {
		var linkType string
		src, linkType, workID = s.resolveLink(ctx, sharelink.Parse(sharelink.Find(link, "")))
		if src == nil || linkType != typ || !slices.Contains(sources, src) {
			s.renderRematch(w, r, http.StatusUnprocessableEntity, "rematch.link_unknown")
			return
		}
	}
	if workID == "" || !slices.Contains(sources, src) { // an unknown source is nil, which isn't one
		s.notFound(w, r)
		return
	}
	if cur, ok := e.Work.ExternalIDs[src.ID()]; ok && fmt.Sprint(cur) == workID && s.refreshSource(e.Work) == src {
		// The same work again: what's wanted is its latest data.
		s.refresh(w, r, e, src)
		return
	}
	work, err := src.Fetch(ctx, typ, workID)
	if err != nil {
		s.Log.Warn("rematch: provider fetch failed", "provider", src.ID(), "err", err)
		s.renderRematch(w, r, http.StatusBadGateway, providerProblem(err))
		return
	}
	before, err := s.store.LastChange(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var res store.Rematched
	var show store.ShowMatch
	to := store.CatalogFrom(typ, src.ID(), work)
	err = s.shared.Together(ctx, func(ctx context.Context) error {
		var err error
		if typ == "show" {
			if show, err = s.store.MatchShow(ctx, u, id, to); err != nil {
				return err
			}
		}
		if !show.Asks() {
			if res, err = s.store.RematchEntry(ctx, u, id, to); err != nil {
				return err
			}
		}
		if s.Refresh == nil || !res.Created && !show.Created {
			return nil
		}
		return s.Refresh.AfterAdd(ctx, src.ID(), typ, cmp.Or(res.WorkID, show.WorkID))
	})
	switch {
	case errors.Is(err, store.ErrIncomplete):
		s.renderRematch(w, r, http.StatusBadGateway, providerProblem(err))
		return
	case err != nil:
		s.fail(w, r, err)
		return
	}
	if show.Asks() {
		if show.NeedsCover {
			s.fetchCovers(ctx, store.Added{WorkID: show.WorkID}, work)
		}
		if show.Into != 0 {
			seeOther(w, r, s.matchMergeURL(show.Into, id))
			return
		}
		seeOther(w, r, s.matchSeasonsURL(id, src.ID(), workID))
		return
	}
	if res.DroppedCover != "" && s.Covers != nil {
		if err := s.Covers.Remove(res.DroppedCover); err != nil {
			s.Log.Error("removing the custom work's cover", "work", res.WorkID, "err", err)
		}
	}
	if res.NeedsCover {
		s.fetchCovers(ctx, store.Added{WorkID: res.WorkID}, work)
	}
	if res.Merged {
		e, err := s.store.Entry(ctx, u, res.EntryID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		pr := reqCtx(ctx).printer
		var said []string
		if res.Moved > 0 {
			moved := "toast.passes_moved"
			if e.Work.Type == "board_game" {
				moved = "toast.plays_moved"
			}
			said = append(said, pr.N(moved, res.Moved))
		}
		if res.KeptScore != 0 {
			said = append(said, pr.T("toast.score_kept", res.KeptScore, res.DroppedScore))
		}
		s.setToast(w, toast{Msg: "toast.merged_entry", Title: e.Work.Shown(), Summary: strings.Join(said, " · ")})
	}
	if !res.Same && !res.Merged {
		if !s.rematchedToast(w, r, e, work.Title, before) {
			return
		}
	}
	seeOther(w, r, s.entryURL(res.EntryID))
}

// rematchedToast says that e, whose last change was before, is matched to
// title now, and answers the request if that fails.
func (s *server) rematchedToast(w http.ResponseWriter, r *http.Request, e store.Entry, title string, before int64) bool {
	after, err := s.store.LastChange(r.Context(), userID(r), e.ID)
	if err != nil {
		s.fail(w, r, err)
		return false
	}
	t := toast{Msg: "toast.rematched", Title: title}
	// A work entered by hand is gone into the one picked: the entry
	// can't go back to it.
	if after > before && !e.Work.IsCustom {
		t.Entry, t.From, t.To = e.ID, before+1, after
	}
	s.setToast(w, t)
	return true
}
