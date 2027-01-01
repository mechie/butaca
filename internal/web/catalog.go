package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/sharelink"
	"github.com/mechie/butaca/internal/store"
)

// searchAgainURL is this page with only what its search depends on, for
// fetching it again once a slow provider has answered.
func searchAgainURL(r *http.Request) string {
	q := r.URL.Query()
	keep := url.Values{}
	for _, k := range []string{"type", "q", "src", "page"} {
		if v, ok := q[k]; ok {
			keep[k] = v
		}
	}
	if sh := sharelink.Find(q.Get("shared"), ""); sh != "" {
		keep.Set("shared", sh)
	}
	return r.URL.Path + "?" + keep.Encode()
}

// searchTimeout bounds a provider call made while the user waits.
const searchTimeout = 15 * time.Second

func (s *server) sourcesFor(typ string) []provider.Source {
	var out []provider.Source
	for _, src := range s.Sources {
		if slices.Contains(src.Types(), typ) {
			out = append(out, src)
		}
	}
	return out
}

// searchChoices is what Add's provider menu offers: every source that can
// search some type, of which only those that fit typ show. The whole list
// is there for app.js to follow the type as it's picked.
type searchChoices struct {
	Sources []sourceChoice
	First   string // the first one picked
	Others  int    // how many more are
	Several bool   // more than one fits
	Missing []missingSource
}

type sourceChoice struct {
	ID, Types     string // Types: space-separated
	Fits, Checked bool
}

// missingSource is a type whose main source isn't set up; Only: no
// other source searches it either.
type missingSource struct {
	Type, Source string
	Only         bool
}

// searchChoices ticks the picked sources that fit typ, else the first.
func (s *server) searchChoices(typ string, picked map[string]bool) searchChoices {
	var c searchChoices
	fits, firstFit := 0, -1
	for _, src := range s.Sources {
		sc := sourceChoice{ID: src.ID(), Types: strings.Join(src.Types(), " "), Fits: slices.Contains(src.Types(), typ)}
		if sc.Fits {
			fits++
			if firstFit < 0 {
				firstFit = len(c.Sources)
			}
			sc.Checked = picked[sc.ID]
		}
		c.Sources = append(c.Sources, sc)
	}
	c.Several = fits > 1
	if firstFit >= 0 && !slices.ContainsFunc(c.Sources, func(sc sourceChoice) bool { return sc.Checked }) {
		c.Sources[firstFit].Checked = true
	}
	for _, sc := range c.Sources {
		switch {
		case !sc.Checked:
		case c.First == "":
			c.First = sc.ID
		default:
			c.Others++
		}
	}
	for _, t := range store.WorkTypes {
		if main := mainSource[t]; main != "" && s.source(main) == nil {
			c.Missing = append(c.Missing, missingSource{t, main, len(s.sourcesFor(t)) == 0})
		}
	}
	return c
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
	Medal  bool // a game the user took to 100%, in their library or on Steam
}

// searched is what a search found, in which of the sources asked.
type searched struct {
	Sources []provider.Source // the ones searched
	Results []result
	// Problem is a message ID saying why there are no results; Failed
	// the sources that failed while others answered; Pending those still
	// searching when the page stopped waiting.
	Problem string
	Failed  []string
	Pending []string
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
func (s *server) search(r *http.Request, typ, query string, srcIDs []string, wait time.Duration) searched {
	r = r.WithContext(provider.WithLang(r.Context(), reqCtx(r.Context()).printer.Lang))
	f := s.searchIn(r, s.sourcesFor(typ), typ, query, srcIDs, wait)
	if len(f.Results) > 0 {
		entries, err := s.store.EntriesOfType(r.Context(), userID(r), typ)
		if err != nil {
			s.Log.Error("library lookup", "err", err)
		}
		markLikely(f.Results, entries)
	}
	return f
}

// likelySameTitle is how close titles must be for a result to look like an
// entry. It's above a subtitle match's discount: a sequel isn't the same work.
const likelySameTitle = 0.9

// markLikely points results at entries that may be the same work under
// another provider or added by hand. Providers share no IDs, so it goes by
// titles and year; a year more than one off is a remake, and another work at
// the entry's own provider is by definition not the same one. A common title
// matches many results, so an entry only marks its closest in year.
func markLikely(results []result, entries []store.Entry) {
	closest := map[int64]int{}
	for i := range results {
		res := &results[i]
		if res.EntryID != 0 {
			continue
		}
		for j := range entries {
			e := &entries[j]
			if !looksLike(res, e) {
				continue
			}
			if k, ok := closest[e.ID]; !ok || yearGap(res, e) < yearGap(&results[k], e) {
				closest[e.ID] = i
			}
		}
	}
	for j := range entries {
		if i, ok := closest[entries[j].ID]; ok && results[i].Likely == nil {
			results[i].Likely = &entries[j]
		}
	}
}

func looksLike(res *result, e *store.Entry) bool {
	if _, ok := e.Work.ExternalIDs[res.Source]; ok || yearGap(res, e) > 1 {
		return false
	}
	for _, a := range []string{res.Title, res.OriginalTitle} {
		for _, b := range []string{e.Work.Title, e.Work.OriginalTitle, e.Work.LocalTitle} {
			if match.TitleSimilarity(a, b) >= likelySameTitle {
				return true
			}
		}
	}
	return false
}

// yearGap is how many years apart they are, or 0 when one has no year.
func yearGap(res *result, e *store.Entry) int {
	a, b := res.ReleaseDate.Year(), e.Work.ReleaseDate.Year()
	if a == 0 || b == 0 {
		return 0
	}
	return abs(a - b)
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// searchIn searches those of sources whose IDs are in srcIDs, else the
// first, as a second source costs another request and mostly adds noise
// (AniList's few Western films). They're searched at once, and their results
// taken in turns, so each source's best come first whatever its count. wait
// is how long the page waits for a first answer.
func (s *server) searchIn(r *http.Request, sources []provider.Source, typ, query string, srcIDs []string, wait time.Duration) (f searched) {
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
	runs := make([]*searchRun, len(f.Sources))
	for i, src := range f.Sources {
		runs[i] = s.startSearch(r.Context(), src, typ, query)
	}
	waitForSearches(r.Context(), runs, wait)
	found := make([][]provider.Candidate, len(runs))
	for i, run := range runs {
		switch {
		case !s.finished(run):
			f.Pending = append(f.Pending, f.Sources[i].ID())
		case run.err != nil:
			f.Failed = append(f.Failed, f.Sources[i].ID())
			if f.Problem == "" {
				f.Problem = providerProblem(run.err)
			}
		default:
			found[i] = run.found
		}
	}
	cands := interleave(found)
	refs := make([]store.CatalogRef, len(cands))
	for i, c := range cands {
		refs[i] = store.CatalogRef{Source: c.Source, ID: c.ID}
	}
	entries := s.libraryEntries(r.Context(), userID(r), typ, refs)
	for i, c := range cands {
		f.Results = append(f.Results, result{Candidate: c, EntryID: entries[i], Thumb: s.thumbURL(c.Source, c.CoverURL),
			Page: resultPage(c.Source, typ, c.ID, c.URL)})
	}
	switch {
	case len(f.Results) > 0, len(f.Pending) > 0:
		f.Problem = ""
	case f.Problem == "":
		f.Problem = "add.no_results"
	}
	if f.Problem != "" || len(f.Sources) == 1 {
		f.Failed = nil // the problem says it
	}
	return f
}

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
	if src == nil || !slices.Contains(src.Types(), typ) || id == "" {
		s.notFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), searchTimeout)
	defer cancel()
	var added addedWork
	work, err := src.Fetch(ctx, typ, id)
	if err == nil {
		added, err = s.addFetched(r, src, typ, work, then == afterBacklog, nil)
		if err != nil && !errors.Is(err, store.ErrIncomplete) {
			s.fail(w, r, err)
			return
		}
	}
	if err != nil {
		s.Log.Warn("provider fetch failed", "provider", src.ID(), "err", err)
		form := url.Values{"type": {typ}, "title": {f.Get("q")}}
		s.renderPage(w, r, http.StatusBadGateway, "add", &page{Nav: "add", Title: "add.title", Form: form,
			Error: reqCtx(r.Context()).printer.T(providerProblem(err)),
			Data:  &addData{Types: store.WorkTypes, Sources: s.sourcesFor(typ), Choices: s.searchChoices(typ, nil), Genres: customGenres(r, nil)}})
		return
	}
	s.afterAdd(w, r, added, then)
}

// afterAdd goes where an add form's button says: logging it started or
// finished, or to the entry. A work already in the library says so.
func (s *server) afterAdd(w http.ResponseWriter, r *http.Request, added addedWork, then string) {
	if added.Existed {
		ctx, u := r.Context(), userID(r)
		e, err := s.store.Entry(ctx, u, added.EntryID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		t := toast{Msg: "toast.already_have", Title: e.Work.Shown(), Waits: then == afterDone}
		if added.Backlog != "" {
			t.Summary = reqCtx(ctx).printer.T(added.Backlog)
		}
		s.setToast(w, t)
	}
	if then != afterStart && then != afterDone {
		seeOther(w, r, s.entryURL(added.EntryID))
		return
	}
	q := url.Values{}
	if added.Existed && then == afterDone {
		q.Set("have", "1") // the sheet says so itself, over the page
	}
	if added.Season != 0 {
		// Picked by one of the show's seasons: log that one.
		q.Set("season", s.IDs.Encode(added.Season))
	}
	seeOther(w, r, s.sheetURL(added.EntryID, then, q))
}

// addedWork is what addFetched did.
type addedWork struct {
	store.Added
	Backlog string // what it did with the backlog for a work in the library already, a message ID; "": nothing asked
}

// addFetched adds a fetched provider work to the user's library, and to
// the backlog if asked (one in the library already too), with the
// follow-up jobs a new work needs (an anime show's season walk) and what
// also saves for its entry (nil: nothing), then fetches its cover.
func (s *server) addFetched(r *http.Request, src provider.Source, typ string, work *provider.Work, backlog bool, also func(ctx context.Context, entryID int64) error) (addedWork, error) {
	u := userID(r)
	var added addedWork
	err := s.shared.Together(r.Context(), func(ctx context.Context) error {
		var err error
		if added.Added, err = s.store.AddFromCatalog(ctx, u, store.CatalogFrom(typ, src.ID(), work), backlog); err != nil {
			return err
		}
		if added.Created && s.Refresh != nil {
			if err := s.Refresh.AfterAdd(ctx, src.ID(), typ, added.WorkID); err != nil {
				return err
			}
		}
		if !added.Existed && typ == "game" {
			if err := s.queueAchievements(ctx, u, added.EntryID); err != nil {
				return err
			}
		}
		if added.Existed && backlog {
			e, err := s.store.Entry(ctx, u, added.EntryID)
			if err != nil {
				return err
			}
			added.Backlog = "toast.already_backlogged"
			if !e.InBacklog {
				if err := s.store.SetBacklog(ctx, u, e.ID, true); err != nil {
					return err
				}
				added.Backlog = "toast.now_backlogged"
			}
		}
		if also == nil {
			return nil
		}
		return also(ctx, added.EntryID)
	})
	if err != nil {
		return added, err
	}
	if !added.Existed {
		s.fetchCovers(r.Context(), added.Added, work)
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
	// Downloaded: kept even if decoding it outlasted ctx.
	old, err := s.shared.SetCover(context.WithoutCancel(ctx), added.WorkID, name)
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
