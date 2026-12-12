package refresh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// KindEpisodes fetches a TMDB show's seasons' episodes, one request per
// season, for how long each season is (works.minutes and friends).
const KindEpisodes = "tmdb_episodes"

// Episodes is what the episodes job needs of tmdb.Source.
type Episodes interface {
	Episodes(ctx context.Context, id string, n int) (json.RawMessage, error)
}

type episodesJob struct {
	WorkID int64 `json:"work_id"`
}

// noEpisodes is stored for a season TMDB doesn't have (any more), so it
// isn't asked for again until the show's next refresh.
var noEpisodes = json.RawMessage(`{"episodes":[]}`)

func (r *Refresher) episodesSource() Episodes {
	src, _ := r.source("tmdb").(Episodes)
	return src
}

// queueEpisodes queues the episodes fetch of a TMDB show at at.
func (r *Refresher) queueEpisodes(ctx context.Context, workID int64, at time.Time) error {
	if r.episodesSource() == nil {
		return nil
	}
	return r.Queue.Enqueue(ctx, KindEpisodes, workKey(workID), episodesJob{workID}, at)
}

func (r *Refresher) episodes(ctx context.Context, payload json.RawMessage) error {
	var j episodesJob
	if err := json.Unmarshal(payload, &j); err != nil {
		return jobs.Permanent(err)
	}
	src := r.episodesSource()
	if src == nil {
		return jobs.Permanent(errors.New("tmdb not configured"))
	}
	w, err := r.Shared.Work(ctx, j.WorkID, "tmdb")
	if errors.Is(err, store.ErrNotFound) || (err == nil && (w.SourceID == "" || w.Type != "show")) {
		return jobs.Permanent(fmt.Errorf("work %d gone or not a TMDB show", j.WorkID))
	}
	if err != nil {
		return err
	}
	seasons, err := r.Shared.Seasons(ctx, w.ID)
	if err != nil {
		return err
	}
	var errs []error
	for _, se := range seasons {
		if err := ctx.Err(); err != nil {
			return err
		}
		eps, err := src.Episodes(provider.Fresh(ctx), w.SourceID, se.Number)
		if errors.Is(err, provider.ErrNotFound) {
			eps, err = noEpisodes, nil
		}
		if err == nil {
			err = r.Shared.SetSeasonEpisodes(ctx, se.WorkID, eps)
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) { // gone, or moved to AniList
			errs = append(errs, fmt.Errorf("season %s/%d: %w", w.SourceID, se.Number, err))
		}
	}
	return errors.Join(errs...)
}
