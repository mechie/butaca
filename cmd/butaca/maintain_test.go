package main

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/store"
)

// until cancels once text is logged.
type until struct {
	bytes.Buffer
	text   string
	cancel context.CancelFunc
}

func (u *until) Write(b []byte) (int, error) {
	if strings.Contains(string(b), u.text) {
		u.cancel()
	}
	return u.Buffer.Write(b)
}

// Matches left waiting without a job are looked for from the start.
func TestMaintainFindsStuckMatches(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	queue := &jobs.Queue{DB: d}
	log := slog.New(slog.DiscardHandler)
	r := &refresh.Refresher{Shared: &store.Shared{DB: d}, Queue: queue, Log: log}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); maintain(ctx, d, queue, r, log) }()
	for queued := false; !queued; time.Sleep(time.Millisecond) {
		var err error
		if queued, err = queue.Pending(ctx, match.KindStuck, "all"); err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	<-done

	// A failure is logged, but stopping isn't one.
	d.Close()
	const failed = "queueing a look for matches left waiting"
	ctx, cancel = context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	u := &until{text: failed, cancel: cancel}
	for _, want := range []int{1, 0} {
		u.Reset()
		maintain(ctx, d, queue, r, slog.New(slog.NewTextHandler(u, nil)))
		if n := strings.Count(u.String(), failed); n != want {
			t.Errorf("logged it %d times, want %d: %s", n, want, u.String())
		}
	}
}
