package db

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// snapshotOf snapshots a migrated database after the seed SQL and
// returns the snapshot's path.
func snapshotOf(t *testing.T, seed ...string) string {
	t.Helper()
	d, _ := migrated(t)
	for _, q := range seed {
		mustExec(t, d, q)
	}
	snap, err := Snapshot(t.Context(), d, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func TestRestoreSignInCodes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)

	// A snapshot from before remote sign-in has no codes to expire.
	old := snapshotOf(t, `DROP TABLE oauth_codes`)
	if _, err := Restore(ctx, old, filepath.Join(t.TempDir(), "butaca.db"), false, now); err != nil {
		t.Errorf("restore without oauth_codes: %v", err)
	}

	// Codes that can't be expired fail the restore.
	stuck := snapshotOf(t,
		`INSERT INTO users (id, display_name, auth_subject) VALUES (1, 'Alex', 'alex@example.com')`,
		`INSERT INTO oauth_clients (id, name, redirect_uris, created_at) VALUES ('c1', 'Claude', '[]', '2026-10-24T11:00:00Z')`,
		`INSERT INTO oauth_codes (hash, client_id, user_id, redirect_uri, code_challenge, scope, resource, lifetime, expires_at)
			VALUES ('h', 'c1', 1, 'https://example.com/cb', 'x', 'library:read', 'https://example.ts.net/mcp', '1y', '2026-10-24T12:00:30Z')`,
		`CREATE TRIGGER keep_codes BEFORE UPDATE ON oauth_codes BEGIN SELECT RAISE(ABORT, 'codes kept'); END`)
	if _, err := Restore(ctx, stuck, filepath.Join(t.TempDir(), "butaca.db"), false, now); err == nil || !strings.Contains(err.Error(), "codes kept") {
		t.Errorf("restore with codes that can't expire: %v", err)
	}
}

func TestSnapshotNames(t *testing.T) {
	t.Parallel()
	d, _ := migrated(t)
	now := time.Date(2026, 10, 24, 3, 30, 0, 0, time.UTC)

	// A temporary file, which another process may be writing, holds its name.
	dir := t.TempDir()
	writing := filepath.Join(dir, SnapshotName(now)+".tmp")
	os.WriteFile(writing, []byte("partial"), 0o600)
	if p, err := Snapshot(t.Context(), d, dir, now); err != nil || p != filepath.Join(dir, SnapshotName(now.Add(time.Second))) {
		t.Errorf("beside a temporary file: %q, %v", p, err)
	}
	if b, err := os.ReadFile(writing); err != nil || string(b) != "partial" {
		t.Errorf("the temporary file holds %q, %v", b, err)
	}

	// A minute of names taken: the next second's is used, then none.
	dir = t.TempDir()
	for s := range 60 {
		os.WriteFile(filepath.Join(dir, SnapshotName(now.Add(time.Duration(s)*time.Second))), nil, 0o600)
	}
	if p, err := Snapshot(t.Context(), d, dir, now); err != nil || p != filepath.Join(dir, SnapshotName(now.Add(time.Minute))) {
		t.Errorf("60 seconds taken: %q, %v", p, err)
	}
	if p, err := Snapshot(t.Context(), d, dir, now); err == nil {
		t.Errorf("61 seconds taken: wrote %s", p)
	}
}

func TestPruneTmpAge(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Date(2026, 10, 24, 3, 30, 0, 0, time.UTC)
	touch := func(name string, age time.Duration) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, nil, 0o600)
		os.Chtimes(p, now.Add(-age), now.Add(-age))
		return p
	}
	// A kept snapshot is never taken for a stale temporary file, however
	// old the file; a temporary file is stale at exactly a day.
	kept := touch(SnapshotName(now.AddDate(0, 0, -1)), 72*time.Hour)
	stale := touch(SnapshotName(now)+".tmp", staleTmpAge)
	fresh := touch(SnapshotName(now.Add(time.Second))+".tmp", staleTmpAge-time.Second)
	removed, err := Prune(dir, DefaultRetention, now)
	if err != nil || len(removed) != 1 || removed[0] != stale {
		t.Errorf("removed %v, %v; want %s", removed, err, stale)
	}
	for _, p := range []string{kept, fresh} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s: %v", filepath.Base(p), err)
		}
	}
}

func TestOpenImmutable(t *testing.T) {
	t.Parallel()
	_, path := migrated(t, `CREATE TABLE t(x)`, `INSERT INTO t VALUES ('kept')`)
	d, err := OpenImmutable(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if got := scalar[string](t, d, `SELECT x FROM t`); got != "kept" {
		t.Errorf("read %q", got)
	}
	if _, err := d.Exec(`INSERT INTO t VALUES ('new')`); err == nil {
		t.Error("wrote to an immutable database")
	}
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		if _, err := os.Stat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s next to it: %v", suffix, err)
		}
	}

	missing := filepath.Join(t.TempDir(), "missing.db")
	if d, err := OpenImmutable(t.Context(), missing); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("opened a missing file: %v", err)
		if d != nil {
			d.Close()
		}
	}
}

func TestMigrateEdges(t *testing.T) {
	t.Parallel()
	if _, err := LoadMigrations(fstest.MapFS{"0001_a.sql": {}, "0003_c.sql": {}}); err == nil || err.Error() != "migration 0003_c.sql: expected version 0002" {
		t.Errorf("gap: %v", err)
	}
	// Nothing pending: nothing is written, so a read-only database will do.
	_, path := migrated(t)
	ro, err := OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if applied, err := Migrate(t.Context(), ro, Migrations); applied != nil || err != nil {
		t.Errorf("up to date: %v, %v", applied, err)
	}
}

// A query refused for its second statement leaves nothing open behind it.
func TestQueryRefusalCloses(t *testing.T) {
	t.Parallel()
	d, _ := openTest(t)
	for _, q := range []string{`SELECT 1; SELECT 2`, `SELECT 1; -- only a comment`} {
		QueryLimit(t.Context(), d, q, 0)
	}
	if err := d.Close(); err != nil {
		t.Errorf("close after the queries: %v", err)
	}
}
