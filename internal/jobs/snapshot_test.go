package jobs

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/db/dbtest"
)

func newNightly(t *testing.T, clock *time.Time) *Nightly {
	t.Helper()
	d := dbtest.Migrated(t)
	return &Nightly{
		DB: d, Dir: t.TempDir(), Hour: 3, Min: 30,
		Retention: db.Retention{Daily: 3, Monthly: 0},
		Log:       slog.New(slog.DiscardHandler),
		Now:       func() time.Time { return *clock },
	}
}

func count(t *testing.T, n *Nightly) int {
	t.Helper()
	snaps, err := db.ListSnapshots(n.Dir, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	return len(snaps)
}

func TestNightly(t *testing.T) {
	t.Parallel()
	clock := time.Date(2026, 10, 24, 14, 0, 0, 0, time.UTC)
	n := newNightly(t, &clock)

	n.Start(t.Context())
	if got := count(t, n); got != 1 {
		t.Fatalf("no catch-up snapshot at start: %d", got)
	}
	if want := time.Date(2026, 10, 25, 3, 30, 0, 0, time.UTC); !n.next.Equal(want) {
		t.Errorf("next %v, want %v", n.next, want)
	}

	// Restarting soon after doesn't take another.
	clock = clock.Add(time.Hour)
	n.Start(t.Context())
	if got := count(t, n); got != 1 {
		t.Errorf("restart took another snapshot: %d", got)
	}

	clock = time.Date(2026, 10, 25, 3, 29, 0, 0, time.UTC)
	n.Tick(t.Context())
	if got := count(t, n); got != 1 {
		t.Errorf("ran early: %d", got)
	}
	// Five nights; retention 3 days.
	for d := range 5 {
		clock = time.Date(2026, 10, 25+d, 3, 30, 20, 0, time.UTC)
		n.Tick(t.Context())
		n.Tick(t.Context()) // a second tick in the same minute does nothing
	}
	if got := count(t, n); got != 3 {
		t.Errorf("%d snapshots after pruning, want 3", got)
	}
}

// Snapshots taken by hand or before a migration don't copy covers, so
// covers can be behind when no snapshot is due.
func TestNightlyStartCopiesCovers(t *testing.T) {
	t.Parallel()
	clock := time.Date(2026, 10, 24, 14, 0, 0, 0, time.UTC)
	n := newNightly(t, &clock)
	n.CoversDir = t.TempDir()
	if _, err := db.Snapshot(t.Context(), n.DB, n.Dir, clock); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(n.Dir, "covers")
	if err := errors.Join(os.Mkdir(backup, 0o700), os.WriteFile(filepath.Join(n.CoversDir, "new.jpg"), nil, 0o600),
		os.WriteFile(filepath.Join(backup, "gone.jpg"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	n.Start(t.Context())
	if got := count(t, n); got != 1 {
		t.Errorf("%d snapshots, want 1", got)
	}
	// A data folder that came up empty must not empty the backup.
	for _, name := range []string{"new.jpg", "gone.jpg"} {
		if _, err := os.Stat(filepath.Join(backup, name)); err != nil {
			t.Error(err)
		}
	}
}

func TestNightlyAfterSleep(t *testing.T) {
	t.Parallel()
	clock := time.Date(2026, 10, 24, 14, 0, 0, 0, time.UTC)
	n := newNightly(t, &clock)
	n.Start(t.Context())
	// The host slept through two scheduled runs: one snapshot on waking.
	clock = time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)
	n.Tick(t.Context())
	n.Tick(t.Context())
	if got := count(t, n); got != 2 {
		t.Errorf("%d snapshots, want 2", got)
	}
	if want := time.Date(2026, 10, 28, 3, 30, 0, 0, time.UTC); !n.next.Equal(want) {
		t.Errorf("next %v, want %v", n.next, want)
	}
}

func TestNextAfterDST(t *testing.T) {
	t.Parallel()
	loc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	n := &Nightly{Hour: 3, Min: 30}
	// Clocks go back on 2026-11-01; the run is still at 03:30 local.
	got := n.nextAfter(time.Date(2026, 10, 31, 4, 0, 0, 0, loc))
	if want := time.Date(2026, 11, 1, 3, 30, 0, 0, loc); !got.Equal(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// Santiago's clocks go forward at midnight: the 6th has no 00:30.
func TestNextAfterSkippedMidnight(t *testing.T) {
	t.Parallel()
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	n := &Nightly{Hour: 0, Min: 30}
	late := time.Date(2026, 9, 5, 23, 45, 0, 0, loc)
	if got, want := n.nextAfter(late), time.Date(2026, 9, 7, 0, 30, 0, 0, loc); !got.Equal(want) {
		t.Errorf("after %v: %v, want %v", late, got, want)
	}
}

func TestParseClock(t *testing.T) {
	t.Parallel()
	if h, m, err := ParseClock("03:30"); err != nil || h != 3 || m != 30 {
		t.Errorf("got %d:%d %v", h, m, err)
	}
	for _, bad := range []string{"25:00", "03:60", "0330", ""} {
		if _, _, err := ParseClock(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
