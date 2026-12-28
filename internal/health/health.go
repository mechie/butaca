// Package health runs the checks behind /healthz that the database
// answering doesn't cover: backups that stopped, covers left out, a disk filling up, a job
// runner that stalled. Results are kept briefly, so a burst of requests
// costs one look.
package health

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/jobs"
)

// A Check is one thing /healthz looks at.
type Check struct {
	// Name is all /healthz says of a failing check: it is served to
	// anyone who reaches the app, so no paths, sizes or times.
	Name string
	// Run returns why the check fails, for the log, or nil.
	Run func(ctx context.Context, now time.Time) error
}

// DefaultTTL is how long a Checker keeps its result.
const DefaultTTL = 30 * time.Second

// A Checker runs its checks at most once per TTL, one run at a time,
// and logs each check that starts or stops failing.
type Checker struct {
	Checks []Check
	TTL    time.Duration // 0: DefaultTTL
	Log    *slog.Logger
	Now    func() time.Time // time.Now if nil

	mu      sync.Mutex
	at      time.Time       // when the last run started; zero: none finished
	failing []string        // the last run's
	running chan struct{}   // closed when the run in flight ends; nil: none
	current string          // the check the run in flight is on
	failed  map[string]bool // the run's own: one at a time
}

// Failing returns the names of the failing checks, in order, from a
// result at most TTL old, starting a run if none is in flight. If ctx
// ends first (a check hangs on a stalled mount, say), it returns the last
// result and the check the run is stuck on: that one counts as failing.
func (c *Checker) Failing(ctx context.Context) []string {
	c.mu.Lock()
	now := c.now()
	ttl := c.TTL
	if ttl == 0 {
		ttl = DefaultTTL
	}
	if c.running == nil {
		if !c.at.IsZero() && now.Sub(c.at) < ttl {
			defer c.mu.Unlock()
			return slices.Clone(c.failing)
		}
		c.running = make(chan struct{})
		if len(c.Checks) > 0 { // before the run starts, for a caller already out of time
			c.current = c.Checks[0].Name
		}
		go c.run(now, c.running) // #nosec G118 -- the run outlives the caller on purpose: one run in flight, which later callers wait on
	}
	done := c.running
	c.mu.Unlock()

	select {
	case <-done:
		c.mu.Lock()
		defer c.mu.Unlock()
		return slices.Clone(c.failing)
	case <-ctx.Done():
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	failing := slices.Clone(c.failing)
	if c.current != "" && !slices.Contains(failing, c.current) {
		failing = append(failing, c.current)
	}
	return failing
}

// run runs every check. Checks take no deadline: a hung one holds up
// only this run, which callers stop waiting for.
func (c *Checker) run(now time.Time, done chan struct{}) {
	if c.failed == nil {
		c.failed = map[string]bool{}
	}
	var failing []string
	for _, ch := range c.Checks {
		c.mu.Lock()
		c.current = ch.Name
		c.mu.Unlock()
		err := ch.Run(context.Background(), now)
		switch {
		case err != nil && !c.failed[ch.Name]:
			c.Log.Error("health: check failing", "check", ch.Name, "err", err)
		case err == nil && c.failed[ch.Name]:
			c.Log.Info("health: check passing again", "check", ch.Name)
		}
		c.failed[ch.Name] = err != nil
		if err != nil {
			failing = append(failing, ch.Name)
		}
	}
	c.mu.Lock()
	c.at, c.failing, c.running, c.current = now, failing, nil, ""
	c.mu.Unlock()
	close(done)
}

func (c *Checker) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// BackupGrace is how long after the process starts Backups passes
// whatever the folder holds: the startup snapshot, taken when the newest
// is over a day old, may still be under way.
const BackupGrace = time.Hour

// Backups fails when the newest snapshot in dir is older than maxAge, or
// there is none, or dir can't be read, once the process has run for
// BackupGrace. The snapshot job only logs its failures, so this is where
// a backup folder that went missing or read-only shows.
func Backups(dir string, maxAge time.Duration, started time.Time) Check {
	return Check{Name: "backups", Run: func(_ context.Context, now time.Time) error {
		if now.Sub(started) < BackupGrace {
			return nil
		}
		snaps, err := db.ListSnapshots(dir, now.Location())
		if err != nil {
			return err
		}
		if len(snaps) == 0 {
			return fmt.Errorf("no snapshot in %s", dir)
		}
		if age := now.Sub(snaps[0].Taken); age > maxAge {
			return fmt.Errorf("newest snapshot, %s, is %s old", snaps[0].Path, age.Round(time.Minute))
		}
		return nil
	}}
}

// Covers fails when a picture in dir older than maxAge isn't in its
// backup, once the process has run for BackupGrace: the nightly copy
// fails, which the snapshot job only logs. Custom covers and people's
// photos aren't in the export, so that copy is the only one.
//
// A run lists the backup, but looks at each copy only until it was whole
// once: a look at every one takes longer than /healthz waits where the
// folder is shared with a host, and a finished copy isn't written again.
func Covers(dir, backup string, maxAge time.Duration, started time.Time) Check {
	whole := map[string]bool{}
	return Check{Name: "covers", Run: func(_ context.Context, now time.Time) error {
		if now.Sub(started) < BackupGrace {
			return nil
		}
		pictures, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		copies, err := os.ReadDir(backup)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		copied := map[string]bool{}
		for _, c := range copies {
			copied[c.Name()] = true
		}
		maps.DeleteFunc(whole, func(name string, _ bool) bool { return !copied[name] })
		for _, e := range pictures {
			if !jobs.Mirrored(e) {
				continue
			}
			info, err := e.Info()
			if errors.Is(err, os.ErrNotExist) { // deleted since
				continue
			}
			if err != nil {
				return err
			}
			age := now.Sub(info.ModTime())
			if age <= maxAge {
				continue
			}
			if copied[e.Name()] && !whole[e.Name()] {
				// The same size is what MirrorCovers takes for a whole copy.
				c, err := os.Stat(filepath.Join(backup, e.Name()))
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
				whole[e.Name()] = err == nil && c.Size() == info.Size()
			}
			if !copied[e.Name()] || !whole[e.Name()] {
				return fmt.Errorf("%s, saved %s ago, isn't in %s", e.Name(), age.Round(time.Minute), backup)
			}
		}
		return nil
	}}
}

// errNoStatfs is freeBytes on a system it can't ask.
var errNoStatfs = errors.New("free space unknown on this system")

// freeSpace is freeBytes, but for tests, which can't set a disk's free
// space to the byte.
var freeSpace = freeBytes

// Disk fails when the filesystem of any of dirs has less free than
// minFree, or than three times the database's size: on one disk, room
// for a snapshot of it, the copy beside it that's made from, and its
// write-ahead log to grow.
func Disk(dbPath string, minFree uint64, dirs ...string) Check {
	return Check{Name: "disk", Run: func(context.Context, time.Time) error {
		need := minFree
		if size, err := fileSize(dbPath); err != nil {
			return err
		} else if 3*size > need {
			need = 3 * size
		}
		for _, dir := range dirs {
			free, err := freeSpace(dir)
			if errors.Is(err, errNoStatfs) {
				return nil
			}
			if err != nil {
				return err
			}
			if free < need {
				return fmt.Errorf("%s has %d MiB free, under %d MiB", dir, free>>20, need>>20)
			}
		}
		return nil
	}}
}

// Jobs fails when the job runner hasn't finished a pass (a job, or a
// look for due ones) for longer than limit: it is stuck in a job or no
// longer running. last is the runner's LastPass; until its first, the
// process's start stands in.
func Jobs(last func() time.Time, limit time.Duration, started time.Time) Check {
	return Check{Name: "jobs", Run: func(_ context.Context, now time.Time) error {
		t := last()
		if t.Before(started) {
			t = started
		}
		if age := now.Sub(t); age > limit {
			return fmt.Errorf("the job runner's last pass was %s ago", age.Round(time.Minute))
		}
		return nil
	}}
}
