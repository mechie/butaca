// Package dbtest gives tests a freshly migrated database without paying
// for the migrations each time: they run once per test binary, and every
// test gets its own copy of the result.
package dbtest

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/mechie/butaca/internal/db"
)

var template = sync.OnceValues(migrate)

// migrate builds the template and keeps its bytes, so no file outlives it.
// VACUUM INTO writes a self-contained copy (no -wal beside it), which is
// what makes copying the bytes safe.
func migrate() ([]byte, error) {
	dir, err := os.MkdirTemp("", "butaca-dbtest-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(dir, "migrating.db"))
	if err != nil {
		return nil, err
	}
	defer d.Close()
	if _, err := db.Migrate(ctx, d, db.Migrations); err != nil {
		return nil, err
	}
	out := filepath.Join(dir, "template.db")
	if _, err := d.ExecContext(ctx, `VACUUM INTO ?`, out); err != nil {
		return nil, err
	}
	return os.ReadFile(out)
}

// Migrated returns a new database at the newest schema, opened as the app
// opens it and closed when the test ends.
func Migrated(t testing.TB) *sql.DB {
	t.Helper()
	d, _ := MigratedFile(t)
	return d
}

// MigratedFile is Migrated for tests that also need the database's path.
func MigratedFile(t testing.TB) (*sql.DB, string) {
	t.Helper()
	b, err := template()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "butaca.db")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d, path
}

// Changes watches d (db.WatchChanges) until the test ends, for a store
// that keeps what it read until the database changes.
func Changes(t testing.TB, d *sql.DB) *db.Changes {
	t.Helper()
	var path string
	if err := d.QueryRowContext(t.Context(), `SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	c, err := db.WatchChanges(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}
