package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// Refresh: an entry's work is fetched again from its source, past the
// response cache, while the user waits. What the source sends with
// content replaces what the work had; nothing it leaves out or sends
// empty is lost (store.RefreshWork), and a cover replaces the old one
// only once it has downloaded.

// refreshAgain is how soon after a fetch another refresh takes the
// response the provider just gave rather than asking again.
const refreshAgain = 10 * time.Minute

// refreshSource is the configured source an entry's work came from: the
// one its menu offers to refresh from. nil for custom works, seasons and
// works whose source isn't configured.
func (s *server) refreshSource(w store.Work) provider.Source {
	if w.IsCustom || w.ParentID != 0 {
		return nil
	}
	for _, src := range s.sourcesFor(w.Type) {
		if _, ok := w.ExternalIDs[src.ID()]; !ok {
			continue
		}
		if walked(src, w) && (s.Refresh == nil || s.Refresh.AniList == nil) {
			return nil
		}
		return src
	}
	return nil
}

// walked says the work is an anime show built from its AniList chain: it
// is refreshed by walking the chain again, not by fetching one entry.
func walked(src provider.Source, w store.Work) bool {
	return src.ID() == "anilist" && w.Type == "show"
}

// shownWork is what a refresh can change that the entry's page shows.
type shownWork struct {
	Title, OriginalTitle, Release, Local, Description string
	Seasons                                           int
}

func (s *server) shownWork(r *http.Request, e store.Entry) (shownWork, error) {
	d, err := s.describe(r, e)
	return shownWork{e.Work.Title, e.Work.OriginalTitle, string(e.Work.ReleaseDate), e.Work.LocalTitle, d, len(e.Seasons)}, err
}

func (s *server) refreshEntry(w http.ResponseWriter, r *http.Request) {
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
	src := s.refreshSource(e.Work)
	if src == nil {
		s.notFound(w, r)
		return
	}
	s.refresh(w, r, e, src)
}

// refresh fetches the entry's work again from src, then goes back to the
// entry with a toast that says how it went.
func (s *server) refresh(w http.ResponseWriter, r *http.Request, e store.Entry, src provider.Source) {
	ctx, u, id := r.Context(), userID(r), e.ID
	if walked(src, e.Work) {
		if err := s.Refresh.Rewalk(ctx, e.Work.ID); err != nil {
			s.fail(w, r, err)
			return
		}
		seeOther(w, r, s.entryURL(id))
		return
	}
	name := i18n.For("en").T("provider." + src.ID())
	before, err := s.shownWork(r, e)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	fetched, err := s.store.EntryFetched(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	fctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	if fetched.IsZero() || s.now().Sub(fetched) > refreshAgain {
		fctx = provider.Fresh(fctx)
	}
	work, err := src.Fetch(fctx, e.Work.Type, fmt.Sprint(e.Work.ExternalIDs[src.ID()]))
	if err != nil {
		s.Log.Warn("refresh: provider fetch failed", "provider", src.ID(), "work", e.Work.ID, "err", err)
		msg := "toast.refresh_failed"
		if errors.Is(err, provider.ErrNotFound) {
			msg = "toast.refresh_gone"
		}
		s.setToast(w, toast{Msg: msg, Title: name})
		seeOther(w, r, s.entryURL(id))
		return
	}
	err = s.shared.Together(ctx, func(ctx context.Context) error {
		if err := s.shared.RefreshWork(ctx, e.Work.ID, store.CatalogFrom(e.Work.Type, src.ID(), work)); err != nil {
			return err
		}
		if src.ID() == "tmdb" && e.Work.Type == "show" && s.Refresh != nil {
			return s.Refresh.QueueEpisodes(ctx, e.Work.ID)
		}
		return nil
	})
	if errors.Is(err, store.ErrIncomplete) {
		s.Log.Warn("refresh: provider sent no title", "provider", src.ID(), "work", e.Work.ID)
		s.setToast(w, toast{Msg: "toast.refresh_failed", Title: name})
		seeOther(w, r, s.entryURL(id))
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	coverChanged := s.replaceCover(ctx, e.Work.ID, e.Work.CoverPath, work)
	if e, err = s.store.Entry(ctx, u, id); err != nil {
		s.fail(w, r, err)
		return
	}
	after, err := s.shownWork(r, e)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	msg := "toast.refresh_same"
	if coverChanged || after != before {
		msg = "toast.refreshed"
	}
	s.setToast(w, toast{Msg: msg, Title: name})
	seeOther(w, r, s.entryURL(id))
}

// replaceCover downloads the cover a refresh found and puts it in place of
// old, unless it's the same image or doesn't download: then old stays.
// It reports whether the cover changed.
func (s *server) replaceCover(ctx context.Context, workID int64, old string, work *provider.Work) bool {
	if s.Covers == nil || work.CoverURL == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	name, err := s.Covers.Download(ctx, work.CoverURL, work.Source)
	if err != nil {
		s.Log.Warn("refresh: cover download failed", "work", workID, "err", err)
		return false
	}
	if old != "" && s.Covers.Same(old, name) {
		s.removeCover(workID, name)
		return false
	}
	// Downloaded: kept even if decoding it outlasted ctx.
	prev, err := s.shared.SetCover(context.WithoutCancel(ctx), workID, name)
	if err != nil {
		s.Log.Error("saving cover", "work", workID, "err", err)
		s.removeCover(workID, name)
		return false
	}
	if prev != "" {
		s.removeCover(workID, prev)
	}
	return true
}

func (s *server) removeCover(workID int64, name string) {
	if err := s.Covers.Remove(name); err != nil {
		s.Log.Error("removing cover", "work", workID, "err", err)
	}
}
