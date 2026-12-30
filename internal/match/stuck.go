package match

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/store"
)

// KindStuck finds pending matches that no job is left for, which would
// otherwise wait forever: those of an import nothing queued yet, or whose
// job gave up. It runs at startup and daily, and after an import from the
// command line.
const KindStuck = "match_stuck"

// QueueStuck queues a run of KindStuck. As a job it doesn't run beside
// another matching job, whose matches may be between two jobs.
func QueueStuck(ctx context.Context, q *jobs.Queue) error {
	return q.Enqueue(ctx, KindStuck, "all", struct{}{}, time.Time{})
}

// runStuck fails the matches whose job gave up, for the user to try
// again, and queues the others.
func (m *Matcher) runStuck(ctx context.Context, _ json.RawMessage) error {
	return m.Shared.Together(ctx, func(ctx context.Context) error {
		stuck, err := m.Shared.StuckMatches(ctx)
		if err != nil {
			return err
		}
		queue := map[int64][]store.QueuedMatch{}
		var errs []error
		for _, s := range stuck {
			if s.GaveUp != "" {
				errs = append(errs, m.Store.FailMatch(ctx, s.UserID, s.ID, s.GaveUp))
				continue
			}
			queue[s.UserID] = append(queue[s.UserID], s.QueuedMatch)
		}
		for user, ms := range queue {
			errs = append(errs, m.QueueMatches(ctx, user, ms))
		}
		if len(stuck) > 0 {
			m.Log.Info("matches left waiting without a job", "matches", len(stuck))
		}
		return errors.Join(errs...)
	})
}
