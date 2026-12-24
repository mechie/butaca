package export

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/pid"
)

// editExport returns the JSON export b with f applied to it.
func editExport(t *testing.T, b []byte, f func(doc map[string]any)) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	f(doc)
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func tablesOf(doc map[string]any) map[string]any { return doc["tables"].(map[string]any) }

func firstRow(doc map[string]any, table string) map[string]any {
	return tablesOf(doc)[table].([]any)[0].(map[string]any)
}

// rowWithID returns table's row whose id is id.
func rowWithID(doc map[string]any, table string, id float64) map[string]any {
	for _, r := range tablesOf(doc)[table].([]any) {
		if r := r.(map[string]any); r["id"] == id {
			return r
		}
	}
	panic("no such row")
}

// refusal imports b into a new user on a new server and returns why it
// was refused.
func refusal(t *testing.T, b []byte, ids *pid.Codec) *Error {
	t.Helper()
	dst := dbtest.Migrated(t)
	user := newUser(t, dst, "alex@example.com")
	data, err := readBytes(b)
	if err == nil {
		_, err = Import(t.Context(), dst, user, data, ids, false)
	}
	var ie *Error
	if !errors.As(err, &ie) {
		t.Fatalf("err %v, want an *Error", err)
	}
	return ie
}

func readCode(b []byte) string {
	_, err := readBytes(b)
	var ie *Error
	if !errors.As(err, &ie) {
		return ""
	}
	return ie.Code
}

func TestReadSize(t *testing.T) {
	t.Parallel()
	// MaxSize bytes are read (and found not to be JSON); one more isn't.
	if code := readCode(make([]byte, MaxSize)); code != CodeNotExport {
		t.Errorf("MaxSize bytes: %q", code)
	}
	if code := readCode(make([]byte, MaxSize+1)); code != CodeTooLarge {
		t.Errorf("MaxSize+1 bytes: %q", code)
	}
}

func TestReadRowNotObject(t *testing.T) {
	t.Parallel()
	ie := refusal(t, []byte(`{"format": "butaca-export", "version": 1, "tables": {"tags": [{"id": 1, "name": "cozy"}, null]}}`), nil)
	if ie.Code != CodeNotExport || ie.Detail != "tags row 2 is not an object" {
		t.Errorf("%+v", ie)
	}
	// A table is a list of rows; null is none.
	ie = refusal(t, []byte(`{"format": "butaca-export", "version": 1, "tables": {"tags": {"id": 1}}}`), nil)
	if ie.Code != CodeNotExport || ie.Detail != "tags is not a list of rows" {
		t.Errorf("an object: %+v", ie)
	}
	if _, err := readBytes([]byte(`{"format": "butaca-export", "version": 1, "tables": {"tags": null}}`)); err != nil {
		t.Errorf("null: %v", err)
	}
}

// The document's keys may come in any order, with others among them, and
// each table is read from where it is.
func TestReadJSONLayout(t *testing.T) {
	t.Parallel()
	data, err := readBytes([]byte(` {"other": {"tables": [1, {"a": []}, "]"]}, "tables" : { "people":null,
		"tags" :  [ {"name": "cozy"} , {"name": "rainy"} ], "works": [], "settings": [{"name": "last"}]},
		"note": 1e400, "user_id": 7, "exported_at": "2026-12-01", "schema_version": 3, "version": 1, "format": "butaca-export"} `))
	if err != nil {
		t.Fatal(err)
	}
	if want := (Header{Format: Format, Version: 1, SchemaVersion: 3, ExportedAt: "2026-12-01", UserID: 7}); data.Header != want {
		t.Errorf("header %+v", data.Header)
	}
	got := map[string]string{}
	for _, table := range data.tableNames() {
		got[table] = ""
		if err := data.each(table, func(n int, r map[string]any) error {
			got[table] += fmt.Sprintf("%d %s ", n, r["name"])
			return nil
		}); err != nil {
			t.Errorf("%s: %v", table, err)
		}
	}
	if want := map[string]string{"people": "", "tags": `1 "cozy" 2 "rainy" `, "works": "", "settings": `1 "last" `}; !maps.Equal(got, want) {
		t.Errorf("%v", got)
	}
}

func TestReadJSONRefuses(t *testing.T) {
	t.Parallel()
	const head = `{"format": "butaca-export", "version": 1`
	for name, doc := range map[string]string{
		"nothing":               ``,
		"a list":                `[]`,
		"no tables":             head + `}`,
		"tables as a list":      head + `, "tables": []}`,
		"a header of text":      `{"format": "butaca-export", "version": "1", "tables": {}}`,
		"cut in a table":        head + `, "tables": {"tags": [{"id": 1}`,
		"cut after a table":     head + `, "tables": {"tags": []`,
		"cut after the tables":  head + `, "tables": {}`,
		"cut in another value":  head + `, "tables": {}, "other": [`,
		"a table closed as map": head + `, "tables": {"tags": [{"id": 1}}}`,
		"another document":      head + `, "tables": {}} {}`,
		"text after it":         head + `, "tables": {}} x`,
	} {
		if code := readCode([]byte(doc)); code != CodeNotExport {
			t.Errorf("%s: %q", name, code)
		}
	}
}

func TestErrorString(t *testing.T) {
	t.Parallel()
	if s := (&Error{Code: CodeNotEmpty}).Error(); s != "import: not_empty" {
		t.Error(s)
	}
	if s := (&Error{Code: CodeInvalid, Detail: "tags row 1: x"}).Error(); s != "import: invalid: tags row 1: x" {
		t.Error(s)
	}
	if s := (&importer{}).invalid("works", 0, errors.New("boom")).Error(); s != "import: invalid: works: boom" {
		t.Error(s)
	}
}

// zipOf makes a CSV export's zip from a manifest and files by name.
func zipOf(t *testing.T, manifest string, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	write := func(name, body string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	write("manifest.json", manifest)
	for name, body := range files {
		write(name, body)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A zip may unpack to MaxSize bytes in all, and no more.
func TestReadZipBudget(t *testing.T) {
	t.Parallel()
	manifest := `{"format": "butaca-export", "version": 1, "tables": [{"name": "tags", "file": "tags.csv"}]}`
	fill := MaxSize - len(manifest) - len("name\n")
	data, err := readBytes(zipOf(t, manifest, map[string]string{"tags.csv": "name\n" + strings.Repeat("x", fill)}))
	if err != nil {
		t.Fatal(err)
	}
	var got int
	data.each("tags", func(_ int, r map[string]any) error { got = len(r["name"].(string)); return nil })
	if got != fill {
		t.Errorf("read %d bytes of %d", got, fill)
	}
	if code := readCode(zipOf(t, manifest, map[string]string{"tags.csv": "name\n" + strings.Repeat("x", fill+1)})); code != CodeTooLarge {
		t.Errorf("a byte over: %q", code)
	}
}

func TestReadZipManifest(t *testing.T) {
	t.Parallel()
	files := map[string]string{"tags.csv": "name\ncozy\n"}
	for name, tables := range map[string]string{
		"twice":   `[{"name": "tags", "file": "tags.csv"}, {"name": "tags", "file": "tags.csv"}]`,
		"unnamed": `[{"name": "", "file": "tags.csv"}]`,
		"a path":  `[{"name": "tags", "file": "../tags.csv"}]`,
	} {
		code := readCode(zipOf(t, `{"format": "butaca-export", "version": 1, "tables": `+tables+`}`, files))
		if code != CodeNotExport {
			t.Errorf("%s: %q", name, code)
		}
	}
}

// A zip whose files can't be read as a manifest and CSVs isn't an export.
func TestReadZipFiles(t *testing.T) {
	t.Parallel()
	manifest := `{"format": "butaca-export", "version": 1, "tables": [{"name": "tags", "file": "tags.csv"}]}`
	for name, c := range map[string]struct {
		manifest string
		files    map[string]string
	}{
		"a missing file":        {manifest, nil},
		"a manifest not JSON":   {`{"format": `, map[string]string{"tags.csv": "name\ncozy\n"}},
		"no header row":         {manifest, map[string]string{"tags.csv": ""}},
		"an unterminated quote": {manifest, map[string]string{"tags.csv": "name\n\"cozy\n"}},
		"too many columns":      {manifest, map[string]string{"tags.csv": strings.Repeat("c,", maxColumns) + "c\n"}},
	} {
		if ie := refusal(t, zipOf(t, c.manifest, c.files), nil); ie.Code != CodeNotExport {
			t.Errorf("%s: %+v", name, ie)
		}
	}
}

// Exports before 2026-12 left out a followed series holding none of the
// user's works: the follow is dropped, and the rest comes in.
func TestImportFollowWithoutSeries(t *testing.T) {
	t.Parallel()
	src, ids := importSource(t)
	b := editExport(t, exportBytes(t, src, 1, false), func(doc map[string]any) {
		for name, rows := range tablesOf(doc) {
			if name == "series_follows" {
				continue
			}
			kept := []any{}
			for _, r := range rows.([]any) {
				r := r.(map[string]any)
				if (name == "collections" && r["id"] == float64(93)) || r["collection_id"] == float64(93) {
					continue
				}
				kept = append(kept, r)
			}
			tablesOf(doc)[name] = kept
		}
	})
	dst := dbtest.Migrated(t)
	user := newUser(t, dst, "alex@example.com")
	importBytes(t, dst, user, b, ids)
	var follows, entries int
	if err := dst.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM series_follows WHERE user_id = ?1),
		(SELECT count(*) FROM library_entries WHERE user_id = ?1)`, user).Scan(&follows, &entries); err != nil {
		t.Fatal(err)
	}
	if follows != 0 || entries == 0 {
		t.Errorf("%d follows and %d entries, want none and some", follows, entries)
	}
}

func TestImportRowErrors(t *testing.T) {
	t.Parallel()
	src, ids := importSource(t)
	good := exportBytes(t, src, 1, false)
	for _, c := range []struct {
		name, detail string
		edit         func(doc map[string]any)
	}{
		{"the row is counted", "people row 2: no column colour", func(d map[string]any) {
			tablesOf(d)["people"].([]any)[1].(map[string]any)["colour"] = "red"
		}},
		{"id 0", "tags row 1: missing or repeated id", func(d map[string]any) { firstRow(d, "tags")["id"] = 0 }},
		{"only an id", "NOT NULL", func(d map[string]any) { tablesOf(d)["tags"] = []any{map[string]any{"id": 5}} }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ie := refusal(t, editExport(t, good, c.edit), ids)
			if ie.Code != CodeInvalid || !strings.Contains(ie.Detail, c.detail) {
				t.Errorf("%v, want %q", ie, c.detail)
			}
		})
	}
}

// A pass naming a season that isn't in the export loses it, even when a
// pass has that ID (its own).
func TestImportDanglingSeason(t *testing.T) {
	t.Parallel()
	src, ids := importSource(t)
	b := editExport(t, exportBytes(t, src, 1, false), func(d map[string]any) {
		p := firstRow(d, "passes")
		p["season_work_id"] = p["id"]
	})
	dst := dbtest.Migrated(t)
	user := newUser(t, dst, "alex@example.com")
	importBytes(t, dst, user, b, ids)
	var wrong int
	dst.QueryRowContext(t.Context(), `SELECT count(*) FROM passes
		WHERE season_work_id IS NOT NULL AND season_work_id NOT IN (SELECT id FROM works WHERE parent_id IS NOT NULL)`).Scan(&wrong)
	if wrong != 0 {
		t.Errorf("%d passes name something that isn't a season", wrong)
	}
}

// Same server, unusual exports: the server's own works and series are
// still found, and a trashed series isn't.
func TestImportSameServerFinds(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name               string
		setup              string
		edit               func(doc map[string]any)
		works, collections int
	}{
		{"seasons before their show", "", func(d map[string]any) {
			works := tablesOf(d)["works"].([]any)
			for i, j := 0, len(works)-1; i < j; i, j = i+1, j-1 {
				works[i], works[j] = works[j], works[i]
			}
		}, 4, 2},
		{"a null ID at the first source", `UPDATE works SET external_ids = '{"tmdb": null, "hardcover": 555}' WHERE id = 18`, nil, 4, 2},
		{"a trashed series", "", func(d map[string]any) {
			rowWithID(d, "collections", 93)["deleted_at"] = "2026-11-01T00:00:00Z"
		}, 4, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			d, ids := importSource(t)
			if _, err := d.ExecContext(t.Context(), c.setup); err != nil {
				t.Fatal(err)
			}
			b := exportBytes(t, d, 1, false)
			if c.edit != nil {
				b = editExport(t, b, c.edit)
			}
			rep := importBytes(t, d, newUser(t, d, "copy@example.com"), b, ids)
			if rep.WorksReused != c.works || rep.CollectionsReused != c.collections {
				t.Errorf("reused %d works, %d collections; want %d, %d", rep.WorksReused, rep.CollectionsReused, c.works, c.collections)
			}
		})
	}
}

func TestConvert(t *testing.T) {
	t.Parallel()
	text := column{typ: "TEXT"}
	textNN := column{typ: "TEXT", notNull: true}
	integer := column{typ: "INTEGER", notNull: true}
	real := column{typ: "REAL"}
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	for _, c := range []struct {
		v    any
		c    column
		want any // an error if nil and wantErr
		err  bool
	}{
		{nil, textNN, "", false},
		{nil, text, nil, false},
		{nil, integer, nil, false},
		{"7", integer, int64(7), false},
		{"1.5", real, 1.5, false},
		{"NaN", real, nil, true},
		{"Inf", real, nil, true},
		{"-Inf", real, nil, true},
		{"x", text, "x", false},
		{raw(" null "), integer, nil, false},
		{raw("true"), integer, int64(1), false},
		{raw("false"), integer, int64(0), false},
		{raw("true"), text, nil, true},
		{raw(`"8"`), integer, nil, true},
		{raw(`"8"`), text, "8", false},
		{raw(`[1, 2]`), text, "[1,2]", false},
		{raw(`{"a": 1}`), text, `{"a":1}`, false},
		{raw(`{"a": 1}`), integer, nil, true},
		{raw(`[1]`), real, nil, true},
		{raw("3"), integer, int64(3), false},
		{raw("2.5"), real, 2.5, false},
		{raw("3"), text, "3", false},
		{raw("3x"), text, nil, true},
		{5, integer, nil, true},
	} {
		got, err := convert(c.v, c.c)
		if (err != nil) != c.err || err == nil && !reflect.DeepEqual(got, c.want) {
			t.Errorf("convert(%s, %s) = %#v, %v", c.v, c.c.typ, got, err)
		}
	}
}

func TestBoolCmp(t *testing.T) {
	t.Parallel()
	if boolCmp(true, false) != 1 || boolCmp(false, true) != -1 || boolCmp(true, true) != 0 || boolCmp(false, false) != 0 {
		t.Error("boolCmp")
	}
}

// A provider work twice in one export (a hand-edited one) is added once:
// the second row is the first one's work.
func TestImportRepeatedWork(t *testing.T) {
	t.Parallel()
	src, ids := importSource(t)
	b := editExport(t, exportBytes(t, src, 1, false), func(d map[string]any) {
		works := tablesOf(d)["works"].([]any)
		for _, w := range works {
			w := w.(map[string]any)
			if w["parent_id"] == nil && w["is_custom"] == float64(0) && w["deleted_at"] == nil {
				again := maps.Clone(w)
				again["id"] = float64(9999)
				tablesOf(d)["works"] = append(works, again)
				return
			}
		}
		panic("no provider work")
	})
	dst := dbtest.Migrated(t)
	rep := importBytes(t, dst, newUser(t, dst, "alex@example.com"), b, ids)
	if rep.WorksReused != 1 {
		t.Errorf("reused %d works, want the repeated one", rep.WorksReused)
	}
}

// A shared series whose IDs find two of the server's is the one its
// first ID by key finds, whatever their order.
func TestImportSeriesFirstKey(t *testing.T) {
	t.Parallel()
	d, ids := importSource(t)
	if _, err := d.ExecContext(t.Context(), `INSERT INTO collections (id, user_id, name, kind, external_ids)
		VALUES (80, NULL, 'Harbor Films', 'series', '{"tmdb_collection": 5}')`); err != nil {
		t.Fatal(err)
	}
	b := editExport(t, exportBytes(t, d, 1, false), func(doc map[string]any) {
		rowWithID(doc, "collections", 93)["external_ids"] = map[string]any{"hardcover_series": 77, "tmdb_collection": 5}
	})
	user := newUser(t, d, "copy@example.com")
	importBytes(t, d, user, b, ids)
	var got int64
	if err := d.QueryRowContext(t.Context(), `SELECT collection_id FROM series_follows WHERE user_id = ?`, user).Scan(&got); err != nil || got != 93 {
		t.Errorf("follows %d, want 93 (%v)", got, err)
	}
}

// A JSON row that isn't an object once decoded, or a CSV row the server
// refuses, is named by its table and number.
func TestDataEach(t *testing.T) {
	t.Parallel()
	rows := `[{"id": 1}, {"id": }]`
	d := &Data{json: map[string]jsonTable{"tags": {export: strings.NewReader(rows)}}}
	err := d.each("tags", func(int, map[string]any) error { return nil })
	var ie *Error
	if !errors.As(err, &ie) || ie.Code != CodeNotExport || !strings.HasPrefix(ie.Detail, "tags row 2: ") {
		t.Errorf("%v", err)
	}
	src, _ := importSource(t)
	csv := &Data{Header: Header{Format: Format, Version: Version, SchemaVersion: 1},
		Tables: map[string][]map[string]any{"tags": {{"id": "1", "name": "cozy", "user_id": "1"}, {"id": "2", "colour": "red"}}}}
	_, err = Import(t.Context(), src, newUser(t, src, "copy@example.com"), csv, nil, true)
	if !errors.As(err, &ie) || ie.Table != "tags" || ie.Row != 2 || !strings.HasPrefix(ie.Detail, "tags row 2: ") {
		t.Errorf("%v", err)
	}
}

// ImportLogin's failures to find or add the user stop it.
func TestImportLoginFails(t *testing.T) {
	t.Parallel()
	src, ids := importSource(t)
	data, err := readBytes(exportBytes(t, src, 1, false))
	if err != nil {
		t.Fatal(err)
	}
	d := dbtest.Migrated(t)
	if _, err := d.ExecContext(t.Context(), `CREATE TRIGGER no_users BEFORE INSERT ON users BEGIN SELECT RAISE(ABORT, 'no new users'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportLogin(t.Context(), d, "new@example.com", data, ids, true); err == nil || !strings.Contains(err.Error(), "no new users") {
		t.Errorf("a user that can't be added: %v", err)
	}
	d.Close()
	if _, err := ImportLogin(t.Context(), d, "new@example.com", data, ids, true); err == nil {
		t.Error("a closed database: no error")
	}
}

// A custom work's genres come in as the edit form would save them: its
// known genre IDs, sorted and once each, anything that isn't a list of
// them as none.
func TestImportCustomGenres(t *testing.T) {
	t.Parallel()
	src, ids := importSource(t)
	good := exportBytes(t, src, 1, false)
	for _, c := range []struct {
		name string
		in   any
		want sql.NullString
	}{
		{"known", `["mystery","drama","mystery"]`, sql.NullString{String: `["drama","mystery"]`, Valid: true}},
		{"some unknown", `["a_new_one","drama"]`, sql.NullString{String: `["drama"]`, Valid: true}},
		{"all unknown", `["a_new_one"]`, sql.NullString{}},
		{"numbers", `[1]`, sql.NullString{}},
		{"not a list", `5`, sql.NullString{}},
		{"not text", 5, sql.NullString{}},
		{"not JSON", `drama`, sql.NullString{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			file := editExport(t, good, func(d map[string]any) {
				for _, r := range tablesOf(d)["works"].([]any) {
					if r := r.(map[string]any); r["is_custom"] == float64(1) && r["parent_id"] == nil {
						r["custom_genres"] = c.in
					}
				}
			})
			dst := dbtest.Migrated(t)
			user := newUser(t, dst, "alex@example.com")
			importBytes(t, dst, user, file, ids)
			rows, err := dst.QueryContext(t.Context(), `SELECT custom_genres, genres FROM works WHERE created_by = ? AND parent_id IS NULL`, user)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			n := 0
			for rows.Next() {
				var custom, genres sql.NullString
				if err := rows.Scan(&custom, &genres); err != nil {
					t.Fatal(err)
				}
				if custom != c.want || genres != c.want {
					t.Errorf("custom_genres %v, genres %v, want %v", custom, genres, c.want)
				}
				n++
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if n == 0 {
				t.Fatal("no custom works came in")
			}
		})
	}
}

// A provider work is shared: custom genres on one neither go out nor come in.
func TestCustomGenresOnlyOnCustomWorks(t *testing.T) {
	t.Parallel()
	src, ids := importSource(t)
	if _, err := src.ExecContext(t.Context(), `UPDATE works SET custom_genres = '["drama"]' WHERE is_custom = 0`); err != nil {
		t.Fatal(err)
	}
	provider := 0
	file := editExport(t, exportBytes(t, src, 1, false), func(d map[string]any) {
		for _, r := range tablesOf(d)["works"].([]any) {
			if r := r.(map[string]any); r["is_custom"] == float64(0) {
				provider++
				if r["custom_genres"] != nil {
					t.Errorf("work %v went out with custom genres %v", r["id"], r["custom_genres"])
				}
				r["custom_genres"] = `["war"]`
			}
		}
	})
	if provider == 0 {
		t.Fatal("no provider works went out")
	}
	dst := dbtest.Migrated(t)
	importBytes(t, dst, newUser(t, dst, "alex@example.com"), file, ids)
	var kept int
	if err := dst.QueryRowContext(t.Context(), `SELECT count(*) FROM works WHERE is_custom = 0 AND custom_genres IS NOT NULL`).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != 0 {
		t.Errorf("%d provider works came in with custom genres", kept)
	}
}

// A provider work merged into a later one but not trashed (a hand edit)
// is no live work: it isn't the server's, and isn't taken for it.
func TestImportMergedNotTrashed(t *testing.T) {
	t.Parallel()
	edit := func(d map[string]any) { rowWithID(d, "works", 8)["deleted_at"] = nil }
	t.Run("another server", func(t *testing.T) {
		t.Parallel()
		src, ids := importSource(t)
		dst := dbtest.Migrated(t)
		rep := importBytes(t, dst, newUser(t, dst, "alex@example.com"), editExport(t, exportBytes(t, src, 1, false), edit), ids)
		var live, self int
		dst.QueryRowContext(t.Context(), `SELECT count(*) FILTER (WHERE title = 'Cover Movie' AND merged_into IS NULL),
			count(*) FILTER (WHERE merged_into = id) FROM works`).Scan(&live, &self)
		if rep.WorksReused != 0 || live != 1 || self != 0 {
			t.Errorf("reused %d, Cover Movie live %d, merged into themselves %d", rep.WorksReused, live, self)
		}
	})
	t.Run("the same server", func(t *testing.T) {
		t.Parallel()
		d, ids := importSource(t)
		importBytes(t, d, newUser(t, d, "copy@example.com"), editExport(t, exportBytes(t, d, 1, false), edit), ids)
		var merged sql.NullInt64
		d.QueryRowContext(t.Context(), `SELECT merged_into FROM works WHERE id = 18`).Scan(&merged)
		if merged.Valid {
			t.Errorf("the server's Cover Movie merged into %d", merged.Int64)
		}
	})
}

// A CSV export's rows are read as they're imported: a row the server
// refuses is named by its number, and a header may be as wide as
// maxColumns.
func TestImportCSVRows(t *testing.T) {
	t.Parallel()
	manifest := `{"format": "butaca-export", "version": 1, "schema_version": 1, "tables": [{"name": "tags", "file": "tags.csv"}]}`
	_, ids := importSource(t)
	ie := refusal(t, zipOf(t, manifest, map[string]string{"tags.csv": "id,user_id,name\n1,1,cozy\nx,1,rainy\n"}), ids)
	if ie.Code != CodeInvalid || ie.Table != "tags" || ie.Row != 2 {
		t.Errorf("%+v", ie)
	}
	wide := strings.TrimSuffix(strings.Repeat("c,", maxColumns), ",") + "\n"
	if _, err := readBytes(zipOf(t, manifest, map[string]string{"tags.csv": wide})); err != nil {
		t.Errorf("%d columns: %v", maxColumns, err)
	}
}

// A recommendation's empty text comes in as none, as the app stores it,
// so it names no recommender.
func TestImportEmptyRecommender(t *testing.T) {
	t.Parallel()
	src, ids := importSource(t)
	file := editExport(t, exportBytes(t, src, 1, false), func(d map[string]any) {
		rowWithID(d, "recommendations", 70)["free_text"] = ""
	})
	dst := dbtest.Migrated(t)
	importBytes(t, dst, newUser(t, dst, "alex@example.com"), file, ids)
	var empty, none int
	if err := dst.QueryRowContext(t.Context(), `SELECT count(*) FILTER (WHERE free_text = ''), count(*) FILTER (WHERE free_text IS NULL)
		FROM recommendations`).Scan(&empty, &none); err != nil {
		t.Fatal(err)
	}
	if empty != 0 || none == 0 {
		t.Errorf("%d recommendations with empty text, %d with none", empty, none)
	}
}
