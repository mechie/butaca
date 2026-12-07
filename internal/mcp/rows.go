package mcp

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mechie/butaca/internal/db"
)

// eachRow runs a query and calls fn with each row's values as text, ""
// for NULL.
func eachRow(ctx context.Context, d *sql.DB, q string, args []any, fn func(cols, row []string) error) error {
	rs, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rs.Close()
	cols, err := rs.Columns()
	if err != nil {
		return err
	}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	row := make([]string, len(cols))
	for rs.Next() {
		if err := rs.Scan(ptrs...); err != nil {
			return err
		}
		for i, v := range vals {
			switch v := v.(type) {
			case nil:
				row[i] = ""
			case []byte:
				row[i] = string(v)
			case string:
				row[i] = v
			default:
				row[i] = db.CellText(v)
			}
		}
		if err := fn(cols, row); err != nil {
			return err
		}
	}
	return rs.Err()
}

// scan runs a query and reads each row into a T, a struct of string
// fields named after the columns (EntryID for entry_id). A column
// without a field, or a field without a column, is an error, so a
// changed SELECT can't mislabel what a tool shows.
func scan[T any](ctx context.Context, d *sql.DB, q string, args ...any) ([]T, error) {
	typ := reflect.TypeFor[T]()
	var out []T
	var fields []int
	err := eachRow(ctx, d, q, args, func(cols, row []string) error {
		if fields == nil {
			if len(cols) != typ.NumField() {
				return fmt.Errorf("%s has %d fields for %d columns", typ, typ.NumField(), len(cols))
			}
			for _, c := range cols {
				f, ok := typ.FieldByNameFunc(func(name string) bool {
					return strings.EqualFold(name, strings.ReplaceAll(c, "_", ""))
				})
				if !ok || slices.Contains(fields, f.Index[0]) {
					return fmt.Errorf("%s has no field for column %s", typ, c)
				}
				fields = append(fields, f.Index[0])
			}
		}
		var r T
		v := reflect.ValueOf(&r).Elem()
		for i, s := range row {
			v.Field(fields[i]).SetString(s)
		}
		out = append(out, r)
		return nil
	})
	return out, err
}

// column runs a one-column query and returns its values.
func column(ctx context.Context, d *sql.DB, q string, args ...any) ([]string, error) {
	var out []string
	err := eachRow(ctx, d, q, args, func(_, row []string) error {
		out = append(out, row[0])
		return nil
	})
	return out, err
}

// table writes rows as tab-separated lines under a header, with newlines
// and tabs in values escaped so each row stays on one line.
func table(b *strings.Builder, header []string, rows [][]string) {
	b.WriteString(strings.Join(header, "\t"))
	b.WriteByte('\n')
	for _, r := range rows {
		for i, v := range r {
			if i > 0 {
				b.WriteByte('\t')
			}
			b.WriteString(db.CellText(v))
		}
		b.WriteByte('\n')
	}
}

// cut shortens s to at most n runes, saying how much was left out.
func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + fmt.Sprintf("…[+%d chars]", len(r)-n)
}

func span(first, last string) string {
	if first == "" || first == last {
		return first
	}
	return first + "-" + last
}

func status(s, ongoing string) string {
	if s == "" {
		s = "none"
	}
	if ongoing == "1" {
		s += " (ongoing)"
	}
	return s
}

// footer says how many rows were shown out of how many.
func footer(b *strings.Builder, shown int, total, noun string) {
	if strconv.Itoa(shown) == total {
		fmt.Fprintf(b, "%s %s.\n", total, noun)
		return
	}
	fmt.Fprintf(b, "First %d of %s %s; narrow the filters or raise limit.\n", shown, total, noun)
}
