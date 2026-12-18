package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
)

//go:embed migrations/*.sql
var embedded embed.FS

var Migrations = mustSub(embedded, "migrations")

func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err)
	}
	return sub
}

// A Migration is one numbered SQL file, e.g. 0001_init.sql.
type Migration struct {
	Version int
	Name    string
	SQL     string
}

var migrationName = regexp.MustCompile(`^(\d{4})_([a-z0-9_]+)\.sql$`)

// LoadMigrations reads the migrations in fsys. Versions must run 1, 2, 3, ...
// with no gaps or duplicates, so a missing or misnumbered file is caught at
// startup rather than skipped.
func LoadMigrations(fsys fs.FS) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	var ms []Migration
	for _, e := range entries {
		if e.IsDir() || path.Ext(e.Name()) != ".sql" {
			continue
		}
		m := migrationName.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("migration %s: name must look like 0001_name.sql", e.Name())
		}
		body, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, err
		}
		v, _ := strconv.Atoi(m[1])
		ms = append(ms, Migration{Version: v, Name: e.Name(), SQL: string(body)})
	}
	slices.SortFunc(ms, func(a, b Migration) int { return a.Version - b.Version })
	for i, m := range ms {
		if m.Version != i+1 {
			return nil, fmt.Errorf("migration %s: expected version %04d", m.Name, i+1)
		}
	}
	return ms, nil
}

const createVersionTable = `CREATE TABLE IF NOT EXISTS schema_migrations (
	version    INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	applied_at TEXT NOT NULL
) STRICT`

// ErrNewerSchema means the database has migrations this binary doesn't
// know, i.e. it was written by a newer version of Butaca.
var ErrNewerSchema = errors.New("database schema is newer than this binary")

// Pending returns the migrations in fsys not yet applied to db.
func Pending(ctx context.Context, db *sql.DB, fsys fs.FS) ([]Migration, error) {
	ms, err := LoadMigrations(fsys)
	if err != nil {
		return nil, err
	}
	current, err := SchemaVersion(ctx, db)
	if err != nil {
		return nil, err
	}
	if current > len(ms) {
		return nil, fmt.Errorf("%w: database at version %d, binary knows %d", ErrNewerSchema, current, len(ms))
	}
	return ms[current:], nil
}

// SchemaVersion returns the highest applied migration, 0 for a new database.
func SchemaVersion(ctx context.Context, db *sql.DB) (int, error) {
	var exists bool
	err := db.QueryRowContext(ctx,
		`SELECT count(*) > 0 FROM sqlite_schema WHERE type = 'table' AND name = 'schema_migrations'`).Scan(&exists)
	if err != nil || !exists {
		return 0, err
	}
	var v int
	err = db.QueryRowContext(ctx, `SELECT coalesce(max(version), 0) FROM schema_migrations`).Scan(&v)
	return v, err
}

// Migrate applies the pending migrations in fsys, each in its own
// transaction together with its schema_migrations row, and returns the ones
// it applied.
func Migrate(ctx context.Context, db *sql.DB, fsys fs.FS) ([]Migration, error) {
	pending, err := Pending(ctx, db, fsys)
	if err != nil || len(pending) == 0 {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, createVersionTable); err != nil {
		return nil, err
	}
	var applied []Migration
	for _, m := range pending {
		ok, err := apply(ctx, db, m)
		if err != nil {
			return applied, fmt.Errorf("migration %s: %w", m.Name, err)
		}
		if ok {
			applied = append(applied, m)
		}
	}
	if len(applied) == 0 {
		return nil, nil
	}
	if err := recount(ctx, db); err != nil {
		return applied, fmt.Errorf("recounting genres: %w", err)
	}
	return applied, nil
}

// recount rebuilds genre_counts from the entries and their works' genres.
// Triggers keep it in step; rebuilding after every upgrade means a
// migration that changes works.genres in bulk, or a trigger that missed a
// case, leaves no drift behind for longer than one release.
func recount(ctx context.Context, db *sql.DB) error {
	var has bool
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) > 0 FROM sqlite_schema WHERE type = 'table' AND name = 'genre_counts'`).Scan(&has); err != nil || !has {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM genre_counts`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO genre_counts (user_id, type, genre, entries)
		SELECT e.user_id, w.type, g.value, count(DISTINCT e.id)
		FROM library_entries e JOIN works w ON w.id = e.work_id, json_each(w.genres) g
		WHERE e.deleted_at IS NULL AND g.type = 'text'
		GROUP BY 1, 2, 3`); err != nil {
		return err
	}
	return tx.Commit()
}

// apply runs one migration. It reports false if another process applied it
// first (transactions take the write lock up front, so the check is safe).
func apply(ctx context.Context, db *sql.DB, m Migration) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var done bool
	if err := tx.QueryRowContext(ctx,
		`SELECT count(*) > 0 FROM schema_migrations WHERE version = ?`, m.Version).Scan(&done); err != nil {
		return false, err
	}
	if done {
		return false, nil
	}
	if err := dropAuditTriggers(ctx, tx); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, m.SQL); err != nil {
		return false, err
	}
	if err := createAuditTriggers(ctx, tx); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))`,
		m.Version, m.Name); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
