package db

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3/driver"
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

	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	aside, err := Restore(ctx, snap, path, false, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(filepath.Dir(path), "replaced-20261024-120000Z"); aside != want {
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

// The app stopped, having read the database (butaca sql, or the restore
// before) leaves -wal and -shm files, which don't mean it's in use.
func TestRestoreAfterReading(t *testing.T) {
	ctx := t.Context()
	live, path := migrated(t)
	mustExec(t, live, `CREATE TABLE t(x)`)
	snap, err := Snapshot(ctx, live, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, live, `INSERT INTO t VALUES ('after')`)
	live.Close()
	ro, err := OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if got := scalar[string](t, ro, `SELECT x FROM t`); got != "after" {
		t.Fatalf("read %q", got)
	}
	// Reading counts as using it.
	if _, err := Restore(ctx, snap, path, false, time.Now()); !errors.Is(err, ErrInUse) {
		t.Fatalf("restore while it's read: %v", err)
	}
	ro.Close()
	if _, err := os.Stat(path + "-shm"); err != nil {
		t.Fatalf("reading left no files, so this tests nothing: %v", err)
	}
	now := time.Now()
	for i := range 2 {
		aside, err := Restore(ctx, snap, path, false, now.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatalf("restore %d: %v", i+1, err)
		}
		old, err := OpenReadOnly(ctx, filepath.Join(aside, "butaca.db"))
		if err != nil {
			t.Fatal(err)
		}
		if got, want := scalar[int64](t, old, `SELECT count(*) FROM t`), int64(1-i); got != want {
			t.Errorf("restore %d put aside a database with %d rows, want %d", i+1, got, want)
		}
		old.Close()
	}
}

// What can't be got ready never takes the database's place.
func TestRestoreFailsBeforeSwapping(t *testing.T) {
	ctx := t.Context()
	stuck := snapshotOf(t,
		`INSERT INTO users (id, display_name, auth_subject) VALUES (1, 'Alex', 'alex@example.com')`,
		`INSERT INTO oauth_clients (id, name, redirect_uris, created_at) VALUES ('c1', 'Claude', '[]', '2026-10-24T11:00:00Z')`,
		`INSERT INTO oauth_codes (hash, client_id, user_id, redirect_uri, code_challenge, scope, resource, lifetime, expires_at)
			VALUES ('h', 'c1', 1, 'https://example.com/cb', 'x', 'library:read', 'https://example.ts.net/mcp', '1y', '2026-10-24T12:00:30Z')`,
		`CREATE TRIGGER keep_codes BEFORE UPDATE ON oauth_codes BEGIN SELECT RAISE(ABORT, 'codes kept'); END`)
	live, path := migrated(t)
	mustExec(t, live, `CREATE TABLE t(x)`)
	mustExec(t, live, `INSERT INTO t VALUES ('current')`)
	live.Close()
	if aside, err := Restore(ctx, stuck, path, false, time.Now()); err == nil || aside != "" {
		t.Fatalf("aside %q, err %v", aside, err)
	}
	if names := list(t, filepath.Dir(path)); !slices.Equal(names, []string{"butaca.db"}) {
		t.Errorf("left behind %v", names)
	}
	d, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if got := scalar[string](t, d, `SELECT x FROM t`); got != "current" {
		t.Errorf("the database has %q", got)
	}
}

// A database too damaged to open can only be replaced with force.
func TestRestoreOverDamage(t *testing.T) {
	ctx := t.Context()
	live, path := migrated(t)
	snap, err := Snapshot(ctx, live, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	live.Close()
	for _, p := range []string{path, path + "-wal"} {
		if err := os.WriteFile(p, []byte("not a database, whatever its name says"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Restore(ctx, snap, path, false, time.Now()); err == nil || errors.Is(err, ErrInUse) {
		t.Fatalf("without force: %v", err)
	}
	if _, err := Restore(ctx, snap, path, true, time.Now()); err != nil {
		t.Fatalf("with force: %v", err)
	}
	if names := list(t, filepath.Dir(path)); len(names) != 2 || names[0] != "butaca.db" {
		t.Errorf("the folder holds %v, want the database and what it replaced", names)
	}
}

// A file that can't be looked at isn't a missing one: whether the
// database is in use, or there to put aside, can't be told.
func TestRestoreUnreadable(t *testing.T) {
	ctx := t.Context()
	live, path := migrated(t)
	snap, err := Snapshot(ctx, live, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	live.Close()
	for _, name := range []string{"butaca.db-journal", "butaca.db-shm", "butaca.db-wal", "butaca.db"} {
		os.Remove(filepath.Join(filepath.Dir(path), name))
		if err := os.Symlink(name, filepath.Join(filepath.Dir(path), name)); err != nil { // to itself
			t.Fatal(err)
		}
		before := list(t, filepath.Dir(path))
		for _, force := range []bool{false, true} {
			if _, err := Restore(ctx, snap, path, force, time.Now()); err == nil {
				t.Fatalf("%s, force %v: restored", name, force)
			}
			if after := list(t, filepath.Dir(path)); !slices.Equal(after, before) {
				t.Errorf("%s, force %v: the folder holds %v, want %v", name, force, after, before)
			}
		}
		if err := os.Remove(filepath.Join(filepath.Dir(path), name)); err != nil {
			t.Fatal(err)
		}
	}
}

// A restore cleans up its own copy, not one another restore got ready.
func TestRestoreLeavesOthersCopies(t *testing.T) {
	live, path := migrated(t)
	snap, err := Snapshot(t.Context(), live, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	live.Close()
	other, err := copyBeside(t.Context(), snap, path, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(t.Context(), snap, path, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Error(err)
	}
}

// With the database gone, nothing can have it open.
func TestRestoreOverLeftovers(t *testing.T) {
	live, path := migrated(t)
	snap, err := Snapshot(t.Context(), live, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	live.Close()
	if err := errors.Join(os.Remove(path), os.WriteFile(path+"-wal", []byte("left"), 0o600)); err != nil {
		t.Fatal(err)
	}
	aside, err := Restore(t.Context(), snap, path, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := list(t, aside); !slices.Equal(got, []string{"butaca.db-wal"}) {
		t.Errorf("put aside %v", got)
	}
}

// Having looked once doesn't hide who opens the database next.
func TestAloneTwice(t *testing.T) {
	live, path := migrated(t)
	live.Close()
	read := func() *sql.DB {
		d, err := OpenReadOnly(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		scalar[int64](t, d, `SELECT count(*) FROM users`)
		return d
	}
	read().Close() // leaves files beside it
	if err := alone(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	reader := read()
	defer reader.Close()
	if err := alone(t.Context(), path); !errors.Is(err, ErrInUse) {
		t.Errorf("with a reader: %v", err)
	}
}

// The app can start while the copy is being made.
func TestSwapLooksAgain(t *testing.T) {
	live, path := migrated(t)
	mustExec(t, live, `CREATE TABLE t(x)`)
	snap, err := Snapshot(t.Context(), live, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, live, `INSERT INTO t VALUES ('since')`) // in the -wal
	tmp, err := copyBeside(t.Context(), snap, path, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if aside, err := swap(t.Context(), tmp, path, false, time.Now()); !errors.Is(err, ErrInUse) || aside != "" {
		t.Fatalf("aside %q, err %v", aside, err)
	}
	aside, err := swap(t.Context(), tmp, path, true, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := list(t, aside); !slices.Equal(got, []string{"butaca.db", "butaca.db-shm", "butaca.db-wal"}) {
		t.Errorf("put aside %v", got)
	}
	restored, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if n := scalar[int64](t, restored, `SELECT count(*) FROM t`); n != 0 {
		t.Errorf("the restored database has %d rows of the one it replaced", n)
	}
}

func TestSwapPutsBack(t *testing.T) {
	live, path := migrated(t)
	mustExec(t, live, `CREATE TABLE t(x)`) // in the -wal
	dir := filepath.Dir(path)
	before := list(t, dir)
	if len(before) != 3 {
		t.Fatalf("beside the database: %v", before)
	}
	missing := filepath.Join(dir, "missing")
	if aside, err := swap(t.Context(), missing, path, true, time.Now()); !errors.Is(err, os.ErrNotExist) || aside != "" {
		t.Errorf("aside %q, err %v", aside, err)
	}
	if after := list(t, dir); !slices.Equal(after, before) {
		t.Errorf("left %v, want %v", after, before)
	}
	if n := scalar[int64](t, live, `SELECT count(*) FROM t`); n != 0 {
		t.Errorf("%d rows", n)
	}

	empty := t.TempDir()
	if aside, err := swap(t.Context(), missing, filepath.Join(empty, "butaca.db"), true, time.Now()); err == nil || aside != "" {
		t.Errorf("with nothing to put back: aside %q, err %v", aside, err)
	}
}

// What can't go back stays aside, and the caller is told where.
func TestPutBackPartly(t *testing.T) {
	aside := t.TempDir()
	stuck := filepath.Join(aside, "butaca.db")
	if err := os.WriteFile(stuck, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("full")
	got, err := putBack(aside, []string{filepath.Join(t.TempDir(), "gone", "butaca.db")}, failed)
	if got != aside || !errors.Is(err, failed) || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("aside %q, err %v", got, err)
	}
	if there, err := exists(stuck); !there || err != nil {
		t.Errorf("the file left aside: %v, %v", there, err)
	}
}

// A crash can leave a journal that rolls back a change the database was in
// the middle of. It must reach that database, and never the restored one.
func TestRestoreOverHotJournal(t *testing.T) {
	for _, force := range []bool{false, true} {
		live, path := migrated(t)
		snap, err := Snapshot(t.Context(), live, t.TempDir(), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		mustExec(t, live, `CREATE TABLE t(x)`)
		mustExec(t, live, `INSERT INTO t VALUES ('kept')`)
		live.Close()
		d, err := driver.Open(dsn(path, "mode=rw&_pragma=journal_mode(delete)&_pragma=cache_size(5)"))
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		tx, err := d.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`UPDATE years SET year = year + 10000`); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 500)
			INSERT INTO t SELECT randomblob(2000) FROM n`); err != nil {
			t.Fatal(err)
		}
		crashed := filepath.Join(t.TempDir(), "butaca.db")
		for _, suffix := range []string{"", "-journal"} {
			b, err := os.ReadFile(path + suffix)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(crashed+suffix, b, 0o600); err != nil {
				t.Fatal(err)
			}
		}

		aside, err := Restore(t.Context(), snap, crashed, force, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := Verify(t.Context(), crashed); err != nil {
			t.Errorf("force %v: the restored database: %v", force, err)
		}
		old, err := Open(t.Context(), filepath.Join(aside, "butaca.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer old.Close()
		if n := scalar[int64](t, old, `SELECT count(*) FROM t`); n != 1 {
			t.Errorf("force %v: the replaced database has %d rows, want 1", force, n)
		}
	}
}

// Going back to a database that was put aside takes what its -wal holds.
func TestRestoreWithWAL(t *testing.T) {
	live, path := migrated(t)
	mustExec(t, live, `CREATE TABLE t(x)`)
	if fi, err := os.Stat(path + "-wal"); err != nil || fi.Size() == 0 {
		t.Fatalf("nothing in the -wal: %v", err)
	}
	to := filepath.Join(t.TempDir(), "butaca.db")
	if _, err := Restore(t.Context(), path, to, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	restored, err := OpenReadOnly(t.Context(), to)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	scalar[int64](t, restored, `SELECT count(*) FROM t`)
}

func TestRestoreThroughLink(t *testing.T) {
	live, path := migrated(t)
	snap, err := Snapshot(t.Context(), live, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "butaca.db")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(t.Context(), snap, link, false, time.Now()); !errors.Is(err, ErrInUse) {
		t.Errorf("while in use: %v", err)
	}
	live.Close()
	if _, err := Restore(t.Context(), snap, link, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if to, err := os.Readlink(link); err != nil || to != path {
		t.Errorf("the link is now %q, %v", to, err)
	}
}

// A database without its -wal lacks changes: they go back together or
// stay aside together.
func TestPutBackAllOrNothing(t *testing.T) {
	live, path := migrated(t)
	defer live.Close()
	mustExec(t, live, `CREATE TABLE t(x)`)
	dir := filepath.Dir(path)
	aside := filepath.Join(dir, "replaced")
	if err := os.Mkdir(aside, 0o700); err != nil {
		t.Fatal(err)
	}
	moved := []string{path, path + "-wal", path + "-shm"}
	for _, p := range moved {
		if err := os.Rename(p, filepath.Join(aside, filepath.Base(p))); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(path+"-wal", 0o700); err != nil { // in the way
		t.Fatal(err)
	}
	if got, err := putBack(aside, moved, errors.New("full")); got != aside || err == nil {
		t.Errorf("aside %q, err %v", got, err)
	}
	if got := list(t, aside); !slices.Equal(got, []string{"butaca.db", "butaca.db-shm", "butaca.db-wal"}) {
		t.Errorf("aside holds %v", got)
	}
}

func TestDropWAL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "butaca.db")
	write := func(body string) {
		for _, p := range []string{path + "-wal", path + "-shm"} {
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	write("changes")
	if err := dropWAL(path); err == nil || len(list(t, filepath.Dir(path))) != 2 {
		t.Errorf("a -wal with changes in it: %v", err)
	}
	write("")
	for range 2 {
		if err := dropWAL(path); err != nil || len(list(t, filepath.Dir(path))) != 0 {
			t.Errorf("an empty -wal, then none: %v", err)
		}
	}
	if err := os.Symlink("butaca.db-wal", path+"-wal"); err != nil {
		t.Fatal(err)
	}
	if err := dropWAL(path); err == nil {
		t.Error("a -wal that can't be looked at")
	}
}

func list(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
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

// A restore cut off between its two renames leaves the database in the
// folder it moves it into, and a new one mustn't be started in its place.
func TestMovedAside(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "butaca.db")
	put := func(name ...string) string {
		t.Helper()
		p := filepath.Join(append([]string{dir}, name...)...)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		return filepath.Dir(p)
	}
	moved := func(what, path, aside string) {
		t.Helper()
		err := MovedAside(path)
		if (err != nil) != (aside != "") || err != nil && !strings.Contains(err.Error(), aside+":") {
			t.Errorf("%s: %v, want it to name %q", what, err, aside)
		}
	}
	moved("no folder", filepath.Join(dir, "none", "butaca.db"), "")
	moved("a new library", path, "")
	put("replaced-20261024-120000Z")
	put("replaced-20261024-130000Z", "butaca.db-wal")
	put("backups", "butaca.db")
	moved("no database in any", path, "")
	first := put("replaced-20261022-120000Z", "butaca.db")
	moved("one replaced", path, first)
	last := put("replaced-20261023-120000Z", "butaca.db")
	moved("two replaced", path, last)

	// The folder is beside the file a link leads to.
	links := t.TempDir()
	link, second := filepath.Join(links, "butaca.db"), filepath.Join(dir, "link.db")
	if err := errors.Join(os.Symlink(second, link), os.Symlink("butaca.db", second)); err != nil {
		t.Fatal(err)
	}
	moved("through links", link, last)
	up, folder := t.TempDir(), filepath.Join(links, "folder")
	if err := errors.Join(os.Mkdir(filepath.Join(up, "a"), 0o700), os.Symlink(filepath.Join(up, "a"), folder),
		os.Symlink("../butaca.db", filepath.Join(up, "a", "butaca.db")), os.Mkdir(filepath.Join(up, "replaced-1"), 0o700),
		os.WriteFile(filepath.Join(up, "replaced-1", "butaca.db"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	moved("up from a linked folder", filepath.Join(folder, "butaca.db"), filepath.Join(up, "replaced-1"))
	// By its text alone, this one would lead back to itself.
	over := t.TempDir()
	if err := errors.Join(os.Symlink(filepath.Join(up, "a"), filepath.Join(over, "folder")),
		os.Symlink("folder/../butaca.db", filepath.Join(over, "butaca.db"))); err != nil {
		t.Fatal(err)
	}
	moved("through a linked folder and up", filepath.Join(over, "butaca.db"), filepath.Join(up, "replaced-1"))

	put("butaca.db")
	moved("restored", path, "")
	moved("restored, through links", link, "")

	// What can't be looked at isn't missing, nor is there a way up from a
	// folder that isn't there.
	for from, to := range map[string]string{
		"loop.db": "loop.db", "one.db": "two.db", "two.db": "one.db",
		"far.db":  filepath.Join(links, "unmounted", "butaca.db"),
		"past.db": "unmounted/../here.db", "round.db": "unmounted/../round.db", "within.db": "unmounted/../file/folder/../../here.db",
	} {
		if err := os.Symlink(to, filepath.Join(links, from)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"loop.db", "one.db", "past.db", "round.db", "within.db"} {
		if err := MovedAside(filepath.Join(links, name)); err == nil {
			t.Errorf("%s: a link that leads nowhere passes for a missing database", name)
		}
	}
	moved("a new library in a folder not made yet", filepath.Join(links, "far.db"), "")
	if err := errors.Join(os.Symlink("folder/../none/butaca.db", filepath.Join(links, "beside.db")),
		os.MkdirAll(filepath.Join(links, "none", "replaced-1"), 0o700),
		os.WriteFile(filepath.Join(links, "none", "replaced-1", "butaca.db"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	moved("another library, where the link's text alone leads", filepath.Join(links, "beside.db"), "")

	// A relative path from a folder reached through a link: "../butaca.db" is
	// up/butaca.db to the system, which isn't there, and a link to itself by
	// the path's text.
	round := t.TempDir()
	if err := errors.Join(os.Symlink(filepath.Join(up, "a"), filepath.Join(round, "folder")),
		os.Symlink("butaca.db", filepath.Join(round, "butaca.db"))); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(round, "folder"))
	if err := MovedAside("../butaca.db"); err == nil {
		t.Error("a relative path to a link that goes round passes for a missing database")
	}
	if err := os.WriteFile(filepath.Join(up, "butaca.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	moved("there, by a relative path", "../butaca.db", "")
}

// A link past a folder that isn't there leads nowhere, whatever its text
// says: the database beside it is another one.
func TestRestorePastAMissingFolder(t *testing.T) {
	live, path := migrated(t)
	snap, err := Snapshot(t.Context(), live, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	live.Close()
	dir := filepath.Dir(path)
	link := filepath.Join(dir, "link.db")
	if err := os.Symlink("missing/../butaca.db", link); err != nil {
		t.Fatal(err)
	}
	before := list(t, dir)
	if _, err := Restore(t.Context(), snap, link, false, time.Now()); err == nil {
		t.Error("restored over a database the link doesn't lead to")
	}
	if after := list(t, dir); !slices.Equal(after, before) {
		t.Errorf("the folder held %v, now %v", before, after)
	}
}

// Run again after one cut off, a restore puts the database where the link
// leads, and leaves the link.
func TestRestoreThroughLinkToNothing(t *testing.T) {
	live, path := migrated(t)
	snap, err := Snapshot(t.Context(), live, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	live.Close()
	link := filepath.Join(t.TempDir(), "butaca.db")
	if err := errors.Join(os.Symlink(path, link), os.Rename(path, path+".moved")); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(t.Context(), snap, link, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if to, err := os.Readlink(link); err != nil || to != path {
		t.Errorf("the link is now %q, %v", to, err)
	}
	if err := Verify(t.Context(), path); err != nil {
		t.Errorf("where the link leads: %v", err)
	}
}
