package web

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
	"github.com/mechie/butaca/internal/store"
)

// The review queue: imported works the matcher wasn't sure about, one at
// a time. Pick a candidate, search again (the matcher's providers for the
// type), or keep the work as entered.

// reviewCandidate is a candidate as the review page shows it.
type reviewCandidate struct {
	store.MatchCandidate
	Percent int    // the score, as a percentage (may pass 100 with a year or author match)
	EntryID int64  // the user's other entry for this work, which picking it merges the import into
	Page    string // its page at the source
	Missing bool   // its source isn't set up here: it can't be picked
	// LocalTitle and LocalOverview are in the viewer's language, when it
	// isn't the catalog's and the source has them; shown, never scored.
	LocalTitle, LocalOverview string
}

func percent(score float64) int { return int(math.Round(score * 100)) }

// localizeCandidates gives search results their titles and overviews in
// the viewer's language, from the same search asked in it, if the source
// can. Scores stay on the catalog's language: they compare against the
// import's titles. One more request; a failure just leaves them as they
// are.
func (s *server) localizeCandidates(ctx context.Context, src provider.Source, typ, query string, found []reviewCandidate) {
	lang := i18n.LangFrom(ctx)
	l, ok := src.(provider.Localizer)
	if lang == i18n.Default || !ok || !l.SearchesIn(lang) || !slices.ContainsFunc(found, func(f reviewCandidate) bool { return f.Source == src.ID() }) {
		return
	}
	local, err := src.Search(provider.WithLang(ctx, lang), typ, query)
	if err != nil {
		s.Log.Warn("review: localized search failed", "source", src.ID(), "lang", lang, "err", err)
		return
	}
	byID := map[string]provider.Candidate{}
	for _, c := range local {
		byID[c.ID] = c
	}
	for i, f := range found {
		c, ok := byID[f.ID]
		if !ok || f.Source != src.ID() {
			continue
		}
		if c.Title != f.Title {
			found[i].LocalTitle = c.Title
		}
		if c.Overview != f.Overview {
			found[i].LocalOverview = c.Overview
		}
	}
}

// reviewData is the import review's page: the counts by status, Grow of
// the matches waiting, and whether a matcher runs (CanMatch), with how
// many imports it hasn't been asked about. Asked: the page follows a
// request that queued Queued of them.
type reviewData struct {
	Counts   map[string]int
	Statuses []string
	Items    []reviewRow
	Grow     growth
	CanMatch bool
	Unqueued int
	Asked    bool
	Queued   int
}

type reviewRow struct {
	store.Match
	Percent int
}

// reviewItemData is one imported title's review: its candidates, and a
// search of Sources with its results.
type reviewItemData struct {
	Match           store.Match
	Candidates      []reviewCandidate
	Sources         []provider.Source
	Open            bool // still to decide
	Query, Problem  string
	Links           []string
	Anime           *animeReview
	Note            string
	Results         []reviewCandidate
	Searched        bool
	Picked          map[string]bool
	Failed, Pending []string
	Again           string
	SearchProblem   string
}

func (s *server) review(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	counts, err := s.store.MatchCounts(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	g := s.growing(r.URL.Query())
	items, err := s.store.Matches(ctx, u, store.MatchReview, g.window())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	list := make([]reviewRow, len(items))
	for i, m := range items {
		list[i] = reviewRow{m, percent(m.Score)}
	}
	data := reviewData{
		Counts: counts, Statuses: store.MatchStatuses, Items: list, Grow: s.grown(g, counts[store.MatchReview], "/review", nil),
	}
	if s.Matcher != nil {
		data.CanMatch = true
		if data.Unqueued, err = s.store.UnqueuedImports(ctx, u); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if n, err := strconv.Atoi(r.URL.Query().Get("queued")); err == nil {
		data.Asked, data.Queued = true, n
	}
	s.render(w, r, http.StatusOK, "review", "more", "review.title", data)
}

// reviewMatch queues the user's imported works for matching.
func (s *server) reviewMatch(w http.ResponseWriter, r *http.Request) {
	if s.Matcher == nil {
		s.notFound(w, r)
		return
	}
	n, err := s.Matcher.QueueAll(r.Context(), userID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	seeOther(w, r, "/review?queued="+strconv.Itoa(n))
}

// reviewItem shows one match: the work, what the lists said, the
// candidates, and a search (?q=, ?src=) to look again.
func (s *server) reviewItem(w http.ResponseWriter, r *http.Request) {
	s.renderReviewItem(w, r, http.StatusOK, "")
}

func (s *server) renderReviewItem(w http.ResponseWriter, r *http.Request, code int, problem string) {
	id, ok := s.pathID(r, "id")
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
	var anime *animeReview
	if s.Matcher != nil {
		sources = s.Matcher.ReviewSources(m)
		if anime, err = s.animeReview(ctx, u, m); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	subject := match.SubjectOf(m)
	refs := make([]store.CatalogRef, len(m.Candidates))
	for i, c := range m.Candidates {
		refs[i] = store.CatalogRef{Source: c.Source, ID: c.ID}
	}
	entries := s.libraryEntries(ctx, u, m.Type, refs)
	cands := make([]reviewCandidate, len(m.Candidates))
	for i, c := range m.Candidates {
		into, err := s.mergesInto(ctx, u, m, c.Source, c.ID, entries[i])
		if err != nil {
			s.fail(w, r, err)
			return
		}
		cands[i] = reviewCandidate{MatchCandidate: c, Percent: percent(c.Score), EntryID: into,
			Page: resultPage(c.Source, m.Type, c.ID, c.URL), Missing: s.Matcher == nil || s.source(c.Source) == nil}
	}
	q := r.URL.Query()
	query := strings.TrimSpace(q.Get("q"))
	data := reviewItemData{
		Match: m, Candidates: cands, Sources: sources, Open: m.Open(),
		Query: query, Links: safeLinks(m.Hints.Links), Problem: problem, Anime: anime,
		Note: m.Error,
	}
	if anime != nil && anime.Error != "" {
		data.Note = anime.Error
	}
	if data.Query == "" {
		// A title that held an email address keeps it out of the search
		// it offers, and one made from a feed's host offers none
		// (decisions "Emails in titles aren't sent or stored", "Feed URLs
		// are never sent to a provider").
		data.Query = match.SearchTitle(m)
	}
	if query != "" && len(sources) > 0 {
		res := s.searchIn(r, sources, m.Type, query, q["src"], searchFirstWait)
		found := make([]reviewCandidate, len(res.Results))
		for i, c := range res.Results {
			mc := store.MatchCandidate{Source: c.Source, ID: c.ID, Title: c.Title, OriginalTitle: c.OriginalTitle,
				ReleaseDate: c.ReleaseDate, Hint: c.Hint, Format: c.Format, Episodes: c.Episodes, Overview: c.Overview, URL: c.URL}
			mc.Score = match.Score(subject, mc)
			into, err := s.mergesInto(ctx, u, m, c.Source, c.ID, c.EntryID)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			found[i] = reviewCandidate{MatchCandidate: mc, Percent: percent(mc.Score), EntryID: into, Page: c.Page}
		}
		for _, src := range res.Sources {
			s.localizeCandidates(ctx, src, m.Type, query, found)
		}
		data.Results, data.Searched, data.Failed, data.Picked = found, true, res.Failed, res.picked()
		data.Pending, data.Again, data.SearchProblem = res.Pending, searchAgainURL(r), res.Problem
	} else if len(sources) > 0 {
		data.Picked = map[string]bool{sources[0].ID(): true}
	}
	s.render(w, r, code, "review_item", "more", "review.title", data)
}

// libraryEntries are the user's entries for provider works of type typ,
// 0 for each not in the library.
func (s *server) libraryEntries(ctx context.Context, userID int64, typ string, refs []store.CatalogRef) []int64 {
	ids, err := s.store.CatalogEntries(ctx, userID, typ, refs)
	if err != nil {
		s.Log.Error("catalog lookup", "err", err)
		return make([]int64, len(refs))
	}
	return ids
}

// mergesInto is the user's entry that picking source's work id for m merges
// m's into, 0 for none; entry is one they have for it (libraryEntries), which
// can be m's own, or one entered by hand.
func (s *server) mergesInto(ctx context.Context, userID int64, m store.Match, source, id string, entry int64) (int64, error) {
	if entry == 0 {
		return 0, nil
	}
	return s.store.OtherEntry(ctx, userID, m.EntryID, m.Type, source, id)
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

// reviewPick accepts a candidate (from the list or a new search), or opens
// the page that merges it into the entry the user has for it
// (entry_merge.go). An AniList show is walked first: the page then shows its
// seasons, unless there are none to place.
func (s *server) reviewPick(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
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
	m, err := s.store.Match(ctx, userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if match.AnimeShow(m.Type, source) {
		into, err := s.Matcher.WholeShowInto(ctx, userID(r), m, workID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if into != 0 {
			seeOther(w, r, s.reviewMergeURL(into, m.EntryID, id, nil))
			return
		}
		if err := s.Matcher.PickAnimeShow(ctx, userID(r), id, workID, score); err != nil {
			s.fail(w, r, err)
			return
		}
		seasons, err := s.store.KeepSeasons(ctx, userID(r), id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if len(seasons) == 0 {
			// Nothing to map: the walk accepts it on its own.
			s.nextReview(w, r, id)
			return
		}
		seeOther(w, r, s.reviewURL(id))
		return
	}
	res, err := s.Matcher.Accept(ctx, userID(r), id, source, workID, "user", score)
	switch {
	case err == nil && res.Into != 0:
		seeOther(w, r, s.reviewMergeURL(res.Into, m.EntryID, id, nil))
	case err == nil:
		s.nextReview(w, r, id)
	case errors.Is(err, store.ErrNotFound):
		s.notFound(w, r)
	default:
		s.Log.Warn("accepting a match failed", "match", id, "provider", source, "err", err)
		s.renderReviewItem(w, r, http.StatusBadGateway, providerProblem(err))
	}
}

// animeReview is an anime show's proposal as the review page shows it:
// the imported show's seasons, each with a choice of the chain's.
type animeReview struct {
	Seed    int64
	Walking bool   // the walk is still to run
	Error   string // why there's no chain to map onto
	Picked  string // the picked entry's title, year and picture
	Year    int
	Thumb   string
	Chain   []chainSeason
	Seasons []seasonChoice
}

type chainSeason struct {
	ID     int64
	Number int
	Title  string
	Year   int
}

type seasonChoice struct {
	WorkID   int64
	Number   int    // as the lists numbered it
	Title    string // its own name from the lists
	Selected int64  // the chain season proposed; 0: none
	Passes   []passLine
}

type passLine struct {
	Status string
	Years  string
}

// walkFailed is the note on a proposal whose walk gave up.
const walkFailed = "walk_failed"

func (s *server) animeReview(ctx context.Context, userID int64, m store.Match) (*animeReview, error) {
	p := m.Proposal
	if p == nil || m.Type != "show" {
		return nil, nil
	}
	a := &animeReview{Seed: p.Seed, Error: p.Error}
	if len(p.Chain) == 0 && p.Error == "" {
		walking, err := s.Matcher.Walking(ctx, m.ID, p.Seed)
		if err != nil {
			return nil, err
		}
		a.Walking = walking
		if !walking {
			a.Error = walkFailed
		}
		return a, nil
	}
	if p.Error != "" {
		return a, nil
	}
	var ch anilist.Chain
	if err := json.Unmarshal(p.Chain, &ch); err != nil {
		return nil, err
	}
	if a.Error = match.ChainNote(ch); a.Error != "" {
		return a, nil // a proposal saved before the walk noted it
	}
	for i, e := range ch.Seasons {
		a.Chain = append(a.Chain, chainSeason{ID: e.ID, Number: i + 1, Title: ch.SeasonTitle(i), Year: e.Start.Year()})
	}
	for _, l := range [][]anilist.Entry{ch.Seasons, ch.Films, ch.Pending, ch.Recuts} {
		for _, e := range l {
			if e.ID == p.Seed {
				a.Picked, _ = e.Titles()
				a.Year, a.Thumb = e.Start.Year(), s.thumbURL("anilist", e.Cover)
			}
		}
	}
	seasons, err := s.store.KeepSeasons(ctx, userID, m.ID)
	if err != nil {
		return nil, err
	}
	proposed := map[int64]int64{}
	for _, sm := range p.Seasons {
		proposed[sm.WorkID] = sm.AniList
	}
	for _, k := range seasons {
		c := seasonChoice{WorkID: k.WorkID, Number: k.Number, Title: k.Title, Selected: proposed[k.WorkID]}
		for _, ps := range k.Passes {
			c.Passes = append(c.Passes, passLine{ps.Status, years(ps.Started, ps.Finished)})
		}
		a.Seasons = append(a.Seasons, c)
	}
	return a, nil
}

// years shows a pass's years: "2020", "2020–2021", or "".
func years(started, finished int) string {
	switch {
	case started == 0 && finished == 0:
		return ""
	case started == 0 || finished == 0 || started == finished:
		return strconv.Itoa(max(started, finished))
	}
	return strconv.Itoa(started) + "–" + strconv.Itoa(finished)
}

// reviewSeasons accepts an anime show with the seasons the user chose
// (season_<work ID> = a chain season's AniList ID, or 0 for none), or opens
// the page that merges it into the show the user has, with those picked.
func (s *server) reviewSeasons(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok || s.Matcher == nil {
		s.notFound(w, r)
		return
	}
	f := r.PostForm
	seed, err := strconv.ParseInt(f.Get("seed"), 10, 64)
	if err != nil {
		s.notFound(w, r)
		return
	}
	seasons := map[int64]int64{}
	for k, v := range f {
		rest, ok := strings.CutPrefix(k, "season_")
		if !ok {
			continue
		}
		work, ok := s.IDs.Decode(rest)
		to, err := strconv.ParseInt(v[0], 10, 64) // an AniList ID
		if !ok || err != nil {
			s.renderReviewItem(w, r, http.StatusConflict, "review.anime.stale")
			return
		}
		seasons[work] = to
	}
	m, err := s.store.Match(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.Matcher.AcceptAnimeSeasons(r.Context(), userID(r), id, seed, seasons)
	switch {
	case err == nil && res.Into != 0:
		seeOther(w, r, s.reviewMergeURL(res.Into, m.EntryID, id, res.Seasons))
	case err == nil:
		s.nextReview(w, r, id)
	case errors.Is(err, store.ErrNotFound):
		s.notFound(w, r)
	case errors.Is(err, match.ErrStale):
		s.renderReviewItem(w, r, http.StatusConflict, "review.anime.stale")
	default:
		s.fail(w, r, err)
	}
}

// reviewKeep keeps the work custom: it won't be matched again.
func (s *server) reviewKeep(w http.ResponseWriter, r *http.Request) {
	if id, ok := s.act(w, r, func(ctx context.Context, u, id int64) error {
		return s.store.KeepCustom(ctx, u, id)
	}); ok {
		s.nextReview(w, r, id)
	}
}

// nextReview goes on to the next work to review after done, or back to the
// queue.
func (s *server) nextReview(w http.ResponseWriter, r *http.Request, done int64) {
	next, err := s.nextReviewURL(r.Context(), userID(r), done)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	seeOther(w, r, next)
}

// nextReviewURL is the next work to review after done (which may still be
// waiting, for its walk or its merge), or the queue.
func (s *server) nextReviewURL(ctx context.Context, userID, done int64) (string, error) {
	next, err := s.store.Matches(ctx, userID, store.MatchReview, store.Window{Limit: 2})
	if err != nil {
		return "", err
	}
	for _, m := range next {
		if m.ID != done {
			return s.reviewURL(m.ID), nil
		}
	}
	return "/review", nil
}

func (s *server) reviewURL(matchID int64) string { return "/review/" + s.IDs.Encode(matchID) }
