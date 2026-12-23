// Package jobs runs Butaca's background work: the nightly snapshot on a
// clock, and a queue of jobs (refreshes, downloads) with retries.
package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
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
	// CoversDir, if set, is mirrored into Dir/covers after each snapshot, and
	// copied there at startup.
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
		n.mirrorCovers(false)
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
	n.mirrorCovers(true)
}

func (n *Nightly) mirrorCovers(prune bool) {
	if n.CoversDir == "" {
		return
	}
	copied, deleted, err := MirrorCovers(n.CoversDir, filepath.Join(n.Dir, "covers"), prune)
	if err != nil {
		n.Log.Error("covers backup failed", "err", err)
	} else if copied+deleted > 0 {
		n.Log.Info("covers backed up", "copied", copied, "deleted", deleted)
	}
}

// MirrorCovers copies src's new or changed cover files into dst (through
// a temporary name). With prune, files gone from src are deleted from
// dst, so a cover dropped under a provider's terms doesn't live on in the
// backups. Covers are written once and never edited, so a size match
// means unchanged.
func MirrorCovers(src, dst string, prune bool) (copied, deleted int, err error) {
	entries, err := os.ReadDir(src)
	if errors.Is(err, os.ErrNotExist) {
		entries, err = nil, nil
	}
	if err != nil {
		return 0, 0, err
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return 0, 0, err
	}
	want, copied, err := mirror(entries, src, dst)
	if err != nil || !prune {
		return copied, 0, err
	}
	have, err := os.ReadDir(dst)
	if err != nil {
		return copied, deleted, err
	}
	for _, e := range have {
		if e.Type().IsRegular() && !want[e.Name()] {
			if err := os.Remove(filepath.Join(dst, e.Name())); err != nil {
				return copied, deleted, err
			}
			deleted++
		}
	}
	return copied, deleted, nil
}

// mirror copies those of src's entries that dst lacks. there are the
// pictures src still had: one deleted since it was listed is no error.
func mirror(entries []os.DirEntry, src, dst string) (there map[string]bool, copied int, err error) {
	there = map[string]bool{}
	for _, e := range entries {
		if !Mirrored(e) {
			continue
		}
		from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		si, err := e.Info()
		if err == nil {
			if di, err := os.Stat(to); err == nil && di.Size() == si.Size() {
				there[e.Name()] = true
				continue
			}
			err = copyFile(from, to)
		}
		if err != nil {
			if _, gone := os.Lstat(from); errors.Is(gone, os.ErrNotExist) {
				continue
			}
			return there, copied, err
		}
		there[e.Name()] = true
		copied++
	}
	return there, copied, nil
}

// Mirrored reports whether MirrorCovers copies a file of the covers
// folder: not one still being written.
func Mirrored(e os.DirEntry) bool {
	return e.Type().IsRegular() && !strings.HasPrefix(e.Name(), ".")
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	// On disk before it takes its name, or a power cut could leave a
	// damaged copy that its size says is whole.
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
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
