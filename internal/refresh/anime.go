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

// rewalkEvery is how often a show with something still airing, announced
// or unknown is walked again.
const rewalkEvery = 7 * 24 * time.Hour

type walkJob struct {
	WorkID int64 `json:"work_id"`
	Fresh  bool  `json:"fresh,omitempty"` // skip the per-entry cache
}

// AfterAdd queues what a newly added provider work needs next: an anime
// show's other seasons.
func (r *Refresher) AfterAdd(ctx context.Context, source, typ string, workID int64) error {
	if source != "anilist" || typ != "show" || r.AniList == nil {
		return nil
	}
	return r.Queue.Enqueue(ctx, KindWalk, workKey(workID), walkJob{WorkID: workID}, time.Time{})
}

// Walking reports whether a work's season walk is still to run.
func (r *Refresher) Walking(ctx context.Context, workID int64) (bool, error) {
	return r.Queue.Pending(ctx, KindWalk, workKey(workID))
}

// scheduleWalks queues a fresh walk for each anime show whose last walk
// left something open and is a week old, or that was never walked.
func (r *Refresher) scheduleWalks(ctx context.Context) error {
	if r.AniList == nil {
		return nil
	}
	now := r.now()
	shows, err := r.Store.AnimeShowsToWalk(ctx, now.Add(-rewalkEvery))
	if err != nil {
		return err
	}
	for i, w := range shows {
		// A walk is a few requests; space them out.
		at := now.Add(time.Duration(i) * time.Minute)
		if err := r.Queue.Enqueue(ctx, KindWalk, workKey(w.ID), walkJob{WorkID: w.ID, Fresh: true}, at); err != nil {
			return err
		}
	}
	if len(shows) > 0 {
		r.Log.Info("refresh: queued anime walks", "shows", len(shows))
	}
	return nil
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
	return r.QueueChainCovers(ctx, res, ch)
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

// QueueChainCovers queues the covers a stored chain needs: the show's
// (the root's), if it has none or was newly keyed by the root, and the
// new films'.
func (r *Refresher) QueueChainCovers(ctx context.Context, res store.ChainApplied, ch *anilist.Chain) error {
	if r.Covers == nil || res.ShowID == 0 {
		return nil
	}
	if res.NeedsCover && len(ch.Seasons) > 0 && ch.Seasons[0].Cover != "" {
		if err := r.QueueCover(ctx, res.ShowID, ch.Seasons[0].Cover, "anilist"); err != nil {
			return err
		}
	}
	for _, e := range ch.Films {
		if id := res.NewFilms[e.ID]; id != 0 && e.Cover != "" {
			if err := r.QueueCover(ctx, id, e.Cover, "anilist"); err != nil {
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
