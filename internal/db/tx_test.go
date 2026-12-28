package db

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func TestInTx(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d, err := Open(ctx, filepath.Join(t.TempDir(), "tx.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.ExecContext(ctx, `CREATE TABLE t (n INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	count := func() (n int) {
		if err := d.QueryRowContext(ctx, `SELECT count(*) FROM t`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	add := func(ctx context.Context, n int) error {
		_, err := Conn(ctx, d).ExecContext(ctx, `INSERT INTO t VALUES (?)`, n)
		return err
	}

	// Without a transaction, a write is there at once, and so is what
	// waits for the commit.
	ran := 0
	if Carried(ctx) {
		t.Error("a plain context carries a transaction")
	}
	if err := add(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if AfterCommit(ctx, func() { ran++ }); ran != 1 || count() != 1 {
		t.Errorf("without a transaction: ran %d, %d rows", ran, count())
	}

	// One inside another is the same one: an error takes both back, and
	// nothing that waited runs.
	oops := errors.New("oops")
	both := func(end error) error {
		return InTx(ctx, d, func(ctx context.Context, outer *sql.Tx) error {
			err := InTx(ctx, d, func(ctx context.Context, inner *sql.Tx) error {
				if inner != outer || !Carried(ctx) {
					t.Error("the inner one is another transaction")
				}
				AfterCommit(ctx, func() {
					ran++
					if n := count(); n != 3 {
						t.Errorf("ran before the commit: %d rows", n)
					}
				})
				return add(ctx, 2)
			})
			if err != nil {
				return err
			}
			if ran != 1 || count() != 1 {
				t.Errorf("the inner one's end: ran %d, %d rows", ran, count())
			}
			if err := add(ctx, 3); err != nil {
				return err
			}
			return end
		})
	}
	if err := both(oops); !errors.Is(err, oops) || ran != 1 || count() != 1 {
		t.Errorf("rolled back: %v, ran %d, %d rows", err, ran, count())
	}
	if err := both(nil); err != nil || ran != 2 || count() != 3 {
		t.Errorf("committed: %v, ran %d, %d rows", err, ran, count())
	}

	// A commit that fails runs nothing, and a closed database starts none.
	if _, err := d.ExecContext(ctx, `CREATE TABLE child (n INTEGER REFERENCES t(n) DEFERRABLE INITIALLY DEFERRED)`); err != nil {
		t.Fatal(err)
	}
	err = InTx(ctx, d, func(ctx context.Context, tx *sql.Tx) error {
		AfterCommit(ctx, func() { ran++ })
		_, err := tx.ExecContext(ctx, `INSERT INTO child VALUES (99)`)
		return err
	})
	if err == nil || ran != 2 {
		t.Errorf("a refused commit: %v, ran %d", err, ran)
	}
	d.Close()
	if err := InTx(ctx, d, func(context.Context, *sql.Tx) error { ran++; return nil }); err == nil || ran != 2 {
		t.Errorf("closed: %v, ran %d", err, ran)
	}
}
