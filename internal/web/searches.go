package web

import (
	"context"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/mechie/butaca/internal/provider"
)

const (
	// searchFirstWait is how long a page waits for a first provider, and
	// searchGrace for the others after that one answers. A slow provider
	// (ComicVine allows a request every 20s) then finishes on its own, and
	// the page says so rather than holding up what's already there.
	searchFirstWait = 5 * time.Second
	searchGrace     = 3 * time.Second
	// searchOpenWait is searchFirstWait for a page that searches as it opens:
	// a link shows nothing while its page is on the way.
	searchOpenWait = time.Second
	// searchLimit bounds a search no page is waiting for any more.
	searchLimit = time.Minute
	// searchKept is how long the outcome of a search a page gave up on stays
	// available to fetching that page again. Errors aren't in the provider's
	// cache, and retrying each time would spend its budget.
	searchKept = 90 * time.Second
)

// searchRun is one provider search, which outlives the page that started it.
type searchRun struct {
	done  chan struct{}
	found []provider.Candidate
	err   error
	left  bool // a page stopped waiting for it
}

// searchRuns are the searches under way, so that fetching a page again joins
// its search instead of queueing another behind the provider's limiter.
type searchRuns struct {
	mu   sync.Mutex
	runs map[string]*searchRun
}

func (s *server) startSearch(ctx context.Context, src provider.Source, typ, query string) *searchRun {
	key := strings.Join([]string{src.ID(), typ, provider.LangFrom(ctx), query}, "\x00")
	s.searches.mu.Lock()
	defer s.searches.mu.Unlock()
	if run := s.searches.runs[key]; run != nil {
		return run
	}
	if s.searches.runs == nil {
		s.searches.runs = map[string]*searchRun{}
	}
	run := &searchRun{done: make(chan struct{})}
	s.searches.runs[key] = run
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), searchLimit)
		defer cancel()
		run.found, run.err = safeSearch(ctx, src, typ, query)
		if run.err != nil {
			s.Log.Warn("provider search failed", "provider", src.ID(), "err", run.err)
		}
		forget := func() {
			s.searches.mu.Lock()
			defer s.searches.mu.Unlock()
			delete(s.searches.runs, key)
		}
		s.searches.mu.Lock()
		close(run.done)
		left := run.left
		s.searches.mu.Unlock()
		if left {
			time.AfterFunc(searchKept, forget)
		} else {
			forget()
		}
	}()
	return run
}

// safeSearch turns a provider's panic into its failure: this runs on its
// own goroutine, out of reach of net/http's recovery.
func safeSearch(ctx context.Context, src provider.Source, typ, query string) (found []provider.Candidate, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v\n%s", p, debug.Stack())
		}
	}()
	return src.Search(ctx, typ, query)
}

// waitForSearches waits up to first for one of runs to finish, then
// searchGrace for the others.
func waitForSearches(ctx context.Context, runs []*searchRun, first time.Duration) {
	answered := make(chan struct{}, len(runs))
	for _, run := range runs {
		go func() {
			<-run.done
			answered <- struct{}{}
		}()
	}
	limit := time.NewTimer(first)
	defer limit.Stop()
	for i := range runs {
		select {
		case <-answered:
			if i == 0 {
				limit.Reset(searchGrace)
			}
		case <-limit.C:
			return
		case <-ctx.Done():
			return
		}
	}
}

// finished says whether the run is done; if not, the page stops waiting.
func (s *server) finished(run *searchRun) bool {
	s.searches.mu.Lock()
	defer s.searches.mu.Unlock()
	select {
	case <-run.done:
		return true
	default:
		run.left = true
		return false
	}
}
