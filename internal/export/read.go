package export

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
)

// MaxSize bounds an export Read takes, and the CSV files of a zip
// unpacked: a large library's JSON is a few MB.
const MaxSize = 64 << 20

// Data is an export read back: its header and each table's rows, a row
// being its columns by name (each). A JSON export's values are
// json.RawMessage; a CSV export's are strings, or nil for an empty field.
// Import reads them by the target column's type.
type Data struct {
	Header Header
	Tables map[string][]map[string]any // rows given as maps (tests)
	// json and csv are a JSON export's tables (each a JSON array) and a
	// CSV export's files, read a row at a time as they're imported: rows
	// as maps take many times the file's size, and more again for a file
	// made to.
	json map[string]json.RawMessage
	csv  map[string][]byte
}

// tableNames are the tables the export has.
func (d *Data) tableNames() []string {
	names := make([]string, 0, len(d.Tables)+len(d.json)+len(d.csv))
	for name := range d.Tables {
		names = append(names, name)
	}
	for name := range d.json {
		names = append(names, name)
	}
	for name := range d.csv {
		names = append(names, name)
	}
	return names
}

// each calls f with each of table t's rows, numbered from 1.
func (d *Data) each(t string, f func(n int, r map[string]any) error) error {
	if b, ok := d.json[t]; ok {
		if err := jsonRows(t, b, func(n int, row json.RawMessage) error {
			var cols map[string]json.RawMessage
			if err := json.Unmarshal(row, &cols); err != nil {
				return fileError(CodeNotExport, "%s row %d: %v", t, n, err)
			}
			r := make(map[string]any, len(cols))
			for k, v := range cols {
				r[k] = v
			}
			return f(n, r)
		}); err != nil {
			return err
		}
	}
	if b, ok := d.csv[t]; ok {
		if err := csvRows(t, b, f); err != nil {
			return err
		}
	}
	for i, r := range d.Tables[t] {
		if err := f(i+1, r); err != nil {
			return err
		}
	}
	return nil
}

// jsonRows calls f with each element of the JSON array b, numbered from
// 1, refusing one that isn't an object.
func jsonRows(t string, b json.RawMessage, f func(n int, row json.RawMessage) error) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	switch tok, err := dec.Token(); {
	case err == nil && tok == nil:
		return nil // null: no rows
	case err != nil || tok != json.Delim('['):
		return fileError(CodeNotExport, "%s is not a list of rows", t)
	}
	for n := 1; dec.More(); n++ {
		var row json.RawMessage
		if err := dec.Decode(&row); err != nil {
			return fileError(CodeNotExport, "%s row %d: %v", t, n, err)
		}
		if len(row) == 0 || row[0] != '{' {
			return fileError(CodeNotExport, "%s row %d is not an object", t, n)
		}
		if err := f(n, row); err != nil {
			return err
		}
	}
	return nil
}

// maxColumns bounds a CSV file's header: the widest table has a few
// dozen columns, and every field of every row becomes a value.
const maxColumns = 256

// csvRows calls f with each row of the CSV file b, numbered from 1, its
// fields by the header's names (nil for an empty one).
func csvRows(t string, b []byte, f func(n int, r map[string]any) error) error {
	cr := csv.NewReader(bytes.NewReader(b))
	head, err := cr.Read()
	if err != nil {
		return fileError(CodeNotExport, "%s: no header row: %v", t, err)
	}
	if len(head) > maxColumns {
		return fileError(CodeNotExport, "%s: %d columns", t, len(head))
	}
	for n := 1; ; n++ {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fileError(CodeNotExport, "%s: %v", t, err)
		}
		row := make(map[string]any, len(head))
		for i, col := range head {
			if rec[i] == "" {
				row[col] = nil
			} else {
				row[col] = rec[i]
			}
		}
		if err := f(n, row); err != nil {
			return err
		}
	}
}

// Read parses an export, JSON or a CSV zip (told apart by their first
// bytes). It checks the shape only: Import checks the header against the
// server and the values against the schema.
func Read(b []byte) (*Data, error) {
	if len(b) > MaxSize {
		return nil, fileError(CodeTooLarge, "over %d MB", MaxSize>>20)
	}
	if bytes.HasPrefix(b, []byte("PK\x03\x04")) {
		return readZip(b)
	}
	return readJSON(b)
}

func readJSON(b []byte) (*Data, error) {
	var doc struct {
		Header
		Tables map[string]json.RawMessage `json:"tables"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&doc); err != nil {
		return nil, fileError(CodeNotExport, "not JSON: %v", err)
	}
	if dec.More() {
		return nil, fileError(CodeNotExport, "data after the document")
	}
	if err := doc.Header.check(); err != nil {
		return nil, err
	}
	if doc.Tables == nil {
		return nil, fileError(CodeNotExport, "no tables")
	}
	for name, rows := range doc.Tables {
		if err := jsonRows(name, rows, func(int, json.RawMessage) error { return nil }); err != nil {
			return nil, err
		}
	}
	return &Data{Header: doc.Header, json: doc.Tables}, nil
}

func readZip(b []byte) (*Data, error) {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, fileError(CodeNotExport, "not a zip: %v", err)
	}
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	budget := int64(MaxSize) // what the zip may unpack to, in all
	open := func(name string) ([]byte, error) {
		f, ok := files[name]
		if !ok {
			return nil, fileError(CodeNotExport, "no %s in the zip", name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fileError(CodeNotExport, "%s: %v", name, err)
		}
		defer rc.Close()
		data, err := io.ReadAll(io.LimitReader(rc, budget+1))
		if err != nil {
			return nil, fileError(CodeNotExport, "%s: %v", name, err)
		}
		if budget -= int64(len(data)); budget < 0 {
			return nil, fileError(CodeTooLarge, "unpacks to over %d MB", MaxSize>>20)
		}
		return data, nil
	}
	raw, err := open("manifest.json")
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fileError(CodeNotExport, "manifest.json: %v", err)
	}
	if err := m.Header.check(); err != nil {
		return nil, err
	}
	d := &Data{Header: m.Header, csv: map[string][]byte{}}
	for _, mt := range m.Tables {
		if _, dup := d.csv[mt.Name]; dup || mt.Name == "" {
			return nil, fileError(CodeNotExport, "manifest.json: table %q twice or unnamed", mt.Name)
		}
		if mt.File != path.Base(mt.File) {
			return nil, fileError(CodeNotExport, "manifest.json: file %q", mt.File)
		}
		raw, err := open(mt.File)
		if err != nil {
			return nil, err
		}
		if err := csvRows(mt.Name, raw, func(int, map[string]any) error { return nil }); err != nil {
			return nil, err
		}
		d.csv[mt.Name] = raw
	}
	return d, nil
}

func (h Header) check() error {
	if h.Format != Format {
		return fileError(CodeNotExport, "format %q", h.Format)
	}
	if h.Version != Version {
		return fileError(CodeVersion, "version %d", h.Version)
	}
	return nil
}

// Error is an export Read or Import refuses. Code says why, for the user;
// Detail is the specifics, in English. A row the schema refused
// (CodeInvalid) is also named by its Table and Row, numbered from 1 (0:
// the table as a whole).
type Error struct {
	Code   string
	Detail string
	Table  string
	Row    int
}

// The codes of Error. CodeInvalid is a row the schema refused: Detail
// names the table and row.
const (
	CodeNotExport = "not_export" // not a Butaca export, or a broken one
	CodeTooLarge  = "too_large"
	CodeVersion   = "version" // a format version this Butaca can't read
	CodeNewer     = "newer"   // made by a newer schema than this server's
	CodeNotEmpty  = "not_empty"
	CodeInvalid   = "invalid"
)

func (e *Error) Error() string {
	if e.Detail == "" {
		return "import: " + e.Code
	}
	return "import: " + e.Code + ": " + e.Detail
}

func fileError(code, format string, args ...any) *Error {
	return &Error{Code: code, Detail: fmt.Sprintf(format, args...)}
}
