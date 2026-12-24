package export

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/demo"
	"github.com/mechie/butaca/internal/store"
)

// An export made by an older Butaca imports into the newest schema: each
// upgrade fixture's exports (internal/db/testdata/upgrade, the demo
// library at that schema version) come in whole, every table's rows.
func TestImportOlderExports(t *testing.T) {
	t.Parallel()
	dir := filepath.Join("..", "db", "testdata", "upgrade")
	files, err := filepath.Glob(filepath.Join(dir, "v*.export.json.gz"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no upgrade fixtures: %v", err)
	}
	name := regexp.MustCompile(`v(\d{4})\.export\.json\.gz$`)
	for _, path := range files {
		version, _ := strconv.Atoi(name.FindStringSubmatch(path)[1])
		t.Run(fmt.Sprintf("v%04d", version), func(t *testing.T) {
			t.Parallel()
			for login, tables := range fixtureExports(t, path) {
				var doc struct {
					Tables map[string][]json.RawMessage `json:"tables"`
				}
				if err := json.Unmarshal(tables, &doc.Tables); err != nil {
					t.Fatal(err)
				}
				b, err := json.Marshal(map[string]any{
					"format": Format, "version": Version, "schema_version": version,
					"exported_at": "2026-11-01T12:00:00Z", "user_id": 1, "tables": doc.Tables,
				})
				if err != nil {
					t.Fatal(err)
				}
				d := dbtest.Migrated(t)
				rep := importBytes(t, d, newUser(t, d, login), b, nil)
				wholeImport(t, login, doc.Tables, rep, unexportedMatchWorks(t, doc.Tables))
				var waiting int
				if err := d.QueryRowContext(t.Context(), `SELECT count(*) FROM steam_playtime WHERE state = 'waiting'`).Scan(&waiting); err != nil || version < 42 && waiting != 0 {
					t.Errorf("%d stretches of play wait that the hours include, %v", waiting, err)
				}
			}
		})
	}
}

// An export made now carries the works the matches name, so all of the
// demo library comes in, its matches whose works were merged away too.
func TestImportDemo(t *testing.T) {
	t.Parallel()
	src := dbtest.Migrated(t)
	// The second library seeded finds the first's works: one of its
	// imported works merges into one.
	var user int64
	for _, login := range []string{"alex@example.com", "robin@example.com"} {
		user = newUser(t, src, login)
		if err := demo.Seed(t.Context(), &store.Store{DB: src}, user, time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC), ""); err != nil {
			t.Fatal(err)
		}
	}
	b := exportBytes(t, src, user, false)
	var doc struct {
		Tables map[string][]json.RawMessage `json:"tables"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if unexportedMatchWorks(t, doc.Tables) != 0 {
		t.Error("the export leaves out works its matches name")
	}
	d := dbtest.Migrated(t)
	wholeImport(t, "robin@example.com", doc.Tables, importBytes(t, d, newUser(t, d, "robin@example.com"), b, nil), 0)
}

// wholeImport checks rep says every row of tables came in but for the
// user row (the importing user's own) and dropped matches; shared works
// and series may be one row for two.
func wholeImport(t *testing.T, login string, tables map[string][]json.RawMessage, rep Report, dropped int) {
	t.Helper()
	for table, rows := range tables {
		want := len(rows)
		if table == "matches" {
			want -= dropped
		}
		if got := rep.Rows[table]; table != "users" && got != want && got+rep.WorksReused+rep.CollectionsReused < want {
			t.Errorf("%s: %s: %d of %d rows imported", login, table, got, want)
		}
	}
}

// unexportedMatchWorks counts the matches whose work isn't among the
// export's: exports before 2026-12 left out a work a match merged away.
func unexportedMatchWorks(t *testing.T, tables map[string][]json.RawMessage) int {
	t.Helper()
	ids := func(table string) []map[string]any {
		var out []map[string]any
		for _, r := range tables[table] {
			var m map[string]any
			if err := json.Unmarshal(r, &m); err != nil {
				t.Fatal(err)
			}
			out = append(out, m)
		}
		return out
	}
	works := map[float64]bool{}
	for _, w := range ids("works") {
		works[w["id"].(float64)] = true
	}
	n := 0
	for _, m := range ids("matches") {
		if !works[m["work_id"].(float64)] {
			n++
		}
	}
	return n
}

// fixtureExports are an upgrade fixture's exports' tables, by login.
func fixtureExports(t *testing.T, path string) map[string]json.RawMessage {
	t.Helper()
	f, err := os.Open(path) // #nosec G304 -- a fixture in the repo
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
	var out map[string]json.RawMessage
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}
