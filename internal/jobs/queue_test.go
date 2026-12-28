package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/db/dbtest"
)

func testQueue(t *testing.T) (*Queue, *time.Time) {
	t.Helper()
	d := dbtest.Migrated(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	return &Queue{DB: d, Now: func() time.Time { return now }}, &now
}

func TestQueue(t *testing.T) {
	t.Parallel()
	q, now := testQueue(t)
	ctx := t.Context()
	var got []int
	fail := 2
	r := &Runner{Queue: q, Log: slog.New(slog.DiscardHandler), MaxAttempts: 3, Handlers: map[string]Handler{
		"ok": func(_ context.Context, p json.RawMessage) error {
			var v struct{ N int }
			json.Unmarshal(p, &v)
			got = append(got, v.N)
			return nil
		},
		"flaky": func(context.Context, json.RawMessage) error {
			if fail > 0 {
				fail--
				return errors.New("try later")
			}
			return nil
		},
		"broken": func(context.Context, json.RawMessage) error { return Permanent(errors.New("never")) },
	}}
	run := func() bool {
		t.Helper()
		ran, err := r.RunOne(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return ran
	}

	q.Enqueue(ctx, "ok", "a", map[string]int{"N": 1}, time.Time{})
	q.Enqueue(ctx, "ok", "a", map[string]int{"N": 99}, time.Time{}) // same key: ignored
	q.Enqueue(ctx, "ok", "b", map[string]int{"N": 2}, now.Add(time.Hour))
	for run() {
	}
	if len(got) != 1 || got[0] != 1 {
		t.Fatalf("ran %v", got)
	}
	*now = now.Add(time.Hour)
	run()
	if len(got) != 2 {
		t.Errorf("scheduled job didn't run: %v", got)
	}
	// Done, the key can be queued again.
	q.Enqueue(ctx, "ok", "a", map[string]int{"N": 3}, time.Time{})
	run()
	if len(got) != 3 || got[2] != 3 {
		t.Errorf("requeue: %v", got)
	}

	// Retries back off, then succeed.
	q.Enqueue(ctx, "flaky", "x", nil, time.Time{})
	run()
	if run() {
		t.Error("retried without waiting")
	}
	*now = now.Add(retryDelay(1))
	run()
	*now = now.Add(retryDelay(2))
	run()
	var attempts int
	var done, failed int
	q.DB.QueryRow(`SELECT attempts, done_at IS NOT NULL, failed FROM jobs WHERE kind = 'flaky'`).Scan(&attempts, &done, &failed)
	if attempts != 3 || done != 1 || failed != 0 {
		t.Errorf("flaky: attempts %d done %d failed %d", attempts, done, failed)
	}

	// Permanent errors and unknown kinds give up at once.
	q.Enqueue(ctx, "broken", "y", nil, time.Time{})
	q.Enqueue(ctx, "unknown", "z", nil, time.Time{})
	run()
	run()
	var n int
	q.DB.QueryRow(`SELECT count(*) FROM jobs WHERE failed = 1 AND attempts = 1`).Scan(&n)
	if n != 2 {
		t.Errorf("%d permanently failed jobs, want 2", n)
	}

	*now = now.Add(31 * 24 * time.Hour)
	if n, err := q.Prune(ctx); err != nil || n != 6 {
		t.Errorf("pruned %d, %v", n, err)
	}
}

// A job that kills the process never gets to report back. Its attempts still
// count and it still waits between them, so restarts can't loop on it.
func TestJobThatKillsTheProcessGivesUp(t *testing.T) {
	t.Parallel()
	q, now := testQueue(t)
	ctx := t.Context()
	runs := 0
	r := &Runner{Queue: q, Log: slog.New(slog.DiscardHandler), MaxAttempts: 3, Handlers: map[string]Handler{
		"deadly": func(context.Context, json.RawMessage) error {
			runs++
			panic("killed")
		},
	}}
	crash := func() {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatal("handler didn't run")
			}
		}()
		r.RunOne(ctx)
	}
	q.Enqueue(ctx, "deadly", "x", nil, time.Time{})
	for attempt := 1; attempt <= 3; attempt++ {
		crash()
		if ran, err := r.RunOne(ctx); ran || err != nil { // the restart
			t.Fatalf("attempt %d: ran again at once (%v)", attempt, err)
		}
		*now = now.Add(retryDelay(attempt))
	}
	if ran, err := r.RunOne(ctx); !ran || err != nil {
		t.Fatalf("not given up: %v %v", ran, err)
	}
	if ran, _ := r.RunOne(ctx); ran || runs != 3 {
		t.Errorf("ran %d times, still running: %v", runs, ran)
	}
	st, ok, err := q.Latest(ctx, "deadly", "x")
	if err != nil || !ok || st.Pending || !st.Failed || st.LastError == "" || !st.Succeeded.IsZero() {
		t.Errorf("state %+v, %v, %v", st, ok, err)
	}
}

// Stopping the server isn't the job's fault: it costs no attempt or wait.
func TestShutdownLeavesTheJobAsItWas(t *testing.T) {
	t.Parallel()
	q, _ := testQueue(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	q.Enqueue(ctx, "slow", "x", nil, time.Time{})
	runs := 0
	r := &Runner{Queue: q, Log: slog.New(slog.DiscardHandler), Handlers: map[string]Handler{
		"slow": func(context.Context, json.RawMessage) error {
			runs++
			if runs == 1 {
				cancel()
				return errors.New("cancelled")
			}
			return nil
		},
	}}
	if _, err := r.RunOne(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	var attempts int
	var lastError *string
	q.DB.QueryRow(`SELECT attempts, last_error FROM jobs`).Scan(&attempts, &lastError)
	if attempts != 0 || lastError != nil {
		t.Errorf("attempts %d, last error %v", attempts, lastError)
	}
	if ran, err := r.RunOne(t.Context()); !ran || err != nil || runs != 2 {
		t.Errorf("not due again: ran %v, %v, runs %d", ran, err, runs)
	}
}

func TestRetryDelay(t *testing.T) {
	t.Parallel()
	prev := time.Duration(0)
	for a := 1; a <= 12; a++ {
		d := retryDelay(a)
		if d < prev || d > 24*time.Hour {
			t.Errorf("attempt %d: %v", a, d)
		}
		prev = d
	}
	if retryDelay(1) != time.Minute || retryDelay(20) != 24*time.Hour {
		t.Error(retryDelay(1), retryDelay(20))
	}
}

func TestEnqueueWhileRunStarts(t *testing.T) {
	t.Parallel()
	q, _ := testQueue(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const n = 20
	done := make(chan struct{}, n)
	r := &Runner{Queue: q, Log: slog.New(slog.DiscardHandler), Every: time.Hour, MaxAttempts: 1, Handlers: map[string]Handler{
		"ok": func(context.Context, json.RawMessage) error {
			done <- struct{}{}
			return nil
		},
	}}
	for i := range n {
		go func() {
			q.poke() // what Enqueue does last, without the database ordering it after Run's start
			if err := q.Enqueue(ctx, "ok", fmt.Sprint(i), nil, time.Time{}); err != nil {
				t.Error(err)
			}
		}()
	}
	go r.Run(ctx)
	for range n {
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("a job enqueued while the runner started was left waiting")
		}
	}
}

func TestRanAfterEachJob(t *testing.T) {
	t.Parallel()
	q, _ := testQueue(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ran := make(chan struct{}, 3)
	r := &Runner{Queue: q, Log: slog.New(slog.DiscardHandler), Every: time.Hour, MaxAttempts: 1, Handlers: map[string]Handler{
		"ok":   func(context.Context, json.RawMessage) error { return nil },
		"fail": func(context.Context, json.RawMessage) error { return errors.New("no") },
	}, Ran: func() { ran <- struct{}{} }}
	for _, kind := range []string{"ok", "fail"} {
		if err := q.Enqueue(ctx, kind, kind, nil, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	go r.Run(ctx)
	for range 2 {
		select {
		case <-ran:
		case <-time.After(10 * time.Second):
			t.Fatal("Ran wasn't called after a job")
		}
	}
	select {
	case <-ran:
		t.Error("Ran was called with no job run")
	case <-time.After(100 * time.Millisecond):
	}
}

// A job asked for again while it runs (EnqueueNow) runs again, with the
// new payload, instead of being marked done.
func TestEnqueueNowWhileRunning(t *testing.T) {
	t.Parallel()
	q, now := testQueue(t)
	ctx := t.Context()
	if err := q.Enqueue(ctx, "walk", "x", 0, time.Time{}); err != nil {
		t.Fatal(err)
	}
	// Each run but the last is asked for again while it runs, the second
	// after running past its retry time; more runs than MaxAttempts allows
	// one request.
	var got []int
	r := &Runner{Queue: q, Log: slog.New(slog.DiscardHandler), MaxAttempts: 2, Handlers: map[string]Handler{
		"walk": func(_ context.Context, payload json.RawMessage) error {
			var n int
			if err := json.Unmarshal(payload, &n); err != nil {
				return err
			}
			got = append(got, n)
			if n == 1 {
				*now = now.Add(2 * time.Minute)
			}
			if n < 3 {
				return q.EnqueueNow(ctx, "walk", "x", n+1)
			}
			return nil
		},
	}}
	for range 5 {
		if _, err := r.RunOne(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if fmt.Sprint(got) != "[0 1 2 3]" {
		t.Errorf("runs: %v", got)
	}
	if st, _, err := q.Latest(ctx, "walk", "x"); err != nil || st.Pending || st.Failed || st.Succeeded.IsZero() {
		t.Errorf("latest: %+v %v", st, err)
	}
}

// LastPass moves when Run finishes a look for jobs, idle or not, and not
// while a job runs: /healthz reads a runner stuck in a job from it.
func TestLastPass(t *testing.T) {
	t.Parallel()
	q, _ := testQueue(t)
	var clock atomic.Int64
	t0 := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	clock.Store(t0.UnixNano())
	q.Now = func() time.Time { return time.Unix(0, clock.Load()) }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	during, after := make(chan time.Time, 1), make(chan time.Time, 1)
	var r *Runner
	r = &Runner{Queue: q, Log: slog.New(slog.DiscardHandler), Every: time.Hour, Handlers: map[string]Handler{
		"ok": func(context.Context, json.RawMessage) error { during <- r.LastPass(); return nil },
	}, Ran: func() { after <- r.LastPass() }}
	if !r.LastPass().IsZero() {
		t.Errorf("before Run: %v", r.LastPass())
	}
	go r.Run(ctx)
	for deadline := time.Now().Add(10 * time.Second); !r.LastPass().Equal(t0); {
		if time.Now().After(deadline) {
			t.Fatalf("an idle look left LastPass at %v", r.LastPass())
		}
		time.Sleep(time.Millisecond)
	}
	clock.Store(t0.Add(time.Hour).UnixNano())
	if err := q.Enqueue(ctx, "ok", "a", nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	for ch, want := range map[chan time.Time]time.Time{during: t0, after: t0.Add(time.Hour)} {
		select {
		case got := <-ch:
			if !got.Equal(want) {
				t.Errorf("LastPass %v, want %v", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the job didn't run")
		}
	}
}

// A job queued in a transaction is there only once that commits, and
// wakes the runner then, not before, when it would find nothing.
func TestQueueInTransaction(t *testing.T) {
	t.Parallel()
	q, _ := testQueue(t)
	ctx := t.Context()
	woken := q.woken()
	for name, add := range map[string]func(ctx context.Context) error{
		"enqueue":     func(ctx context.Context) error { return q.Enqueue(ctx, "ok", "a", nil, time.Time{}) },
		"enqueue now": func(ctx context.Context) error { return q.EnqueueNow(ctx, "ok", "b", nil) },
	} {
		count := func() (n int) {
			if err := q.DB.QueryRowContext(ctx, `SELECT count(*) FROM jobs`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		before := count()
		oops := errors.New("oops")
		for _, end := range []error{oops, nil} {
			err := db.InTx(ctx, q.DB, func(ctx context.Context, _ *sql.Tx) error {
				if err := add(ctx); err != nil {
					t.Fatal(err)
				}
				if len(woken) != 0 || count() != before {
					t.Errorf("%s: woken before the commit, or queued: %d jobs", name, count())
				}
				return end
			})
			if !errors.Is(err, end) {
				t.Fatal(err)
			}
			if end != nil && (len(woken) != 0 || count() != before) {
				t.Errorf("%s: rolled back, but woken or queued: %d jobs", name, count())
			}
		}
		if len(woken) != 1 || count() != before+1 {
			t.Errorf("%s: committed, but not woken or not queued: %d jobs", name, count())
		}
		<-woken
	}
}
