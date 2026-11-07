package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/match"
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

// result is a search hit with whether the user already has it, its
// picture's link (thumbs.go) and its page at the source.
type result struct {
	provider.Candidate
	EntryID int64
	Thumb   string
	Page    string
	// Likely is an entry that may be this same work from elsewhere.
	Likely *store.Entry
}

// searched is what a search found, in which of the sources asked.
type searched struct {
	Sources []provider.Source // the ones searched
	Results []result
	// Problem is a message ID saying why there are no results; Failed
	// the sources that failed while others answered.
	Problem string
	Failed  []string
}

// picked is whether the source with id was searched, for its checkbox.
func (f searched) picked() map[string]bool {
	m := map[string]bool{}
	for _, src := range f.Sources {
		m[src.ID()] = true
	}
	return m
}

// search runs the add page's provider search, if the form asks for one.
// It asks in the viewer's language: the results are only read. (The
// review page's searches stay in English: the matcher scores them
// against the import's titles.)
func (s *server) search(r *http.Request, typ, query string, srcIDs []string) searched {
	r = r.WithContext(provider.WithLang(r.Context(), reqCtx(r.Context()).printer.Lang))
	f := s.searchIn(r, s.sourcesFor(typ), typ, query, srcIDs)
	if len(f.Results) > 0 {
		entries, err := s.store.EntriesOfType(r.Context(), userID(r), typ)
		if err != nil {
			s.Log.Error("library lookup", "err", err)
		}
		for i := range f.Results {
			f.Results[i].Likely = likelyEntry(f.Results[i], entries)
		}
	}
	return f
}

// likelySameTitle is how close titles must be for a result to look like an
// entry. It's above a subtitle match's discount: a sequel isn't the same work.
const likelySameTitle = 0.9

// likelyEntry finds an entry that may be this result under another
// provider or added by hand. Providers share no IDs, so it goes by titles
// and year; a year more than one off is a remake. Another work at the same
// provider is by definition not the same one.
func likelyEntry(res result, entries []store.Entry) *store.Entry {
	if res.EntryID != 0 {
		return nil
	}
	year := res.ReleaseDate.Year()
	for i := range entries {
		w := &entries[i].Work
		if _, ok := w.ExternalIDs[res.Source]; ok {
			continue
		}
		if other := w.ReleaseDate.Year(); year != 0 && other != 0 && abs(year-other) > 1 {
			continue
		}
		for _, a := range []string{res.Title, res.OriginalTitle} {
			for _, b := range []string{w.Title, w.OriginalTitle, w.LocalTitle} {
				if match.TitleSimilarity(a, b) >= likelySameTitle {
					return &entries[i]
				}
			}
		}
	}
	return nil
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// searchIn searches those of sources whose IDs are in srcIDs, else the
// first: by default the one that covers the type best, as a second
// source costs another request and mostly adds noise (AniList's few
// Western films). They're searched at once, and their results taken in
// turns, so each source's best come first whatever its count.
func (s *server) searchIn(r *http.Request, sources []provider.Source, typ, query string, srcIDs []string) (f searched) {
	if len(sources) == 0 || strings.TrimSpace(query) == "" {
		return f
	}
	for _, src := range sources {
		if slices.Contains(srcIDs, src.ID()) {
			f.Sources = append(f.Sources, src)
		}
	}
	if len(f.Sources) == 0 {
		f.Sources = sources[:1]
	}
	ctx, cancel := context.WithTimeout(r.Context(), searchTimeout)
	defer cancel()
	found := make([][]provider.Candidate, len(f.Sources))
	errs := make([]error, len(f.Sources))
	var wg sync.WaitGroup
	for i, src := range f.Sources {
		wg.Go(func() {
			// net/http only recovers panics on the request's own goroutine.
			defer func() {
				if p := recover(); p != nil {
					errs[i] = fmt.Errorf("panic: %v\n%s", p, debug.Stack())
				}
			}()
			found[i], errs[i] = src.Search(ctx, typ, query)
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			s.Log.Warn("provider search failed", "provider", f.Sources[i].ID(), "err", err)
			found[i], f.Failed = nil, append(f.Failed, f.Sources[i].ID())
			if f.Problem == "" {
				f.Problem = providerProblem(err)
			}
		}
	}
	for _, c := range interleave(found) {
		id, err := s.store.CatalogEntry(r.Context(), userID(r), typ, c.Source, c.ID)
		if err != nil {
			s.Log.Error("catalog lookup", "err", err)
		}
		f.Results = append(f.Results, result{Candidate: c, EntryID: id, Thumb: s.thumbURL(c.Source, c.CoverURL),
			Page: resultPage(c.Source, typ, c.ID, c.URL)})
	}
	switch {
	case len(f.Results) > 0:
		f.Problem = ""
	case f.Problem == "":
		f.Problem = "add.no_results"
	}
	if len(f.Results) == 0 || len(f.Sources) == 1 {
		f.Failed = nil // the problem says it
	}
	return f
}

// interleave takes one from each list in turn until all are used.
func interleave[T any](lists [][]T) []T {
	var out []T
	for i := 0; ; i++ {
		took := false
		for _, l := range lists {
			if i < len(l) {
				out, took = append(out, l[i]), true
			}
		}
		if !took {
			return out
		}
	}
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
	entry := s.entryURL(added.EntryID)
	log := entry + "/log?status="
	if added.Season != 0 {
		// Picked by one of the show's seasons: log that one.
		log = entry + "/log?season=" + s.IDs.Encode(added.Season) + "&status="
	}
	switch {
	case added.Existed:
		seeOther(w, r, entry)
	case then == afterStart:
		seeOther(w, r, log+"in_progress")
	case then == afterDone:
		seeOther(w, r, log+"done")
	default:
		seeOther(w, r, entry)
	}
}

// addFetched adds a fetched provider work to the user's library, then
// starts what a new work needs: its follow-up jobs (an anime show's
// season walk) and its cover.
func (s *server) addFetched(r *http.Request, src provider.Source, typ string, work *provider.Work, backlog bool) (store.Added, error) {
	added, err := s.store.AddFromCatalog(r.Context(), userID(r), store.CatalogFrom(typ, src.ID(), work), backlog)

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
// longer; a failure queues a retry in the background, unless the file
// isn't a usable image.
func (s *server) fetchCovers(ctx context.Context, added store.Added, work *provider.Work) {
	if s.Covers == nil || work.CoverURL == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	name, err := s.Covers.Download(ctx, work.CoverURL, work.Source)
	if err != nil {
		s.Log.Warn("cover download failed", "work", added.WorkID, "err", err)
		if s.Refresh != nil && !errors.Is(err, covers.ErrImage) {
			// Retry in the background; ctx may be past its deadline.
			if err := s.Refresh.QueueCover(context.WithoutCancel(ctx), added.WorkID, work.CoverURL, work.Source); err != nil {
				s.Log.Error("queueing cover retry", "work", added.WorkID, "err", err)
			}
		}
		return
	}
	old, err := s.store.SetCover(ctx, added.WorkID, name)
	if err != nil {
		s.Log.Error("saving cover", "work", added.WorkID, "err", err)
		old = name // nothing points at the new file
	}
	if old != "" {
		if err := s.Covers.Remove(old); err != nil {
			s.Log.Error("removing cover", "work", added.WorkID, "err", err)
		}
	}
}
