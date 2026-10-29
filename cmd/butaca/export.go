package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/export"
)

const exportUsage = `usage: butaca export -login LOGIN [-format json|csv] [-o FILE] [-db FILE]

Writes everything LOGIN's library holds (entries, passes, activity,
recommendations, people, tags, plays, collections, saved views, year
rankings, Steam games, import matches; trashed rows too) and the catalog
works they reference: one JSON document, or with
-format csv a zip of one CSV file per table. Reads through a read-only
connection, so it is safe while the app runs. docs/schema.md describes the
format. Without -o it writes to stdout.
`

func exportCmd(ctx context.Context, cfg config, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(fs.Output(), exportUsage) }
	login := fs.String("login", "", "whose data")
	format := fs.String("format", "json", "json or csv")
	out := fs.String("o", "", "output file (default stdout)")
	path := fs.String("db", cfg.dbPath(), "database file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	write := map[string]func(context.Context, *sql.DB, int64, time.Time, io.Writer) error{
		"json": export.JSON, "csv": export.CSV,
	}[*format]
	if fs.NArg() != 0 || *login == "" || write == nil {
		fs.Usage()
		return flag.ErrHelp
	}

	d, err := db.OpenReadOnly(ctx, *path)
	if err != nil {
		return err
	}
	defer d.Close()
	id, err := export.UserID(ctx, d, *login)
	if err != nil {
		return err
	}
	now := time.Now()
	if *out == "" {
		return write(ctx, d, id, now, stdout)
	}
	// Into a temp file renamed at the end, so FILE is never half written.
	f, err := os.CreateTemp(filepath.Dir(*out), ".butaca-export-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := write(ctx, d, id, now, f); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), *out); err != nil {
		return err
	}
	fmt.Fprintln(stdout, *out)
	return nil
}
