package refresh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// KindSeries reads a provider series (a Hardcover series, a TMDB
// collection) into its shared collection.
const KindSeries = "series_sync"

const (
	seriesOpenEvery = 7 * 24 * time.Hour  // an entry undated or to come
	seriesAllEvery  = 30 * 24 * time.Hour // everything else
	// memberGap spaces the fetches of a series' new entries (Discworld
	// has ~50), so searches made meanwhile aren't kept waiting.
	memberGap = 10 * time.Second
)

type seriesJob struct {
	Source string `json:"source"`
	ID     string `json:"id"`
}

func seriesKey(source, id string) string { return "series:" + source + ":" + id }

func seriesSlice(source string) string { return source + "-series" }

func (r *Refresher) seriesSource(id string) provider.SeriesSource {
	s, _ := r.source(id).(provider.SeriesSource)
	return s
}

// queueSeries reads a newly added work's series, unless it's a shared
// collection already.
func (r *Refresher) queueSeries(ctx context.Context, source string, workID int64) error {
	if r.seriesSource(source) == nil {
		return nil
	}
	id, err := r.Shared.UnsyncedSeries(ctx, workID, source)
	if err != nil || id == "" {
		return err
	}
	return r.Queue.Enqueue(ctx, KindSeries, seriesKey(source, id), seriesJob{source, id}, time.Time{})
}

// sweepSeries queues today's series reads for each source.
func (r *Refresher) sweepSeries(ctx context.Context) error {
	now := r.now()
	for _, source := range store.SeriesSources() {
		if r.seriesSource(source) == nil || !r.available(r.source(source)) {
			continue
		}
		ids, err := r.Shared.SeriesToSync(ctx, source, now.Add(-seriesOpenEvery), now.Add(-seriesAllEvery), fuzzy.DayOf(now))
		if err != nil {
			return err
		}
		err = spread(ctx, r, seriesSlice(source), ids, func(id string) (string, string, any) {
			return KindSeries, seriesKey(source, id), seriesJob{source, id}
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *Refresher) syncSeries(ctx context.Context, payload json.RawMessage) error {
	var j seriesJob
	if err := json.Unmarshal(payload, &j); err != nil {
		return jobs.Permanent(err)
	}
	src := r.seriesSource(j.Source)
	if src == nil {
		return jobs.Permanent(fmt.Errorf("no series from %q", j.Source))
	}
	sr, err := src.Series(provider.Fresh(ctx), j.ID)
	if errors.Is(err, provider.ErrNotFound) {
		return jobs.Permanent(err)
	}
	if err != nil {
		return err
	}
	res, err := r.Shared.ApplySeries(ctx, j.Source, j.ID, sr)
	if errors.Is(err, store.ErrIncomplete) {
		return jobs.Permanent(err) // sent with no name: read again at its next sync
	}
	if err != nil {
		return err
	}
	// Their snapshots, covers and descriptions.
	now := r.now()
	for i, id := range res.Unfetched {
		if err := r.Queue.Enqueue(ctx, KindRefresh, workKey(id), refreshJob{id, j.Source}, now.Add(time.Duration(i)*memberGap)); err != nil {
			return err
		}
	}
	return nil
}
