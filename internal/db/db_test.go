package db

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
)

func openTest(t *testing.T) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "butaca.db")
	db, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, path
}

// templates are databases built once per run (as dbtest does, which this
// package can't import), keyed by the SQL run after migrating.
var templates sync.Map // seed SQL → func() ([]byte, error)

func template(seed ...string) ([]byte, error) {
	build, _ := templates.LoadOrStore(strings.Join(seed, "\n"), sync.OnceValues(func() ([]byte, error) {
		dir, err := os.MkdirTemp("", "butaca-db-test-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		ctx := context.Background()
		db, err := Open(ctx, filepath.Join(dir, "building.db"))
		if err != nil {
			return nil, err
		}
		defer db.Close()
		if _, err := Migrate(ctx, db, Migrations); err != nil {
			return nil, err
		}
		for _, q := range seed {
			if _, err := db.ExecContext(ctx, q); err != nil {
				return nil, err
			}
		}
		out := filepath.Join(dir, "template.db")
		if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, out); err != nil {
			return nil, err
		}
		return os.ReadFile(out)
	}))
	return build.(func() ([]byte, error))()
}

// migrated is a database at the newest schema, after the seed SQL: a copy
// of one built once per run.
func migrated(t *testing.T, seed ...string) (*sql.DB, string) {
	t.Helper()
	b, err := template(seed...)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "butaca.db")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, path
}

func scalar[T any](t *testing.T, db *sql.DB, q string, args ...any) T {
	t.Helper()
	var v T
	if err := db.QueryRow(q, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// A new database is for its owner alone, and so is its -wal; one that's
// there keeps the mode it has.
func TestOpenMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.db")
	for _, mode := range []os.FileMode{0o600, 0o640} {
		d, err := Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		mustExec(t, d, `CREATE TABLE IF NOT EXISTS t(x)`)
		mustExec(t, d, `INSERT INTO t VALUES (1)`)
		for _, p := range []string{path, path + "-wal"} {
			if fi, err := os.Stat(p); err != nil {
				t.Error(err)
			} else if fi.Mode().Perm() != mode {
				t.Errorf("%s: %v, want %v", filepath.Base(p), fi.Mode(), mode)
			}
		}
		d.Close()
		if err := os.Chmod(path, 0o640); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOpenPragmas(t *testing.T) {
	db, _ := openTest(t)
	if got := scalar[string](t, db, "PRAGMA journal_mode"); got != "wal" {
		t.Errorf("journal_mode=%s", got)
	}
	if got := scalar[int](t, db, "PRAGMA foreign_keys"); got != 1 {
		t.Errorf("foreign_keys=%d", got)
	}
	if got := scalar[int](t, db, "PRAGMA busy_timeout"); got != 5000 {
		t.Errorf("busy_timeout=%d", got)
	}
	if got := scalar[int](t, db, "PRAGMA synchronous"); got != 1 {
		t.Errorf("synchronous=%d, want 1 (NORMAL)", got)
	}
}

func TestOpenPathWithSpaces(t *testing.T) {
	path := filepath.Join(t.TempDir(), "with space?#", "butaca.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mustExec(t, db, "CREATE TABLE t(x)")
	if _, err := os.Stat(path); err != nil {
		t.Errorf("database not at %s: %v", path, err)
	}
}

func TestOpenReadOnlyMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.db")
	if db, err := OpenReadOnly(t.Context(), path); err == nil {
		db.Close()
		t.Fatal("opened a missing database")
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("read-only open created the file")
	}
}

// holds is on every connection the app reads its library through.
func TestHolds(t *testing.T) {
	d, path := migrated(t)
	mustExec(t, d, `CREATE TABLE items(id INTEGER PRIMARY KEY, title TEXT)`)
	mustExec(t, d, `INSERT INTO items(title) VALUES ('Història d''una Ànima'), ('Dune'), (NULL)`)
	ro, err := OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	for name, conn := range map[string]*sql.DB{"read-write": d, "read-only": ro} {
		// One statement, run again with another search.
		stmt, err := conn.PrepareContext(t.Context(), `SELECT group_concat(id || ':' || holds(title, ?1), ' ' ORDER BY id) FROM items`)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		defer stmt.Close()
		for _, c := range [][2]string{{"anima d’una", "1:1 2:0 3:0"}, {"DUNE", "1:0 2:1 3:0"}, {"zz", "1:0 2:0 3:0"}, {"", "1:1 2:1 3:0"}} {
			var got string
			if err := stmt.QueryRowContext(t.Context(), c[0]).Scan(&got); err != nil || got != c[1] {
				t.Errorf("%s: holds %q: %q, %v, want %q", name, c[0], got, err, c[1])
			}
		}
	}
	var together string
	if err := ro.QueryRowContext(t.Context(), `SELECT holds('The Thing', 'thing the') || holds_phrase('The Thing', 'thing the')
		|| holds_phrase('The Thing', 'the thing') || holds_phrase(NULL, 'the')
		|| same_but_case('ÀNIMA', 'ànima') || same_but_case('Ànima', 'anima')
		|| same_title('The Thing', 'thing') || same_title('The Thíng', 'the thing')`).Scan(&together); err != nil || together != "10101001" {
		t.Errorf("the lookups' functions: %q, %v", together, err)
	}
	// Not from the schema: a snapshot must open in any SQLite.
	mustExec(t, d, `CREATE VIEW v AS SELECT holds(title, 'dune') FROM items`)
	if _, err := d.ExecContext(t.Context(), `SELECT * FROM v`); err == nil {
		t.Error("a view may call holds")
	}
}

func TestReadOnly(t *testing.T) {
	db, path := migrated(t)
	mustExec(t, db, `CREATE TABLE items(id INTEGER PRIMARY KEY, title TEXT, metadata TEXT)`)
	mustExec(t, db, `CREATE INDEX items_title ON items(title)`)
	mustExec(t, db, `INSERT INTO items(title, metadata) VALUES ('Dune', '{"a":1}'), ('Pact', NULL)`)

	ro, err := OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()

	other := filepath.Join(t.TempDir(), "other.db")
	vacuumed := filepath.Join(t.TempDir(), "copy.db")
	denied := []string{
		`INSERT INTO items(title) VALUES ('x')`,
		`UPDATE items SET title = 'x'`,
		`DELETE FROM items`,
		`CREATE TABLE evil(x)`,
		`CREATE TEMP TABLE evil(x)`,
		`CREATE VIEW v AS SELECT 1`,
		`DROP TABLE items`,
		`ALTER TABLE items ADD COLUMN x`,
		`ATTACH DATABASE '` + other + `' AS x`,
		`DETACH DATABASE main`,
		`VACUUM`,
		`VACUUM INTO '` + vacuumed + `'`,
		`REINDEX`,
		`ANALYZE`,
		`PRAGMA query_only = 0`,
		`PRAGMA query_only = 0; DELETE FROM items`,
		`PRAGMA journal_mode = DELETE`,
		`PRAGMA user_version = 7`,
		`PRAGMA writable_schema = 1`,
		`PRAGMA wal_checkpoint(TRUNCATE)`,
		`PRAGMA optimize`,
		`SELECT * FROM pragma_user_version(7)`,
		`WITH x AS (SELECT 1) DELETE FROM items`,
	}
	for _, q := range denied {
		if _, err := Query(t.Context(), ro, q); err == nil {
			t.Errorf("allowed: %s", q)
		}
		if _, err := ro.ExecContext(t.Context(), q); err == nil {
			t.Errorf("allowed through database/sql: %s", q)
		}
	}
	for _, f := range []string{other, vacuumed} {
		if _, err := os.Stat(f); err == nil {
			t.Errorf("read-only connection created %s", f)
		}
	}
	if got := scalar[int](t, db, `SELECT count(*) FROM items`); got != 2 {
		t.Errorf("items has %d rows after denied statements", got)
	}

	allowed := []string{
		`SELECT * FROM items`,
		`SELECT json_extract(metadata, '$.a') FROM items`,
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 5) SELECT sum(i) FROM n`,
		`SELECT name FROM sqlite_schema`,
		`PRAGMA table_info(items)`,
		`PRAGMA Table_Info('items')`,
		`SELECT name FROM pragma_table_info('items')`,
		`PRAGMA index_list(items)`,
		`PRAGMA foreign_key_check`,
		`PRAGMA integrity_check`,
		`PRAGMA user_version`,
		`EXPLAIN QUERY PLAN SELECT * FROM items WHERE id = 1`,
		`SELECT 1; -- trailing comment`,
	}
	for _, q := range allowed {
		if _, err := Query(t.Context(), ro, q); err != nil {
			t.Errorf("denied %s: %v", q, err)
		}
	}
}

func TestQuery(t *testing.T) {
	db, path := migrated(t)
	mustExec(t, db, `CREATE TABLE t(i INTEGER, r REAL, s TEXT, b BLOB, n)`)
	mustExec(t, db, `INSERT INTO t VALUES (42, 1.5, 'héllo', x'00ff', NULL)`)
	ro, err := OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()

	res, err := Query(t.Context(), ro, `SELECT i, r, s, b, n AS none FROM t`)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(res.Columns, ","); got != "i,r,s,b,none" {
		t.Errorf("columns %s", got)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("%d rows", len(res.Rows))
	}
	row := res.Rows[0]
	if row[0] != int64(42) || row[1] != 1.5 || row[2] != "héllo" || string(row[3].([]byte)) != "\x00\xff" || row[4] != nil {
		t.Errorf("row %#v", row)
	}

	if _, err := Query(t.Context(), ro, `SELECT 1; SELECT 2`); !errors.Is(err, ErrMultipleStatements) {
		t.Errorf("two statements: %v", err)
	}
	if _, err := Query(t.Context(), ro, `   `); err == nil {
		t.Error("empty query accepted")
	}
	if _, err := Query(t.Context(), ro, `SELEC 1`); err == nil { // typos:ignore-line (bad SQL)
		t.Error("syntax error accepted")
	}
	if _, err := Query(t.Context(), ro, `VACUUM INTO '`+filepath.Join(t.TempDir(), "x.db")+`'`); err == nil {
		t.Error("VACUUM INTO accepted")
	}
	// Nor does it leave a transaction open for the connection's next user.
	ro.SetMaxOpenConns(1)
	for _, q := range []string{`BEGIN`, `BEGIN DEFERRED`, `SAVEPOINT s`} {
		if res, err := Query(t.Context(), ro, q); res != nil || !errors.Is(err, ErrNotReadOnly) {
			t.Errorf("%s: %v, %v", q, res, err)
		}
		if _, err := ro.ExecContext(t.Context(), `ROLLBACK`); err == nil {
			t.Errorf("%s left its transaction open", q)
		}
	}

	for _, tc := range []struct {
		limit, rows int
		more        bool
	}{{0, 3, false}, {2, 2, true}, {3, 3, false}, {4, 3, false}} {
		res, err := QueryLimit(t.Context(), ro, `SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3`, tc.limit)
		if err != nil || len(res.Rows) != tc.rows || res.More != tc.more {
			t.Errorf("limit %d: %v %+v", tc.limit, err, res)
		}
	}
}

func TestCellText(t *testing.T) {
	for v, want := range map[any]string{
		nil: "NULL", int64(-3): "-3", 1.5: "1.5", "a\tb\nc\\": `a\tb\nc\\`, "a\fb\vc\rd": `a\fb\vc\rd`, "x": "x",
	} {
		if got := CellText(v); got != want {
			t.Errorf("CellText(%#v) = %q, want %q", v, got, want)
		}
	}
	if got := CellText([]byte{0, 0xff}); got != "x'00ff'" {
		t.Errorf("blob: %s", got)
	}
}

func TestQueryWhileWriting(t *testing.T) {
	db, path := migrated(t)
	mustExec(t, db, `CREATE TABLE t(x)`)
	ro, err := OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO t VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	// WAL: a reader sees the last committed state while a write is open.
	res, err := Query(t.Context(), ro, `SELECT count(*) FROM t`)
	if err != nil {
		t.Fatal(err)
	}
	if res.Rows[0][0] != int64(0) {
		t.Errorf("reader saw uncommitted row: %v", res.Rows[0][0])
	}
}

func TestMigrateEmbedded(t *testing.T) {
	db, _ := openTest(t)
	ctx := t.Context()
	applied, err := Migrate(ctx, db, Migrations)
	if err != nil {
		t.Fatal(err)
	}
	all, err := LoadMigrations(Migrations)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != len(all) || len(all) == 0 {
		t.Fatalf("applied %d of %d", len(applied), len(all))
	}
	if got := scalar[int64](t, db, "PRAGMA application_id"); got != ApplicationID {
		t.Errorf("application_id=%#x", got)
	}
	again, err := Migrate(ctx, db, Migrations)
	if err != nil || len(again) != 0 {
		t.Errorf("second run applied %d, err %v", len(again), err)
	}
	v, err := SchemaVersion(ctx, db)
	if err != nil || v != len(all) {
		t.Errorf("version %d, err %v", v, err)
	}
}

func TestLoadMigrationsRejects(t *testing.T) {
	for name, fsys := range map[string]fstest.MapFS{
		"gap":       {"0001_a.sql": {}, "0003_c.sql": {}},
		"duplicate": {"0001_a.sql": {}, "0001_b.sql": {}},
		"bad name":  {"1_a.sql": {}},
		"no zero":   {"0000_a.sql": {}},
	} {
		if _, err := LoadMigrations(fsys); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	ms, err := LoadMigrations(fstest.MapFS{"0002_b.sql": {}, "0001_a.sql": {}, "README": {}})
	if err != nil || len(ms) != 2 || ms[0].Name != "0001_a.sql" {
		t.Errorf("got %v, %v", ms, err)
	}
}

func TestMigrateFailureRollsBack(t *testing.T) {
	db, _ := openTest(t)
	fsys := fstest.MapFS{
		"0001_a.sql": {Data: []byte(`CREATE TABLE a(x INTEGER) STRICT;`)},
		"0002_b.sql": {Data: []byte(`CREATE TABLE b(x INTEGER) STRICT; INSERT INTO a VALUES ('not an int');`)},
	}
	applied, err := Migrate(t.Context(), db, fsys)
	if err == nil {
		t.Fatal("failing migration succeeded")
	}
	if len(applied) != 1 {
		t.Errorf("applied %d", len(applied))
	}
	if v, _ := SchemaVersion(t.Context(), db); v != 1 {
		t.Errorf("version %d, want 1", v)
	}
	if n := scalar[int](t, db, `SELECT count(*) FROM sqlite_schema WHERE name = 'b'`); n != 0 {
		t.Error("table from the failed migration exists")
	}
}

// An upgrade rebuilds genre_counts, whatever drift it held.
func TestMigrateRecountsGenres(t *testing.T) {
	db, _ := openTest(t)
	fsys := fstest.MapFS{
		"0001_a.sql": {Data: []byte(`
CREATE TABLE works (id INTEGER PRIMARY KEY, type TEXT, genres TEXT);
CREATE TABLE library_entries (id INTEGER PRIMARY KEY, user_id INTEGER, work_id INTEGER, deleted_at TEXT);
CREATE TABLE genre_counts (user_id INTEGER, type TEXT, genre TEXT, entries INTEGER, PRIMARY KEY (user_id, type, genre));
INSERT INTO works VALUES (1, 'movie', '["drama","comedy"]'), (2, 'movie', '["drama"]'), (3, 'movie', NULL), (4, 'movie', '[null,3]'), (5, 'book', '["drama"]');
INSERT INTO library_entries VALUES (1, 1, 1, NULL), (2, 1, 2, NULL), (3, 1, 2, '2025-01-01'), (4, 2, 1, NULL), (5, 1, 3, NULL), (6, 1, 4, NULL), (7, 1, 5, NULL);
INSERT INTO genre_counts VALUES (1, 'movie', 'drama', 7), (1, 'movie', 'horror', 2);`)},
	}
	if _, err := Migrate(t.Context(), db, fsys); err != nil {
		t.Fatal(err)
	}
	got := scalar[string](t, db, `SELECT group_concat(user_id || ' ' || type || ' ' || genre || ' ' || entries, ', ')
		FROM (SELECT * FROM genre_counts ORDER BY user_id, type, genre)`)
	if want := "1 book drama 1, 1 movie comedy 1, 1 movie drama 2, 2 movie comedy 1, 2 movie drama 1"; got != want {
		t.Errorf("counts %q, want %q", got, want)
	}
	if _, err := db.Exec(`UPDATE genre_counts SET entries = 9`); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(t.Context(), db, fsys); err != nil {
		t.Fatal(err)
	}
	if n := scalar[int](t, db, `SELECT count(*) FROM genre_counts WHERE entries = 9`); n != 5 {
		t.Errorf("a run that applied nothing recounted: %d left", n)
	}
}

func TestMigrateNewerSchema(t *testing.T) {
	db, _ := openTest(t)
	two := fstest.MapFS{"0001_a.sql": {Data: []byte(`SELECT 1;`)}, "0002_b.sql": {Data: []byte(`SELECT 1;`)}}
	if _, err := Migrate(t.Context(), db, two); err != nil {
		t.Fatal(err)
	}
	one := fstest.MapFS{"0001_a.sql": {Data: []byte(`SELECT 1;`)}}
	if _, err := Migrate(t.Context(), db, one); !errors.Is(err, ErrNewerSchema) {
		t.Errorf("got %v, want ErrNewerSchema", err)
	}
}

func TestMigrateConcurrent(t *testing.T) {
	_, path := openTest(t)
	fsys := fstest.MapFS{}
	for i, name := range []string{"0001_a.sql", "0002_b.sql", "0003_c.sql"} {
		fsys[name] = &fstest.MapFile{Data: []byte(`CREATE TABLE t` + string(rune('a'+i)) + `(x);`)}
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	total := 0
	for range 4 {
		wg.Go(func() {
			db, err := Open(context.Background(), path)
			if err != nil {
				t.Error(err)
				return
			}
			defer db.Close()
			applied, err := Migrate(context.Background(), db, fsys)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			total += len(applied)
			mu.Unlock()
		})
	}
	wg.Wait()
	if total != 3 {
		t.Errorf("applied %d migrations in total, want 3", total)
	}
}

// The read-only guard has layers (query_only, the authorizer, no ATTACH),
// so a query that one refuses usually fails on another too. Each layer is
// checked here on its own.
func TestReadOnlyLayers(t *testing.T) {
	for _, c := range []struct {
		action           sqlite3.AuthorizerActionCode
		name3rd, name4th string
		want             sqlite3.AuthorizerReturnCode
	}{
		{sqlite3.AUTH_SELECT, "", "", sqlite3.AUTH_OK},
		{sqlite3.AUTH_READ, "works", "title", sqlite3.AUTH_OK},
		{sqlite3.AUTH_READ, "store_accounts", "connected", sqlite3.AUTH_OK},
		{sqlite3.AUTH_READ, "store_accounts", "secret", sqlite3.AUTH_DENY},
		{sqlite3.AUTH_PRAGMA, "user_version", "", sqlite3.AUTH_OK},
		{sqlite3.AUTH_PRAGMA, "table_info", "works", sqlite3.AUTH_OK},
		{sqlite3.AUTH_PRAGMA, "user_version", "5", sqlite3.AUTH_DENY},
		{sqlite3.AUTH_PRAGMA, "optimize", "", sqlite3.AUTH_DENY},
		{sqlite3.AUTH_PRAGMA, "WAL_CHECKPOINT", "", sqlite3.AUTH_DENY},
		{sqlite3.AUTH_PRAGMA, "shrink_memory", "", sqlite3.AUTH_DENY},
		{sqlite3.AUTH_INSERT, "works", "", sqlite3.AUTH_DENY},
		{sqlite3.AUTH_ATTACH, "x.db", "", sqlite3.AUTH_DENY},
		{sqlite3.AUTH_CREATE_TEMP_TABLE, "t", "", sqlite3.AUTH_DENY},
	} {
		if got := readOnlyAuthorizer(c.action, c.name3rd, c.name4th, "", ""); got != c.want {
			t.Errorf("%v %s(%s): %v, want %v", c.action, c.name3rd, c.name4th, got, c.want)
		}
	}

	_, path := openTest(t)
	ro, err := OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	conn, err := ro.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.Raw(func(dc any) error {
		if n := dc.(driver.Conn).Raw().Limit(sqlite3.LIMIT_ATTACHED, -1); n != 0 {
			t.Errorf("a read-only connection may attach %d databases", n)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestOptimize(t *testing.T) {
	db, _ := openTest(t)
	if _, err := db.Exec(`CREATE TABLE t (a INTEGER, b TEXT);
		CREATE INDEX t_a ON t(a);
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 500)
		INSERT INTO t SELECT i % 7, i FROM n`); err != nil {
		t.Fatal(err)
	}
	if err := Optimize(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if n := scalar[int](t, db, `SELECT count(*) FROM sqlite_stat1 WHERE tbl = 't'`); n == 0 {
		t.Error("no statistics for t")
	}
}

// An empty blob is a value, not NULL.
func TestQueryEmptyBlob(t *testing.T) {
	_, path := migrated(t)
	d, err := OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	res, err := Query(t.Context(), d, `SELECT x'', NULL, x'00'`)
	if err != nil {
		t.Fatal(err)
	}
	row := res.Rows[0]
	if b, ok := row[0].([]byte); !ok || b == nil || len(b) != 0 {
		t.Errorf("an empty blob reads as %#v", row[0])
	}
	if row[1] != nil {
		t.Errorf("NULL reads as %#v", row[1])
	}
	if b, ok := row[2].([]byte); !ok || !bytes.Equal(b, []byte{0}) {
		t.Errorf("a blob reads as %#v", row[2])
	}
}
