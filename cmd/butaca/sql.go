package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mechie/butaca/internal/db"
)

const sqlUsage = `usage: butaca sql [-json] [-db FILE] QUERY

Runs one read-only statement against the live database (or FILE, e.g. a
snapshot) and prints the rows as a table, or as a JSON array of objects.
The connection cannot write, attach other files or change settings.
`

func sqlCmd(ctx context.Context, cfg config, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("sql", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(fs.Output(), sqlUsage) }
	asJSON := fs.Bool("json", false, "print JSON")
	path := fs.String("db", cfg.dbPath(), "database file")
	timeout := fs.Duration("timeout", 30*time.Second, "give up after this long")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return flag.ErrHelp
	}

	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	d, err := db.OpenReadOnly(ctx, *path)
	if err != nil {
		return err
	}
	defer d.Close()
	res, err := db.Query(ctx, d, fs.Arg(0))
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(stdout, res)
	}
	return writeTable(stdout, res)
}

func writeTable(w io.Writer, res *db.Result) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(res.Columns, "\t"))
	for _, row := range res.Rows {
		cells := make([]string, len(row))
		for i, v := range row {
			cells[i] = tableCell(v)
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "(%d rows)\n", len(res.Rows))
	return err
}

// tableCell renders a value on one line, so the table stays aligned.
func tableCell(v any) string {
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
		return strings.NewReplacer("\\", `\\`, "\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(v)
	}
	return fmt.Sprint(v)
}

// writeJSON prints rows as objects with keys in column order. Blobs are
// base64, as encoding/json does for []byte.
func writeJSON(w io.Writer, res *db.Result) error {
	var buf bytes.Buffer
	buf.WriteString("[")
	for r, row := range res.Rows {
		if r > 0 {
			buf.WriteString(",")
		}
		buf.WriteString("\n  {")
		for i, v := range row {
			if i > 0 {
				buf.WriteString(", ")
			}
			k, _ := json.Marshal(res.Columns[i])
			val, err := json.Marshal(v)
			if err != nil {
				return err
			}
			buf.Write(k)
			buf.WriteString(": ")
			buf.Write(val)
		}
		buf.WriteString("}")
	}
	if len(res.Rows) > 0 {
		buf.WriteString("\n")
	}
	buf.WriteString("]\n")
	_, err := w.Write(buf.Bytes())
	return err
}
