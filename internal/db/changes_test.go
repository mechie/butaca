package db

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestChanges(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d, path := openTest(t)
	if _, err := d.ExecContext(ctx, `CREATE TABLE t (x INTEGER)`); err != nil {
		t.Fatal(err)
	}
	c, err := WatchChanges(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	version := func() Version {
		t.Helper()
		v, err := c.Version(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	exec := func(q string) {
		t.Helper()
		if _, err := d.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}

	v := version()
	var n int
	if err := d.QueryRowContext(ctx, `SELECT count(*) FROM t`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if got := version(); got != v {
		t.Errorf("a read changed the version: %v, then %v", v, got)
	}

	exec(`INSERT INTO t VALUES (1)`)
	if got := version(); got == v {
		t.Errorf("a commit by the pool kept the version %v", got)
	}

	// Another process's commit counts too: a second pool on the file
	// stands in for one.
	v = version()
	other, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.ExecContext(ctx, `UPDATE t SET x = 2`); err != nil {
		t.Fatal(err)
	}
	if got := version(); got == v {
		t.Errorf("a commit by another pool kept the version %v", got)
	}

	// What's rolled back never changed anything.
	v = version()
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO t VALUES (3)`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if got := version(); got != v {
		t.Errorf("a rolled-back write changed the version: %v, then %v", v, got)
	}

	// A new connection's counts start over, so its versions are new.
	c.conn.Close()
	if _, err := c.Version(ctx); err == nil {
		t.Fatal("Version on a closed connection succeeded")
	}
	if got := version(); got == v {
		t.Errorf("a new connection kept the version %v", got)
	}
}

func TestWatchChangesMissing(t *testing.T) {
	t.Parallel()
	if c, err := WatchChanges(context.Background(), filepath.Join(t.TempDir(), "none.db")); err == nil {
		c.Close()
		t.Error("watching a missing database succeeded")
	}
}

func TestChangesClose(t *testing.T) {
	t.Parallel()
	_, path := openTest(t)
	c, err := WatchChanges(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Version(t.Context()); err == nil {
		t.Error("Version after Close succeeded")
	}
}

func TestChangesOutlastCancelledRequests(t *testing.T) {
	t.Parallel()
	_, path := openTest(t)
	c, err := WatchChanges(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	v, err := c.Version(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// A request that gave up neither fails nor drops the connection, whose
	// versions would then all be new.
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := c.Version(gone); err != nil || got != v {
		t.Errorf("Version for a cancelled request: %v, %v; want %v", got, err, v)
	}
	if got, err := c.Version(t.Context()); err != nil || got != v {
		t.Errorf("Version after a cancelled request: %v, %v; want %v", got, err, v)
	}
}

func TestChangesWaitInLine(t *testing.T) {
	t.Parallel()
	_, path := openTest(t)
	c, err := WatchChanges(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	v, err := c.Version(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	version := func(ctx context.Context) <-chan error {
		done := make(chan error, 1)
		go func() {
			got, err := c.Version(ctx)
			if err == nil && got != v {
				err = errors.New("version changed")
			}
			done <- err
		}()
		return done
	}
	settled := func(done <-chan error) error {
		t.Helper()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			t.Fatal("Version still waits")
			return nil
		}
	}

	c.turn <- struct{}{} // another request's turn, stuck
	// Give it back if the test stops early, or Close would wait for it.
	t.Cleanup(func() {
		select {
		case <-c.turn:
		default:
		}
	})
	// A request that gives up leaves the line at once.
	gone, cancel := context.WithCancel(t.Context())
	left := version(gone)
	cancel()
	if err := settled(left); !errors.Is(err, context.Canceled) {
		t.Errorf("Version for a request that gave up waiting: %v, want %v", err, context.Canceled)
	}
	// One still there takes its turn once the other's ends.
	waiting := version(t.Context())
	select {
	case err := <-waiting:
		t.Fatalf("Version ran during another's turn: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	<-c.turn
	if err := settled(waiting); err != nil {
		t.Errorf("Version after waiting its turn: %v", err)
	}
}
