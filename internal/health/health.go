// Package health runs the checks behind /healthz that the database
// answering doesn't cover: backups that stopped, a disk filling up, a job
// runner that stalled. Results are kept briefly, so a burst of requests
// costs one look.
package health

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/mechie/butaca/internal/db"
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

// A Checker runs its checks at most once per TTL and logs each one that
// starts or stops failing.
type Checker struct {
	Checks []Check
	TTL    time.Duration // 0: DefaultTTL
	Log    *slog.Logger
	Now    func() time.Time // time.Now if nil

	mu      sync.Mutex
	at      time.Time // when failing was found; zero: never
	failing []string
	failed  map[string]bool
}

// Failing returns the names of the failing checks, in order, from a
// result at most TTL old. Callers wait for one run at a time.
func (c *Checker) Failing(ctx context.Context) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	ttl := c.TTL
	if ttl == 0 {
		ttl = DefaultTTL
	}
	if !c.at.IsZero() && now.Sub(c.at) < ttl {
		return c.failing
	}
	if c.failed == nil {
		c.failed = map[string]bool{}
	}
	var failing []string
	for _, ch := range c.Checks {
		err := ch.Run(ctx, now)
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
	c.at, c.failing = now, failing
	return failing
}

func (c *Checker) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// since is how long ago t was, counting from started if t is earlier:
// until a process has run for a check's limit, its start stands in for
// the first snapshot or pass, which may still be under way.
func since(now, t, started time.Time) time.Duration {
	if t.Before(started) {
		t = started
	}
	return now.Sub(t)
}

// Backups fails when the newest snapshot in dir is older than maxAge, or
// dir can't be read. The snapshot job only logs its failures, so this is
// where a backup folder that went missing or read-only shows.
func Backups(dir string, maxAge time.Duration, started time.Time) Check {
	return Check{Name: "backups", Run: func(_ context.Context, now time.Time) error {
		snaps, err := db.ListSnapshots(dir, now.Location())
		if err != nil {
			return err
		}
		var newest time.Time
		if len(snaps) > 0 {
			newest = snaps[0].Taken
		}
		if age := since(now, newest, started); age > maxAge {
			if newest.IsZero() {
				return fmt.Errorf("no snapshot in %s after %s", dir, age.Round(time.Minute))
			}
			return fmt.Errorf("newest snapshot, %s, is %s old", snaps[0].Path, age.Round(time.Minute))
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
// minFree, or than twice the database's size: room for a snapshot of it
// and for its write-ahead log to grow.
func Disk(dbPath string, minFree uint64, dirs ...string) Check {
	return Check{Name: "disk", Run: func(context.Context, time.Time) error {
		need := minFree
		if size, err := fileSize(dbPath); err != nil {
			return err
		} else if 2*size > need {
			need = 2 * size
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
// longer running. last is the runner's LastPass.
func Jobs(last func() time.Time, limit time.Duration, started time.Time) Check {
	return Check{Name: "jobs", Run: func(_ context.Context, now time.Time) error {
		if age := since(now, last(), started); age > limit {
			return fmt.Errorf("the job runner's last pass was %s ago", age.Round(time.Minute))
		}
		return nil
	}}
}
