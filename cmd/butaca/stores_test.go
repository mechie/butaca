package main

import (
	"context"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/demostores"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/storesync"
)

func TestSyncStores(t *testing.T) {
	t.Parallel()
	if every := storesync.Every; every != 12*time.Hour {
		t.Errorf("looked over every %s", every)
	}
	d := dbtest.Migrated(t)
	d.Close()
	s := &storesync.Syncer{Shared: &store.Shared{DB: d}, Queue: &jobs.Queue{DB: d}}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	l := &logged{cancel: cancel}
	log := slog.New(slog.NewTextHandler(l, nil))
	syncStores(ctx, s, log)
	if strings.Count(l.String(), "scheduling store syncs") != 1 {
		t.Errorf("a failure logged %q", l.String())
	}
	// Stopping isn't a failure.
	l.Reset()
	syncStores(ctx, s, log)
	if l.Len() != 0 {
		t.Errorf("stopped, it logged %q", l.String())
	}
}

func TestDemoStoresAsk(t *testing.T) {
	for v, want := range map[string]config{"": {}, "0": {}, "1": {DemoStores: true}, "http://127.0.0.1:9": {DemoStores: true, DemoStoresAsk: "http://127.0.0.1:9"}} {
		c, err := loadConfig(func(k string) string { return map[string]string{"BUTACA_DEMO_STORES": v}[k] })
		if err != nil || c.DemoStores != want.DemoStores || c.DemoStoresAsk != want.DemoStoresAsk {
			t.Errorf("%q: %v, asking %q, %v", v, c.DemoStores, c.DemoStoresAsk, err)
		}
	}
}

// The demo library's accounts hold no one's credentials: with it, no
// store is ever asked.
func TestDemoStoresAreNeverCalled(t *testing.T) {
	c, err := loadConfig(func(k string) string { return map[string]string{"BUTACA_DEMO_STORES": "1"}[k] })
	if err != nil {
		t.Fatal(err)
	}
	s := storeSyncer(c, nil, nil, nil, nil, slog.New(slog.DiscardHandler))
	accounts, files := demostores.Connectors("")
	if !reflect.DeepEqual(s.Accounts, accounts) || !reflect.DeepEqual(s.Files, files) {
		t.Errorf("connectors besides the demo's: %v, %v", s.Accounts, s.Files)
	}
}

func TestStoreConnectors(t *testing.T) {
	s := storeSyncer(config{}, nil, nil, nil, nil, slog.New(slog.DiscardHandler))
	for _, service := range []string{"itch", "gog", "epic"} {
		if !s.CanConnect(service) {
			t.Errorf("%s can't be connected", service)
		}
	}
}

func TestStoresRead(t *testing.T) {
	s := storeSyncer(config{}, nil, nil, nil, nil, slog.New(slog.DiscardHandler))
	if !s.CanImport("battlenet") {
		t.Error("Battle.net's games can't be imported")
	}
}
