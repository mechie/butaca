package db_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/demo"
	"github.com/mechie/butaca/internal/export"
	"github.com/mechie/butaca/internal/store"
)

// Upgrade fixtures (testdata/upgrade/) are the demo library as it was at
// a schema version, for two users: vNNNN.sql.gz, the whole database as
// SQL, and vNNNN.export.json.gz, each user's export then. TestUpgrades
// loads each, migrates it to the newest schema and checks nothing was
// lost: migrations run on real libraries, which hold rows in states a
// migration from empty never meets.
//
// A PR that adds a migration also adds the fixture for it, which
// -update writes (go test ./internal/db -run TestUpgrades -update), and
// commits it: the next migration then runs on data the newest schema
// shaped. The data is the demo's, all invented.

var update = flag.Bool("update", false, "write the upgrade fixture for the newest schema version")

var upgradeLogins = []string{"alex@example.com", "robin@example.com"}

// upgradeNow is when fixtures are seeded and exported; the demo's dates
// are relative to it.
var upgradeNow = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

// upgradeChanges are the changes a later migration makes to
// rows an older fixture's export holds, keyed "vNNNN table.column" (the
// fixture's version) or "vNNNN table" (whole rows gone), with why.
var upgradeChanges = map[string]string{
	"v0017 works.title": seasonTitles, "v0018 works.title": seasonTitles, "v0019 works.title": seasonTitles,
	"v0020 works.title": seasonTitles, "v0021 works.title": seasonTitles, "v0022 works.title": seasonTitles,
	"v0023 works.title": seasonTitles, "v0024 works.title": seasonTitles,
}

const seasonTitles = `0025: AniList seasons named "Season N: <romaji>" keep the romaji`

// upgradeShrinks are tables a later migration empties or thins on
// purpose, keyed "vNNNN table", with why.
var upgradeShrinks = map[string]string{}

var fixtureName = regexp.MustCompile(`^v(\d{4})\.sql\.gz$`)

func TestUpgrades(t *testing.T) {
	ms, err := db.LoadMigrations(db.Migrations)
	if err != nil {
		t.Fatal(err)
	}
	head := ms[len(ms)-1].Version
	dir := filepath.Join("testdata", "upgrade")
	if *update {
		writeFixture(t, dir, head)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var versions []int
	for _, e := range entries {
		if m := fixtureName.FindStringSubmatch(e.Name()); m != nil {
			v, _ := strconv.Atoi(m[1])
			versions = append(versions, v)
		}
	}
	if !slices.Contains(versions, head) {
		t.Errorf("no upgrade fixture for schema version %d: run go test ./internal/db -run TestUpgrades -update, and commit testdata/upgrade/", head)
	}
	fresh := schema(t, openMigrated(t, filepath.Join(t.TempDir(), "fresh.db")))

	for _, v := range versions {
		t.Run(fmt.Sprintf("v%04d", v), func(t *testing.T) {
			t.Parallel()
			d := loadFixture(t, filepath.Join(dir, fmt.Sprintf("v%04d.sql.gz", v)))
			if got := scalar(t, d, `SELECT max(version) FROM schema_migrations`); got != strconv.Itoa(v) {
				t.Fatalf("fixture's schema version is %s", got)
			}
			before := rowCounts(t, d)
			if _, err := db.Migrate(t.Context(), d, db.Migrations); err != nil {
				t.Fatalf("migrating: %v", err)
			}

			// The database is sound, and shaped as one migrated from empty.
			if got := scalar(t, d, `PRAGMA integrity_check`); got != "ok" {
				t.Errorf("integrity_check: %s", got)
			}
			if bad := column(t, d, `SELECT DISTINCT "table" FROM pragma_foreign_key_check`); len(bad) > 0 {
				t.Errorf("foreign keys broken in %v", bad)
			}
			if got := schema(t, d); !slices.Equal(got, fresh) {
				for _, s := range got {
					if !slices.Contains(fresh, s) {
						t.Errorf("only after upgrading: %s", s)
					}
				}
				for _, s := range fresh {
					if !slices.Contains(got, s) {
						t.Errorf("only when migrated from empty: %s", s)
					}
				}
			}

			// Counts kept by triggers match counting afresh, with every
			// live entry in the trash and back again (the upgrade has just
			// rebuilt them).
			counts := func(when string) {
				kept := column(t, d, `SELECT user_id || ' ' || type || ' ' || genre || ' ' || entries FROM genre_counts WHERE entries <> 0 ORDER BY 1`)
				counted := column(t, d, `SELECT e.user_id || ' ' || w.type || ' ' || g.value || ' ' || count(*)
					FROM library_entries e JOIN works w ON w.id = e.work_id, json_each(w.genres) g
					WHERE e.deleted_at IS NULL GROUP BY e.user_id, w.type, g.value ORDER BY 1`)
				if !slices.Equal(kept, counted) {
					t.Errorf("%s: genre_counts %q, counted %q", when, kept, counted)
				}
			}
			if _, err := d.Exec(`CREATE TEMP TABLE live AS SELECT id FROM library_entries WHERE deleted_at IS NULL;
				UPDATE library_entries SET deleted_at = '2026-01-01T00:00:00Z' WHERE id IN (SELECT id FROM live)`); err != nil {
				t.Fatal(err)
			}
			counts("trashed")
			if _, err := d.Exec(`UPDATE library_entries SET deleted_at = NULL WHERE id IN (SELECT id FROM live); DROP TABLE live`); err != nil {
				t.Fatal(err)
			}
			counts("restored")

			// The first fill gave each work the genres its triggers would.
			filled := column(t, d, `SELECT id || ' ' || coalesce(genres, '-') FROM works ORDER BY id`)
			if _, err := d.Exec(`UPDATE works SET metadata = metadata`); err != nil {
				t.Fatal(err)
			}
			if again := column(t, d, `SELECT id || ' ' || coalesce(genres, '-') FROM works ORDER BY id`); !slices.Equal(filled, again) {
				t.Errorf("works' genres %q, by the triggers %q", filled, again)
			}

			// No table lost rows.
			after := rowCounts(t, d)
			for table, n := range before {
				if after[table] < n && upgradeShrinks[fmt.Sprintf("v%04d %s", v, table)] == "" {
					t.Errorf("%s: %d rows, %d before upgrading", table, after[table], n)
				}
			}

			// Each user's export still holds everything it held, unchanged.
			old := readExports(t, filepath.Join(dir, fmt.Sprintf("v%04d.export.json.gz", v)))
			for _, login := range upgradeLogins {
				got := userExport(t, d, login)
				compareExports(t, fmt.Sprintf("v%04d", v), login, old[login], got)
			}
		})
	}
}

// writeFixture seeds the demo library for both users at the newest
// schema and writes it and their exports, unless that version has one.
func writeFixture(t *testing.T, dir string, version int) {
	path := filepath.Join(dir, fmt.Sprintf("v%04d.sql.gz", version))
	if _, err := os.Stat(path); err == nil {
		t.Logf("%s exists; delete it to write it again", path)
		return
	}
	ctx := t.Context()
	d := openMigrated(t, filepath.Join(t.TempDir(), "butaca.db"))
	st := &store.Store{DB: d}
	for _, login := range upgradeLogins {
		u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, login, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := demo.Seed(ctx, st, u.ID, upgradeNow, ""); err != nil {
			t.Fatal(err)
		}
	}
	exports := map[string]json.RawMessage{}
	for _, login := range upgradeLogins {
		exports[login] = userExport(t, d, login)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeGzip(t, path, []byte(dump(t, d, version)))
	b, err := json.MarshalIndent(exports, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	writeGzip(t, filepath.Join(dir, fmt.Sprintf("v%04d.export.json.gz", version)), append(b, '\n'))
	t.Logf("wrote %s", path)
}

func openMigrated(t *testing.T, path string) *sql.DB {
	t.Helper()
	d, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(t.Context(), d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	return d
}

// dump is the database as SQL: tables, their rows (named columns, so
// generated ones are left out), then indexes, views and triggers, so the
// triggers don't log the rows as they're loaded.
func dump(t *testing.T, d *sql.DB, version int) string {
	t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, "-- Butaca upgrade fixture: the demo library at schema version %d (internal/db/upgrade_test.go).\n", version)
	objects := func(where string) [][2]string {
		var out [][2]string
		rows, err := d.Query(`SELECT name, sql FROM sqlite_master WHERE sql IS NOT NULL AND name NOT LIKE 'sqlite_%' AND ` + where + ` ORDER BY rowid`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var o [2]string
			if err := rows.Scan(&o[0], &o[1]); err != nil {
				t.Fatal(err)
			}
			out = append(out, o)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	tables := objects(`type = 'table'`)
	for _, tb := range tables {
		b.WriteString(tb[1] + ";\n")
	}
	for _, tb := range tables {
		cols := column(t, d, `SELECT name FROM pragma_table_info(?) ORDER BY cid`, tb[0])
		quoted := make([]string, len(cols))
		for i, c := range cols {
			quoted[i] = `quote("` + c + `")`
		}
		names := `"` + strings.Join(cols, `", "`) + `"`
		for _, row := range column(t, d, `SELECT `+strings.Join(quoted, ` || ', ' || `)+` FROM "`+tb[0]+`" ORDER BY rowid`) {
			fmt.Fprintf(&b, "INSERT INTO \"%s\" (%s) VALUES (%s);\n", tb[0], names, row)
		}
	}
	for _, o := range objects(`type IN ('index', 'view', 'trigger')`) {
		b.WriteString(o[1] + ";\n")
	}
	return b.String()
}

// loadFixture makes a database from a fixture's SQL.
func loadFixture(t *testing.T, path string) *sql.DB {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	c, err := d.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// Rows go in table by table, before the rows they point at.
	if _, err := c.ExecContext(t.Context(), `PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ExecContext(t.Context(), "BEGIN;\n"+string(readGzip(t, path))+"COMMIT;"); err != nil {
		t.Fatalf("loading %s: %v", path, err)
	}
	if _, err := c.ExecContext(t.Context(), `PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	return d
}

// schema is every table, index, view and trigger, as SQL.
func schema(t *testing.T, d *sql.DB) []string {
	t.Helper()
	s := column(t, d, `SELECT type || ' ' || name || ': ' || sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY type, name`)
	return s
}

func rowCounts(t *testing.T, d *sql.DB) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, table := range column(t, d, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`) {
		n, _ := strconv.Atoi(scalar(t, d, `SELECT count(*) FROM "`+table+`"`))
		out[table] = n
	}
	return out
}

// userExport is the user's export, without the header (its time and
// schema version change).
func userExport(t *testing.T, d *sql.DB, login string) json.RawMessage {
	t.Helper()
	id, err := export.UserID(t.Context(), d, login)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := export.JSON(t.Context(), d, id, upgradeNow, &buf); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Tables json.RawMessage `json:"tables"`
	}
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Tables
}

func readExports(t *testing.T, path string) map[string]json.RawMessage {
	t.Helper()
	var out map[string]json.RawMessage
	if err := json.Unmarshal(readGzip(t, path), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

type exportRows map[string][]map[string]any

// compareExports checks every row of old is in got with the same values:
// rows with an id by id, link rows by all their old values. New tables,
// rows and columns are fine.
func compareExports(t *testing.T, version, login string, old, got json.RawMessage) {
	t.Helper()
	var o, g exportRows
	if err := json.Unmarshal(old, &o); err != nil {
		t.Fatalf("%s's old export: %v", login, err)
	}
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatal(err)
	}
	for _, table := range slices.Sorted(maps.Keys(o)) {
		if _, ok := g[table]; !ok {
			if upgradeChanges[version+" "+table] == "" {
				t.Errorf("%s: table %s left the export", login, table)
			}
			continue
		}
		byID := map[any]map[string]any{}
		for _, r := range g[table] {
			if id, ok := r["id"]; ok {
				byID[id] = r
			}
		}
		for _, r := range o[table] {
			var match map[string]any
			if id, ok := r["id"]; ok {
				match = byID[id]
			} else {
				for _, c := range g[table] {
					if sameValues(r, c, table, version) {
						match = c
						break
					}
				}
			}
			if match == nil {
				if upgradeChanges[version+" "+table] == "" {
					t.Errorf("%s: %s row gone: %v", login, table, r)
				}
				continue
			}
			for col, v := range r {
				if !reflect.DeepEqual(match[col], v) && upgradeChanges[version+" "+table+"."+col] == "" {
					t.Errorf("%s: %s %v: %s was %v, now %v", login, table, r["id"], col, v, match[col])
				}
			}
		}
	}
}

// sameValues says whether got holds every value of old (bar the columns
// upgradeChanges lets change).
func sameValues(old, got map[string]any, table, version string) bool {
	for col, v := range old {
		if upgradeChanges[version+" "+table+"."+col] != "" {
			continue
		}
		if !reflect.DeepEqual(got[col], v) {
			return false
		}
	}
	return true
}

func scalar(t *testing.T, d *sql.DB, q string) string {
	t.Helper()
	var v sql.NullString
	if err := d.QueryRowContext(context.Background(), q).Scan(&v); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v.String
}

func column(t *testing.T, d *sql.DB, q string, args ...any) []string {
	t.Helper()
	rows, err := d.Query(q, args...)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v sql.NullString
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v.String)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func writeGzip(t *testing.T, path string, b []byte) {
	t.Helper()
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	zw.Write(b)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readGzip(t *testing.T, path string) []byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
