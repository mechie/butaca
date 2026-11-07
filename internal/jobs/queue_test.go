package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
)

func testQueue(t *testing.T) (*Queue, *time.Time) {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(t.Context(), d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	return &Queue{DB: d, Now: func() time.Time { return now }}, &now
}

func TestQueue(t *testing.T) {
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
	if err != nil || !ok || st.Pending || !st.Failed || st.LastError == "" {
		t.Errorf("state %+v, %v, %v", st, ok, err)
	}
}

// Stopping the server isn't the job's fault: it costs no attempt or wait.
func TestShutdownLeavesTheJobAsItWas(t *testing.T) {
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
