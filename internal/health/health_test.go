package health

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
)

var t0 = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

func TestCheckerCachesAndLogsChanges(t *testing.T) {
	t.Parallel()
	now := t0
	var logs bytes.Buffer
	runs := 0
	diskFails, jobsFail := true, false
	c := &Checker{
		Log: slog.New(slog.NewTextHandler(&logs, nil)),
		Now: func() time.Time { return now },
		Checks: []Check{
			{Name: "disk", Run: func(context.Context, time.Time) error {
				runs++
				if diskFails {
					return errors.New("/data has 3 MiB free")
				}
				return nil
			}},
			{Name: "jobs", Run: func(_ context.Context, at time.Time) error {
				if !at.Equal(now) {
					t.Errorf("checked at %v, not %v", at, now)
				}
				if jobsFail {
					return errors.New("stuck")
				}
				return nil
			}},
		},
	}
	failing := func(want ...string) {
		t.Helper()
		if got := c.Failing(t.Context()); !slices.Equal(got, want) {
			t.Errorf("at %v: failing %q, want %q", now.Sub(t0), got, want)
		}
	}
	failing("disk")
	if runs != 1 || strings.Count(logs.String(), "check failing") != 1 || !strings.Contains(logs.String(), "/data has 3 MiB free") {
		t.Errorf("first look: %d runs, log %q", runs, logs.String())
	}

	// Within DefaultTTL, 30 seconds, the result stands, whatever changed.
	diskFails, jobsFail = false, true
	now = t0.Add(29 * time.Second)
	failing("disk")
	now = t0.Add(DefaultTTL - time.Nanosecond)
	failing("disk")
	if runs != 1 {
		t.Errorf("ran again within the TTL: %d", runs)
	}

	now = t0.Add(DefaultTTL)
	failing("jobs")
	if runs != 2 || !strings.Contains(logs.String(), "check passing again") || strings.Count(logs.String(), "check failing") != 2 {
		t.Errorf("after the TTL: %d runs, log %q", runs, logs.String())
	}

	// Still failing: no new line.
	before := logs.Len()
	now = now.Add(time.Hour)
	failing("jobs")
	if logs.Len() != before {
		t.Errorf("logged a check that was already failing: %q", logs.String()[before:])
	}

	jobsFail = false
	c.TTL = time.Hour
	now = now.Add(time.Hour)
	failing()
	diskFails = true
	now = now.Add(59 * time.Minute)
	failing()
	now = now.Add(time.Minute)
	failing("disk")
}

// A check that hangs holds up only its own run: callers give up when
// their context ends, get the last result plus the hung check, and don't
// start another run behind it.
func TestCheckerHungCheck(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	var runs atomic.Int32
	c := &Checker{
		Log: slog.New(slog.DiscardHandler),
		Now: func() time.Time { return t0 },
		Checks: []Check{
			{Name: "disk", Run: func(context.Context, time.Time) error { return errors.New("full") }},
			{Name: "backups", Run: func(context.Context, time.Time) error {
				runs.Add(1)
				<-release
				return nil
			}},
		},
	}
	var wg sync.WaitGroup
	results := make([][]string, 4)
	for i := range results {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			results[i] = c.Failing(ctx)
		})
	}
	wg.Wait()
	for i, got := range results {
		if !slices.Equal(got, []string{"backups"}) {
			t.Errorf("caller %d while hung: %q", i, got)
		}
	}
	if n := runs.Load(); n != 1 {
		t.Errorf("%d runs in flight", n)
	}
	close(release)
	if got := c.Failing(t.Context()); !slices.Equal(got, []string{"disk"}) {
		t.Errorf("once it ends: %q", got)
	}
	if n := runs.Load(); n != 1 {
		t.Errorf("ran again within the TTL: %d runs", n)
	}
}

// A caller already out of time still learns which check it didn't wait for.
func TestCheckerOutOfTime(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	defer close(release)
	c := &Checker{Log: slog.New(slog.DiscardHandler), Checks: []Check{
		{Name: "disk", Run: func(context.Context, time.Time) error { <-release; return nil }},
	}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := c.Failing(ctx); !slices.Equal(got, []string{"disk"}) {
		t.Errorf("failing: %q", got)
	}
}

func TestCheckerWithoutChecks(t *testing.T) {
	t.Parallel()
	c := &Checker{Log: slog.New(slog.DiscardHandler)}
	if got := c.Failing(t.Context()); len(got) != 0 {
		t.Errorf("failing: %q", got)
	}
}

// A check that failed last time and hangs this time is named once.
func TestCheckerHungCheckThatFailed(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	now := t0
	c := &Checker{
		Log: slog.New(slog.DiscardHandler),
		Now: func() time.Time { return now },
		Checks: []Check{{Name: "backups", Run: func(context.Context, time.Time) error {
			if calls.Add(1) > 1 {
				<-release
			}
			return errors.New("stale")
		}}},
	}
	if got := c.Failing(t.Context()); !slices.Equal(got, []string{"backups"}) {
		t.Fatalf("first: %q", got)
	}
	now = now.Add(DefaultTTL)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if got := c.Failing(ctx); !slices.Equal(got, []string{"backups"}) {
		t.Errorf("hung: %q", got)
	}
}

func snapshotAt(t *testing.T, dir string, at time.Time) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, db.SnapshotName(at)), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func run(ch Check, now time.Time) error { return ch.Run(context.Background(), now) }

func TestBackups(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ch := Backups(dir, 36*time.Hour, t0)
	if ch.Name != "backups" {
		t.Errorf("name %q", ch.Name)
	}
	// For an hour after the start, the startup snapshot may be writing.
	if err := run(ch, t0.Add(BackupGrace-time.Nanosecond)); err != nil {
		t.Errorf("new install within the grace: %v", err)
	}
	if err := run(ch, t0.Add(BackupGrace)); err == nil || !strings.Contains(err.Error(), "no snapshot") {
		t.Errorf("no snapshot after the grace: %v", err)
	}

	// Restarted 2h ago over a 10-day-old snapshot: the restart doesn't
	// make it new.
	snapshotAt(t, dir, t0.Add(-10*24*time.Hour))
	os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o600)
	if err := run(ch, t0.Add(30*time.Minute)); err != nil {
		t.Errorf("old snapshot, within the grace: %v", err)
	}
	if err := run(ch, t0.Add(2*time.Hour)); err == nil || !strings.Contains(err.Error(), "is 242h0m0s old") {
		t.Errorf("old snapshot, restarted 2h ago: %v", err)
	}

	snapshotAt(t, dir, t0.Add(48*time.Hour))
	if err := run(ch, t0.Add(84*time.Hour)); err != nil {
		t.Errorf("36h old: %v", err)
	}
	err := run(ch, t0.Add(84*time.Hour+time.Minute))
	if err == nil || !strings.Contains(err.Error(), "is 36h1m0s old") || !strings.Contains(err.Error(), db.SnapshotName(t0.Add(48*time.Hour))) {
		t.Errorf("36h1m old: %v", err)
	}
	// A snapshot from a clock ahead of this one.
	if err := run(ch, t0.Add(47*time.Hour)); err != nil {
		t.Errorf("snapshot in the future: %v", err)
	}

	missing := Backups(filepath.Join(dir, "missing"), 36*time.Hour, t0)
	if err := run(missing, t0.Add(BackupGrace)); err == nil {
		t.Error("a backup folder that's gone passes")
	}
}

func TestBackupsReadsNamesInLocalTime(t *testing.T) {
	t.Parallel()
	madrid, err := time.LoadLocation("Europe/Madrid")
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	taken := time.Date(2026, 12, 16, 3, 30, 0, 0, madrid)
	snapshotAt(t, dir, taken)
	ch := Backups(dir, 2*time.Hour, taken.Add(-BackupGrace))
	if err := run(ch, taken.Add(2*time.Hour)); err != nil {
		t.Errorf("2h after, in Madrid: %v", err)
	}
	if err := run(ch, taken.Add(2*time.Hour+time.Second)); err == nil {
		t.Error("2h and a second after, in Madrid: passed")
	}
}

func TestCovers(t *testing.T) {
	t.Parallel()
	dir, backup := t.TempDir(), t.TempDir()
	save := func(dir, name string, at time.Time) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := errors.Join(os.WriteFile(p, []byte(name), 0o600), os.Chtimes(p, at, at)); err != nil {
			t.Fatal(err)
		}
	}
	ch := Covers(dir, backup, 36*time.Hour, t0)
	if ch.Name != "covers" {
		t.Errorf("name %q", ch.Name)
	}
	save(dir, "copied.jpg", t0.Add(-240*time.Hour))
	save(backup, "copied.jpg", t0)
	save(dir, ".cover-123", t0.Add(-240*time.Hour)) // a write that a crash ended
	save(dir, "new.jpg", t0)
	if err := run(ch, t0.Add(36*time.Hour)); err != nil {
		t.Errorf("36h without a copy: %v", err)
	}
	if err := run(ch, t0.Add(36*time.Hour+time.Second)); err == nil || !strings.Contains(err.Error(), "new.jpg") {
		t.Errorf("over 36h without a copy: %v", err)
	}
	save(backup, "new.jpg", t0)
	if err := run(ch, t0.Add(37*time.Hour)); err != nil {
		t.Errorf("copied: %v", err)
	}
	if err := os.WriteFile(filepath.Join(backup, "new.jpg"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(Covers(dir, backup, 36*time.Hour, t0), t0.Add(37*time.Hour)); err == nil || !strings.Contains(err.Error(), "new.jpg") {
		t.Errorf("a copy cut short: %v", err)
	}
	// Looking at thousands of copies takes seconds on a shared folder: one
	// found whole is only looked for again, by name.
	if err := run(ch, t0.Add(37*time.Hour)); err != nil {
		t.Errorf("looked at a copy again: %v", err)
	}
	if err := os.Remove(filepath.Join(backup, "copied.jpg")); err != nil {
		t.Fatal(err)
	}
	if err := run(ch, t0.Add(37*time.Hour)); err == nil || !strings.Contains(err.Error(), "copied.jpg") {
		t.Errorf("a copy deleted since: %v", err)
	}
	save(backup, "copied.jpg", t0)
	if err := os.Truncate(filepath.Join(backup, "copied.jpg"), 3); err != nil {
		t.Fatal(err)
	}
	if err := run(ch, t0.Add(37*time.Hour)); err == nil || !strings.Contains(err.Error(), "copied.jpg") {
		t.Errorf("a copy back, but cut short: %v", err)
	}
	// For an hour after the start, the startup snapshot may be copying.
	restarted := Covers(dir, backup, 36*time.Hour, t0.Add(48*time.Hour))
	if err := run(restarted, t0.Add(48*time.Hour+BackupGrace-time.Nanosecond)); err != nil {
		t.Errorf("within the grace: %v", err)
	}
	if err := run(restarted, t0.Add(48*time.Hour+BackupGrace)); err == nil {
		t.Error("after the grace: passed")
	}
	if err := run(Covers(dir, filepath.Join(backup, "missing"), 36*time.Hour, t0), t0.Add(BackupGrace)); err == nil || !strings.Contains(err.Error(), "copied.jpg") {
		t.Errorf("no backup folder: %v", err)
	}
	if err := run(Covers(filepath.Join(dir, "missing"), backup, 36*time.Hour, t0), t0.Add(BackupGrace)); err != nil {
		t.Errorf("no covers yet: %v", err)
	}
}

func TestDisk(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "butaca.db")
	if err := os.WriteFile(dbPath, make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	free, err := freeBytes(dir)
	if errors.Is(err, errNoStatfs) {
		t.Skip(err)
	}
	if err != nil || free == 0 {
		t.Fatalf("free %d, %v", free, err)
	}
	ch := Disk(dbPath, 1, dir, dir)
	if ch.Name != "disk" {
		t.Errorf("name %q", ch.Name)
	}
	if err := run(ch, t0); err != nil {
		t.Errorf("1 byte: %v", err)
	}
	// Free space moves as other tests write, so leave room either side.
	if err := run(Disk(dbPath, free/2, dir), t0); err != nil {
		t.Errorf("half of what's free: %v", err)
	}
	err = run(Disk(dbPath, free*2, dir), t0)
	if err == nil || !strings.Contains(err.Error(), dir+" has ") {
		t.Errorf("twice what's free: %v", err)
	}
	if err := run(Disk(dbPath, 1, dir, filepath.Join(dir, "missing")), t0); err == nil {
		t.Error("a second folder that's gone passes")
	}
	if err := run(Disk(filepath.Join(dir, "gone.db"), 1, dir), t0); err == nil {
		t.Error("a database that's gone passes")
	}
}

// The database's size raises the bar: three times it must be free.
func TestDiskWantsRoomForCopies(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	free, err := freeBytes(dir)
	if errors.Is(err, errNoStatfs) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	// A sparse file as large as what's free: three times it can't be.
	dbPath := filepath.Join(dir, "butaca.db")
	f, err := os.Create(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(int64(free)); err != nil {
		f.Close()
		t.Skip("no sparse files here:", err)
	}
	f.Close()
	if err := run(Disk(dbPath, 1, dir), t0); err == nil {
		t.Error("a database as large as the free space passes")
	}
	if err := os.Truncate(dbPath, int64(free/8)); err != nil {
		t.Fatal(err)
	}
	if err := run(Disk(dbPath, 1, dir), t0); err != nil {
		t.Errorf("a database an eighth of the free space: %v", err)
	}
}

// Exactly enough free passes; a byte less fails. Not parallel: it swaps
// freeSpace.
func TestDiskBoundaries(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "butaca.db")
	if err := os.WriteFile(dbPath, make([]byte, 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	var free uint64
	freeSpace = func(string) (uint64, error) { return free, nil }
	t.Cleanup(func() { freeSpace = freeBytes })
	for _, c := range []struct {
		minFree, free uint64
		ok            bool
	}{
		{minFree: 5000, free: 5000, ok: true},
		{minFree: 5000, free: 4999},
		{minFree: 100, free: 3000, ok: true}, // three times the database
		{minFree: 100, free: 2999},
		{minFree: 3000, free: 3000, ok: true},
	} {
		free = c.free
		if err := run(Disk(dbPath, c.minFree, dir), t0); (err == nil) != c.ok {
			t.Errorf("min %d, free %d: %v", c.minFree, c.free, err)
		}
	}
	freeSpace = func(string) (uint64, error) { return 0, errNoStatfs }
	if err := run(Disk(dbPath, 1, dir), t0); err != nil {
		t.Errorf("free space unknown: %v", err)
	}
}

func TestJobs(t *testing.T) {
	t.Parallel()
	var last time.Time
	ch := Jobs(func() time.Time { return last }, time.Hour, t0)
	if ch.Name != "jobs" {
		t.Errorf("name %q", ch.Name)
	}
	// Before the runner's first pass, its start stands in.
	if err := run(ch, t0.Add(time.Hour)); err != nil {
		t.Errorf("no pass yet, an hour in: %v", err)
	}
	if err := run(ch, t0.Add(time.Hour+time.Second)); err == nil {
		t.Error("no pass in over an hour: passed")
	}
	last = t0.Add(5 * time.Hour)
	if err := run(ch, t0.Add(6*time.Hour)); err != nil {
		t.Errorf("an hour since the last pass: %v", err)
	}
	err := run(ch, t0.Add(6*time.Hour+time.Minute))
	if err == nil || !strings.Contains(err.Error(), "1h1m0s ago") {
		t.Errorf("1h1m since the last pass: %v", err)
	}
}
