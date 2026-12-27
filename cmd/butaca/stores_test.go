package main

import (
	"log/slog"
	"reflect"
	"testing"

	"github.com/mechie/butaca/internal/demostores"
)

// The demo library's accounts hold no one's credentials: with it, no
// store is ever asked.
func TestDemoStoresAreNeverCalled(t *testing.T) {
	c, err := loadConfig(func(k string) string { return map[string]string{"BUTACA_DEMO_STORES": "1"}[k] })
	if err != nil {
		t.Fatal(err)
	}
	s := storeSyncer(c, nil, nil, nil, nil, slog.New(slog.DiscardHandler))
	accounts, files := demostores.Connectors()
	if !reflect.DeepEqual(s.Accounts, accounts) || !reflect.DeepEqual(s.Files, files) {
		t.Errorf("connectors besides the demo's: %v, %v", s.Accounts, s.Files)
	}
}
