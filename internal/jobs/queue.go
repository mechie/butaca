package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mechie/butaca/internal/db"
)

// Queue is the jobs table. One Runner per process works through it.
type Queue struct {
	DB  *sql.DB
	Now func() time.Time // time.Now if nil

	wakeOnce sync.Once
	wake     chan struct{}
}

// woken is the channel that wakes the runner, made on first use so a
// job enqueued before Run starts is never missed or raced over.
func (q *Queue) woken() chan struct{} {
	q.wakeOnce.Do(func() { q.wake = make(chan struct{}, 1) })
	return q.wake
}

func (q *Queue) now() time.Time {
	if q.Now != nil {
		return q.Now()
	}
	return time.Now()
}

// Enqueue adds a job to run at or after runAfter (now if zero). If the
// same kind and key is already pending, nothing changes: a work needs
// one refresh, not three.
func (q *Queue) Enqueue(ctx context.Context, kind, key string, payload any, runAfter time.Time) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if runAfter.IsZero() {
		runAfter = q.now()
	}
	_, err = q.DB.ExecContext(ctx, `INSERT INTO jobs (kind, key, payload, run_after) VALUES (?, ?, ?, ?)
		ON CONFLICT (kind, key) WHERE done_at IS NULL DO NOTHING`,
		kind, key, string(b), db.Time(runAfter))
	if err == nil {
		q.poke()
	}
	return err
}

// poke wakes the runner, if one is waiting, to look for due jobs.
func (q *Queue) poke() {
	select {
	case q.woken() <- struct{}{}:
	default:
	}
}

// Pending reports whether a job of this kind and key is waiting to run
// (or being retried).
func (q *Queue) Pending(ctx context.Context, kind, key string) (bool, error) {
	var n int
	err := q.DB.QueryRowContext(ctx, `SELECT count(*) FROM jobs WHERE kind = ? AND key = ? AND done_at IS NULL`, kind, key).Scan(&n)
	return n > 0, err
}

// EnqueueNow adds a job to run now, or moves the pending one with the same
// kind and key up to now (e.g. waiting out a retry), with this payload and
// its attempts afresh: the user asked, and for this. One running then runs
// again.
func (q *Queue) EnqueueNow(ctx context.Context, kind, key string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = q.DB.ExecContext(ctx, `INSERT INTO jobs (kind, key, payload, run_after) VALUES (?, ?, ?, ?)
		ON CONFLICT (kind, key) WHERE done_at IS NULL DO UPDATE SET payload = excluded.payload, run_after = min(run_after, excluded.run_after), attempts = 0`,
		kind, key, string(b), db.Time(q.now()))
	if err == nil {
		q.poke()
	}
	return err
}

// State is the latest job of a kind and key.
type State struct {
	Pending   bool      // not done yet (maybe waiting to retry)
	Failed    bool      // gave up
	LastError string    // the latest attempt's error, if it failed
	Succeeded time.Time // when one last did; zero: never
}

// Latest returns the state of the newest job with this kind and key; ok
// is false if there is none.
func (q *Queue) Latest(ctx context.Context, kind, key string) (st State, ok bool, err error) {
	var succeeded string
	err = q.DB.QueryRowContext(ctx, `SELECT done_at IS NULL, failed, coalesce(last_error, ''),
			coalesce((SELECT max(done_at) FROM jobs WHERE kind = ?1 AND key = ?2 AND NOT failed), '')
		FROM jobs WHERE kind = ?1 AND key = ?2 ORDER BY id DESC LIMIT 1`, kind, key).Scan(&st.Pending, &st.Failed, &st.LastError, &succeeded)
	if errors.Is(err, sql.ErrNoRows) {
		return st, false, nil
	}
	if err == nil && succeeded != "" {
		st.Succeeded, err = time.Parse(db.TimeLayout, succeeded)
	}
	return st, err == nil, err
}

// Handler does one job. Returning Permanent(err) gives up at once.
type Handler func(ctx context.Context, payload json.RawMessage) error

type permanent struct{ error }

func (p permanent) Unwrap() error { return p.error }

// Permanent marks an error that retrying won't fix.
func Permanent(err error) error { return permanent{err} }

// Runner runs due jobs one at a time.
type Runner struct {
	Queue    *Queue
	Handlers map[string]Handler
	Log      *slog.Logger
	// Every is how often it looks for due jobs when nothing wakes it.
	Every time.Duration
	// MaxAttempts before a job is given up (marked failed).
	MaxAttempts int
	// Ran, if set, is called after each job, however it went.
	Ran func()

	pass atomic.Int64 // when Run last finished a job or a look for one (Unix ns)
}

// LastPass is when Run last finished a job or a look for due ones; zero
// before it starts. A runner stuck in a job, or no longer running, stops
// moving it.
func (r *Runner) LastPass() time.Time {
	ns := r.pass.Load()
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

func (r *Runner) passed() { r.pass.Store(r.Queue.now().UnixNano()) }

// retryDelay grows from a minute to a day.
func retryDelay(attempts int) time.Duration {
	d := time.Minute << (2 * min(attempts-1, 6)) // 1m, 4m, 16m, ~1h, ~4h, ~17h, then a day
	return min(d, 24*time.Hour)
}

// Run works until ctx is done.
func (r *Runner) Run(ctx context.Context) {
	every := r.Every
	if every == 0 {
		every = time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		for {
			ran, err := r.RunOne(ctx)
			r.passed()
			if err != nil && ctx.Err() == nil {
				r.Log.Error("jobs: queue", "err", err)
			}
			if ran && r.Ran != nil {
				r.Ran()
			}
			if !ran || ctx.Err() != nil {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-r.Queue.woken():
		}
	}
}

// RunOne runs the next due job, if any, and reports whether it ran one.
// The attempt is counted before the handler starts, so a job that takes the
// whole process down (out of memory, say) backs off like any other failure
// and eventually gives up, instead of running again on every restart.
func (r *Runner) RunOne(ctx context.Context) (bool, error) {
	q := r.Queue
	now := q.now()
	var (
		id       int64
		kind     string
		payload  string
		attempts int
		runAfter string
	)
	err := q.DB.QueryRowContext(ctx, `SELECT id, kind, payload, attempts, run_after FROM jobs
		WHERE done_at IS NULL AND run_after <= ? ORDER BY run_after, id LIMIT 1`,
		db.Time(now)).Scan(&id, &kind, &payload, &attempts, &runAfter)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	maxAttempts := r.MaxAttempts
	if maxAttempts == 0 {
		maxAttempts = 8
	}
	if attempts >= maxAttempts {
		// Failures give up as they happen, so these attempts never finished.
		err = fmt.Errorf("the process stopped during all %d attempts", attempts)
		r.Log.Warn("jobs: giving up", "kind", kind, "id", id, "attempts", attempts, "err", err)
		_, err = q.DB.ExecContext(ctx, `UPDATE jobs SET done_at = ?, failed = 1, last_error = ? WHERE id = ?`,
			db.Time(now), err.Error(), id)
		return true, err
	}
	attempts++
	retryAt := func() string { return db.Time(q.now().Add(retryDelay(attempts))) }
	// A job asked for again while it ran (EnqueueNow) has its attempts
	// reset: it runs again rather than ending with this run.
	if _, err = q.DB.ExecContext(ctx, `UPDATE jobs SET attempts = ?, run_after = ? WHERE id = ?`, attempts, retryAt(), id); err != nil {
		return false, err
	}
	h, ok := r.Handlers[kind]
	if !ok {
		err = Permanent(fmt.Errorf("no handler for %q", kind))
	} else {
		err = h(ctx, json.RawMessage(payload))
	}
	if ctx.Err() != nil {
		// Shutting down isn't the job's fault: leave it as it was for next time.
		_, undoErr := q.DB.ExecContext(context.WithoutCancel(ctx), `UPDATE jobs SET attempts = ?, run_after = ? WHERE id = ? AND attempts = ?`, attempts-1, runAfter, id, attempts)
		return false, errors.Join(ctx.Err(), undoErr)
	}
	ts := db.Time(q.now())
	var perm permanent
	switch {
	case err == nil:
		_, err = q.DB.ExecContext(ctx, `UPDATE jobs SET done_at = ?, last_error = NULL WHERE id = ? AND attempts = ?`, ts, id, attempts)
	case errors.As(err, &perm) || attempts >= maxAttempts:
		r.Log.Warn("jobs: giving up", "kind", kind, "id", id, "attempts", attempts, "err", err)
		_, err = q.DB.ExecContext(ctx, `UPDATE jobs SET done_at = ?, failed = 1, last_error = ? WHERE id = ? AND attempts = ?`,
			ts, err.Error(), id, attempts)
	default:
		r.Log.Info("jobs: will retry", "kind", kind, "id", id, "attempts", attempts, "err", err)
		_, err = q.DB.ExecContext(ctx, `UPDATE jobs SET last_error = ?, run_after = ? WHERE id = ? AND attempts = ?`,
			err.Error(), retryAt(), id, attempts)
	}
	return true, err
}

// Prune deletes jobs finished more than a month ago.
func (q *Queue) Prune(ctx context.Context) (int64, error) {
	res, err := q.DB.ExecContext(ctx, `DELETE FROM jobs WHERE done_at IS NOT NULL AND done_at < ?`,
		db.Time(q.now().Add(-30*24*time.Hour)))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
