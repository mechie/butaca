package db

import (
	"context"
	"database/sql"
)

// Querier is what a database and a transaction in it both do.
type Querier interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type txKey struct{}

// openTx is a transaction a context carries, and what waits for its commit.
type openTx struct {
	tx     *sql.Tx
	commit []func()
}

func carried(ctx context.Context) *openTx {
	o, _ := ctx.Value(txKey{}).(*openTx)
	return o
}

// InTx runs fn in the transaction ctx carries, or else in one of its own,
// which fn's context then carries: what is called with that context joins
// it, so it all commits or rolls back together.
func InTx(ctx context.Context, d *sql.DB, fn func(ctx context.Context, tx *sql.Tx) error) error {
	if o := carried(ctx); o != nil {
		return fn(ctx, o.tx)
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	o := &openTx{tx: tx}
	if err := fn(context.WithValue(ctx, txKey{}, o), tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, f := range o.commit {
		f()
	}
	return nil
}

// Conn is what to read and write through: the transaction ctx carries, or
// else the database.
func Conn(ctx context.Context, d *sql.DB) Querier {
	if o := carried(ctx); o != nil {
		return o.tx
	}
	return d
}

// Carried reports whether ctx carries a transaction, whose writes may
// still roll back.
func Carried(ctx context.Context) bool { return carried(ctx) != nil }

// AfterCommit runs fn once the transaction ctx carries has committed, and
// never if it rolls back; at once if ctx carries none.
func AfterCommit(ctx context.Context, fn func()) {
	if o := carried(ctx); o != nil {
		o.commit = append(o.commit, fn)
		return
	}
	fn()
}
