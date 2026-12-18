package export

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/db/dbtest"
)

// seed has two users. Alex (1) has one of everything, some of it trashed;
// Robin (2) shares a catalog work with Alex and has private rows that must
// not appear in Alex's export.
const seed = `
INSERT INTO users (id, display_name, auth_subject) VALUES (1, 'Alex', 'alex@example.com'), (2, 'Robin', 'robin@example.com');
INSERT INTO works (id, type, title, external_ids, metadata, metadata_at, is_custom) VALUES
  (10, 'show', 'Harbor Lights', '{"tmdb": 101}', '{"overview": "provider snapshot"}', '2026-10-01T00:00:00Z', 0),
  (11, 'show', 'Harbor Lights S1', '{}', NULL, NULL, 0),
  (12, 'show', 'Harbor Lights S2', '{}', NULL, NULL, 0),
  (13, 'board_game', 'Tidepool', '{}', '{"keep": {"key": "board_game:tidepool", "creator": "A. Maker"}}', NULL, 1),
  (14, 'book', 'Robin Secret Book', '{}', NULL, NULL, 1),
  (15, 'book', 'Unreferenced Book', '{}', NULL, NULL, 1),
  (16, 'book', 'Series Book Two', '{}', NULL, NULL, 1),
  (17, 'movie', 'Trashed Movie', '{}', NULL, NULL, 1);
UPDATE works SET parent_id = 10, sort_index = 1 WHERE id = 11;
UPDATE works SET parent_id = 10, sort_index = 2 WHERE id = 12;
UPDATE works SET titles = '{"ca": "Llums del Port"}' WHERE id = 10;

INSERT INTO people (id, user_id, name) VALUES (20, 1, 'Sam'), (21, 2, 'Robin Friend');
INSERT INTO people (id, user_id, name, merged_into, deleted_at) VALUES (22, 1, 'Sammy', 20, '2026-10-02T00:00:00Z');
INSERT INTO person_aliases (user_id, alias, person_id) VALUES (1, 'S', 20), (2, 'RF', 21);
INSERT INTO tags (id, user_id, name) VALUES (30, 1, 'cozy'), (31, 2, 'robin-tag');

INSERT INTO library_entries (id, user_id, work_id, notes) VALUES (40, 1, 10, 'with notes'), (41, 1, 13, NULL), (42, 2, 10, 'robin notes'), (43, 2, 14, NULL);
INSERT INTO library_entries (id, user_id, work_id, deleted_at) VALUES (44, 1, 17, '2026-10-03T00:00:00Z');
INSERT INTO passes (id, entry_id, season_work_id, status, finished, score, details) VALUES
  (50, 40, 11, 'done', '2025-06', 8, '{"city": "Lisbon"}'),
  (51, 42, 11, 'done', '2024', 3, NULL);
INSERT INTO passes (id, entry_id, status, hours, deleted_at) VALUES (52, 40, 'dropped', 12.5, '2026-10-04T00:00:00Z');
INSERT INTO pass_people (pass_id, person_id) VALUES (50, 20), (51, 21);
INSERT INTO activity (id, entry_id, date) VALUES (60, 40, '2026'), (61, 42, '2023');
INSERT INTO recommendations (id, entry_id, person_id, free_text) VALUES (70, 40, 20, NULL), (71, 42, NULL, 'a podcast');
INSERT INTO entry_tags (entry_id, tag_id) VALUES (40, 30), (42, 31);
INSERT INTO plays (id, entry_id, date, outcome) VALUES (80, 41, '2026-10-01', 'competitive');
INSERT INTO play_players (play_id, person_id, is_self, is_winner, score) VALUES (80, NULL, 1, 1, 42), (80, 20, 0, 0, 30);
INSERT INTO collections (id, user_id, name, kind) VALUES (90, 1, 'Alex Series', 'series'), (91, 2, 'Robin List', 'custom'), (92, NULL, 'Harbor Universe', 'franchise');
INSERT INTO collection_works (collection_id, work_id, position) VALUES (90, 13, 1), (90, 16, 2), (91, 14, 1), (92, 10, 1);
INSERT INTO saved_views (id, user_id, name, query) VALUES (95, 1, 'Games', 'type=game'), (96, 2, 'Robin view', 'type=book');
`

func testDB(t testing.TB) (*sql.DB, string) {
	t.Helper()
	d, path := dbtest.MigratedFile(t)
	if _, err := d.ExecContext(t.Context(), seed); err != nil {
		t.Fatal(err)
	}
	return d, path
}

var now = time.Date(2026, 10, 28, 9, 30, 0, 0, time.UTC)

type document struct {
	Header
	Tables map[string][]map[string]any `json:"tables"`
}

func exportJSON(t *testing.T, d *sql.DB, user int64) (document, string) {
	t.Helper()
	var buf bytes.Buffer
	if err := JSON(t.Context(), d, user, now, &buf); err != nil {
		t.Fatal(err)
	}
	var doc document
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("%v\n%s", err, buf.String())
	}
	return doc, buf.String()
}

func ids(rows []map[string]any, col string) []int {
	var out []int
	for _, r := range rows {
		out = append(out, int(r[col].(float64)))
	}
	return out
}

func TestJSON(t *testing.T) {
	t.Parallel()
	d, _ := testDB(t)
	doc, raw := exportJSON(t, d, 1)

	if doc.Format != Format || doc.Version != Version || doc.UserID != 1 ||
		doc.ExportedAt != "2026-10-28T09:30:00Z" || doc.SchemaVersion != len(mustMigrations(t)) {
		t.Errorf("header %+v", doc.Header)
	}
	// Every table is present, in import order, even when empty.
	var order []string
	for _, tb := range tables {
		order = append(order, tb.name)
		if _, ok := doc.Tables[tb.name]; !ok {
			t.Errorf("no %s", tb.name)
		}
	}
	last := -1
	for _, name := range order {
		i := strings.Index(raw, `"`+name+`": [`)
		if i < last {
			t.Errorf("%s out of order", name)
		}
		last = i
	}
	for name := range internal {
		if _, ok := doc.Tables[name]; ok {
			t.Errorf("internal table %s exported", name)
		}
	}

	want := map[string][]int{
		"users":           {1},
		"works":           {10, 11, 12, 13, 16, 17}, // entries, their seasons, collection members
		"people":          {20, 22},
		"tags":            {30},
		"library_entries": {40, 41, 44},
		"passes":          {50, 52},
		"activity":        {60},
		"recommendations": {70},
		"plays":           {80},
		"collections":     {90, 92},
		"saved_views":     {95},
	}
	for table, w := range want {
		if got := ids(doc.Tables[table], "id"); !slices.Equal(got, w) {
			t.Errorf("%s: ids %v, want %v", table, got, w)
		}
	}
	for table, n := range map[string]int{"person_aliases": 1, "pass_people": 1, "entry_tags": 1, "play_players": 2, "collection_works": 3} {
		if got := len(doc.Tables[table]); got != n {
			t.Errorf("%s: %d rows, want %d", table, got, n)
		}
	}
	for _, s := range []string{"Robin", "robin", "Unreferenced", "a podcast", "provider snapshot"} {
		if strings.Contains(raw, s) {
			t.Errorf("export contains %q", s)
		}
	}

	// Trashed rows keep deleted_at; merged people keep merged_into.
	sammy := doc.Tables["people"][1]
	if sammy["deleted_at"] != "2026-10-02T00:00:00Z" || sammy["merged_into"] != 20.0 {
		t.Errorf("merged person %v", sammy)
	}
	if doc.Tables["library_entries"][2]["deleted_at"] == nil {
		t.Error("trashed entry lost deleted_at")
	}

	// works: provider snapshot out, Keep hints in, JSON embedded, no
	// metadata_at, no generated columns.
	works := doc.Tables["works"]
	show, custom := works[0], works[3]
	if show["metadata"] != nil || show["external_ids"].(map[string]any)["tmdb"] != 101.0 {
		t.Errorf("show %v", show)
	}
	if _, ok := show["metadata_at"]; ok {
		t.Error("metadata_at exported")
	}
	if _, ok := show["titles"]; ok {
		t.Error("provider titles exported")
	}
	if _, ok := show["release_year"]; ok {
		t.Error("generated column exported")
	}
	if hints := custom["metadata"].(map[string]any)["keep"].(map[string]any); hints["creator"] != "A. Maker" {
		t.Errorf("keep hints %v", custom["metadata"])
	}
	if works[1]["parent_id"] != 10.0 || works[1]["sort_index"] != 1.0 {
		t.Errorf("season %v", works[1])
	}
	pass := doc.Tables["passes"][0]
	if pass["details"].(map[string]any)["city"] != "Lisbon" || pass["season_work_id"] != 11.0 || pass["finished"] != "2025-06" {
		t.Errorf("pass %v", pass)
	}
	if doc.Tables["passes"][1]["hours"] != 12.5 {
		t.Errorf("hours %v", doc.Tables["passes"][1]["hours"])
	}

	// Robin's export has the shared work but none of Alex's rows.
	robin, raw2 := exportJSON(t, d, 2)
	if got := ids(robin.Tables["works"], "id"); !slices.Equal(got, []int{10, 11, 12, 14}) {
		t.Errorf("robin works %v", got)
	}
	for _, s := range []string{"Alex", "Sam", "cozy", "with notes", "Tidepool"} {
		if strings.Contains(raw2, s) {
			t.Errorf("robin's export contains %q", s)
		}
	}
}

func mustMigrations(t *testing.T) []db.Migration {
	ms, err := db.LoadMigrations(db.Migrations)
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

func TestCSV(t *testing.T) {
	t.Parallel()
	d, _ := testDB(t)
	var buf bytes.Buffer
	if err := CSV(t.Context(), d, 1, now, &buf); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name], _ = io.ReadAll(rc)
		rc.Close()
		if !f.Modified.Equal(now) {
			t.Errorf("%s modified %v", f.Name, f.Modified)
		}
	}
	var m Manifest
	if err := json.Unmarshal(files["manifest.json"], &m); err != nil {
		t.Fatal(err)
	}
	if m.Format != Format || m.Version != Version || m.UserID != 1 || len(m.Tables) != len(tables) {
		t.Fatalf("manifest %+v", m)
	}
	doc, _ := exportJSON(t, d, 1)
	for _, mt := range m.Tables {
		recs, err := csv.NewReader(bytes.NewReader(files[mt.File])).ReadAll()
		if err != nil {
			t.Fatalf("%s: %v", mt.File, err)
		}
		if len(recs) != mt.Rows+1 || mt.Rows != len(doc.Tables[mt.Name]) {
			t.Errorf("%s: %d records, manifest %d, JSON %d", mt.Name, len(recs), mt.Rows, len(doc.Tables[mt.Name]))
		}
		for i, c := range mt.Columns {
			if recs[0][i] != c.Name {
				t.Errorf("%s: header %v", mt.Name, recs[0])
			}
		}
	}

	entries, _ := csv.NewReader(bytes.NewReader(files["library_entries.csv"])).ReadAll()
	col := func(rec []string, name string) string {
		return rec[slices.Index(entries[0], name)]
	}
	if col(entries[1], "notes") != "with notes" || col(entries[2], "notes") != "" || col(entries[3], "deleted_at") != "2026-10-03T00:00:00Z" {
		t.Errorf("entries %v", entries)
	}
	cols := m.Tables[slices.IndexFunc(m.Tables, func(mt ManifestTable) bool { return mt.Name == "library_entries" })].Columns
	if c := cols[slices.IndexFunc(cols, func(c Column) bool { return c.Name == "notes" })]; c.NotNull || c.Type != "TEXT" {
		t.Errorf("notes column %+v", c)
	}
	if !strings.Contains(string(files["passes.csv"]), `"{""city"": ""Lisbon""}"`) || !strings.Contains(string(files["passes.csv"]), ",12.5,") {
		t.Errorf("passes.csv:\n%s", files["passes.csv"])
	}
	if strings.Contains(string(files["people.csv"]), "Robin") {
		t.Error("CSV has another user's person")
	}
}

// The CLI exports through a read-only connection, as butaca sql does.
func TestReadOnly(t *testing.T) {
	t.Parallel()
	_, path := testDB(t)
	ro, err := db.OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	id, err := UserID(t.Context(), ro, "Alex@Example.com")
	if err != nil || id != 1 {
		t.Fatalf("UserID %d %v", id, err)
	}
	if _, err := UserID(t.Context(), ro, "nobody@example.com"); !errors.Is(err, ErrUnknownLogin) {
		t.Errorf("unknown login: %v", err)
	}
	if err := JSON(t.Context(), ro, id, now, io.Discard); err != nil {
		t.Error(err)
	}
	if err := CSV(t.Context(), ro, id, now, io.Discard); err != nil {
		t.Error(err)
	}
	if err := JSON(t.Context(), ro, 99, now, io.Discard); err == nil {
		t.Error("exported a missing user")
	}
}

// Every table is exported or left out, and each exported
// table's query runs.
func TestEveryTableDecided(t *testing.T) {
	t.Parallel()
	d, _ := testDB(t)
	exported := map[string]bool{}
	for _, tb := range tables {
		exported[tb.name] = true
	}
	for _, name := range schemaTables(t, d) {
		if exported[name] == internal[name] {
			t.Errorf("table %s: list it in tables or internal", name)
		}
	}
}

// schemaTables are the database's tables, SQLite's own left out.
func schemaTables(t *testing.T, d *sql.DB) []string {
	t.Helper()
	rows, err := d.QueryContext(t.Context(), `SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return names
}

func TestNeedsMigrating(t *testing.T) {
	t.Parallel()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := JSON(t.Context(), d, 1, now, io.Discard); err == nil || !strings.Contains(err.Error(), "migrating") {
		t.Errorf("unmigrated database: %v", err)
	}
}

// Text that happens to be valid JSON stays a string outside the JSON
// columns, and a table without rows is an empty array.
func TestJSONKeepsTextAsText(t *testing.T) {
	t.Parallel()
	d, _ := testDB(t)
	if _, err := d.ExecContext(t.Context(), `UPDATE people SET name = '1984' WHERE id = 20`); err != nil {
		t.Fatal(err)
	}
	doc, raw := exportJSON(t, d, 1)
	if got := doc.Tables["people"][0]["name"]; got != "1984" {
		t.Errorf("name %#v", got)
	}
	if !strings.Contains(raw, `"name": "1984"`) {
		t.Errorf("name not a string in:\n%s", raw)
	}
	empty := 0
	for _, tb := range tables {
		if len(doc.Tables[tb.name]) > 0 {
			continue
		}
		empty++
		if !strings.Contains(raw, `"`+tb.name+`": []`) {
			t.Errorf("%s: empty table is not []", tb.name)
		}
	}
	if empty == 0 {
		t.Fatal("no empty table to check")
	}
}
