package export

import (
	"archive/zip"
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
	// json and csv are where a JSON export's tables and a CSV export's
	// files are, read from the export a row at a time as they're
	// imported: held in memory, a large one takes many times its size.
	json map[string]jsonTable
	csv  map[string]*zip.File
}

// jsonTable is where a table's JSON array starts in an export; one
// without an export is a null, which has no rows.
type jsonTable struct {
	export io.ReaderAt
	off    int64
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
	if jt := d.json[t]; jt.export != nil {
		dec := json.NewDecoder(io.NewSectionReader(jt.export, jt.off, MaxSize))
		if _, err := openRows(t, dec); err != nil {
			return err
		}
		if err := jsonRows(t, dec, func(n int, row json.RawMessage) error {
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
	if zf, ok := d.csv[t]; ok {
		rc, err := zf.Open()
		if err != nil {
			return fileError(CodeNotExport, "%s: %v", zf.Name, err)
		}
		defer rc.Close()
		if err := csvRows(t, rc, f); err != nil {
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

// openRows reads the start of table t's JSON array; false for a null.
func openRows(t string, dec *json.Decoder) (bool, error) {
	switch tok, err := dec.Token(); {
	case err == nil && tok == nil:
		return false, nil
	case err != nil || tok != json.Delim('['):
		return false, fileError(CodeNotExport, "%s is not a list of rows", t)
	}
	return true, nil
}

// jsonRows calls f with each element of the JSON array openRows opened,
// numbered from 1, refusing one that isn't an object, and reads the
// array's end. A row is only f's until it returns.
func jsonRows(t string, dec *json.Decoder, f func(n int, row json.RawMessage) error) error {
	var row json.RawMessage
	for n := 1; dec.More(); n++ {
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
	if _, err := dec.Token(); err != nil {
		return fileError(CodeNotExport, "%s: %v", t, err)
	}
	return nil
}

// maxColumns bounds a CSV file's header: the widest table has a few
// dozen columns, and every field of every row becomes a value.
const maxColumns = 256

// csvRows calls f with each row of the CSV file r, numbered from 1, its
// fields by the header's names (nil for an empty one).
func csvRows(t string, r io.Reader, f func(n int, r map[string]any) error) error {
	cr := csv.NewReader(r)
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

// Read parses the export of size bytes in r, JSON or a CSV zip (told
// apart by their first bytes). It checks the shape only: Import checks
// the header against the server and the values against the schema, and
// reads the rows again, so r must stay open until it's done.
func Read(r io.ReaderAt, size int64) (*Data, error) {
	if size > MaxSize {
		return nil, fileError(CodeTooLarge, "over %d MB", MaxSize>>20)
	}
	var magic [4]byte
	if _, err := r.ReadAt(magic[:], 0); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if string(magic[:]) == "PK\x03\x04" {
		return readZip(r, size)
	}
	return readJSON(r, size)
}

func readJSON(r io.ReaderAt, size int64) (*Data, error) {
	d := &Data{}
	header := map[string]any{
		"format": &d.Header.Format, "version": &d.Header.Version,
		"schema_version": &d.Header.SchemaVersion, "exported_at": &d.Header.ExportedAt,
		"user_id": &d.Header.UserID,
	}
	dec := json.NewDecoder(io.NewSectionReader(r, 0, size))
	dec.UseNumber() // a skipped number may be too large for a float64
	err := members(dec, func(key string) error {
		if v, ok := header[key]; ok {
			return dec.Decode(v)
		}
		if key == "tables" {
			d.json = map[string]jsonTable{}
			return members(dec, func(t string) error {
				some, err := openRows(t, dec)
				if err != nil || !some {
					d.json[t] = jsonTable{}
					return err
				}
				d.json[t] = jsonTable{export: r, off: dec.InputOffset() - 1}
				return jsonRows(t, dec, func(int, json.RawMessage) error { return nil })
			})
		}
		return skipValue(dec)
	})
	var refused *Error
	if errors.As(err, &refused) {
		return nil, err
	}
	if err != nil {
		return nil, fileError(CodeNotExport, "not JSON: %v", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fileError(CodeNotExport, "data after the document")
	}
	if err := d.Header.check(); err != nil {
		return nil, err
	}
	if d.json == nil {
		return nil, fileError(CodeNotExport, "no tables")
	}
	return d, nil
}

// members calls f with each key of the JSON object dec is at, for f to
// read its value.
func members(dec *json.Decoder, f func(key string) error) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok != json.Delim('{') {
		return fmt.Errorf("%v where an object goes", tok)
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if err := f(tok.(string)); err != nil { // a key is always text
			return err
		}
	}
	_, err = dec.Token()
	return err
}

// skipValue reads past the JSON value dec is at, holding none of it: in
// a file that isn't an export, it can be most of the file.
func skipValue(dec *json.Decoder) error {
	for depth := 0; ; {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
		if depth == 0 {
			return nil
		}
	}
}

func readZip(r io.ReaderAt, size int64) (*Data, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, fileError(CodeNotExport, "not a zip: %v", err)
	}
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	budget := int64(MaxSize) // what the zip may unpack to, in all
	read := func(name string, f func(io.Reader) error) error {
		zf, ok := files[name]
		if !ok {
			return fileError(CodeNotExport, "no %s in the zip", name)
		}
		rc, err := zf.Open()
		if err != nil {
			return fileError(CodeNotExport, "%s: %v", name, err)
		}
		defer rc.Close()
		left := &io.LimitedReader{R: rc, N: budget + 1}
		err = f(left)
		if budget = left.N - 1; budget < 0 {
			return fileError(CodeTooLarge, "unpacks to over %d MB", MaxSize>>20)
		}
		return err
	}
	var m Manifest
	err = read("manifest.json", func(r io.Reader) error {
		raw, err := io.ReadAll(r)
		if err == nil {
			err = json.Unmarshal(raw, &m)
		}
		if err != nil {
			return fileError(CodeNotExport, "manifest.json: %v", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := m.Header.check(); err != nil {
		return nil, err
	}
	d := &Data{Header: m.Header, csv: map[string]*zip.File{}}
	for _, mt := range m.Tables {
		if _, dup := d.csv[mt.Name]; dup || mt.Name == "" {
			return nil, fileError(CodeNotExport, "manifest.json: table %q twice or unnamed", mt.Name)
		}
		if mt.File != path.Base(mt.File) {
			return nil, fileError(CodeNotExport, "manifest.json: file %q", mt.File)
		}
		if err := read(mt.File, func(r io.Reader) error {
			return csvRows(mt.Name, r, func(int, map[string]any) error { return nil })
		}); err != nil {
			return nil, err
		}
		d.csv[mt.Name] = files[mt.File]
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
