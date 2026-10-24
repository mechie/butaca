// Spike: does each pure-Go SQLite driver do what the spec needs?
// Run with: go test -v ./...
package spike

import (
	"database/sql"
	_ "embed"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"context"

	"github.com/ncruces/go-sqlite3"
	ncdriver "github.com/ncruces/go-sqlite3/driver"
	modernc "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

// Both drivers accept the same _pragma/_txlock DSN parameters.
var drivers = map[string]string{"modernc": "sqlite", "ncruces": "sqlite3"}

func rwDSN(path string) string {
	return "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_txlock=immediate"
}

func roDSN(path string) string {
	return "file:" + path + "?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)"
}

func forEachDriver(t *testing.T, fn func(t *testing.T, driver string, db *sql.DB, path string)) {
	for name, driver := range drivers {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "butaca.db")
			db, err := sql.Open(driver, rwDSN(path))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			if _, err := db.Exec(schema); err != nil {
				t.Fatalf("schema: %v", err)
			}
			fn(t, driver, db, path)
		})
	}
}

func scalar[T any](t *testing.T, db *sql.DB, q string, args ...any) T {
	t.Helper()
	var v T
	if err := db.QueryRow(q, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v
}

func TestPragmasAndVersion(t *testing.T) {
	forEachDriver(t, func(t *testing.T, driver string, db *sql.DB, path string) {
		t.Logf("sqlite_version=%s", scalar[string](t, db, "SELECT sqlite_version()"))
		if got := scalar[string](t, db, "PRAGMA journal_mode"); got != "wal" {
			t.Errorf("journal_mode=%s", got)
		}
		if got := scalar[int](t, db, "PRAGMA foreign_keys"); got != 1 {
			t.Errorf("foreign_keys=%d", got)
		}
		if got := scalar[int](t, db, "PRAGMA busy_timeout"); got != 5000 {
			t.Errorf("busy_timeout=%d", got)
		}
		// JSONB + json functions are needed for metadata/external_ids.
		if got := scalar[string](t, db, `SELECT json_extract(json('{"tmdb":438631}'), '$.tmdb')`); got != "438631" {
			t.Errorf("json_extract=%s", got)
		}
		scalar[[]byte](t, db, `SELECT jsonb('{"a":1}')`)
	})
}

func TestFuzzyDates(t *testing.T) {
	forEachDriver(t, func(t *testing.T, driver string, db *sql.DB, path string) {
		mustExec(t, db, `INSERT INTO works(id,type,title) VALUES (1,'movie','Dune')`)
		mustExec(t, db, `INSERT INTO library_entries(id,user_id,work_id) VALUES (1,1,1)`)
		for _, ok := range []string{"2019", "2019-03", "2019-03-14", "2024-02-29"} {
			if _, err := db.Exec(`INSERT INTO passes(entry_id,status,started) VALUES (1,'done',?)`, ok); err != nil {
				t.Errorf("valid %q rejected: %v", ok, err)
			}
		}
		for _, bad := range []string{"19", "2019-13", "2019-3", "2019-02-30", "2023-02-29", "2019/03", "march 2019", ""} {
			if _, err := db.Exec(`INSERT INTO passes(entry_id,status,started) VALUES (1,'done',?)`, bad); err == nil {
				t.Errorf("invalid %q accepted", bad)
			}
		}
		// STRICT rejects a wrongly typed score.
		if _, err := db.Exec(`INSERT INTO passes(entry_id,status,score) VALUES (1,'done','ten')`); err == nil {
			t.Error("STRICT accepted text score")
		}
		rows, _ := db.Query(`SELECT started FROM passes ORDER BY started`)
		var got []string
		for rows.Next() {
			var s string
			rows.Scan(&s)
			got = append(got, s)
		}
		if want := []string{"2019", "2019-03", "2019-03-14", "2024-02-29"}; !slices.Equal(got, want) {
			t.Errorf("sort order %v, want %v", got, want)
		}
		if got := scalar[int](t, db, `SELECT count(*) FROM passes WHERE started_year = 2019`); got != 3 {
			t.Errorf("generated year column matched %d rows, want 3", got)
		}
	})
}

func TestYearMembership(t *testing.T) {
	forEachDriver(t, func(t *testing.T, driver string, db *sql.DB, path string) {
		now := time.Now().Year()
		mustExec(t, db, `
INSERT INTO works(id,type,title) VALUES
 (1,'book','Pact'),(2,'game','Zelda: BotW'),(3,'comic','Dandadan'),(4,'game','Darkwood'),
 (5,'movie','Hard to Be a God'),(6,'board_game','Wingspan'),(7,'movie','Deleted thing');
INSERT INTO library_entries(id,user_id,work_id,deleted_at) VALUES
 (1,1,1,NULL),(2,1,2,NULL),(3,1,3,NULL),(4,1,4,NULL),(5,1,5,NULL),(6,1,6,NULL),(7,1,7,'2026-01-01T00:00:00Z');
-- done over three years
INSERT INTO passes(id,entry_id,status,started,finished) VALUES (1,1,'done','2019','2021');
-- in progress, no finish: extends to the current year
INSERT INTO passes(id,entry_id,status,started) VALUES (2,2,'in_progress','2023-05');
-- ongoing serial: rule 1 + activity rows only
INSERT INTO passes(id,entry_id,status,ongoing,started) VALUES (3,3,'in_progress',1,'2021');
INSERT INTO activity(entry_id,pass_id,date) VALUES (3,3,'2022'),(3,3,'2024');
-- paused, no finish: started year only
INSERT INTO passes(id,entry_id,status,started) VALUES (4,4,'paused','2020');
-- dropped within a year, plus a soft-deleted pass that must not count
INSERT INTO passes(id,entry_id,status,started,finished) VALUES (5,5,'dropped','2018-05','2018-06');
INSERT INTO passes(id,entry_id,status,started,finished,deleted_at) VALUES (6,5,'done','2025','2025','2026-01-01T00:00:00Z');
-- board game plays
INSERT INTO plays(entry_id,date) VALUES (6,'2026-01-29'),(6,'2026-02-05'),(6,'2023-01-07');
-- entry soft-deleted: nothing counts
INSERT INTO passes(id,entry_id,status,started,finished) VALUES (7,7,'done','2024','2024');
`)
		want := map[int][]int{
			1: {2019, 2020, 2021},
			2: rangeYears(2023, now),
			3: {2021, 2022, 2024},
			4: {2020},
			5: {2018},
			6: {2023, 2026},
		}
		got := map[int][]int{}
		rows, err := db.Query(`SELECT DISTINCT entry_id, year FROM v_entry_years ORDER BY entry_id, year`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var e, y int
			rows.Scan(&e, &y)
			got[e] = append(got[e], y)
		}
		for e, w := range want {
			if !slices.Equal(got[e], w) {
				t.Errorf("entry %d: years %v, want %v", e, got[e], w)
			}
		}
		if len(got[7]) > 0 {
			t.Errorf("deleted entry counted: %v", got[7])
		}
	})
}

func TestSnapshotAndReadOnly(t *testing.T) {
	forEachDriver(t, func(t *testing.T, driver string, db *sql.DB, path string) {
		mustExec(t, db, `INSERT INTO works(type,title) VALUES ('movie','Dune')`)
		snap := filepath.Join(t.TempDir(), "snap.sqlite3")
		mustExec(t, db, `VACUUM INTO ?`, snap)

		s, err := sql.Open(driver, "file:"+snap+"?mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if got := scalar[string](t, s, "PRAGMA integrity_check"); got != "ok" {
			t.Errorf("integrity_check=%s", got)
		}
		// A snapshot should open with stock sqlite3 without -wal/-shm files.
		t.Logf("snapshot journal_mode=%s", scalar[string](t, s, "PRAGMA journal_mode"))
		if _, err := os.Stat(snap + "-wal"); err == nil {
			t.Error("snapshot left a -wal file")
		}

		// The `butaca sql` connection: a second, read-only pool on the live WAL DB.
		rodb, err := sql.Open(driver, roDSN(path))
		if err != nil {
			t.Fatal(err)
		}
		defer rodb.Close()
		ro, err := rodb.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer ro.Close()
		// mode=ro + query_only still allow ATTACH; forbid attaching anything.
		if err := forbidAttach(ro); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := ro.QueryRowContext(context.Background(), "SELECT count(*) FROM works").Scan(&n); err != nil || n != 1 {
			t.Errorf("ro read %d rows, err %v", n, err)
		}
		for _, q := range []string{
			`INSERT INTO works(type,title) VALUES ('movie','x')`,
			`DELETE FROM works`,
			`CREATE TABLE evil(x)`,
			`PRAGMA query_only=0; DELETE FROM works`,
			`ATTACH DATABASE '` + filepath.Join(t.TempDir(), "x.db") + `' AS x`,
		} {
			if _, err := ro.ExecContext(context.Background(), q); err == nil {
				t.Errorf("read-only connection allowed: %s", q)
			}
		}
		if got := scalar[int](t, db, "SELECT count(*) FROM works"); got != 1 {
			t.Errorf("rows after ro attempts: %d", got)
		}
	})
}

// Concurrent writers with _txlock=immediate and busy_timeout should never
// surface SQLITE_BUSY to the app.
func TestConcurrentWrites(t *testing.T) {
	forEachDriver(t, func(t *testing.T, driver string, db *sql.DB, path string) {
		var wg sync.WaitGroup
		errs := make(chan error, 200)
		for i := range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := range 25 {
					tx, err := db.Begin()
					if err != nil {
						errs <- err
						return
					}
					if _, err := tx.Exec(`INSERT INTO works(type,title) VALUES ('other',?)`, fmt.Sprint(i, "-", j)); err != nil {
						tx.Rollback()
						errs <- err
						return
					}
					if err := tx.Commit(); err != nil {
						errs <- err
					}
				}
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Error(err)
		}
		if got := scalar[int](t, db, "SELECT count(*) FROM works"); got != 200 {
			t.Errorf("rows=%d", got)
		}
	})
}

// net/http.CrossOriginProtection (Go 1.25+), as it will sit behind
// Tailscale Serve: browsers send Sec-Fetch-Site; Host is the ts.net name.
func TestCrossOriginProtection(t *testing.T) {
	cop := http.NewCrossOriginProtection()
	h := cop.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	cases := []struct {
		name, method string
		hdr          map[string]string
		want         int
	}{
		{"same-origin POST", "POST", map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "https://butaca.example.ts.net:8444"}, 200},
		{"cross-site POST", "POST", map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"}, 403},
		{"same-site other port POST", "POST", map[string]string{"Sec-Fetch-Site": "same-site", "Origin": "https://butaca.example.ts.net"}, 403},
		{"cross-site GET", "GET", map[string]string{"Sec-Fetch-Site": "cross-site"}, 200},
		{"no headers (curl/CLI)", "POST", nil, 200},
		{"old browser, Origin matches Host", "POST", map[string]string{"Origin": "https://butaca.example.ts.net:8444"}, 200},
		{"old browser, Origin differs", "POST", map[string]string{"Origin": "https://evil.example"}, 403},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, "https://butaca.example.ts.net:8444/passes", strings.NewReader(""))
		r.Host = "butaca.example.ts.net:8444"
		for k, v := range c.hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s: got %d, want %d", c.name, w.Code, c.want)
		}
	}
}

// forbidAttach sets SQLITE_LIMIT_ATTACHED to 0 on this one connection.
func forbidAttach(c *sql.Conn) error {
	isNcruces := false
	c.Raw(func(dc any) error {
		if dc, ok := dc.(ncdriver.Conn); ok {
			dc.Raw().Limit(sqlite3.LIMIT_ATTACHED, 0)
			isNcruces = true
		}
		return nil
	})
	if isNcruces {
		return nil
	}
	_, err := modernc.Limit(c, 7 /* SQLITE_LIMIT_ATTACHED */, 0)
	return err
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("%v\n%s", err, q)
	}
}

func rangeYears(a, b int) []int {
	var out []int
	for y := a; y <= b; y++ {
		out = append(out, y)
	}
	return out
}
