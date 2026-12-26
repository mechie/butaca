package store

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/fuzzy"
)

func TestWaitingKept(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "sam@example.com")
	const today = fuzzy.Date("2026-10-24")
	unscored := func(userID int64) int { return must[Waiting](t)(s.Waiting(ctx, userID, today, time.UTC)).ToRate }

	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	p := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done"}))
	if n := unscored(u); n != 1 {
		t.Fatalf("unscored %d, want the one finished pass", n)
	}
	if n := unscored(other); n != 0 {
		t.Errorf("another user's unscored %d, want 0", n)
	}
	check(t, s.RatePass(ctx, u, p, Rating{Score: 8}, "", ""))
	if n := unscored(u); n != 0 {
		t.Errorf("unscored %d after scoring the pass, want 0", n)
	}

	// Another process's write counts too (an import run beside the
	// server): a second pool on the file stands in for one.
	var file string
	check(t, s.DB.QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&file))
	outside, err := db.Open(ctx, file)
	check(t, err)
	defer outside.Close()
	if _, err := outside.ExecContext(ctx, `UPDATE passes SET score = NULL WHERE id = ?`, p); err != nil {
		t.Fatal(err)
	}
	if n := unscored(u); n != 1 {
		t.Errorf("unscored %d after another process cleared the score, want 1", n)
	}

	// Kept counts are read without the database: with it closed, only a
	// new day has to count again, and fails.
	check(t, s.DB.Close())
	if n := unscored(u); n != 1 {
		t.Errorf("kept unscored %d, want 1", n)
	}
	if _, err := s.Waiting(ctx, u, "2026-10-25", time.UTC); err == nil {
		t.Error("a new day's counts came from the cache")
	}
}

func TestWaitingNotKept(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	kept := func(s *Store) int {
		s.waiting.mu.Lock()
		defer s.waiting.mu.Unlock()
		return len(s.waiting.byUser)
	}
	setup := func(s *Store) int64 {
		u := user(t, s, "alex@example.com")
		e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
		must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done"}))
		return u
	}
	const today = fuzzy.Date("2026-10-24")

	t.Run("no changes", func(t *testing.T) {
		s := &Store{DB: dbtest.Migrated(t)}
		u := setup(s)
		if w := must[Waiting](t)(s.Waiting(ctx, u, today, time.UTC)); w.ToRate != 1 {
			t.Errorf("unscored %d, want 1", w.ToRate)
		}
		if n := kept(s); n != 0 {
			t.Errorf("kept %d users' counts with nothing watching for changes", n)
		}
	})
	t.Run("in a transaction", func(t *testing.T) {
		s := newStore(t)
		u := setup(s)
		check(t, withTx(ctx, s.DB, func(ctx context.Context, _ *sql.Tx) error {
			if w := must[Waiting](t)(s.Waiting(ctx, u, today, time.UTC)); w.ToRate != 1 {
				t.Errorf("unscored %d, want 1", w.ToRate)
			}
			return nil
		}))
		if n := kept(s); n != 0 {
			t.Errorf("kept %d users' counts read in a transaction, which may roll back", n)
		}
	})
	t.Run("changes unreadable", func(t *testing.T) {
		s := newStore(t)
		u := setup(s)
		check(t, s.Changes.Close())
		if w := must[Waiting](t)(s.Waiting(ctx, u, today, time.UTC)); w.ToRate != 1 {
			t.Errorf("unscored %d, want 1", w.ToRate)
		}
		if n := kept(s); n != 0 {
			t.Errorf("kept %d users' counts with no version to keep them by", n)
		}
	})
	t.Run("count fails", func(t *testing.T) {
		s := newStore(t)
		u := setup(s)
		check(t, s.DB.Close())
		if _, err := s.Waiting(ctx, u, today, time.UTC); err == nil {
			t.Fatal("counting on a closed database succeeded")
		}
		if n := kept(s); n != 0 {
			t.Errorf("kept %d users' counts from a failed count", n)
		}
	})
}
