package export

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
)

// Any edit to an export's rows, JSON or CSV, imported into a new server
// or into another user's on the server it came from, for a user who has
// a login or one the import adds: Import refuses it with an *Error and
// writes nothing, or imports it, the same as a dry run said, changing no
// row it didn't add but the user's settings, and the library it made
// exports and imports again to the same library.
func FuzzImport(f *testing.F) {
	f.Add(byte(1), []byte{3, 1, 2, 4}, `"2026-13-40"`)
	f.Add(byte(2), []byte{0, 0, 0}, `11`)
	f.Add(byte(4), []byte{0, 0, 0}, `11`)
	src, ids := importSource(f)
	csvFiles, jsonExport := unzip(f, exportBytes(f, src, 1, true)), exportBytes(f, src, 1, false)
	f.Fuzz(func(t *testing.T, mode byte, edits []byte, value string) {
		csv, sameServer, byLogin := mode&1 != 0, mode&2 != 0, mode&4 != 0
		var b []byte
		if csv {
			b = editCSV(t, csvFiles, edits, value)
		} else {
			b = editExport(t, jsonExport, func(doc map[string]any) { fuzzEdit(doc, edits, value) })
		}
		data, err := readBytes(b)
		if err != nil {
			var ie *Error
			if !errors.As(err, &ie) {
				t.Fatalf("Read: %v", err)
			}
			return
		}
		var dst *sql.DB
		if sameServer {
			dst, _ = importSource(t)
		} else {
			dst = dbtest.Migrated(t)
		}
		const login = "new@example.com"
		var user int64
		if !byLogin {
			user = newUser(t, dst, login)
		}
		before := dumpRows(t, dst)
		run := func(dry bool) (Report, error) {
			if byLogin {
				return ImportLogin(t.Context(), dst, login, data, ids, dry)
			}
			return Import(t.Context(), dst, user, data, ids, dry)
		}
		dry, dryErr := run(true)
		if after := dumpRows(t, dst); !reflect.DeepEqual(before, after) {
			t.Fatal("a dry run wrote rows")
		}
		rep, err := run(false)
		if dry.NewUser != rep.NewUser || (err == nil) != (dryErr == nil) || err == nil && !reflect.DeepEqual(dry, rep) {
			t.Fatalf("dry run %+v, %v; import %+v, %v", dry, dryErr, rep, err)
		}
		if err != nil {
			var ie *Error
			if !errors.As(err, &ie) {
				t.Fatalf("refused with %T: %v", err, err)
			}
			if after := dumpRows(t, dst); !reflect.DeepEqual(before, after) {
				t.Fatalf("a refused import (%v) wrote rows", err)
			}
			return
		}
		if byLogin {
			if user, err = UserID(t.Context(), dst, login); err != nil {
				t.Fatal(err)
			}
		}
		// Every row there before is still there, as it was, but for the
		// user's own (settings filled).
		after := dumpRows(t, dst)
		for table, rows := range before {
			for _, r := range rows {
				if !slices.Contains(after[table], r) && !(table == "users" && strings.HasPrefix(r, fmt.Sprint(user, "|"))) {
					t.Fatalf("%s row %s changed", table, r)
				}
			}
		}
		again := dbtest.Migrated(t)
		other := newUser(t, again, "alex@example.com")
		made := exportBytes(t, dst, user, false)
		data2, err := readBytes(made)
		if err != nil {
			t.Fatal(err)
		}
		// Their counts can differ: a shared series the export holds that
		// the user no longer follows or has works in isn't exported again.
		if _, err := Import(t.Context(), again, other, data2, ids, false); err != nil {
			t.Fatalf("the imported library doesn't import: %v", err)
		}
		sameLibrary(t, fingerprints(t, dst, made), fingerprints(t, again, exportBytes(t, again, other, false)))
	})
}

// dumpRows is every row of every table, each its columns joined by "|",
// sorted, by table.
func dumpRows(t *testing.T, d *sql.DB) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, tb := range schemaTables(t, d) {
		rows, err := d.QueryContext(t.Context(), `SELECT * FROM "`+tb+`"`) // #nosec G202 -- the schema's own table names
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			parts := make([]string, len(vals))
			for i, v := range vals {
				if b, ok := v.([]byte); ok {
					v = string(b)
				}
				parts[i] = fmt.Sprint(v)
			}
			out[tb] = append(out[tb], strings.Join(parts, "|"))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		slices.Sort(out[tb])
	}
	return out
}

func unzip(t testing.TB, b []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name], err = io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// editCSV edits a CSV export's files as fuzzEdit edits a JSON one,
// value set as the field's text, and zips them again.
func editCSV(t *testing.T, export map[string][]byte, edits []byte, value string) []byte {
	t.Helper()
	files := map[string][][]string{}
	var names []string
	for name, b := range export {
		if name == "manifest.json" {
			continue
		}
		recs, err := csv.NewReader(bytes.NewReader(b)).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		files[name] = recs
		names = append(names, name)
	}
	slices.Sort(names)
	for len(edits) >= 3 {
		name := names[int(edits[0])%len(names)]
		op, at := edits[1]%4, int(edits[2])
		edits = edits[3:]
		recs := files[name]
		if len(recs) < 2 {
			continue
		}
		i := 1 + at%(len(recs)-1)
		switch col := at / (len(recs) - 1) % len(recs[0]); op {
		case 0:
			recs[i][col] = value
		case 1:
			recs[i][col] = ""
		case 2:
			recs = slices.Delete(recs, i, i+1)
		case 3:
			recs = append(recs, slices.Clone(recs[i]))
		}
		files[name] = recs
	}
	out := map[string]string{}
	for name, recs := range files {
		var buf bytes.Buffer
		w := csv.NewWriter(&buf)
		if err := w.WriteAll(recs); err != nil {
			t.Fatal(err)
		}
		out[name] = buf.String()
	}
	return zipOf(t, string(export["manifest.json"]), out)
}

// fuzzEdit edits doc's rows, each pair of bytes in edits naming a table
// and what to do: set a column (to value, as JSON when it is JSON), drop
// a column, drop a row or repeat one.
func fuzzEdit(doc map[string]any, edits []byte, value string) {
	tables := tablesOf(doc)
	names := slices.Sorted(maps.Keys(tables))
	var v any = value
	if json.Valid([]byte(value)) {
		json.Unmarshal([]byte(value), &v)
	}
	for len(edits) >= 3 {
		name := names[int(edits[0])%len(names)]
		op, at := edits[1]%4, int(edits[2])
		edits = edits[3:]
		rows, _ := tables[name].([]any)
		if len(rows) == 0 {
			continue
		}
		row := rows[at%len(rows)].(map[string]any)
		cols := slices.Sorted(maps.Keys(row))
		if len(cols) == 0 && op < 2 {
			continue
		}
		col := func() string { return cols[at/len(rows)%len(cols)] }
		switch op {
		case 0:
			row[col()] = v
		case 1:
			delete(row, col())
		case 2:
			rows = slices.Delete(rows, at%len(rows), at%len(rows)+1)
		case 3:
			rows = append(rows, maps.Clone(row))
		}
		tables[name] = rows
	}
}
