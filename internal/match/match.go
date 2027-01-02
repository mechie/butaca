// Package match finds provider works for the custom works an import
// created (the Keep migration's matching step). Each work is a
// match_work job: it searches the type's providers through their
// clients (so every request keeps to the provider's budget and cache),
// scores the candidates, and either accepts the best one or leaves the
// work in the review queue with the top few.
package match

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/wikidata"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/store"
)

const Kind = "match_work"

// keepCandidates is how many candidates a work in review keeps.
const keepCandidates = 5

// NoProvider is the note on a match whose type has no configured
// provider; the review page explains it.
const NoProvider = "no_provider"

// plan lists the sources searched for each type, in order. all marks
// types whose sources are all searched and compared (comics: manga on
// AniList, Western comics on ComicVine); otherwise a later source is
// only asked when the earlier ones found nothing decisive (books: Open
// Library after Hardcover). Shows and films the lists marked as anime
// are searched on AniList instead (anime.go).
var plan = map[string]struct {
	sources []string
	all     bool
}{
	"movie":      {sources: []string{"tmdb"}},
	"show":       {sources: []string{"tmdb"}},
	"book":       {sources: []string{"hardcover", "openlibrary"}},
	"game":       {sources: []string{"igdb"}},
	"comic":      {sources: []string{"anilist", "comicvine"}, all: true},
	"podcast":    {sources: []string{"podcastindex"}},
	"board_game": {sources: []string{"bgg"}},
}

type Matcher struct {
	Store   *store.Store
	Shared  *store.Shared
	Queue   *jobs.Queue
	Sources []provider.Source
	Refresh *refresh.Refresher // queues accepted works' follow-ups and covers; nil: none
	// Wikidata names a TMDB anime's AniList entry (anime_move.go); nil:
	// searched by title.
	Wikidata *wikidata.Linker
	Log      *slog.Logger
}

type job struct {
	UserID  int64 `json:"user_id"`
	MatchID int64 `json:"match_id"`
}

// Handlers returns the job handlers to register with a jobs.Runner.
func (m *Matcher) Handlers() map[string]jobs.Handler {
	return map[string]jobs.Handler{Kind: m.run, KindAnime: m.runAnime, KindAnimeWalk: m.runWalk,
		KindAnimeMoves: m.runMoves, KindStuck: m.runStuck}
}

// QueueAll queues a match job for each of the user's imported custom
// works not yet matched (anime ones in batches: anime.go), and returns
// how many are pending. The matches are pending only if their jobs are
// queued.
func (m *Matcher) QueueAll(ctx context.Context, userID int64) (int, error) {
	n := 0
	err := m.Shared.Together(ctx, func(ctx context.Context) error {
		pending, err := m.Store.QueueImportMatches(ctx, userID)
		if err != nil {
			return err
		}
		n = len(pending)
		return m.QueueMatches(ctx, userID, pending)
	})
	return n, err
}

// QueueMatches queues the jobs of the user's pending matches, all of them
// or none.
func (m *Matcher) QueueMatches(ctx context.Context, userID int64, pending []store.QueuedMatch) error {
	return m.Shared.Together(ctx, func(ctx context.Context) error { return m.queueMatches(ctx, userID, pending) })
}

func (m *Matcher) queueMatches(ctx context.Context, userID int64, pending []store.QueuedMatch) error {
	var anime []int64
	for _, q := range pending {
		if q.Anime {
			anime = append(anime, q.ID)
			continue
		}
		if err := m.Queue.Enqueue(ctx, Kind, "match:"+strconv.FormatInt(q.ID, 10), job{userID, q.ID}, time.Time{}); err != nil {
			return err
		}
	}
	for batch := range slices.Chunk(anime, animeBatch) {
		if err := m.Queue.Enqueue(ctx, KindAnime, batchKey(batch), animeJob{userID, batch}, time.Time{}); err != nil {
			return err
		}
	}
	return nil
}

// SourcesFor returns the configured sources a type is matched against,
// in plan order (the review page adds AniList: ReviewSources).
func (m *Matcher) SourcesFor(typ string) []provider.Source {
	var out []provider.Source
	for _, id := range plan[typ].sources {
		if src := m.source(id); src != nil && slices.Contains(src.Types(), typ) {
			out = append(out, src)
		}
	}
	return out
}

func (m *Matcher) source(id string) provider.Source {
	for _, s := range m.Sources {
		if s.ID() == id {
			return s
		}
	}
	return nil
}

func (m *Matcher) run(ctx context.Context, payload json.RawMessage) error {
	var j job
	if err := json.Unmarshal(payload, &j); err != nil {
		return jobs.Permanent(err)
	}
	mt, err := m.Store.Match(ctx, j.UserID, j.MatchID)
	if errors.Is(err, store.ErrNotFound) {
		return jobs.Permanent(err)
	}
	if err != nil {
		return err
	}
	if mt.Status != store.MatchPending {
		return nil // dealt with meanwhile
	}
	if mt.EntryID == 0 {
		return m.Store.FailMatch(ctx, j.UserID, mt.ID, "the entry is in the Trash")
	}
	if m.userPicked(mt) {
		return m.walkPick(ctx, j.UserID, mt.ID)
	}
	if IsAnime(mt) {
		return m.matchAnime(ctx, j.UserID, []store.Match{mt})
	}
	sources := m.SourcesFor(mt.Type)
	if len(sources) == 0 {
		return m.Store.SetMatchReview(ctx, j.UserID, mt.ID, nil, NoProvider)
	}
	queries := searchable(&mt)
	subject := SubjectOf(mt)
	var cands []store.MatchCandidate
	seen := map[string]bool{}
	for _, src := range sources {
		for i, q := range queries {
			if i > 0 && Decisive(cands) {
				break
			}
			found, err := src.Search(ctx, mt.Type, q)
			if provider.Rejected(err) {
				m.Log.Warn("search rejected", "match", mt.ID, "source", src.ID(), "err", err)
			}
			if err != nil && !errors.Is(err, provider.ErrNotFound) && !provider.Rejected(err) {
				return fmt.Errorf("%s search: %w", src.ID(), err)
			}
			found = titled(found)
			if i := slices.IndexFunc(found, func(c provider.Candidate) bool { return sameFeed(c, mt.Hints.FeedURL) }); i >= 0 {
				mc := candidate(found[i])
				mc.Score = 1
				return m.decide(ctx, j.UserID, mt, []store.MatchCandidate{mc})
			}
			for _, c := range found {
				key := c.Source + ":" + c.ID
				if seen[key] {
					continue
				}
				seen[key] = true
				mc := candidate(c)
				mc.Score = Score(subject, mc)
				cands = append(cands, mc)
			}
			Rank(cands)
		}
		if !plan[mt.Type].all && Decisive(cands) {
			break
		}
	}
	return m.decide(ctx, j.UserID, mt, cands)
}

// titled drops search results with no title: they can't be accepted,
// nor told apart in review.
func titled(found []provider.Candidate) []provider.Candidate {
	return slices.DeleteFunc(found, func(c provider.Candidate) bool { return strings.TrimSpace(c.Title) == "" })
}

// searchable returns the titles to search a match by, with what never
// goes to a provider taken out of them and of the match. A title that held
// some goes to review, since all that's left may not name the work; so does
// a podcast named for its feed's host, which isn't searched for at all.
func searchable(mt *store.Match) []string {
	title, scrubbed := provider.ScrubTitle(mt.Title, mt.Hints.FeedURL)
	mt.Title = title
	mt.Hints.Uncertain = mt.Hints.Uncertain || scrubbed
	if feedHost(*mt) {
		mt.Hints.Uncertain = true
		return nil
	}
	var queries []string
	if title != "" {
		queries = append(queries, title)
	}
	if len(mt.Hints.AltTitles) > 0 {
		alt, scrubbed := provider.ScrubTitle(mt.Hints.AltTitles[0], mt.Hints.FeedURL)
		mt.Hints.Uncertain = mt.Hints.Uncertain || scrubbed
		if strings.TrimSpace(alt) != "" {
			queries = append(queries, alt)
		}
	}
	return queries
}

// SearchTitle is what to search a match by, or offer to: its title less
// what never goes to a provider, and none when the title is its feed's host
// (an AntennaPod feed with no title of its own).
func SearchTitle(mt store.Match) string {
	mt.Title, _ = provider.ScrubTitle(mt.Title, mt.Hints.FeedURL)
	if feedHost(mt) {
		return ""
	}
	return mt.Title
}

// feedHost reports whether the match's title is its feed URL's host,
// with or without its port, "www." or a trailing dot (an edited title
// can drop them).
func feedHost(mt store.Match) bool {
	return slices.Contains(provider.FeedHosts(mt.Hints.FeedURL), provider.BareHost(mt.Title))
}

// sameFeed reports whether a search result is the feed itself, which
// makes it a sure match. Feed URLs can hold a token, so this is compared
// here and the URL is never sent to a provider.
func sameFeed(c provider.Candidate, feedURL string) bool {
	return slices.ContainsFunc(c.FeedURLs, func(u string) bool { return store.SameFeed(u, feedURL) })
}

// decide accepts a match's best candidate or leaves the match in review.
func (m *Matcher) decide(ctx context.Context, userID int64, mt store.Match, cands []store.MatchCandidate) error {
	if autoAccept(mt.Type, mt.Hints.Uncertain, cands) {
		best := cands[0]
		_, err := m.Accept(ctx, userID, mt.ID, best.Source, best.ID, "auto", best.Score)
		if errors.Is(err, store.ErrNotFound) {
			return nil // dealt with meanwhile
		}
		if !errors.Is(err, provider.ErrNotFound) && !errors.Is(err, store.ErrWouldMerge) && !errors.Is(err, store.ErrIncomplete) {
			return err
		}
		// The provider lost it between search and fetch, sent it without
		// a title, or it would merge an import kept apart: review.
	}
	if len(cands) > keepCandidates {
		cands = cands[:keepCandidates]
	}
	return m.Store.SetMatchReview(ctx, userID, mt.ID, cands, "")
}

// autoAccept reports whether a match can be accepted without review: a
// decisive best candidate, for a line that wasn't itself unsure. TMDB
// shows always go to review: the lists may have missed marking an anime
// show, whose seasons should come from AniList. (Anime shows have their
// own rule: anime.go.)
func autoAccept(typ string, uncertain bool, ranked []store.MatchCandidate) bool {
	return Decisive(ranked) && !uncertain && typ != "show"
}

// Rank sorts candidates best first (ties keep the provider's order).
func Rank(cands []store.MatchCandidate) {
	slices.SortStableFunc(cands, func(a, b store.MatchCandidate) int { return cmp.Compare(b.Score, a.Score) })
}

// Decisive reports whether the best of ranked candidates can be accepted
// without review: it scores at least AutoAccept, and no other candidate
// from its provider is within Margin of it. (The same work found at two
// providers isn't a rival.)
func Decisive(ranked []store.MatchCandidate) bool {
	if len(ranked) == 0 || ranked[0].Score < AutoAccept {
		return false
	}
	for _, c := range ranked[1:] {
		if c.Source == ranked[0].Source {
			return ranked[0].Score-c.Score >= Margin-1e-9
		}
	}
	return true
}

func candidate(c provider.Candidate) store.MatchCandidate {
	overview := c.Overview
	if r := []rune(overview); len(r) > 280 {
		overview = string(r[:279]) + "…"
	}
	return store.MatchCandidate{
		Source: c.Source, ID: c.ID, Title: c.Title, OriginalTitle: c.OriginalTitle, ReleaseDate: c.ReleaseDate,
		Hint: c.Hint, Format: c.Format, Episodes: c.Episodes, Overview: overview, CoverURL: c.CoverURL, URL: c.URL,
	}
}

// Accepted is what accepting a pick did, or, with Into, what it left for the
// user to say: that's their other entry for the work, which the import's
// merges into from a page of its own, as a merge can't be undone. Seasons
// are then where the import's go, as they picked: to those of Into's show,
// or 0.
type Accepted struct {
	store.AcceptResult
	Into    int64
	Seasons map[int64]int64
}

// Accept fetches the picked work from its source and makes the match's
// custom work that work (store.AcceptMatch), then queues what a new work
// needs next (refresh.AfterAdd) and its cover. by is "auto" or "user", whose
// pick merges nothing (Accepted.Into).
func (m *Matcher) Accept(ctx context.Context, userID, matchID int64, sourceID, id, by string, score float64) (Accepted, error) {
	var res Accepted
	mt, err := m.Store.Match(ctx, userID, matchID)
	if err != nil {
		return res, err
	}
	src := m.source(sourceID)
	if src == nil || !slices.Contains(src.Types(), mt.Type) {
		return res, fmt.Errorf("source %q can't provide a %s: %w", sourceID, mt.Type, store.ErrNotFound)
	}
	if AnimeShow(mt.Type, sourceID) {
		return res, errors.New("an AniList show needs its seasons mapped: use PickAnimeShow")
	}
	work, err := src.Fetch(ctx, mt.Type, id)
	if err != nil {
		return res, err
	}
	to := store.CatalogFrom(mt.Type, src.ID(), work)
	err = m.Shared.Together(ctx, func(ctx context.Context) error {
		if by == "user" && mt.Open() {
			found, err := m.Store.MatchEntry(ctx, userID, mt.EntryID, to)
			if err != nil {
				return err
			}
			if found.Into != 0 {
				res.Into, res.WorkID, res.NeedsCover = found.Into, found.WorkID, found.NeedsCover
				if err := m.Store.HoldMatch(ctx, userID, matchID, 0); err != nil {
					return err
				}
			}
		}
		if res.Into == 0 {
			var err error
			if res.AcceptResult, err = m.Store.AcceptMatch(ctx, userID, matchID, to, by, score); err != nil {
				return err
			}
		}
		if m.Refresh == nil {
			return nil
		}
		if !res.Merged && res.Into == 0 {
			if err := m.Refresh.AfterAdd(ctx, src.ID(), mt.Type, res.WorkID); err != nil {
				return err
			}
		}
		if res.NeedsCover && work.CoverURL != "" && m.Refresh.Covers != nil {
			return m.Refresh.QueueCover(ctx, res.WorkID, work.CoverURL, src.ID())
		}
		return nil
	})
	if err != nil || res.Into != 0 {
		return res, err
	}
	m.Log.Info("match accepted", "match", matchID, "source", src.ID(), "by", by, "merged", res.Merged)
	m.removeCover(res.AcceptResult)
	return res, nil
}

// removeCover deletes the cover file uploaded for an accepted custom
// work, which the provider work doesn't keep.
func (m *Matcher) removeCover(res store.AcceptResult) {
	if res.DroppedCover == "" || m.Refresh == nil || m.Refresh.Covers == nil {
		return
	}
	if err := m.Refresh.Covers.Remove(res.DroppedCover); err != nil {
		m.Log.Error("removing the custom work's cover", "work", res.WorkID, "err", err)
	}
}
