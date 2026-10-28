package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// searchTimeout bounds a provider call made while the user waits.
const searchTimeout = 15 * time.Second

// sourcesFor returns the configured sources that can search typ.
func (s *server) sourcesFor(typ string) []provider.Source {
	var out []provider.Source
	for _, src := range s.Sources {
		if inList(typ, src.Types()) {
			out = append(out, src)
		}
	}
	return out
}

func (s *server) source(id string) provider.Source {
	for _, src := range s.Sources {
		if src.ID() == id {
			return src
		}
	}
	return nil
}

// result is a search hit with whether the user already has it.
type result struct {
	provider.Candidate
	EntryID int64
}

// search runs the add page's provider search, if the form asks for one.
// It returns the results, or a message ID explaining why there are none.
func (s *server) search(r *http.Request, typ, query, srcID string) (src provider.Source, results []result, problem string) {
	return s.searchIn(r, s.sourcesFor(typ), typ, query, srcID)
}

// searchIn searches one of sources: srcID's, else the first.
func (s *server) searchIn(r *http.Request, sources []provider.Source, typ, query, srcID string) (src provider.Source, results []result, problem string) {
	if len(sources) == 0 || strings.TrimSpace(query) == "" {
		return nil, nil, ""
	}
	src = sources[0]
	for _, alt := range sources {
		if alt.ID() == srcID {
			src = alt
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), searchTimeout)
	defer cancel()
	cands, err := src.Search(ctx, typ, query)
	if err != nil {
		s.Log.Warn("provider search failed", "provider", src.ID(), "err", err)
		return src, nil, providerProblem(err)
	}
	for _, c := range cands {
		id, err := s.store.CatalogEntry(r.Context(), userID(r), typ, c.Source, c.ID)
		if err != nil {
			s.Log.Error("catalog lookup", "err", err)
		}
		results = append(results, result{Candidate: c, EntryID: id})
	}
	if len(results) == 0 {
		return src, nil, "add.no_results"
	}
	return src, results, ""
}

// providerProblem turns a provider error into a message ID.
func providerProblem(err error) string {
	switch {
	case errors.Is(err, provider.ErrUnavailable):
		return "provider.unavailable"
	case errors.Is(err, provider.ErrRateLimited):
		return "provider.rate_limited"
	case errors.Is(err, provider.ErrNotFound):
		return "provider.not_found"
	}
	return "provider.failed"
}

// addCatalog adds a provider work to the library, then goes where the
// add form's buttons say.
func (s *server) addCatalog(w http.ResponseWriter, r *http.Request) {
	f := r.PostForm
	typ, id, then := f.Get("type"), f.Get("id"), f.Get("then")
	src := s.source(f.Get("source"))
	if src == nil || !inList(typ, src.Types()) || id == "" {
		s.notFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), searchTimeout)
	defer cancel()
	work, err := src.Fetch(ctx, typ, id)
	if err != nil {
		s.Log.Warn("provider fetch failed", "provider", src.ID(), "err", err)
		form := url.Values{"type": {typ}, "title": {f.Get("q")}}
		s.renderPage(w, r, http.StatusBadGateway, "add", &page{Nav: "add", Title: "add.title", Form: form,
			Error: reqCtx(r.Context()).printer.T(providerProblem(err)),
			Data:  map[string]any{"Types": store.WorkTypes, "Sources": s.sourcesFor(typ)}})
		return
	}
	added, err := s.addFetched(r, src, typ, work, then == afterBacklog)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	entry := entryURL(added.EntryID)
	log := entry + "/log?status="
	if added.Season != 0 {
		// Picked by one of the show's seasons: log that one.
		log = entry + "/log?season=" + strconv.FormatInt(added.Season, 10) + "&status="
	}
	switch {
	case added.Existed:
		http.Redirect(w, r, entry, http.StatusSeeOther)
	case then == afterStart:
		http.Redirect(w, r, log+"in_progress", http.StatusSeeOther)
	case then == afterDone:
		http.Redirect(w, r, log+"done", http.StatusSeeOther)
	default:
		http.Redirect(w, r, entry, http.StatusSeeOther)
	}
}

// addFetched adds a fetched provider work to the user's library, then
// starts what a new work needs: its follow-up jobs (an anime show's
// season walk) and its cover.
func (s *server) addFetched(r *http.Request, src provider.Source, typ string, work *provider.Work, backlog bool) (store.Added, error) {
	cw := store.CatalogWork{
		Type: typ, Title: work.Title, OriginalTitle: work.OriginalTitle, ReleaseDate: work.ReleaseDate,
		Source: src.ID(), ExternalIDs: work.ExternalIDs, Metadata: work.Raw,
	}
	for _, se := range work.Seasons {
		cw.Seasons = append(cw.Seasons, store.CatalogSeason{
			Number: se.Number, Title: se.Title, ReleaseDate: se.ReleaseDate, ExternalIDs: se.ExternalIDs,
		})
	}
	added, err := s.store.AddFromCatalog(r.Context(), userID(r), cw, backlog)
	if err != nil {
		return added, err
	}
	if added.Created && s.Refresh != nil {
		if err := s.Refresh.AfterAdd(r.Context(), src.ID(), typ, added.WorkID); err != nil {
			s.Log.Error("queueing work's follow-up", "work", added.WorkID, "err", err)
		}
	}
	if !added.Existed {
		s.fetchCovers(r.Context(), added, work)
	}
	return added, nil
}

// fetchCovers downloads the work's cover while the user waits a moment
// longer; a failure queues a retry in the background.
func (s *server) fetchCovers(ctx context.Context, added store.Added, work *provider.Work) {
	if s.Covers == nil || work.CoverURL == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	name, err := s.Covers.Download(ctx, added.WorkID, work.CoverURL, work.Source)
	if err != nil {
		s.Log.Warn("cover download failed", "work", added.WorkID, "err", err)
		if s.Refresh != nil {
			// Retry in the background; ctx may be past its deadline.
			if err := s.Refresh.QueueCover(context.WithoutCancel(ctx), added.WorkID, work.CoverURL, work.Source); err != nil {
				s.Log.Error("queueing cover retry", "work", added.WorkID, "err", err)
			}
		}
		return
	}
	if err := s.store.SetCover(ctx, added.WorkID, name); err != nil {
		s.Log.Error("saving cover", "work", added.WorkID, "err", err)
	}
}
