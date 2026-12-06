package refresh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
	"github.com/mechie/butaca/internal/store"
)

// KindWalk walks an anime show's AniList chain and stores its seasons.
const KindWalk = "anilist_walk"

type walkJob struct {
	WorkID int64 `json:"work_id"`
	Fresh  bool  `json:"fresh,omitempty"` // skip the per-entry cache
}

// KindAnimeMoves moves TMDB shows and films that are anime to AniList
// (internal/match handles it: it matches them as it does imported
// anime). It runs daily, and soon after a TMDB show or film is added.
const KindAnimeMoves = "anime_off_tmdb"

const movesAfterAdd = time.Minute

// QueueAnimeMoves schedules a run of KindAnimeMoves after delay.
func (r *Refresher) QueueAnimeMoves(ctx context.Context, delay time.Duration) error {
	if r.AniList == nil {
		return nil
	}
	return r.Queue.Enqueue(ctx, KindAnimeMoves, "tmdb", struct{}{}, r.now().Add(delay))
}

// AfterAdd queues what a newly added provider work needs next: its
// series' other entries, an anime show's other seasons, an anime's links
// to TMDB and IMDb, and a check that a TMDB show or film isn't anime.
func (r *Refresher) AfterAdd(ctx context.Context, source, typ string, workID int64) error {
	if err := r.queueSeries(ctx, source, workID); err != nil {
		return err
	}
	if typ != "show" && typ != "movie" {
		return nil
	}
	if source == "tmdb" {
		return r.QueueAnimeMoves(ctx, movesAfterAdd)
	}
	if source != "anilist" {
		return nil
	}
	if err := r.queueLinks(ctx, linksAfterAdd); err != nil {
		return err
	}
	if typ != "show" || r.AniList == nil {
		return nil
	}
	return r.Queue.Enqueue(ctx, KindWalk, workKey(workID), walkJob{WorkID: workID}, time.Time{})
}

// Rewalk walks an anime show's chain again now, past the cache: the
// user asked for its latest seasons.
func (r *Refresher) Rewalk(ctx context.Context, workID int64) error {
	return r.Queue.EnqueueNow(ctx, KindWalk, workKey(workID), walkJob{WorkID: workID, Fresh: true})
}

// Walking reports whether a work's season walk is still to run.
func (r *Refresher) Walking(ctx context.Context, workID int64) (bool, error) {
	return r.Queue.Pending(ctx, KindWalk, workKey(workID))
}

func (r *Refresher) walk(ctx context.Context, payload json.RawMessage) error {
	var j walkJob
	if err := json.Unmarshal(payload, &j); err != nil {
		return jobs.Permanent(err)
	}
	if r.AniList == nil {
		return jobs.Permanent(errors.New("anilist not configured"))
	}
	w, err := r.Store.Work(ctx, j.WorkID, "anilist")
	if errors.Is(err, store.ErrNotFound) {
		return nil // merged into another show meanwhile
	}
	if err != nil {
		return err
	}
	seed, err := strconv.ParseInt(w.SourceID, 10, 64)
	if err != nil || w.Type != "show" {
		return jobs.Permanent(fmt.Errorf("work %d is not an AniList show", w.ID))
	}
	if j.Fresh {
		ctx = provider.Fresh(ctx)
	}
	ch, err := r.AniList.Walk(ctx, seed)
	if errors.Is(err, provider.ErrNotFound) {
		return jobs.Permanent(err)
	}
	if err != nil {
		return err
	}
	if !ch.HasSeason(seed) {
		snapshot, err := json.Marshal(ch)
		if err != nil {
			return err
		}
		// Picked as a show, but a recut or film in its chain: it stays a
		// show of its own.
		r.Log.Info("anime walk: the picked entry isn't a season of its chain", "work", w.ID, "anilist", seed)
		return r.Store.SetAnimeChainSnapshot(ctx, w.ID, snapshot, ch.Open)
	}
	ac, err := StoreChain(ch)
	if err != nil {
		return err
	}
	res, err := r.Store.ApplyAnimeChain(ctx, w.ID, ac)
	if err != nil {
		return err
	}
	if len(res.Merged) > 0 {
		r.Log.Info("anime walk: merged shows", "into", res.ShowID, "merged", res.Merged)
	}
	return r.AfterChain(ctx, res, ch)
}

// StoreChain turns a walked chain with seasons into what the store keeps:
// seasons titled and numbered in order, the root naming the show, the
// films, and the walk itself as the show's snapshot.
func StoreChain(ch *anilist.Chain) (store.AnimeChain, error) {
	if len(ch.Seasons) == 0 {
		return store.AnimeChain{}, errors.New("anime chain without seasons")
	}
	snapshot, err := json.Marshal(ch)
	if err != nil {
		return store.AnimeChain{}, err
	}
	ac := store.AnimeChain{Open: ch.Open, Snapshot: snapshot}
	for i, e := range ch.Seasons {
		ce := chainEntry(e)
		ce.Title = ch.SeasonTitle(i)
		ac.Seasons = append(ac.Seasons, ce)
	}
	ac.Root = chainEntry(ch.Seasons[0])
	for _, e := range ch.Films {
		ac.Films = append(ac.Films, chainEntry(e))
	}
	return ac, nil
}

// AfterChain queues what a stored chain needs next: the show's cover
// (the root's), if it has none or was newly keyed by the root, and a
// fetch of each film without a snapshot, which brings its description
// and, for a new one, its cover.
func (r *Refresher) AfterChain(ctx context.Context, res store.ChainApplied, ch *anilist.Chain) error {
	if res.ShowID == 0 {
		return nil
	}
	if r.Covers != nil && res.NeedsCover && len(ch.Seasons) > 0 && ch.Seasons[0].Cover != "" {
		if err := r.QueueCover(ctx, res.ShowID, ch.Seasons[0].Cover, "anilist"); err != nil {
			return err
		}
	}
	for _, e := range ch.Films {
		if id := res.Unfetched[e.ID]; id != 0 {
			if err := r.Queue.Enqueue(ctx, KindRefresh, workKey(id), refreshJob{id, "anilist"}, time.Time{}); err != nil {
				return err
			}
		}
	}
	return nil
}

func chainEntry(e anilist.Entry) store.ChainEntry {
	title, original := e.Titles()
	return store.ChainEntry{AniList: e.ID, Mal: e.MalID, Title: title, OriginalTitle: original, ReleaseDate: e.Start}
}
