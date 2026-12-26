package store_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/demo"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/store"
)

// BenchmarkWaiting times the menu's counts, which every page shows, on
// the demo library grown by 4,000 entries: counted afresh, as with no
// db.Changes, and kept until the database changes, as the server does.
//
//	go test ./internal/store -run '^$' -bench Waiting
func BenchmarkWaiting(b *testing.B) {
	ctx := b.Context()
	d := dbtest.Migrated(b)
	s := &store.Store{DB: d}
	u, err := (&store.Shared{DB: d}).EnsureUser(ctx, "alex@example.com", "Alex")
	if err != nil {
		b.Fatal(err)
	}
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	if err := demo.Seed(ctx, s, u.ID, now, ""); err != nil {
		b.Fatal(err)
	}
	types := []string{"movie", "book", "game", "show"}
	for i := range 4000 {
		n := store.NewEntry{Type: types[i%len(types)], Title: fmt.Sprintf("Extra %d", i)}
		if n.Type == "show" {
			n.Seasons = 2
		}
		e, err := s.AddEntry(ctx, u.ID, n)
		if err != nil {
			b.Fatal(err)
		}
		in := store.PassInput{Status: "done", Finished: "2026-03"}
		if i%5 != 0 {
			in.Score = 7
		}
		if _, err := s.AddPass(ctx, u.ID, e, in); err != nil {
			b.Fatal(err)
		}
	}
	today := fuzzy.DayOf(now)

	b.Run("counted", func(b *testing.B) {
		for b.Loop() {
			if _, err := s.Waiting(ctx, u.ID, today, time.UTC); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("kept", func(b *testing.B) {
		kept := &store.Store{DB: d, Changes: dbtest.Changes(b, d)}
		for b.Loop() {
			if _, err := kept.Waiting(ctx, u.ID, today, time.UTC); err != nil {
				b.Fatal(err)
			}
		}
	})
}
