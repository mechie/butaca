package db

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ncruces/go-sqlite3/driver"
)

// connectStores gives a user accounts at stores: two whose secrets are
// secret, one of them signed out, GOG's public name, and a file's games.
func connectStores(t *testing.T, d *sql.DB) {
	t.Helper()
	mustExec(t, d, `INSERT INTO users (id, display_name, auth_subject) VALUES (1, 'Alex', 'alex@example.com')`)
	mustExec(t, d, `INSERT INTO store_accounts (user_id, service, name, secret, signed_out_at, synced_at) VALUES
		(1, 'epic', 'alex', 'epic-s3cret', '2026-03-01T00:00:00Z', '2026-02-28T00:00:00Z'),
		(1, 'itch', 'alex', 'itch-s3cret', NULL, '2026-03-14T00:00:00Z'),
		(1, 'gog', 'alex', 'alex-on-gog', NULL, '2026-03-14T00:00:00Z'),
		(1, 'battlenet', '', NULL, NULL, '2026-03-14T00:00:00Z')`)
}

const storeAccounts = `SELECT group_concat(service || ':' || coalesce(secret, '-') || ':' || connected || ':' || coalesce(signed_out_at, '-') || ':' || synced_at, ' ')
	FROM (SELECT * FROM store_accounts WHERE user_id = 1 ORDER BY service)`

const signedOutStores = "battlenet:-:0:-:2026-03-14T00:00:00Z epic:" + NoSignIn + ":1:2026-03-01T00:00:00Z:2026-02-28T00:00:00Z " +
	"gog:alex-on-gog:1:-:2026-03-14T00:00:00Z itch:" + NoSignIn + ":1:2026-03-14T03:30:00Z:2026-03-14T00:00:00Z"

// manyConnected adds users with secrets as long as Epic's, which take
// several of the file's pages.
func manyConnected(t *testing.T, d *sql.DB) {
	t.Helper()
	for id := 2; id < 8; id++ {
		mustExec(t, d, `INSERT INTO users (id, display_name, auth_subject) VALUES (?1, 'Robin', ?1 || '@example.com')`, id)
		mustExec(t, d, `INSERT INTO store_accounts (user_id, service, name, secret) VALUES
			(?1, 'epic', 'robin', ?2), (?1, 'itch', 'robin', 'itch-s3cret-' || ?1)`, id, strings.Repeat("s3cret-", 200))
	}
}

func TestSnapshotLeavesSignInsOut(t *testing.T) {
	t.Parallel()
	d, path := migrated(t)
	connectStores(t, d)
	manyConnected(t, d)
	before := scalar[string](t, d, storeAccounts)
	// Replaced on use, each leaves its bytes in the file.
	for range 50 {
		mustExec(t, d, `UPDATE store_accounts SET secret = secret || 'x' WHERE service = 'epic'`)
	}
	mustExec(t, d, `UPDATE store_accounts SET secret = 'epic-s3cret' WHERE service = 'epic'`)
	now := time.Date(2026, 3, 14, 3, 30, 0, 0, time.UTC)
	for _, take := range []func(context.Context, *sql.DB, string, time.Time) (string, error){Snapshot, SnapshotBeforeUpdate} {
		snap, err := take(t.Context(), d, t.TempDir(), now)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(snap)
		b, err := os.ReadFile(snap)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte("s3cret")) {
			t.Errorf("%s holds a secret", name)
		}
		s, err := Open(t.Context(), snap)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if got := scalar[string](t, s, storeAccounts); got != signedOutStores {
			t.Errorf("%s has\n%s, want\n%s", name, got, signedOutStores)
		}
	}
	if got := scalar[string](t, d, storeAccounts); got != before {
		t.Errorf("the database has\n%s, had\n%s", got, before)
	}
	if names := list(t, filepath.Dir(path)); slices.ContainsFunc(names, func(n string) bool { return strings.Contains(n, "snapshot") }) {
		t.Errorf("left beside the database: %v", names)
	}
}

// A snapshot from before they left sign-ins out, as SQLite's own copy is.
func TestRestoreSignsStoresOut(t *testing.T) {
	t.Parallel()
	d, path := migrated(t)
	connectStores(t, d)
	manyConnected(t, d)
	old := filepath.Join(t.TempDir(), "butaca-20260301-033000Z.sqlite3")
	mustExec(t, d, `VACUUM INTO ?`, old)
	d.Close()
	if b, err := os.ReadFile(old); err != nil || !bytes.Contains(b, []byte("s3cret")) {
		t.Fatalf("the old snapshot has no secret, so this tests nothing: %v", err)
	}
	if _, err := Restore(t.Context(), old, path, false, time.Date(2026, 3, 14, 3, 30, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || bytes.Contains(b, []byte("s3cret")) {
		t.Errorf("the restored database's file holds a secret, or %v", err)
	}
	r, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got := scalar[string](t, r, storeAccounts); got != signedOutStores {
		t.Errorf("restored\n%s, want\n%s", got, signedOutStores)
	}
}

// Without its sign-ins taken out, there's no snapshot, nor anything left.
func TestSnapshotFailsWithSignIns(t *testing.T) {
	t.Parallel()
	d, path := migrated(t)
	connectStores(t, d)
	mustExec(t, d, `CREATE TRIGGER keep_secrets BEFORE UPDATE ON store_accounts BEGIN SELECT RAISE(ABORT, 'kept'); END`)
	dir := t.TempDir()
	if p, err := Snapshot(t.Context(), d, dir, time.Now()); err == nil || !strings.Contains(err.Error(), "kept") {
		t.Errorf("snapshot %q, %v", p, err)
	}
	if names := list(t, dir); len(names) != 0 {
		t.Errorf("the backup folder holds %v", names)
	}
	if names := list(t, filepath.Dir(path)); slices.ContainsFunc(names, func(n string) bool { return strings.Contains(n, "snapshot") }) {
		t.Errorf("left beside the database: %v", names)
	}
}

// An update takes one before migrating, when there may be no accounts yet.
func TestSnapshotOfAnOlderSchema(t *testing.T) {
	t.Parallel()
	d, path := openTest(t)
	all, err := LoadMigrations(Migrations)
	if err != nil {
		t.Fatal(err)
	}
	before := fstest.MapFS{}
	for _, m := range all {
		if m.Version < 47 { // 0047_store_games.sql
			before[m.Name] = &fstest.MapFile{Data: []byte(m.SQL)}
		}
	}
	if _, err := Migrate(t.Context(), d, before); err != nil {
		t.Fatal(err)
	}
	snap, err := Snapshot(t.Context(), d, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	if _, err := Restore(t.Context(), snap, path, false, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// What a crash left beside the database goes, a day later: another
// snapshot may be running.
func TestSnapshotTidiesUp(t *testing.T) {
	t.Parallel()
	d, path := migrated(t)
	dir := filepath.Dir(path)
	live, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	stale, day := live.ModTime().Add(-staleTmpAge-time.Hour), live.ModTime().Add(-staleTmpAge+time.Hour)
	for name, at := range map[string]time.Time{
		"butaca.db.1.snapshot.tmp": stale, "butaca.db.1.snapshot.tmp-journal": stale,
		"butaca.db.2.snapshot.tmp": day, "butaca.db.restore-3.tmp": stale, "other.db.4.snapshot.tmp": stale,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(dir, name), at, at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Snapshot(t.Context(), d, t.TempDir(), time.Now()); err != nil {
		t.Fatal(err)
	}
	got := slices.DeleteFunc(list(t, dir), func(n string) bool { return !strings.HasSuffix(n, "tmp") && !strings.HasSuffix(n, "tmp-journal") })
	if want := []string{"butaca.db.2.snapshot.tmp", "butaca.db.restore-3.tmp", "other.db.4.snapshot.tmp"}; !slices.Equal(got, want) {
		t.Errorf("kept %v, want %v", got, want)
	}
}

func TestSnapshotOfMemory(t *testing.T) {
	t.Parallel()
	d, err := driver.Open("file::memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if p, err := Snapshot(t.Context(), d, t.TempDir(), time.Now()); err == nil || !strings.Contains(err.Error(), "in memory") {
		t.Errorf("a snapshot at %q, %v", p, err)
	}
}

// With the data folder given as ".", its database has no folder in its path.
func TestRestoreInTheCurrentFolder(t *testing.T) {
	snap := snapshotOf(t)
	t.Chdir(t.TempDir())
	if _, err := Restore(t.Context(), snap, "butaca.db", false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if names := list(t, "."); !slices.Equal(names, []string{"butaca.db"}) {
		t.Errorf("the folder holds %v", names)
	}
}
