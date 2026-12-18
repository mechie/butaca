package db_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/demo"
	"github.com/mechie/butaca/internal/store"
)

// recursiveEntryYears is v_entry_years as 0002 defined it, walking each
// span a year at a time; 0036 replaced it with a join on years.
const recursiveEntryYears = `
WITH RECURSIVE
  now_year(y) AS (SELECT CAST(strftime('%Y', 'now', 'localtime') AS INTEGER)),
  spans(pass_id, entry_id, y, last) AS (
    SELECT id, entry_id, started_year,
           CASE WHEN finished_year IS NOT NULL THEN finished_year
                WHEN status = 'in_progress' THEN max(started_year, (SELECT y FROM now_year))
                ELSE started_year END
    FROM v_passes
    WHERE ongoing = 0 AND started_year IS NOT NULL
    UNION ALL
    SELECT pass_id, entry_id, y + 1, last FROM spans WHERE y < last
  )
SELECT entry_id, y AS year, 'span' AS via, pass_id FROM spans
UNION ALL
SELECT entry_id, started_year, 'started', id FROM v_passes WHERE started_year IS NOT NULL
UNION ALL
SELECT entry_id, finished_year, 'finished', id FROM v_passes WHERE finished_year IS NOT NULL
UNION ALL
SELECT a.entry_id, a.year, 'activity', a.pass_id FROM activity a
  JOIN library_entries e ON e.id = a.entry_id AND e.deleted_at IS NULL
  WHERE a.deleted_at IS NULL
UNION ALL
SELECT pl.entry_id, pl.year, 'play', NULL FROM plays pl
  JOIN library_entries e ON e.id = pl.entry_id AND e.deleted_at IS NULL
  WHERE pl.deleted_at IS NULL AND pl.year IS NOT NULL`

// TestEntryYearsUnchanged checks that v_entry_years gives the rows the
// recursive view gave, each as many times, on the demo library and on
// passes at the edges: in progress with no finish (to this year), paused
// with no finish, within one year, ongoing, deleted, and the
// first and last years a date can hold.
func TestEntryYearsUnchanged(t *testing.T) {
	ctx := t.Context()
	d := openMigrated(t, filepath.Join(t.TempDir(), "butaca.db"))
	st := &store.Store{DB: d}
	var users []int64
	for _, login := range upgradeLogins {
		u, err := (&store.Shared{DB: d}).EnsureUser(ctx, login, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := demo.Seed(ctx, st, u.ID, upgradeNow, ""); err != nil {
			t.Fatal(err)
		}
		users = append(users, u.ID)
	}
	for _, q := range []string{
		`INSERT INTO works(id, type, title) VALUES
 (9000001,'book','A'),(9000002,'game','B'),(9000003,'comic','C'),(9000004,'game','D'),
 (9000005,'movie','E'),(9000006,'book','F'),(9000007,'book','G'),(9000008,'book','H')`,
		`INSERT INTO library_entries(id, user_id, work_id, deleted_at) VALUES
 (9000001,?1,9000001,NULL),(9000002,?1,9000002,NULL),(9000003,?1,9000003,NULL),(9000004,?1,9000004,NULL),
 (9000005,?1,9000005,NULL),(9000006,?1,9000006,'2026-01-01T00:00:00Z'),(9000007,?1,9000007,NULL),(9000008,?1,9000008,NULL)`,

		`INSERT INTO passes(id, entry_id, status, started, finished, ongoing, deleted_at) VALUES
 (9000001,9000001,'in_progress','2019-04',NULL,0,NULL),
 (9000002,9000002,'paused','2020',NULL,0,NULL),
 (9000003,9000003,'in_progress','2018',NULL,1,NULL),
 (9000004,9000004,'dropped','2021-03','2021-05',0,NULL),
 (9000005,9000005,'done','2010','2012',0,'2026-01-01T00:00:00Z'),
 (9000006,9000006,'done','2014','2016',0,NULL),
 (9000007,9000007,'done','1000','1002',0,NULL),
 (9000008,9000008,'in_progress','2999',NULL,0,NULL),
 (9000009,9000008,'done','2997','2999',0,NULL)`,
	} {
		var args []any
		if strings.Contains(q, "?1") {
			args = append(args, users[0])
		}
		if _, err := d.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	cols := `entry_id, year, via, pass_id`
	for _, q := range []struct{ name, a, b string }{
		{"only in the new view", `SELECT ` + cols + `, count(*) AS n FROM v_entry_years GROUP BY ` + cols,
			`SELECT ` + cols + `, count(*) AS n FROM old GROUP BY ` + cols},
		{"only in the recursive view", `SELECT ` + cols + `, count(*) AS n FROM old GROUP BY ` + cols,
			`SELECT ` + cols + `, count(*) AS n FROM v_entry_years GROUP BY ` + cols},
	} {
		got := column(t, d, `WITH old AS (`+recursiveEntryYears+`)
			SELECT entry_id || ' ' || year || ' ' || via || ' ' || coalesce(pass_id, '-') || ' x' || n
			FROM (`+q.a+` EXCEPT `+q.b+`)`)
		if len(got) > 0 {
			t.Errorf("%s: %q", q.name, got)
		}
	}
	if n := scalar(t, d, `SELECT count(*) FROM v_entry_years`); n == "0" {
		t.Fatal("no rows to compare")
	}

	// user_id is the entry's owner.
	if got := column(t, d, `SELECT y.entry_id FROM v_entry_years y
		JOIN library_entries e ON e.id = y.entry_id WHERE y.user_id IS NOT e.user_id`); len(got) > 0 {
		t.Errorf("rows with another user's ID: %q", got)
	}
}
