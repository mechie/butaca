package db

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRestore(t *testing.T) {
	ctx := t.Context()
	live, path := migrated(t)
	mustExec(t, live, `CREATE TABLE t(x)`)
	mustExec(t, live, `INSERT INTO t VALUES ('before')`)
	// A sign-in code still unredeemed when the snapshot is taken.
	mustExec(t, live, `INSERT INTO users (id, display_name, auth_subject) VALUES (1, 'Alex', 'alex@example.com')`)
	mustExec(t, live, `INSERT INTO oauth_clients (id, name, redirect_uris, created_at) VALUES ('c1', 'Claude', '[]', '2026-10-24T11:00:00Z')`)
	mustExec(t, live, `INSERT INTO oauth_codes (hash, client_id, user_id, redirect_uri, code_challenge, scope, resource, lifetime, expires_at)
		VALUES ('h', 'c1', 1, 'https://claude.ai/api/mcp/auth_callback', 'x', 'library:read library:write', 'https://butaca-mcp.example.ts.net/mcp', '1y', '2026-10-24T12:00:30Z')`)
	snap, err := Snapshot(ctx, live, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, live, `UPDATE t SET x = 'after'`)

	// While the app has the database open, -wal/-shm exist.
	if _, err := Restore(ctx, snap, path, false, time.Now()); !errors.Is(err, ErrInUse) {
		t.Fatalf("restore over an open database: %v", err)
	}
	live.Close()
	if _, err := os.Stat(path + "-wal"); err == nil {
		t.Fatal("-wal still there after close; the in-use check would misfire")
	}

	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	aside, err := Restore(ctx, snap, path, false, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(filepath.Dir(path), "replaced-20261024-120000"); aside != want {
		t.Errorf("aside %s, want %s", aside, want)
	}
	old, err := OpenReadOnly(ctx, filepath.Join(aside, "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if got := scalar[string](t, old, `SELECT x FROM t`); got != "after" {
		t.Errorf("replaced database has %q", got)
	}

	restored, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if got := scalar[string](t, restored, `SELECT x FROM t`); got != "before" {
		t.Errorf("restored database has %q", got)
	}
	if got := scalar[string](t, restored, `PRAGMA journal_mode`); got != "wal" {
		t.Errorf("restored journal_mode=%s", got)
	}
	// Its codes expire at once: one exchanged since would work again.
	if got := scalar[string](t, restored, `SELECT expires_at FROM oauth_codes`); got != Time(now) {
		t.Errorf("restored code expires at %s, want %s", got, Time(now))
	}
}

func TestRestoreRefusesBadSnapshot(t *testing.T) {
	_, path := migrated(t)
	bad := filepath.Join(t.TempDir(), "bad.sqlite3")
	os.WriteFile(bad, []byte("not a database"), 0o644)
	if _, err := Restore(t.Context(), bad, path, true, time.Now()); err == nil {
		t.Fatal("restored a bad snapshot")
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	for _, e := range entries {
		if e.IsDir() {
			t.Errorf("moved files aside for a bad snapshot: %s", e.Name())
		}
	}
}

func TestRestoreIntoEmpty(t *testing.T) {
	live, _ := migrated(t)
	snap, err := Snapshot(t.Context(), live, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "butaca.db")
	aside, err := Restore(t.Context(), snap, path, false, time.Now())
	if err != nil || aside != "" {
		t.Errorf("aside %q, err %v", aside, err)
	}
}
