package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
)

// syncBuffer is a log both the runner's goroutine and the test touch.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestPendingAndWake(t *testing.T) {
	t.Parallel()
	q, _ := testQueue(t)
	ctx := t.Context()
	woken, another := q.woken(), q.woken()
	woke := func() bool {
		select {
		case <-another:
		default:
			return false
		}
		select {
		case <-woken:
			return true
		default:
			return false
		}
	}

	if err := q.Enqueue(ctx, "ok", "a", nil, time.Time{}); err != nil || !woke() {
		t.Errorf("Enqueue didn't wake the runner: %v", err)
	}
	if err := q.EnqueueNow(ctx, "ok", "b", nil); err != nil || !woke() {
		t.Errorf("EnqueueNow didn't wake the runner: %v", err)
	}
	for key, want := range map[string]bool{"a": true, "b": true, "c": false} {
		if got, err := q.Pending(ctx, "ok", key); got != want || err != nil {
			t.Errorf("Pending(%s) = %v, %v", key, got, err)
		}
	}
	r := &Runner{Queue: q, Log: slog.New(slog.DiscardHandler), Handlers: map[string]Handler{
		"ok": func(context.Context, json.RawMessage) error { return nil },
	}}
	for {
		if ran, err := r.RunOne(ctx); err != nil || !ran {
			break
		}
	}
	if got, err := q.Pending(ctx, "ok", "a"); got || err != nil {
		t.Errorf("Pending after the run = %v, %v", got, err)
	}
}

// The last attempt's own error is kept, not the restart's.
func TestLastAttemptGivesUp(t *testing.T) {
	t.Parallel()
	q, now := testQueue(t)
	r := &Runner{Queue: q, Log: slog.New(slog.DiscardHandler), MaxAttempts: 2, Handlers: map[string]Handler{
		"flaky": func(context.Context, json.RawMessage) error { return errors.New("try later") },
	}}
	q.Enqueue(t.Context(), "flaky", "x", nil, time.Time{})
	r.RunOne(t.Context())
	*now = now.Add(retryDelay(1))
	r.RunOne(t.Context())
	var done, failed bool
	var lastErr string
	q.DB.QueryRow(`SELECT done_at IS NOT NULL, failed, last_error FROM jobs`).Scan(&done, &failed, &lastErr)
	if !done || !failed || lastErr != "try later" {
		t.Errorf("after the last attempt: done %v failed %v error %q", done, failed, lastErr)
	}
}

func TestPruneKeepsAMonth(t *testing.T) {
	t.Parallel()
	q, now := testQueue(t)
	month := 30 * 24 * time.Hour
	for key, doneAt := range map[string]time.Time{
		"old": now.Add(-month - time.Minute), "recent": now.Add(-month + time.Minute),
	} {
		if _, err := q.DB.Exec(`INSERT INTO jobs (kind, key, payload, run_after, done_at) VALUES ('ok', ?, 'null', ?, ?)`,
			key, db.Time(doneAt), db.Time(doneAt)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := q.DB.Exec(`INSERT INTO jobs (kind, key, payload, run_after) VALUES ('ok', 'pending', 'null', ?)`,
		db.Time(now.Add(-2*month))); err != nil {
		t.Fatal(err)
	}
	if n, err := q.Prune(t.Context()); n != 1 || err != nil {
		t.Errorf("pruned %d, %v", n, err)
	}
	var left []string
	rows, err := q.DB.Query(`SELECT key FROM jobs ORDER BY key`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		left = append(left, k)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(left, " ") != "pending recent" {
		t.Errorf("left %v", left)
	}
}

func TestRunLoop(t *testing.T) {
	t.Parallel()
	q, now := testQueue(t)
	var looks atomic.Int64
	clock := *now
	q.Now = func() time.Time { looks.Add(1); return clock }
	var log syncBuffer
	ran := make(chan string, 10)
	runner := func(every time.Duration) *Runner {
		return &Runner{Queue: q, Log: slog.New(slog.NewTextHandler(&log, nil)), Every: every, Handlers: map[string]Handler{
			"ok": func(_ context.Context, p json.RawMessage) error {
				ran <- string(p)
				return nil
			},
		}}
	}
	wait := func(want string) {
		t.Helper()
		select {
		case got := <-ran:
			if got != want {
				t.Errorf("ran %s, want %s", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("job %s didn't run", want)
		}
	}
	allDone := func() {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for left := 1; left > 0; time.Sleep(time.Millisecond) {
			if err := q.DB.QueryRow(`SELECT count(*) FROM jobs WHERE done_at IS NULL`).Scan(&left); err != nil {
				t.Fatal(err)
			}
			if time.Now().After(deadline) {
				t.Fatalf("%d jobs not marked done", left)
			}
		}
	}
	// Three queued before it starts all run in one go: with an hour
	// between ticks and a single wake-up, nothing else would run the third.
	for _, n := range []string{"1", "2", "3"} {
		q.Enqueue(t.Context(), "ok", n, n, time.Time{})
	}
	drain, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { runner(time.Hour).Run(drain); close(done) }()
	wait(`"1"`)
	wait(`"2"`)
	wait(`"3"`)
	allDone() // stopped before that, it would run the third again
	stop()
	<-done

	// One added behind the queue's back is found on the next tick, not by
	// the runner's first look.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := looks.Load()
	go runner(20 * time.Millisecond).Run(ctx)
	for looks.Load() == first {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(5 * time.Millisecond)
	if _, err := q.DB.Exec(`INSERT INTO jobs (kind, key, payload, run_after) VALUES ('ok', '4', '"4"', ?)`, db.Time(clock)); err != nil {
		t.Fatal(err)
	}
	wait(`"4"`)
	allDone()
	// With nothing due it looks once a tick, reading the clock twice, not
	// over and over.
	time.Sleep(10 * time.Millisecond)
	before, since := looks.Load(), time.Now()
	time.Sleep(100 * time.Millisecond)
	n, took := looks.Load()-before, time.Since(since)
	if ticks := int64(took/(20*time.Millisecond)) + 2; n > 2*ticks {
		t.Errorf("read the clock %d times in %v of ticks every 20ms", n, took)
	}
	if strings.Contains(log.String(), "jobs: queue") {
		t.Errorf("a quiet queue logged errors:\n%s", log.String())
	}
}

func TestRunLogsQueueErrors(t *testing.T) {
	t.Parallel()
	q, _ := testQueue(t)
	var log syncBuffer
	r := &Runner{Queue: q, Log: slog.New(slog.NewTextHandler(&log, nil)), Every: time.Hour}
	q.DB.Close()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(log.String(), `msg="jobs: queue" err="sql: database is closed"`) {
		if time.Now().After(deadline) {
			t.Fatalf("no error logged:\n%s", log.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
}

func TestNightlyStartAfterADay(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 10, 24, 14, 0, 0, 0, time.UTC)
	clock := start
	n := newNightly(t, &clock)
	n.Start(t.Context())
	// The newest snapshot is under a day old: none taken.
	clock = start.Add(24*time.Hour - time.Second)
	n.Start(t.Context())
	if got := count(t, n); got != 1 {
		t.Errorf("%d snapshots a second short of a day", got)
	}
	clock = start.Add(24 * time.Hour)
	n.Start(t.Context())
	if got := count(t, n); got != 2 {
		t.Errorf("%d snapshots a day after", got)
	}
	// Without covers to mirror, no covers folder is made.
	if _, err := os.Stat(filepath.Join(n.Dir, "covers")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("covers folder without CoversDir: %v", err)
	}
}

func TestNightlyLogs(t *testing.T) {
	t.Parallel()
	clock := time.Date(2026, 10, 24, 14, 0, 0, 0, time.UTC)
	var log bytes.Buffer
	logged := func() string { s := log.String(); log.Reset(); return s }

	// A backup folder that can't be listed is logged, and no snapshot tried.
	n := newNightly(t, &clock)
	n.Log = slog.New(slog.NewTextHandler(&log, nil))
	n.Dir = filepath.Join(t.TempDir(), "file")
	os.WriteFile(n.Dir, nil, 0o600)
	n.Start(t.Context())
	if got := logged(); !strings.Contains(got, `msg="snapshot: list backups"`) || strings.Contains(got, "snapshot failed") {
		t.Errorf("unlistable folder:\n%s", got)
	}

	// Covers are mirrored after each snapshot, and what changed logged.
	n = newNightly(t, &clock)
	n.Log = slog.New(slog.NewTextHandler(&log, nil))
	n.CoversDir = t.TempDir()
	os.WriteFile(filepath.Join(n.CoversDir, "a.jpg"), []byte("jpg"), 0o600)
	n.Start(t.Context())
	got := logged()
	if !strings.Contains(got, `msg="covers backed up" copied=1 deleted=0`) || strings.Contains(got, "failed") {
		t.Errorf("first night:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(n.Dir, "covers", "a.jpg")); err != nil {
		t.Error(err)
	}
	os.Remove(filepath.Join(n.CoversDir, "a.jpg"))
	clock = clock.Add(24 * time.Hour)
	n.Tick(t.Context())
	if got := logged(); !strings.Contains(got, `msg="covers backed up" copied=0 deleted=1`) {
		t.Errorf("a cover dropped:\n%s", got)
	}
	clock = clock.Add(24 * time.Hour)
	n.Tick(t.Context())
	if got := logged(); !strings.Contains(got, `msg="snapshot written"`) || strings.Contains(got, "covers") || strings.Contains(got, "failed") {
		t.Errorf("nothing to mirror:\n%s", got)
	}

	// A covers folder that can't be read is logged.
	n.CoversDir = filepath.Join(n.CoversDir, "file")
	os.WriteFile(n.CoversDir, nil, 0o600)
	clock = clock.Add(24 * time.Hour)
	n.Tick(t.Context())
	if got := logged(); !strings.Contains(got, `msg="covers backup failed"`) {
		t.Errorf("unreadable covers:\n%s", got)
	}
}

// A slow job holds up only its own kind, and doesn't hide that the
// others' lane is stuck; two of them never run at once.
func TestSlowKinds(t *testing.T) {
	t.Parallel()
	q, _ := testQueue(t)
	started, release, quick := make(chan string), make(chan struct{}), make(chan struct{}, 1)
	r := &Runner{Queue: q, Log: slog.New(slog.DiscardHandler), Every: time.Hour, Slow: []string{"slow"}, Handlers: map[string]Handler{
		"slow": func(ctx context.Context, p json.RawMessage) error {
			select {
			case started <- string(p):
			case <-ctx.Done():
				return ctx.Err()
			}
			<-release
			return nil
		},
		"quick": func(context.Context, json.RawMessage) error { quick <- struct{}{}; return nil },
	}}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	for _, n := range []string{"1", "2"} {
		if err := q.Enqueue(ctx, "slow", n, n, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	if got := <-started; got != `"1"` {
		t.Errorf("started %s", got)
	}
	if err := q.Enqueue(ctx, "quick", "a", nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	<-quick
	select {
	case n := <-started:
		t.Errorf("%s started beside another", n)
	case <-time.After(20 * time.Millisecond):
	}
	release <- struct{}{}
	if got := <-started; got != `"2"` {
		t.Errorf("then started %s", got)
	}
	release <- struct{}{}
	stop()
	<-done
}

// A job waiting for its time isn't about to run; one asked for again has
// no error yet.
func TestLatestWaiting(t *testing.T) {
	t.Parallel()
	q, now := testQueue(t)
	ctx := t.Context()
	r := &Runner{Queue: q, Log: slog.New(slog.DiscardHandler), Handlers: map[string]Handler{
		"k": func(context.Context, json.RawMessage) error { return errors.New("no luck") }}}
	want := func(what string, waiting bool, problem string) {
		t.Helper()
		st, ok, err := q.Latest(ctx, "k", "a")
		if err != nil || !ok || !st.Pending || st.Waiting != waiting || st.LastError != problem {
			t.Errorf("%s: %+v %v %v", what, st, ok, err)
		}
	}
	if err := q.Enqueue(ctx, "k", "a", nil, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	want("scheduled", true, "")
	*now = now.Add(time.Minute)
	want("due", false, "")
	if _, err := r.RunOne(ctx); err != nil {
		t.Fatal(err)
	}
	want("to retry", false, "no luck")
	if err := q.EnqueueNow(ctx, "k", "a", nil); err != nil {
		t.Fatal(err)
	}
	want("asked for again", false, "")

	// Given up on, that's still how it went while the next one waits.
	r.MaxAttempts = 1
	if _, err := r.RunOne(ctx); err != nil {
		t.Fatal(err)
	}
	if err := q.Enqueue(ctx, "k", "a", nil, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	want("scheduled after a failure", true, "no luck")
	*now = now.Add(time.Minute)
	want("due after a failure", false, "")
}
