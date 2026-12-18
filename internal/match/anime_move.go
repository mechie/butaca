package match

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// Anime on TMDB. A TMDB show or film whose snapshot says Japanese
// animation is moved to AniList (store.QueueAnimeMoves; the job is
// KindAnimeMoves). Wikidata names its AniList entry when it
// can: a film is then accepted, a show's chain walked and its TMDB
// seasons mapped onto it as an import's are, accepted only if the
// mapping is sure and one to one (TMDB often splits a show otherwise).
// Otherwise its titles are searched on AniList like an imported anime's.
// Either way what isn't sure waits in review. See docs/decisions.md, "Moving anime off TMDB".

// KindAnimeMoves moves TMDB shows and films that are anime to AniList.
// It runs daily, and soon after a TMDB show or film is added
// (refresh.Refresher.AnimeMoves).
const KindAnimeMoves = "anime_off_tmdb"

// QueueAnimeMoves queues a run of KindAnimeMoves at at, if AniList is
// configured.
func (m *Matcher) QueueAnimeMoves(ctx context.Context, at time.Time) error {
	if m.aniList() == nil {
		return nil
	}
	return m.Queue.Enqueue(ctx, KindAnimeMoves, "tmdb", struct{}{}, at)
}

// movesPerRun caps the works a run looks at: each may take a Wikidata
// query (one every 5 s).
const movesPerRun = 20

func (m *Matcher) runMoves(ctx context.Context, _ json.RawMessage) error {
	if m.aniList() == nil {
		return nil
	}
	moves, err := m.Shared.QueueAnimeMoves(ctx, movesPerRun)
	if err != nil {
		return err
	}
	search := map[int64][]int64{} // user → matches to search for
	for _, mv := range moves {
		seed := m.wikidataSeed(ctx, mv)
		for _, um := range mv.Matches {
			if seed != "" {
				done, err := m.moveBySeed(ctx, um, mv.Type, seed)
				if err != nil {
					return err
				}
				if done {
					continue
				}
			}
			search[um.UserID] = append(search[um.UserID], um.MatchID)
		}
	}
	for user, ids := range search {
		for batch := range slices.Chunk(ids, animeBatch) {
			if err := m.Queue.Enqueue(ctx, KindAnime, batchKey(batch), animeJob{user, batch}, time.Time{}); err != nil {
				return err
			}
		}
	}
	if len(moves) > 0 {
		m.Log.Info("anime on TMDB: moving to AniList", "works", len(moves))
	}
	return nil
}

// wikidataSeed returns the AniList entry Wikidata links to a move's TMDB
// work, or "" (not linked, or Wikidata not there).
func (m *Matcher) wikidataSeed(ctx context.Context, mv store.AnimeMove) string {
	if m.Wikidata == nil {
		return ""
	}
	seed, err := m.Wikidata.AniListFor(ctx, mv.Type, mv.TMDB)
	if err != nil {
		m.Log.Warn("anime on TMDB: wikidata lookup failed; searching AniList instead", "work", mv.WorkID, "err", err)
		return ""
	}
	return seed
}

// moveBySeed starts moving a user's TMDB work to the AniList entry
// Wikidata named: a show's chain is walked (the walk job accepts or
// reviews it), a film accepted. done is false if AniList no longer has
// the film, sent it without a title, or accepting it would merge an
// import kept apart: it is searched for instead, and the search's own
// matching reviews it.
func (m *Matcher) moveBySeed(ctx context.Context, um store.UserMatch, typ, seed string) (done bool, err error) {
	if typ == "show" {
		return true, m.propose(ctx, um.UserID, um.MatchID, seed, 1, "auto")
	}
	_, err = m.Accept(ctx, um.UserID, um.MatchID, "anilist", seed, "auto", 1)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return true, nil // dealt with meanwhile
	case errors.Is(err, provider.ErrNotFound), errors.Is(err, store.ErrWouldMerge), errors.Is(err, store.ErrIncomplete):
		return false, nil
	}
	return true, err
}
