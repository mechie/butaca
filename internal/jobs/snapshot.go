// Package jobs runs Butaca's background work: the nightly snapshot on a
// clock, and a queue of jobs (refreshes, downloads) with retries.
package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/mechie/butaca/internal/db"
)

// Nightly takes a snapshot every day at a set local time and prunes old
// ones. It also takes one at startup if the newest snapshot is more than a
// day old, so a host that was off at the scheduled time doesn't skip days.
type Nightly struct {
	DB        *sql.DB
	Dir       string
	Hour, Min int
	Retention db.Retention
	// CoversDir, if set, is mirrored into Dir/covers after each snapshot
	// (but for what a snapshot kept still needs), and copied there at
	// startup.
	CoversDir string
	Log       *slog.Logger
	Now       func() time.Time // time.Now if nil

	next time.Time
}

// ParseClock parses "HH:MM".
func ParseClock(s string) (hour, min int, err error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, 0, fmt.Errorf("time of day %q: want HH:MM", s)
	}
	return t.Hour(), t.Minute(), nil
}

// Run checks once a minute whether a snapshot is due, until ctx is done.
// Checking by wall clock rather than sleeping until the next run copes with
// the host sleeping and with daylight-saving changes.
func (n *Nightly) Run(ctx context.Context) {
	n.Start(ctx)
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n.Tick(ctx)
		}
	}
}

// Start takes a catch-up snapshot if needed and schedules the next one.
func (n *Nightly) Start(ctx context.Context) {
	now := n.now()
	snaps, err := db.ListSnapshots(n.Dir, now.Location())
	if err != nil {
		n.Log.Error("snapshot: list backups", "dir", n.Dir, "err", err)
	}
	switch {
	case err != nil:
	case len(snaps) == 0 || now.Sub(snaps[0].Taken) >= 24*time.Hour:
		n.run(ctx, now)
	default:
		// That snapshot may be a manual one, which leaves covers out.
		n.mirrorCovers(ctx, false)
	}
	n.next = n.nextAfter(now)
	n.Log.Info("snapshot: next run", "at", n.next.Format(time.RFC3339))
}

func (n *Nightly) Tick(ctx context.Context) {
	now := n.now()
	if now.Before(n.next) {
		return
	}
	n.run(ctx, now)
	n.next = n.nextAfter(now)
}

func (n *Nightly) run(ctx context.Context, now time.Time) {
	path, err := db.Snapshot(ctx, n.DB, n.Dir, now)
	if err != nil {
		n.Log.Error("snapshot failed", "err", err)
		return
	}
	n.Log.Info("snapshot written", "path", path)
	removed, err := db.Prune(n.Dir, n.Retention, now)
	for _, p := range removed {
		n.Log.Info("snapshot pruned", "path", p)
	}
	if err != nil {
		n.Log.Error("snapshot prune failed", "err", err)
	}
	n.mirrorCovers(ctx, true)
}

func (n *Nightly) mirrorCovers(ctx context.Context, prune bool) {
	if n.CoversDir == "" {
		return
	}
	backup := filepath.Join(n.Dir, "covers")
	copied, err := copyCovers(n.CoversDir, backup, nil)
	deleted := 0
	if prune {
		var pruneErr error
		deleted, pruneErr = pruneCovers(n.CoversDir, backup, func() (map[string]bool, error) { return snapshotPictures(ctx, n.Dir) })
		err = errors.Join(err, pruneErr)
	}
	if err != nil {
		n.Log.Error("covers backup failed", "err", err)
	}
	if copied+deleted > 0 {
		n.Log.Info("covers backed up", "copied", copied, "deleted", deleted)
	}
}

func (n *Nightly) nextAfter(t time.Time) time.Time {
	// Where clocks go forward at midnight, tomorrow's 00:30 can be 23:30
	// today, already past.
	for day := t.Day(); ; day++ {
		if next := time.Date(t.Year(), t.Month(), day, n.Hour, n.Min, 0, 0, t.Location()); next.After(t) {
			return next
		}
	}
}

func (n *Nightly) now() time.Time {
	if n.Now != nil {
		return n.Now()
	}
	return time.Now()
}
