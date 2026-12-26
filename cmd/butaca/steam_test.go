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
	"github.com/mechie/butaca/internal/steamsync"
	"github.com/mechie/butaca/internal/store"
)

// logged cancels what's running once something is logged.
type logged struct {
	bytes.Buffer
	cancel context.CancelFunc
}

func (l *logged) Write(b []byte) (int, error) {
	defer l.cancel()
	return l.Buffer.Write(b)
}

func TestSyncSteam(t *testing.T) {
	t.Parallel()
	if perDay := 24 * time.Hour / steamsync.Every; perDay != 4 {
		t.Errorf("%d syncs a day", perDay)
	}
	d := dbtest.Migrated(t)
	d.Close()
	s := &steamsync.Syncer{Shared: &store.Shared{DB: d}, Queue: &jobs.Queue{DB: d}}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	l := &logged{cancel: cancel}
	log := slog.New(slog.NewTextHandler(l, nil))
	syncSteam(ctx, s, log)
	if strings.Count(l.String(), "scheduling Steam syncs") != 1 {
		t.Errorf("a failure logged %q", l.String())
	}
	// Stopping isn't a failure.
	l.Reset()
	syncSteam(ctx, s, log)
	if l.Len() != 0 {
		t.Errorf("stopped, it logged %q", l.String())
	}
}
