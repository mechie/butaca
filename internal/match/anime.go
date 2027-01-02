package match

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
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
	NoTitle   = "no_title"   // the chain's first season has no title at all
)

// ChainNote is why a walked chain can't become a show
// (store.AnimeChainFrom refuses it): NoSeasons or NoTitle, or "" when it
// can. Proposals saved before a note existed are checked again with it.
func ChainNote(ch anilist.Chain) string {
	switch _, err := store.AnimeChainFrom(&ch); {
	case !errors.Is(err, store.ErrIncomplete):
		return ""
	case len(ch.Seasons) == 0:
		return NoSeasons
	}
	return NoTitle
}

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
		if m.userPicked(mt) {
			if err := m.walkPick(ctx, j.UserID, mt.ID); err != nil {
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
	// Titles go out with email addresses and URLs taken out, as other
	// searches' do (searchable); a title that held one goes to review.
	queries := make([][]string, len(ms))
	for i := range ms {
		queries[i] = searchable(&ms[i])
	}
	var search func(which []int, nth int) error
	search = func(which []int, nth int) error {
		if len(which) == 0 {
			return nil
		}
		qs := make([]anilist.Query, len(which))
		for k, i := range which {
			qs[k] = anilist.Query{Type: ms[i].Type, Text: queries[i][nth]}
		}
		found, err := a.SearchBatch(ctx, qs)
		if provider.Rejected(err) {
			// AniList turned the request down for what it asked: one
			// title at a time finds the one it won't take, which, as in
			// other searches, finds nothing.
			m.Log.Warn("anilist search rejected", "titles", len(which), "err", err)
			if len(which) == 1 {
				return nil
			}
			for _, i := range which {
				if err := search([]int{i}, nth); err != nil {
					return err
				}
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("anilist search: %w", err)
		}
		for k, i := range which {
			subject := SubjectOf(ms[i])
			for _, c := range titled(found[k]) {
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
	var first, again []int
	for i := range ms {
		if len(queries[i]) > 0 {
			first = append(first, i)
		}
	}
	if err := search(first, 0); err != nil {
		return err
	}
	for i := range ms {
		if !Decisive(cands[i]) && len(queries[i]) > 1 {
			again = append(again, i)
		}
	}
	if err := search(again, 1); err != nil {
		return err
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

// WholeShowInto is the entry an import of an anime show with no seasons to
// place merges into, for the user's pick of AniList entry id, as Accept's
// Into; 0 if there's none, or there are seasons, which are placed first.
func (m *Matcher) WholeShowInto(ctx context.Context, userID int64, mt store.Match, id string) (into int64, err error) {
	if !mt.Open() || mt.EntryID == 0 {
		return 0, nil
	}
	err = m.Shared.Together(ctx, func(ctx context.Context) error {
		seasons, err := m.Store.KeepSeasons(ctx, userID, mt.ID)
		if err != nil || len(seasons) > 0 {
			return err
		}
		if into, err = m.Store.OtherEntry(ctx, userID, mt.EntryID, mt.Type, "anilist", id); err != nil || into == 0 {
			return err
		}
		return m.Store.HoldMatch(ctx, userID, mt.ID, 0)
	})
	return into, err
}

func (m *Matcher) propose(ctx context.Context, userID, matchID int64, id string, score float64, by string) error {
	seed, err := strconv.ParseInt(id, 10, 64)
	if err != nil || seed <= 0 {
		return fmt.Errorf("bad AniList ID %q: %w", id, store.ErrNotFound)
	}
	err = m.Shared.Together(ctx, func(ctx context.Context) error {
		if err := m.Store.PickAnime(ctx, userID, matchID, seed, score, by); err != nil {
			return err
		}
		j := walkJob{UserID: userID, MatchID: matchID, Seed: seed}
		if by == "user" {
			return m.Queue.EnqueueNow(ctx, KindAnimeWalk, walkKey(matchID, seed), j)
		}
		return m.Queue.Enqueue(ctx, KindAnimeWalk, walkKey(matchID, seed), j, time.Time{})
	})
	if errors.Is(err, store.ErrNotFound) && by == "auto" {
		return nil // dealt with meanwhile
	}
	return err
}

// userPicked reports whether the user picked a pending match's AniList
// entry: there's nothing to search for, only its walk still to run, or to
// try again.
func (m *Matcher) userPicked(mt store.Match) bool {
	return mt.Type == "show" && mt.Proposal != nil && mt.Proposal.By == "user" && m.aniList() != nil
}

// walkPick queues the walk of the entry the user has picked for a pending
// match by now.
func (m *Matcher) walkPick(ctx context.Context, userID, matchID int64) error {
	return m.Shared.Together(ctx, func(ctx context.Context) error {
		mt, err := m.Store.Match(ctx, userID, matchID)
		if err != nil || mt.Status != store.MatchPending || !m.userPicked(mt) {
			return err // or dealt with meanwhile
		}
		j := walkJob{UserID: userID, MatchID: matchID, Seed: mt.Proposal.Seed}
		return m.Queue.EnqueueNow(ctx, KindAnimeWalk, walkKey(matchID, j.Seed), j)
	})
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
	// Walked already, a retry walks again (the chain is cached) and
	// decides from the passes as they are now.
	switch {
	case p.By == "auto" && mt.Status != store.MatchPending,
		mt.Status != store.MatchPending && mt.Status != store.MatchReview && mt.Status != store.MatchFailed:
		return nil // dealt with meanwhile
	}
	a := m.aniList()
	if a == nil {
		return jobs.Permanent(errors.New("anilist not configured"))
	}
	w := store.AnimeProposal{Seed: j.Seed}
	ch, err := a.Walk(ctx, j.Seed)
	if errors.Is(err, provider.ErrNotFound) {
		w.Error = NotFound
		return m.proposed(ctx, j.UserID, mt, w)
	}
	if err != nil {
		return err
	}
	if w.Chain, err = json.Marshal(ch); err != nil {
		return err
	}
	if w.Error = ChainNote(*ch); w.Error != "" {
		return m.proposed(ctx, j.UserID, mt, w)
	}
	seasons, err := m.Store.KeepSeasons(ctx, j.UserID, mt.ID)
	if err != nil {
		return err
	}
	w.Seasons, w.Sure = MapSeasons(mt.Title, seasons, ch)
	if mt.Hints.FromTMDB && !oneToOne(w.Seasons, len(ch.Seasons)) {
		w.Sure = false // TMDB split it differently: have it looked at
	}
	return m.proposed(ctx, j.UserID, mt, w)
}

// proposed fills in walk w on the match's proposal and accepts it when
// nothing is left to decide: the matching job's own pick if it's sure,
// the user's if the show has no seasons to map. Others go to review.
// Whoever picked the entry when the walk is stored owns it. A pick made
// meanwhile queues this walk again (a pick of the same entry moves the
// running job up, which then runs again), so a stale step just stops.
func (m *Matcher) proposed(ctx context.Context, userID int64, mt store.Match, w store.AnimeProposal) error {
	p, err := m.Store.SetAnimeWalk(ctx, userID, mt.ID, w)
	if errors.Is(err, store.ErrNotFound) {
		return nil // another entry picked, or dealt with meanwhile
	}
	if err != nil {
		return err
	}
	if p.Error == "" && (p.By == "auto" && p.Sure && !mt.Hints.Uncertain || p.By == "user" && len(p.Seasons) == 0) {
		res, err := m.acceptAnime(ctx, userID, mt.ID, p, p.By)
		if errors.Is(err, store.ErrNotFound) {
			return nil // picked again meanwhile
		}
		// An accept that would merge, for the user to say so: review.
		if err != nil && !errors.Is(err, store.ErrWouldMerge) || err == nil && res.Into == 0 {
			return err
		}
	}
	return m.Store.SetMatchReview(ctx, userID, mt.ID, mt.Candidates, "")
}

// ErrStale is returned for seasons chosen on a proposal that has changed
// since (another entry picked), or that name seasons it doesn't have.
var ErrStale = errors.New("the proposed seasons changed")

// AcceptAnimeSeasons accepts the user's season mapping for a match's
// walked proposal of entry seed: seasons maps each of the imported
// show's seasons (work ID) to a chain season's AniList ID, or 0 for none.
// Seasons left out keep the proposal's mapping. Nothing merges yet if the
// user has the show (Accepted.Into).
func (m *Matcher) AcceptAnimeSeasons(ctx context.Context, userID, matchID, seed int64, seasons map[int64]int64) (Accepted, error) {
	mt, err := m.Store.Match(ctx, userID, matchID)
	if err != nil {
		return Accepted{}, err
	}
	p := mt.Proposal
	if p == nil || p.Seed != seed || len(p.Chain) == 0 || p.Error != "" {
		return Accepted{}, ErrStale
	}
	var ch anilist.Chain
	if err := json.Unmarshal(p.Chain, &ch); err != nil {
		return Accepted{}, err
	}
	if ChainNote(ch) != "" {
		return Accepted{}, ErrStale
	}
	known := map[int64]bool{}
	for i, sm := range p.Seasons {
		known[sm.WorkID] = true
		if to, ok := seasons[sm.WorkID]; ok {
			if to != 0 && !ch.HasSeason(to) {
				return Accepted{}, ErrStale
			}
			p.Seasons[i] = store.SeasonMapping{WorkID: sm.WorkID, AniList: to, How: "user"}
		}
	}
	for w := range seasons {
		if !known[w] {
			return Accepted{}, ErrStale
		}
	}
	return m.acceptAnime(ctx, userID, matchID, *p, "user")
}

// acceptAnime accepts a walked proposal: the show becomes the chain's
// AniList show (store.AcceptAnimeMatch), and what it needs next is
// queued (refresh.AfterAnimeMatch). By the user, who has the show, only that
// one gets what the walk found. ErrNotFound: another entry is picked by now.
func (m *Matcher) acceptAnime(ctx context.Context, userID, matchID int64, p store.AnimeProposal, by string) (Accepted, error) {
	var ch anilist.Chain
	if err := json.Unmarshal(p.Chain, &ch); err != nil {
		return Accepted{}, err
	}
	ac, err := store.AnimeChainFrom(&ch)
	if err != nil {
		return Accepted{}, err
	}
	seasons := map[int64]int64{}
	for _, sm := range p.Seasons {
		seasons[sm.WorkID] = sm.AniList
	}
	var res Accepted
	err = m.Shared.Together(ctx, func(ctx context.Context) error {
		mt, err := m.Store.Match(ctx, userID, matchID)
		if err != nil {
			return err
		}
		if mt.Proposal == nil || mt.Proposal.Seed != p.Seed {
			return store.ErrNotFound
		}
		var applied store.ChainApplied
		if by == "user" && mt.Open() && mt.EntryID != 0 {
			if res, applied, err = m.chainInto(ctx, userID, mt.EntryID, ac, seasons); err != nil {
				return err
			}
		}
		if res.Into != 0 {
			if err := m.Store.HoldMatch(ctx, userID, matchID, p.Seed); err != nil {
				return err
			}
		} else if res.AcceptResult, applied, err = m.Store.AcceptAnimeMatch(ctx, userID, matchID, ac, seasons, p.Seed, by, p.Score); err != nil {
			return err
		}
		if m.Refresh == nil {
			return nil
		}
		return m.Refresh.AfterAnimeMatch(ctx, applied, &ch)
	})
	if err != nil || res.Into != 0 {
		return res, err
	}
	m.Log.Info("anime match accepted", "match", matchID, "anilist", p.Seed, "by", by, "show", res.WorkID, "merged", res.Merged)
	m.removeCover(res.AcceptResult)
	return res, nil
}

// chainInto is the user's other entry for the show of chain ch, if they have
// one (Accepted.Into), with the chain stored on it, as its own walk would, so
// that it has the seasons that seasons says the import's are.
func (m *Matcher) chainInto(ctx context.Context, userID, entryID int64, ch store.AnimeChain, seasons map[int64]int64) (res Accepted, applied store.ChainApplied, err error) {
	id, err := m.Store.ChainEntry(ctx, userID, entryID, ch)
	if err != nil || id == 0 {
		return res, applied, err
	}
	show, err := m.Store.Entry(ctx, userID, id)
	if err != nil {
		return res, applied, err
	}
	if applied, err = m.Shared.ApplyAnimeChain(ctx, show.Work.ID, ch); err != nil {
		return res, applied, err
	}
	// Two shows of the chain are one by now, and so are the entries.
	if res.Into, err = m.Store.ChainEntry(ctx, userID, entryID, ch); err != nil {
		return res, applied, err
	}
	if show, err = m.Store.Entry(ctx, userID, res.Into); err != nil {
		return res, applied, err
	}
	at := map[int64]int64{} // the chain's are numbered in its order
	for _, w := range show.Seasons {
		if !w.IsCustom && w.SortIndex >= 1 && w.SortIndex <= len(ch.Seasons) {
			at[ch.Seasons[w.SortIndex-1].AniList] = w.ID
		}
	}
	res.Seasons = map[int64]int64{}
	for season, entry := range seasons {
		res.Seasons[season] = at[entry]
	}
	return res, applied, nil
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

// MapMerged says which season of the kept show each of a merge's is: the
// one of the same name, whatever each has of the show's in it, else, as
// AniList's numbers are its own, the one it aired as or in (airedIn), else
// of the same number, else none (0). The page has them picked already, so a
// name that's only near doesn't count.
func MapMerged(m store.EntriesMerge) map[int64]int64 {
	var shows []string
	for _, w := range []store.Work{m.Keep.Work, m.From.Work} {
		for _, t := range []string{w.Title, w.OriginalTitle} {
			shows = append(shows, titles.Fold(t), titles.Fold(titles.Subtitle(t)))
		}
	}
	slices.SortFunc(shows, func(a, b string) int { return len(b) - len(a) })
	// names are what a season is called besides the show.
	names := func(w store.Work) (out []string) {
		for _, t := range []string{titles.Fold(w.Title), titles.Fold(w.OriginalTitle)} {
			for _, show := range shows {
				if rest, ok := strings.CutPrefix(t+" ", show+" "); ok && show != "" {
					t = titles.Fold(rest)
					break
				}
			}
			if t != "" && !w.IsCustom {
				out = append(out, t)
			}
		}
		return out
	}
	out := map[int64]int64{}
	for _, x := range m.Seasons {
		own := names(x.Work)
		var same []int64
		for _, k := range m.Keep.Seasons {
			if slices.ContainsFunc(names(k), func(n string) bool { return slices.Contains(own, n) }) {
				same = append(same, k.ID)
			}
		}
		switch {
		case len(same) == 1:
			out[x.Work.ID] = same[0]
		case m.AcrossAniList():
			out[x.Work.ID] = cmp.Or(airedIn(m.Keep.Seasons, x.Work), m.Numbered(x.Work))
		default:
			out[x.Work.ID] = m.Numbered(x.Work)
		}
	}
	return out
}

// airedIn is the season w aired as, or as a part of, by when it started:
// the nearest, as two providers may say it started some weeks apart, else
// the last that had by then, as one splits what another has as one, but
// not the last of several if it started over a year before: w is newer than
// all there is. A lone one may be all that the other splits over years. 0:
// it's newer, no month is known, or it's from before them all.
func airedIn(seasons []store.Work, w store.Work) (id int64) {
	const apart = 45 * 24 * time.Hour
	const split = 365*24*time.Hour + apart
	start := func(w store.Work) time.Time {
		d := w.ReleaseDate
		if d.Month() == 0 {
			return time.Time{}
		}
		return time.Date(d.Year(), time.Month(d.Month()), max(d.Day(), 1), 0, 0, 0, 0, time.UTC)
	}
	var in int64
	var last time.Time
	began, nearest := start(w), apart+1
	followed := false
	if began.IsZero() {
		return 0
	}
	for _, k := range seasons {
		at := start(k)
		if off := at.Sub(began).Abs(); off < nearest {
			id, nearest = k.ID, off
		}
		if at.After(began) {
			followed = true
		} else if at.After(last) {
			in, last = k.ID, at
		}
	}
	if len(seasons) > 1 && !followed && began.Sub(last) > split {
		in = 0
	}
	return cmp.Or(id, in)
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
