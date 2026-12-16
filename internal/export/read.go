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
	Tables map[string][]map[string]any // a CSV export's rows
	// raw are a JSON export's rows, each a JSON object, decoded one at a
	// time as they're imported: rows as maps take about ten times the
	// file's size.
	raw map[string][]json.RawMessage
}

// tableNames are the tables the export has.
func (d *Data) tableNames() []string {
	names := make([]string, 0, len(d.Tables)+len(d.raw))
	for name := range d.Tables {
		names = append(names, name)
	}
	for name := range d.raw {
		names = append(names, name)
	}
	return names
}

// each calls f with each of table t's rows, numbered from 1.
func (d *Data) each(t string, f func(n int, r map[string]any) error) error {
	for i, b := range d.raw[t] {
		var cols map[string]json.RawMessage
		if err := json.Unmarshal(b, &cols); err != nil {
			return fileError(CodeNotExport, "%s row %d: %v", t, i+1, err)
		}
		r := make(map[string]any, len(cols))
		for k, v := range cols {
			r[k] = v
		}
		if err := f(i+1, r); err != nil {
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
		Tables map[string][]json.RawMessage `json:"tables"`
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
		for i, r := range rows {
			if r = bytes.TrimSpace(r); len(r) == 0 || r[0] != '{' {
				return nil, fileError(CodeNotExport, "%s row %d is not an object", name, i+1)
			}
		}
	}
	return &Data{Header: doc.Header, raw: doc.Tables}, nil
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
	d := &Data{Header: m.Header, Tables: map[string][]map[string]any{}}
	for _, mt := range m.Tables {
		if _, dup := d.Tables[mt.Name]; dup || mt.Name == "" {
			return nil, fileError(CodeNotExport, "manifest.json: table %q twice or unnamed", mt.Name)
		}
		if mt.File != path.Base(mt.File) {
			return nil, fileError(CodeNotExport, "manifest.json: file %q", mt.File)
		}
		raw, err := open(mt.File)
		if err != nil {
			return nil, err
		}
		cr := csv.NewReader(bytes.NewReader(raw))
		cr.ReuseRecord = false
		head, err := cr.Read()
		if err != nil {
			return nil, fileError(CodeNotExport, "%s: no header row: %v", mt.File, err)
		}
		rows := []map[string]any{}
		for {
			rec, err := cr.Read()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, fileError(CodeNotExport, "%s: %v", mt.File, err)
			}
			row := make(map[string]any, len(head))
			for i, col := range head {
				if rec[i] == "" {
					row[col] = nil
				} else {
					row[col] = rec[i]
				}
			}
			rows = append(rows, row)
		}
		d.Tables[mt.Name] = rows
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
