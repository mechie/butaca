package db

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
)

// ErrNotReadOnly is returned by Query for a statement that could change
// something, even on a read-only connection (e.g. VACUUM INTO, which
// writes a new file).
var ErrNotReadOnly = errors.New("only read-only statements are allowed")

// ErrMultipleStatements is returned by Query when given more than one
// statement.
var ErrMultipleStatements = errors.New("only one statement is allowed")

// Result is the outcome of Query. Values are int64, float64, string,
// []byte or nil.
type Result struct {
	Columns []string
	Rows    [][]any
	More    bool // QueryLimit stopped with rows left
}

// Header is the column names as CellText renders cells, between tabs: a
// column without an alias is named by its expression, line breaks and all.
func (r *Result) Header() string {
	names := make([]string, len(r.Columns))
	for i, c := range r.Columns {
		names[i] = CellText(c)
	}
	return strings.Join(names, "\t")
}

// Query runs one read-only statement on a connection from db, which should
// come from OpenReadOnly. Statements SQLite doesn't consider read-only are
// refused before they run.
func Query(ctx context.Context, db *sql.DB, query string) (*Result, error) {
	return QueryLimit(ctx, db, query, 0)
}

// QueryLimit is Query, stopping after maxRows rows (0: no limit).
func QueryLimit(ctx context.Context, db *sql.DB, query string, maxRows int) (*Result, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	var res *Result
	err = conn.Raw(func(dc any) (err error) {
		c := dc.(driver.Conn).Raw()
		// BEGIN and SAVEPOINT count as read-only, but would leave the
		// connection in a transaction: its next queries would read what was
		// there then, and the -wal couldn't shrink meanwhile.
		defer func() {
			if !c.GetAutocommit() {
				res, err = nil, errors.Join(ErrNotReadOnly, c.Exec(`ROLLBACK`))
			}
		}()
		old := c.SetInterrupt(ctx)
		defer c.SetInterrupt(old)

		stmt, tail, err := c.Prepare(query)
		if err != nil {
			return err
		}
		if stmt == nil {
			return errors.New("empty query")
		}
		defer stmt.Close()
		if strings.TrimSpace(tail) != "" && !onlyComments(c, tail) {
			return ErrMultipleStatements
		}
		if !stmt.ReadOnly() {
			return ErrNotReadOnly
		}

		res = &Result{}
		for i := range stmt.ColumnCount() {
			res.Columns = append(res.Columns, stmt.ColumnName(i))
		}
		for stmt.Step() {
			if maxRows > 0 && len(res.Rows) == maxRows {
				res.More = true
				break
			}
			row := make([]any, len(res.Columns))
			for i := range row {
				switch stmt.ColumnType(i) {
				case sqlite3.INTEGER:
					row[i] = stmt.ColumnInt64(i)
				case sqlite3.FLOAT:
					row[i] = stmt.ColumnFloat(i)
				case sqlite3.TEXT:
					row[i] = stmt.ColumnText(i)
				case sqlite3.BLOB:
					row[i] = stmt.ColumnBlob(i, []byte{}) // an empty blob isn't NULL
				}
			}
			res.Rows = append(res.Rows, row)
		}
		return stmt.Err()
	})
	return res, err
}

// onlyComments reports whether sql contains no statement.
func onlyComments(c *sqlite3.Conn, sql string) bool {
	stmt, _, err := c.Prepare(sql)
	if stmt != nil {
		stmt.Close()
	}
	return err == nil && stmt == nil
}

// CellText renders a Result value on one line: NULL, numbers, x'hex' for
// blobs, and text with backslashes, line breaks and tabs escaped.
func CellText(v any) string {
	switch v := v.(type) {
	case nil:
		return "NULL"
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	case []byte:
		return "x'" + hex.EncodeToString(v) + "'"
	case string:
		return cellEscaper.Replace(v)
	}
	return fmt.Sprint(v)
}

var cellEscaper = strings.NewReplacer("\\", `\\`, "\n", `\n`, "\r", `\r`, "\t", `\t`, "\v", `\v`, "\f", `\f`)
