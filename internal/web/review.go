package web

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// The review queue: imported works the matcher wasn't sure about, one at
// a time. Pick a candidate, search again (the matcher's providers for the
// type), or keep the work as entered.

// reviewListSize caps the list on the review page.
const reviewListSize = 100

// reviewCandidate is a candidate as the review page shows it.
type reviewCandidate struct {
	store.MatchCandidate
	Percent int   // the score, as a percentage (may pass 100 with a year or author match)
	EntryID int64 // the user already has this work: picking merges
}

func percent(score float64) int { return int(math.Round(score * 100)) }

func (s *server) review(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	counts, err := s.store.MatchCounts(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := s.store.Matches(ctx, u, store.MatchReview, reviewListSize)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	type item struct {
		store.Match
		Percent int
	}
	list := make([]item, len(items))
	for i, m := range items {
		list[i] = item{m, percent(m.Score)}
	}
	s.render(w, r, http.StatusOK, "review", "more", "review.title", map[string]any{
		"Counts": counts, "Statuses": store.MatchStatuses, "Items": list, "More": counts[store.MatchReview] > len(items),
		"CanMatch": s.Matcher != nil,
	})
}

// reviewMatch queues the user's imported works for matching.
func (s *server) reviewMatch(w http.ResponseWriter, r *http.Request) {
	if s.Matcher == nil {
		s.notFound(w, r)
		return
	}
	if _, err := s.Matcher.QueueAll(r.Context(), userID(r)); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/review", http.StatusSeeOther)
}

// reviewItem shows one match: the work, what the lists said, the
// candidates, and a search (?q=, ?src=) to look again.
func (s *server) reviewItem(w http.ResponseWriter, r *http.Request) {
	s.renderReviewItem(w, r, http.StatusOK, "")
}

func (s *server) renderReviewItem(w http.ResponseWriter, r *http.Request, code int, problem string) {
	id, ok := pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, u := r.Context(), userID(r)
	m, err := s.store.Match(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var sources []provider.Source
	if s.Matcher != nil {
		sources = s.Matcher.SourcesFor(m.Type)
	}
	subject := match.SubjectOf(m)
	cands := make([]reviewCandidate, len(m.Candidates))
	for i, c := range m.Candidates {
		cands[i] = reviewCandidate{MatchCandidate: c, Percent: percent(c.Score), EntryID: s.libraryEntry(ctx, u, m.Type, c.Source, c.ID)}
	}
	q := r.URL.Query()
	query := strings.TrimSpace(q.Get("q"))
	data := map[string]any{
		"Match": m, "Candidates": cands, "Sources": sources, "Open": m.Status == store.MatchReview || m.Status == store.MatchPending ||
			m.Status == store.MatchFailed,
		"Query": query, "Links": safeLinks(m.Hints.Links), "Problem": problem,
	}
	if data["Query"] == "" {
		data["Query"] = m.Title
	}
	if query != "" && len(sources) > 0 {
		src, results, searchProblem := s.searchIn(r, sources, m.Type, query, q.Get("src"))
		found := make([]reviewCandidate, len(results))
		for i, res := range results {
			mc := store.MatchCandidate{Source: res.Source, ID: res.ID, Title: res.Title, OriginalTitle: res.OriginalTitle,
				ReleaseDate: res.ReleaseDate, Hint: res.Hint, Overview: res.Overview}
			mc.Score = match.Score(subject, mc)
			found[i] = reviewCandidate{MatchCandidate: mc, Percent: percent(mc.Score), EntryID: res.EntryID}
		}
		data["Results"], data["Searched"] = found, true
		if src != nil {
			data["Source"] = src.ID()
		}
		if data["Problem"] == "" {
			data["Problem"] = searchProblem
		}
	} else if len(sources) > 0 {
		data["Source"] = sources[0].ID()
	}
	s.render(w, r, code, "review_item", "more", "review.title", data)
}

// libraryEntry is the user's entry for a provider work, or 0.
func (s *server) libraryEntry(ctx context.Context, userID int64, typ, source, id string) int64 {
	e, err := s.store.CatalogEntry(ctx, userID, typ, source, id)
	if err != nil {
		s.Log.Error("catalog lookup", "err", err)
	}
	return e
}

// safeLinks keeps the http(s) links of an import's hints, for showing as
// links; anything else is shown as text.
func safeLinks(links []string) []string {
	var out []string
	for _, l := range links {
		if u, err := url.Parse(l); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
			out = append(out, l)
		}
	}
	return out
}

// reviewPick accepts a candidate (from the list or a new search).
func (s *server) reviewPick(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok || s.Matcher == nil {
		s.notFound(w, r)
		return
	}
	f := r.PostForm
	source, workID := f.Get("source"), f.Get("work")
	if source == "" || workID == "" {
		s.notFound(w, r)
		return
	}
	score, _ := strconv.ParseFloat(f.Get("score"), 64)
	ctx, cancel := context.WithTimeout(r.Context(), searchTimeout)
	defer cancel()
	_, err := s.Matcher.Accept(ctx, userID(r), id, source, workID, "user", score)
	switch {
	case err == nil:
		s.nextReview(w, r)
	case errors.Is(err, store.ErrNotFound):
		s.notFound(w, r)
	default:
		s.Log.Warn("accepting a match failed", "match", id, "provider", source, "err", err)
		s.renderReviewItem(w, r, http.StatusBadGateway, providerProblem(err))
	}
}

// reviewKeep keeps the work custom: it won't be matched again.
func (s *server) reviewKeep(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.store.KeepCustom(r.Context(), userID(r), id); err != nil {
		s.fail(w, r, err)
		return
	}
	s.nextReview(w, r)
}

// nextReview goes on to the next work to review, or back to the queue.
func (s *server) nextReview(w http.ResponseWriter, r *http.Request) {
	next, err := s.store.Matches(r.Context(), userID(r), store.MatchReview, 1)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(next) == 0 {
		http.Redirect(w, r, "/review", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/review/"+strconv.FormatInt(next[0].ID, 10), http.StatusSeeOther)
}
