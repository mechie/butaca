package db

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

//go:embed testdata/seed.sql
var seedSQL string

//go:embed testdata/seed_steam.sql
var seedSteamSQL string

//go:embed testdata/seed_matches.sql
var seedMatchesSQL string

func seeded(t *testing.T) *sql.DB {
	t.Helper()
	db, _ := migrated(t, seedSQL, seedSteamSQL, seedMatchesSQL)
	return db
}

// column returns the first column of every row of q, as text.
func column(t *testing.T, db *sql.DB, q string, args ...any) []string {
	t.Helper()
	rows, err := db.Query(q, args...)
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

func TestEveryTableHasAuditDecision(t *testing.T) {
	db, _ := migrated(t)
	for _, table := range column(t, db, `SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\'`) {
		_, audited := auditOwners[table]
		if audited == unaudited[table] {
			t.Errorf("table %s: list it in exactly one of auditOwners and unaudited", table)
		}
		if !audited {
			continue
		}
		for _, op := range []string{"insert", "update", "delete"} {
			if auditUpdatesOnly[table] && op != "update" {
				continue
			}
			if n := scalar[int](t, db, `SELECT count(*) FROM sqlite_schema WHERE type = 'trigger' AND name = ?`, auditPrefix+table+"_"+op); n != 1 {
				t.Errorf("table %s has no %s audit trigger", table, op)
			}
		}
	}
	for table, owner := range auditOwners {
		if n := scalar[int](t, db, `SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = ?`, table); n != 1 {
			t.Errorf("auditOwners lists %s, which doesn't exist", table)
		}
		hasEntry := scalar[int](t, db, `SELECT count(*) FROM pragma_table_info(?) WHERE name = 'entry_id'`, table) == 1
		if _, ok := auditEntries[table]; !ok && (hasEntry || strings.Contains(owner, "library_entries")) {
			t.Errorf("table %s belongs to an entry: list it in auditEntries", table)
		}
	}
	for table := range auditEntries {
		if _, ok := auditOwners[table]; !ok {
			t.Errorf("auditEntries lists %s, which isn't audited", table)
		}
	}
}

func TestFuzzyDates(t *testing.T) {
	db := seeded(t)
	for _, ok := range []string{"2019", "2019-03", "2019-03-14", "2024-02-29"} {
		if _, err := db.Exec(`INSERT INTO passes(entry_id, status, started) VALUES (1, 'done', ?)`, ok); err != nil {
			t.Errorf("valid %q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"19", "2019-13", "2019-00", "2019-3", "2019-02-30", "2023-02-29", "2019/03", "march 2019", "", "2019-03-14T10:00"} {
		if _, err := db.Exec(`INSERT INTO passes(entry_id, status, started) VALUES (1, 'done', ?)`, bad); err == nil {
			t.Errorf("invalid %q accepted", bad)
		}
		if _, err := db.Exec(`INSERT INTO activity(entry_id, date) VALUES (1, ?)`, bad); err == nil {
			t.Errorf("invalid activity date %q accepted", bad)
		}
	}
	// Finish before start is refused, compared at the coarser precision.
	for _, c := range []struct {
		started, finished string
		ok                bool
	}{
		{"2019-03", "2019", true},
		{"2019", "2019-01-01", true},
		{"2019-03-14", "2019-03-14", true},
		{"2019-03", "2019-02", false},
		{"2020", "2019-12-31", false},
	} {
		_, err := db.Exec(`INSERT INTO passes(entry_id, status, started, finished) VALUES (1, 'done', ?, ?)`, c.started, c.finished)
		if (err == nil) != c.ok {
			t.Errorf("started %s finished %s: err %v", c.started, c.finished, err)
		}
	}
	if _, err := db.Exec(`INSERT INTO passes(entry_id, status, score) VALUES (1, 'done', 'ten')`); err == nil {
		t.Error("STRICT accepted a text score")
	}
	if _, err := db.Exec(`INSERT INTO passes(entry_id, status, score) VALUES (1, 'done', 11)`); err == nil {
		t.Error("score 11 accepted")
	}
}

func TestYearMembership(t *testing.T) {
	db, _ := migrated(t)
	now := time.Now().Year()
	mustExec(t, db, `
INSERT INTO users(id, display_name, auth_subject) VALUES (1, 'Alex', 'alex@example.com');
INSERT INTO works(id, type, title) VALUES
 (1,'book','A'),(2,'game','B'),(3,'comic','C'),(4,'game','D'),
 (5,'movie','E'),(6,'board_game','F'),(7,'movie','G'),(8,'book','H');
INSERT INTO library_entries(id, user_id, work_id, deleted_at) VALUES
 (1,1,1,NULL),(2,1,2,NULL),(3,1,3,NULL),(4,1,4,NULL),(5,1,5,NULL),(6,1,6,NULL),
 (7,1,7,'2026-01-01T00:00:00Z'),(8,1,8,NULL);
-- done over three years
INSERT INTO passes(id, entry_id, status, started, finished) VALUES (1,1,'done','2019','2021');
-- in progress, no finish: extends to the current year
INSERT INTO passes(id, entry_id, status, started) VALUES (2,2,'in_progress','2023-05');
-- ongoing serial: start + activity rows only
INSERT INTO passes(id, entry_id, status, ongoing, started) VALUES (3,3,'in_progress',1,'2021');
INSERT INTO activity(entry_id, pass_id, date) VALUES (3,3,'2022'),(3,3,'2024');
-- paused, no finish: started year only
INSERT INTO passes(id, entry_id, status, started) VALUES (4,4,'paused','2020');
-- dropped within a year, plus a soft-deleted pass that must not count
INSERT INTO passes(id, entry_id, status, started, finished) VALUES (5,5,'dropped','2018-05','2018-06');
INSERT INTO passes(id, entry_id, status, started, finished, deleted_at) VALUES (6,5,'done','2025','2025','2026-01-01T00:00:00Z');
-- board game plays
INSERT INTO plays(entry_id, date) VALUES (6,'2026-01-29'),(6,'2026-02-05'),(6,'2023-01-07');
-- entry soft-deleted: nothing counts
INSERT INTO passes(id, entry_id, status, started, finished) VALUES (7,7,'done','2024','2024');
-- finished with no start date; a deleted activity row doesn't count
INSERT INTO passes(id, entry_id, status, finished) VALUES (8,8,'done','2017');
INSERT INTO activity(entry_id, date, deleted_at) VALUES (8,'2016','2026-01-01T00:00:00Z');
`)
	want := map[int][]int{
		1: {2019, 2020, 2021},
		2: rangeYears(2023, now),
		3: {2021, 2022, 2024},
		4: {2020},
		5: {2018},
		6: {2023, 2026},
		8: {2017},
	}
	got := map[int][]int{}
	rows, err := db.Query(`SELECT DISTINCT entry_id, year FROM v_entry_years ORDER BY entry_id, year`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var e, y int
		rows.Scan(&e, &y)
		got[e] = append(got[e], y)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for e, w := range want {
		if !slices.Equal(got[e], w) {
			t.Errorf("entry %d: years %v, want %v", e, got[e], w)
		}
	}
	if len(got[7]) > 0 {
		t.Errorf("deleted entry counted: %v", got[7])
	}
}

func rangeYears(a, b int) []int {
	var out []int
	for y := a; y <= b; y++ {
		out = append(out, y)
	}
	return out
}

type logRow struct {
	UserID        sql.NullInt64
	Table, Op     string
	RowID         int64
	Before, After sql.NullString
}

func changes(t *testing.T, db *sql.DB, afterID int64) []logRow {
	t.Helper()
	rows, err := db.Query(`SELECT user_id, table_name, row_id, op, before, after FROM change_log WHERE id > ? ORDER BY id`, afterID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []logRow
	for rows.Next() {
		var r logRow
		if err := rows.Scan(&r.UserID, &r.Table, &r.RowID, &r.Op, &r.Before, &r.After); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func lastLogID(t *testing.T, db *sql.DB) int64 {
	return scalar[int64](t, db, `SELECT coalesce(max(id), 0) FROM change_log`)
}

func TestChangeLog(t *testing.T) {
	db := seeded(t)
	if n := scalar[int](t, db, `SELECT count(*) FROM change_log WHERE op = 'insert' AND table_name = 'passes'`); n != 16 {
		t.Errorf("seed logged %d pass inserts, want 16", n)
	}

	mark := lastLogID(t, db)
	mustExec(t, db, `UPDATE passes SET score = 5, updated_at = 'x' WHERE id = 9`)
	mustExec(t, db, `UPDATE passes SET updated_at = 'y' WHERE id = 9`) // not logged
	mustExec(t, db, `UPDATE passes SET deleted_at = '2026-10-01T00:00:00Z' WHERE id = 9`)
	mustExec(t, db, `UPDATE passes SET deleted_at = NULL WHERE id = 9`)
	mustExec(t, db, `DELETE FROM pass_people WHERE pass_id = 9`)
	mustExec(t, db, `UPDATE works SET metadata = '{"big":true}' WHERE id = 9`) // not logged
	mustExec(t, db, `UPDATE works SET external_ids = '{"tmdb":1}' WHERE id = 9`)
	mustExec(t, db, `UPDATE passes SET details = '{"city":"Porto"}' WHERE id = 11`)
	mustExec(t, db, `DELETE FROM activity WHERE id = 1`)

	got := changes(t, db, mark)
	want := []struct {
		table, op string
		user      int64 // 0 = NULL
	}{
		{"passes", "update", 1},
		{"passes", "delete", 1},
		{"passes", "restore", 1},
		{"pass_people", "delete", 1},
		{"works", "update", 0},
		{"passes", "update", 1},
		{"activity", "purge", 1},
	}
	if len(got) != len(want) {
		t.Fatalf("logged %d changes, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.Table != w.table || g.Op != w.op || g.UserID.Int64 != w.user || g.UserID.Valid != (w.user != 0) {
			t.Errorf("change %d: %s %s user %v, want %s %s user %d", i, g.Table, g.Op, g.UserID, w.table, w.op, w.user)
		}
	}

	var before, after map[string]any
	json.Unmarshal([]byte(got[0].Before.String), &before)
	json.Unmarshal([]byte(got[0].After.String), &after)
	if before["score"] != 6.0 || after["score"] != 5.0 || after["id"] != 9.0 {
		t.Errorf("score change logged as %v -> %v", before, after)
	}
	if _, ok := after["updated_at"]; ok {
		t.Error("updated_at is logged")
	}
	if _, ok := after["started_year"]; ok {
		t.Error("generated column is logged")
	}
	json.Unmarshal([]byte(got[4].After.String), &after)
	if _, ok := after["metadata"]; ok {
		t.Error("works.metadata is logged")
	}
	if ids, ok := after["external_ids"].(map[string]any); !ok || ids["tmdb"] != 1.0 {
		t.Errorf("external_ids logged as %#v, want a JSON object", after["external_ids"])
	}
	if g := got[3]; g.After.Valid || !strings.Contains(g.Before.String, `"person_id":1`) {
		t.Errorf("link removal logged as %+v", g)
	}

	// Each change names its entry, the way the migration that added
	// entry_id filled it in for the rows before.
	mustExec(t, db, `UPDATE play_players SET score = coalesce(score, 0) + 1 WHERE rowid = (SELECT min(rowid) FROM play_players)`)
	mustExec(t, db, `INSERT INTO year_ranks (user_id, year, entry_id, rank) SELECT user_id, 2998, id, 'a' FROM library_entries LIMIT 1`)
	mustExec(t, db, `INSERT INTO steam_playtime (user_id, steam_id, app_id, minutes, since, seen_at) SELECT id, steam_id, 1, 5, '2026-01-01', '2026-01-02' FROM users WHERE id = 1;
		UPDATE steam_playtime SET state = 'skipped', entry_id = (SELECT min(id) FROM library_entries WHERE user_id = 1)`)
	mustExec(t, db, `INSERT INTO entry_owned (entry_id, service, state) SELECT id, 'gog', 'owned' FROM library_entries WHERE user_id = 1 LIMIT 1`)
	for _, table := range slices.Sorted(maps.Keys(auditEntries)) {
		if auditEntries[table] == "NULL" {
			continue // kept out of the entry's history on purpose
		}
		if n := scalar[int](t, db, `SELECT count(*) FROM change_log WHERE table_name = ? AND entry_id IS NOT NULL`, table); n == 0 {
			t.Errorf("no %s change names its entry", table)
		}
	}
	if n := scalar[int](t, db, `SELECT count(*) FROM change_log WHERE entry_id IS NOT CASE table_name
			WHEN 'library_entries' THEN row_id
			WHEN 'pass_people' THEN (SELECT entry_id FROM passes WHERE id = coalesce(after ->> 'pass_id', before ->> 'pass_id'))
			WHEN 'play_players' THEN (SELECT entry_id FROM plays WHERE id = coalesce(after ->> 'play_id', before ->> 'play_id'))
			WHEN 'health_dismissals' THEN NULL
			ELSE coalesce(after ->> 'entry_id', before ->> 'entry_id') END`); n != 0 {
		t.Errorf("%d changes name the wrong entry", n)
	}

	// A failed write leaves no log row.
	mark = lastLogID(t, db)
	if _, err := db.Exec(`UPDATE passes SET score = 99 WHERE id = 1`); err == nil {
		t.Fatal("score 99 accepted")
	}
	if got := changes(t, db, mark); len(got) != 0 {
		t.Errorf("failed update logged: %+v", got)
	}
}

func TestLibraryView(t *testing.T) {
	db := seeded(t)
	type row struct {
		status          sql.NullString
		ongoing         int
		score           sql.NullInt64
		repeated        int
		total, doneSeas sql.NullInt64
	}
	get := func(entry int) row {
		var r row
		err := db.QueryRow(`SELECT status, ongoing, score, repeated, seasons_total, seasons_done FROM v_library WHERE entry_id = ?`, entry).
			Scan(&r.status, &r.ongoing, &r.score, &r.repeated, &r.total, &r.doneSeas)
		if err != nil {
			t.Fatalf("entry %d: %v", entry, err)
		}
		return r
	}
	if r := get(6); r.status.String != "in_progress" || r.total.Int64 != 2 || r.doneSeas.Int64 != 1 || r.repeated != 0 {
		t.Errorf("show with one season done: %+v", r)
	}
	mustExec(t, db, `UPDATE passes SET status = 'done', finished = '2024-12' WHERE id = 8`)
	if r := get(6); r.status.String != "done" {
		t.Errorf("show with every season done: %+v", r)
	}
	mustExec(t, db, `INSERT INTO passes (entry_id, season_work_id, status, started) SELECT entry_id, season_work_id, 'in_progress', '2025-03' FROM passes WHERE id = 8`)
	if r := get(6); r.status.String != "in_progress" {
		t.Errorf("show rewatched after every season was done: %+v", r)
	}
	if got := column(t, db, `SELECT finished FROM v_library WHERE entry_id = 6`); !slices.Equal(got, []string{"1"}) {
		t.Errorf("rewatched show finished %q, want 1", got)
	}
	mustExec(t, db, `UPDATE passes SET deleted_at = '2026-10-01T00:00:00Z' WHERE entry_id = 6 AND started = '2025-03'`)
	if r := get(2); r.score.Int64 != 8 || r.repeated != 1 {
		t.Errorf("reread book: %+v, want latest score 8 and repeated", r)
	}
	if r := get(11); r.score.Int64 != 7 {
		t.Errorf("board game score %+v", r)
	}
	if r := get(10); r.status.String != "in_progress" || r.ongoing != 1 {
		t.Errorf("ongoing comic: %+v", r)
	}
	if r := get(15); r.status.Valid {
		t.Errorf("backlog entry has status %+v", r)
	}
	// Another user's pass of the same work doesn't leak into user 1's row.
	if got := column(t, db, `SELECT companions FROM v_library WHERE entry_id = 9`); !slices.Equal(got, []string{"Sam"}) {
		t.Errorf("companions %q", got)
	}
	if got := column(t, db, `SELECT score FROM v_library WHERE entry_id = 9`); !slices.Equal(got, []string{"6"}) {
		t.Errorf("score %q", got)
	}
	// Trashing an entry hides it everywhere.
	mustExec(t, db, `UPDATE library_entries SET deleted_at = '2026-10-01T00:00:00Z' WHERE id = 9`)
	for _, q := range []string{
		`SELECT count(*) FROM v_library WHERE entry_id = 9`,
		`SELECT count(*) FROM v_entry_years WHERE entry_id = 9`,
		`SELECT count(*) FROM v_passes WHERE entry_id = 9`,
	} {
		if n := scalar[int](t, db, q); n != 0 {
			t.Errorf("%s = %d after trashing", q, n)
		}
	}
	// The work can be added again; restoring the trashed entry then fails.
	mustExec(t, db, `INSERT INTO library_entries(user_id, work_id) VALUES (1, 9)`)
	if _, err := db.Exec(`UPDATE library_entries SET deleted_at = NULL WHERE id = 9`); err == nil {
		t.Error("restored a second live entry for the same work")
	}
}

// The example queries in docs/schema.md, run against testdata/seed*.sql.
// Each want is the first column of the expected rows, in order.
func TestSchemaDocExamples(t *testing.T) {
	doc, err := os.ReadFile("../../docs/schema.md")
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		1:  {"The Long Orbit", "Salt and Static"},
		2:  {"Harbor Lights", "Iron Garden", "Hollow Lanterns", "Tidebreaker", "The Glass Opera", "Deep Field", "Small Hours", "Paper Moons"},
		3:  {"Quiet Valley", "Starfall Tactics"},
		4:  {"Paper Moons", "Tidebreaker", "Iron Garden"},
		5:  {"Hollow Lanterns", "Northbound"},
		6:  {"Northbound", "Paper Moons"},
		7:  {"Paper Moons"},
		8:  {"Salt and Static", "Salt and Static"},
		9:  {"Hollow Lanterns"},
		10: {"Harbor Lights"},
		11: {"Chicago", "Lisbon"},
		12: {"Deep Field", "Small Hours"},
		13: {"Lantern Drift"},
		14: {"Iron Garden", "A Quiet Engine"},
		15: {"Salt and Static", "Lanterns at Sea"},
		16: {"Sam", "Jordan"},
		17: {"Paper Moons", "Rumb al Nord"},
		18: {"2024"},
		19: {"drama", "mystery", "science_fiction"},
		20: {"Quiet Valley", "Starfall Tactics"},
	}
	section := regexp.MustCompile("(?s)\n### (\\d+)\\. [^\n]*\n.*?```sql\n(.*?)```")
	db := seeded(t)
	mustExec(t, db, `INSERT INTO entry_owned (entry_id, service, state) VALUES (16, 'gog', 'owned'), (15, 'epic', 'owned'), (15, 'gog', 'not_owned')`)
	found := 0
	for _, m := range section.FindAllStringSubmatch(string(doc), -1) {
		var n int
		fmt.Sscan(m[1], &n)
		found++
		res, err := Query(t.Context(), db, m[2])
		if err != nil {
			t.Errorf("question %d: %v", n, err)
			continue
		}
		var got []string
		for _, r := range res.Rows {
			got = append(got, fmt.Sprint(r[0]))
		}
		if n >= len(want) || !slices.Equal(got, want[n]) {
			t.Errorf("question %d: got %q", n, got)
		}
	}
	if found != len(want)-1 {
		t.Errorf("found %d example queries, want %d", found, len(want)-1)
	}
	// Spot checks beyond the first column.
	if got := column(t, db, `SELECT win_pct FROM (`+exampleQuery(t, doc, 10)+`)`); !slices.Equal(got, []string{"67"}) {
		t.Errorf("win rate %q", got)
	}
	if got := column(t, db, `SELECT average FROM (`+exampleQuery(t, doc, 5)+`)`); !slices.Equal(got, []string{"7", "7"}) {
		t.Errorf("average %q", got)
	}
	// Northbound (132 min) and Paper Moons' season 1 (two episodes, 95).
	if got := column(t, db, `SELECT movie_hours || ' ' || show_hours || ' ' || episodes FROM (`+exampleQuery(t, doc, 18)+`)`); !slices.Equal(got, []string{"2.0 2.0 2"}) {
		t.Errorf("hours watched %q", got)
	}
}

func exampleQuery(t *testing.T, doc []byte, n int) string {
	t.Helper()
	re := regexp.MustCompile(fmt.Sprintf("(?s)\n### %d\\. [^\n]*\n.*?```sql\n(.*?)```", n))
	m := re.FindSubmatch(doc)
	if m == nil {
		t.Fatalf("no example %d", n)
	}
	return string(m[1])
}
