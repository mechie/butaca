package match

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/titles"
)

// Anime. Shows and films the lists marked as anime are searched on
// AniList only, ten works to a request (KindAnime). Films are then
// accepted or reviewed like any other work. A show needs its season
// chain: once an entry is chosen (decisively by the job, or by the user
// in review), a KindAnimeWalk job walks it and maps the imported show's
// seasons, numbered as the lists had them, onto the chain's (MapSeasons).
// The job accepts an unambiguous mapping on its own; otherwise the
// proposal waits in review, where the user corrects it. See
// docs/decisions.md, "Anime comes from AniList".

// Job kinds.
const (
	KindAnime     = "match_anime"      // search a batch of anime works
	KindAnimeWalk = "match_anime_walk" // walk an anime show's picked entry
)

// animeBatch is how many anime works a KindAnime job searches together:
// one AniList request holds ten searches.
const animeBatch = 10

// Season mapping by title (see MapSeasons).
const (
	// SeasonTitleSure is the similarity at which a season's own title
	// maps it without review, if no other chain season comes within
	// Margin.
	SeasonTitleSure = 0.85
	// SeasonTitleMin is the similarity below which a title isn't used to
	// propose a season; the season's number is used instead.
	SeasonTitleMin = 0.6
)

// Notes on a match whose anime proposal failed (the review page explains
// them).
const (
	NotFound  = "not_found"  // AniList no longer has the picked entry
	NoSeasons = "no_seasons" // the entry's chain has no seasons (films only)
)

// AniList is what anime matching needs of the AniList source beyond
// searching and fetching one work.
type AniList interface {
	provider.Source
	SearchBatch(ctx context.Context, queries []anilist.Query) ([][]provider.Candidate, error)
	Walk(ctx context.Context, seed int64) (*anilist.Chain, error)
}

type animeJob struct {
	UserID   int64   `json:"user_id"`
	MatchIDs []int64 `json:"match_ids"`
}

type walkJob struct {
	UserID  int64 `json:"user_id"`
	MatchID int64 `json:"match_id"`
	Seed    int64 `json:"seed"`
}

func batchKey(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return "batch:" + strings.Join(parts, ",")
}

func walkKey(matchID, seed int64) string {
	return "match:" + strconv.FormatInt(matchID, 10) + ":" + strconv.FormatInt(seed, 10)
}

// IsAnime reports whether a match is for an anime show or film.
func IsAnime(mt store.Match) bool {
	return mt.Hints.Anime && (mt.Type == "show" || mt.Type == "movie")
}

// AnimeShow reports whether picking a candidate from source for a work
// of type typ makes it an AniList show, whose seasons need mapping.
func AnimeShow(typ, source string) bool { return typ == "show" && source == "anilist" }

func (m *Matcher) aniList() AniList {
	a, _ := m.source("anilist").(AniList)
	return a
}

// ReviewSources returns the sources the review page searches for a
// match, the matcher's first: for shows and films, AniList as well as
// TMDB, whichever the lists said, since they may have missed marking
// something as anime. A TMDB anime being moved gets AniList only.
func (m *Matcher) ReviewSources(mt store.Match) []provider.Source {
	out := m.SourcesFor(mt.Type)
	if mt.Type != "show" && mt.Type != "movie" {
		return out
	}
	a := m.aniList()
	if a == nil {
		return out
	}
	if mt.Hints.FromTMDB {
		return []provider.Source{a} // keeping it on TMDB is the other choice
	}
	if IsAnime(mt) {
		return append([]provider.Source{a}, out...)
	}
	return append(out, a)
}

func (m *Matcher) runAnime(ctx context.Context, payload json.RawMessage) error {
	var j animeJob
	if err := json.Unmarshal(payload, &j); err != nil {
		return jobs.Permanent(err)
	}
	var todo []store.Match
	for _, id := range j.MatchIDs {
		mt, err := m.Store.Match(ctx, j.UserID, id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if mt.Status != store.MatchPending {
			continue // dealt with meanwhile
		}
		if mt.EntryID == 0 {
			if err := m.Store.FailMatch(ctx, j.UserID, mt.ID, "the entry is in the Trash"); err != nil {
				return err
			}
			continue
		}
		todo = append(todo, mt)
	}
	return m.matchAnime(ctx, j.UserID, todo)
}

// matchAnime searches AniList for pending anime works, all titles in one
// request, then the other titles of those the title didn't settle in
// another, and decides each.
func (m *Matcher) matchAnime(ctx context.Context, userID int64, ms []store.Match) error {
	if len(ms) == 0 {
		return nil
	}
	a := m.aniList()
	if a == nil {
		for _, mt := range ms {
			if err := m.Store.SetMatchReview(ctx, userID, mt.ID, nil, NoProvider); err != nil {
				return err
			}
		}
		return nil
	}
	cands := make([][]store.MatchCandidate, len(ms))
	seen := make([]map[string]bool, len(ms))
	for i := range ms {
		seen[i] = map[string]bool{}
	}
	search := func(which []int, query func(store.Match) string) error {
		qs := make([]anilist.Query, len(which))
		for k, i := range which {
			qs[k] = anilist.Query{Type: ms[i].Type, Text: query(ms[i])}
		}
		found, err := a.SearchBatch(ctx, qs)
		if err != nil {
			return fmt.Errorf("anilist search: %w", err)
		}
		for k, i := range which {
			subject := SubjectOf(ms[i])
			for _, c := range found[k] {
				if seen[i][c.ID] {
					continue
				}
				seen[i][c.ID] = true
				mc := candidate(c)
				mc.Score = Score(subject, mc)
				cands[i] = append(cands[i], mc)
			}
			Rank(cands[i])
		}
		return nil
	}
	all := make([]int, len(ms))
	for i := range ms {
		all[i] = i
	}
	if err := search(all, func(mt store.Match) string { return mt.Title }); err != nil {
		return err
	}
	var again []int
	for i, mt := range ms {
		if !Decisive(cands[i]) && len(mt.Hints.AltTitles) > 0 {
			again = append(again, i)
		}
	}
	if len(again) > 0 {
		if err := search(again, func(mt store.Match) string { return mt.Hints.AltTitles[0] }); err != nil {
			return err
		}
	}
	for i, mt := range ms {
		var err error
		if mt.Type == "show" {
			err = m.decideAnimeShow(ctx, userID, mt, cands[i])
		} else {
			err = m.decide(ctx, userID, mt, cands[i])
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// decideAnimeShow queues the walk of a decisive best candidate (the walk
// job accepts it if the seasons map unambiguously), or leaves the show in
// review.
func (m *Matcher) decideAnimeShow(ctx context.Context, userID int64, mt store.Match, cands []store.MatchCandidate) error {
	if len(cands) > keepCandidates {
		cands = cands[:keepCandidates]
	}
	if !Decisive(cands) || mt.Hints.Uncertain {
		return m.Store.SetMatchReview(ctx, userID, mt.ID, cands, "")
	}
	if err := m.Store.SetMatchCandidates(ctx, userID, mt.ID, cands); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil // dealt with meanwhile
		}
		return err
	}
	return m.propose(ctx, userID, mt.ID, cands[0].ID, cands[0].Score, "auto")
}

// PickAnimeShow records the user's pick of an AniList entry for a show
// and queues the walk of its chain; the review page then shows the
// proposed seasons.
func (m *Matcher) PickAnimeShow(ctx context.Context, userID, matchID int64, id string, score float64) error {
	mt, err := m.Store.Match(ctx, userID, matchID)
	if err != nil {
		return err
	}
	if mt.Type != "show" || m.aniList() == nil {
		return store.ErrNotFound
	}
	switch mt.Status {
	case store.MatchPending, store.MatchReview, store.MatchFailed:
	default:
		return store.ErrNotFound
	}
	return m.propose(ctx, userID, matchID, id, score, "user")
}

func (m *Matcher) propose(ctx context.Context, userID, matchID int64, id string, score float64, by string) error {
	seed, err := strconv.ParseInt(id, 10, 64)
	if err != nil || seed <= 0 {
		return fmt.Errorf("bad AniList ID %q: %w", id, store.ErrNotFound)
	}
	if err := m.Store.SetAnimeProposal(ctx, userID, matchID, store.AnimeProposal{Seed: seed, Score: score, By: by}); err != nil {
		if errors.Is(err, store.ErrNotFound) && by == "auto" {
			return nil // dealt with meanwhile
		}
		return err
	}
	j := walkJob{UserID: userID, MatchID: matchID, Seed: seed}
	if by == "user" {
		return m.Queue.EnqueueNow(ctx, KindAnimeWalk, walkKey(matchID, seed), j)
	}
	return m.Queue.Enqueue(ctx, KindAnimeWalk, walkKey(matchID, seed), j, time.Time{})
}

// Walking reports whether the walk of a match's picked entry is still to
// run.
func (m *Matcher) Walking(ctx context.Context, matchID, seed int64) (bool, error) {
	return m.Queue.Pending(ctx, KindAnimeWalk, walkKey(matchID, seed))
}

func (m *Matcher) runWalk(ctx context.Context, payload json.RawMessage) error {
	var j walkJob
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
	p := mt.Proposal
	if p == nil || p.Seed != j.Seed {
		return nil // another entry was picked
	}
	// A walk saved before its outcome (left pending, or the user's pick
	// with no seasons left unaccepted) is walked again.
	if len(p.Chain) > 0 && mt.Status != store.MatchPending && (p.By != "user" || len(p.Seasons) > 0 || p.Error != "") {
		return nil // walked already
	}
	auto := p.By == "auto"
	switch {
	case auto && mt.Status != store.MatchPending,
		mt.Status != store.MatchPending && mt.Status != store.MatchReview && mt.Status != store.MatchFailed:
		return nil // dealt with meanwhile
	}
	a := m.aniList()
	if a == nil {
		return jobs.Permanent(errors.New("anilist not configured"))
	}
	ch, err := a.Walk(ctx, j.Seed)
	p.Error = "" // a walk done again says what this one found
	if errors.Is(err, provider.ErrNotFound) {
		p.Error = NotFound
		return m.proposed(ctx, j.UserID, mt, *p)
	}
	if err != nil {
		return err
	}
	if p.Chain, err = json.Marshal(ch); err != nil {
		return err
	}
	if len(ch.Seasons) == 0 {
		p.Error = NoSeasons
		return m.proposed(ctx, j.UserID, mt, *p)
	}
	seasons, err := m.Store.KeepSeasons(ctx, j.UserID, mt.ID)
	if err != nil {
		return err
	}
	p.Seasons, p.Sure = MapSeasons(mt.Title, seasons, ch)
	if mt.Hints.FromTMDB && !oneToOne(p.Seasons, len(ch.Seasons)) {
		p.Sure = false // TMDB split it differently: have it looked at
	}
	return m.proposed(ctx, j.UserID, mt, *p)
}

// proposed stores a walked proposal and accepts it when nothing is left
// to decide: the matching job's own pick if it's sure, the user's if the
// show has no seasons to map. Others go to review (a pending match the
// user picked an entry for, too). The job's walk of an entry the user
// picked while it ran is the user's.
func (m *Matcher) proposed(ctx context.Context, userID int64, mt store.Match, p store.AnimeProposal) error {
	if err := m.Store.SetAnimeProposal(ctx, userID, mt.ID, p); err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		_, err := m.userPick(ctx, userID, mt.ID, p) // or dealt with meanwhile
		return err
	}
	if p.Error == "" && (p.By == "auto" && p.Sure && !mt.Hints.Uncertain || p.By == "user" && len(p.Seasons) == 0) {
		_, err := m.acceptAnime(ctx, userID, mt.ID, p, p.By)
		if errors.Is(err, store.ErrNotFound) {
			_, err := m.userPick(ctx, userID, mt.ID, p) // or dealt with meanwhile
			return err
		}
		if !errors.Is(err, store.ErrWouldMerge) {
			return err
		}
	}
	return m.Store.SetMatchReview(ctx, userID, mt.ID, mt.Candidates, "")
}

// userPick hands the job's walk p over to the user's pick of the same
// entry, made while the walk ran (folding their walk into this one), and
// reports whether there was one.
func (m *Matcher) userPick(ctx context.Context, userID, matchID int64, p store.AnimeProposal) (bool, error) {
	if p.By != "auto" {
		return false, nil
	}
	now, err := m.Store.Match(ctx, userID, matchID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if now.Proposal == nil || now.Proposal.By != "user" || now.Proposal.Seed != p.Seed || len(now.Proposal.Chain) > 0 {
		return false, nil
	}
	p.By, p.Score = "user", now.Proposal.Score
	return true, m.proposed(ctx, userID, now, p)
}

// ErrStale is returned for seasons chosen on a proposal that has changed
// since (another entry picked), or that name seasons it doesn't have.
var ErrStale = errors.New("the proposed seasons changed")

// AcceptAnimeSeasons accepts the user's season mapping for a match's
// walked proposal of entry seed: seasons maps each of the imported
// show's seasons (work ID) to a chain season's AniList ID, or 0 for none.
// Seasons left out keep the proposal's mapping.
func (m *Matcher) AcceptAnimeSeasons(ctx context.Context, userID, matchID, seed int64, seasons map[int64]int64) (store.AcceptResult, error) {
	mt, err := m.Store.Match(ctx, userID, matchID)
	if err != nil {
		return store.AcceptResult{}, err
	}
	p := mt.Proposal
	if p == nil || p.Seed != seed || len(p.Chain) == 0 || p.Error != "" {
		return store.AcceptResult{}, ErrStale
	}
	var ch anilist.Chain
	if err := json.Unmarshal(p.Chain, &ch); err != nil {
		return store.AcceptResult{}, err
	}
	known := map[int64]bool{}
	for i, sm := range p.Seasons {
		known[sm.WorkID] = true
		if to, ok := seasons[sm.WorkID]; ok {
			if to != 0 && !ch.HasSeason(to) {
				return store.AcceptResult{}, ErrStale
			}
			p.Seasons[i] = store.SeasonMapping{WorkID: sm.WorkID, AniList: to, How: "user"}
		}
	}
	for w := range seasons {
		if !known[w] {
			return store.AcceptResult{}, ErrStale
		}
	}
	return m.acceptAnime(ctx, userID, matchID, *p, "user")
}

// acceptAnime accepts a walked proposal: the show becomes the chain's
// AniList show (store.AcceptAnimeMatch), and what it needs next is
// queued (refresh.AfterAnimeMatch).
func (m *Matcher) acceptAnime(ctx context.Context, userID, matchID int64, p store.AnimeProposal, by string) (store.AcceptResult, error) {
	var ch anilist.Chain
	if err := json.Unmarshal(p.Chain, &ch); err != nil {
		return store.AcceptResult{}, err
	}
	ac, err := store.AnimeChainFrom(&ch)
	if err != nil {
		return store.AcceptResult{}, err
	}
	seasons := map[int64]int64{}
	for _, sm := range p.Seasons {
		seasons[sm.WorkID] = sm.AniList
	}
	res, applied, err := m.Store.AcceptAnimeMatch(ctx, userID, matchID, ac, seasons, p.Seed, by, p.Score)
	if err != nil {
		return res, err
	}
	m.Log.Info("anime match accepted", "match", matchID, "anilist", p.Seed, "by", by, "show", res.WorkID, "merged", res.Merged)
	if m.Refresh != nil {
		if err := m.Refresh.AfterAnimeMatch(ctx, applied, &ch); err != nil {
			m.Log.Error("queueing after an anime chain", "work", res.WorkID, "err", err)
		}
	}
	return res, nil
}

// oneToOne reports whether a TMDB show's seasons map onto a chain of n
// seasons one to one: as many, each to a different entry.
func oneToOne(seasons []store.SeasonMapping, n int) bool {
	if len(seasons) != n {
		return false
	}
	seen := map[int64]bool{}
	for _, sm := range seasons {
		if sm.AniList == 0 || seen[sm.AniList] {
			return false
		}
		seen[sm.AniList] = true
	}
	return true
}

// MapSeasons maps an imported show's seasons onto a walked chain's: by
// the season's own title (from the lists) when it has one and it is like
// a chain season's English or romaji title (alone, after the show's
// title: "Final Season" is "<show> Final Season", or as the chain
// title's subtitle: "<show>: Second Arc"), else by number (the
// lists' season 2 is the chain's second season) when the chain has that
// many. Several seasons may map to one chain season (one long entry held
// what the lists split), and a season may map to none. sure reports
// whether the mapping can be accepted unseen: every season with passes
// is mapped by a title at least SeasonTitleSure and Margin ahead of any
// other chain season, or by number with no title given.
func MapSeasons(show string, seasons []store.KeepSeason, ch *anilist.Chain) (out []store.SeasonMapping, sure bool) {
	sure = true
	for _, k := range seasons {
		sm := store.SeasonMapping{WorkID: k.WorkID}
		if k.Title != "" {
			best, second, at := 0.0, 0.0, -1
			for i, e := range ch.Seasons {
				sim := seasonSimilarity(show, k.Title, e)
				if sim > best {
					best, second, at = sim, best, i
				} else if sim > second {
					second = sim
				}
			}
			if at >= 0 && best >= SeasonTitleMin {
				sm.AniList, sm.How, sm.Score = ch.Seasons[at].ID, "title", math.Round(best*100)/100
				sm.Sure = best >= SeasonTitleSure && best-second >= Margin-1e-9
			}
		}
		if sm.How == "" && k.Number >= 1 && k.Number <= len(ch.Seasons) {
			sm.AniList, sm.How = ch.Seasons[k.Number-1].ID, "number"
			sm.Sure = k.Title == ""
		}
		if len(k.Passes) > 0 && !sm.Sure {
			sure = false
		}
		out = append(out, sm)
	}
	return out, sure
}

// seasonSimilarity compares a season's title from the lists with a chain
// season's English and romaji titles: as it is, after the show's title,
// and against the chain title's subtitle (an arc is often named after a
// colon: "<show>: Second Arc").
func seasonSimilarity(show, title string, e anilist.Entry) float64 {
	best := 0.0
	for _, t := range []string{e.English, e.Romaji} {
		if t == "" {
			continue
		}
		best = max(best, TitleSimilarity(title, t), TitleSimilarity(show+" "+title, t))
		if sub := titles.Subtitle(t); sub != "" {
			best = max(best, TitleSimilarity(title, sub))
		}
	}
	return best
}
