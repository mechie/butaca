package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/antennapod"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/export"
	"github.com/mechie/butaca/internal/store"
)

const antennapodUsage = `usage: butaca import antennapod -plan BACKUP
       butaca import antennapod -login LOGIN [-dry-run] BACKUP
       butaca import antennapod -rollback -login LOGIN

Imports podcast history from an AntennaPod database export (in the app:
Settings, Import/Export, Database export). The file is only read.

Each podcast with an episode listened to (a minute of it, or half) gets
one pass and an activity row for each year it was listened in, in LOGIN's
library: done when every episode is played and no new episode came out
in the 90 days before the backup's newest timestamp; in progress
(ongoing) when still subscribed and listened to in the half year before
it; paused otherwise. Dates are local to TZ. Podcasts never listened to
are skipped and listed.

A podcast already in the library (by an earlier import's rows, feed URL
or title) is reused, and an entry with passes of its own only gets the
years. Rows carry where they came from, so importing a newer backup adds
new podcasts and years without duplicating anything. It never changes a
value already stored (a podcast finished since the last import stays as
it was: mark it done by hand); it only fills empty dates. One
transaction, after a snapshot; -dry-run reports without writing.

-plan: prints what the import would make of the backup as JSON, without
opening the database.

-rollback: trashes what AntennaPod imports added, after a snapshot.

Its custom works are matched to providers from /review (Match imported
titles): podcasts are searched by title, and a result with the same feed
URL is a sure match. The URL itself is never sent.
`

func importCmd(ctx context.Context, cfg config, args []string, stdout, stderr io.Writer) error {
	switch {
	case len(args) > 0 && args[0] == "antennapod":
		return antennapodCmd(ctx, cfg, args[1:], stdout, stderr)
	case len(args) > 0 && args[0] == "export":
		return importExportCmd(ctx, cfg, args[1:], stdout, stderr)
	}
	fmt.Fprint(stderr, antennapodUsage, "\n", importExportUsage)
	return flag.ErrHelp
}

func antennapodCmd(ctx context.Context, cfg config, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("import antennapod", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(fs.Output(), antennapodUsage) }
	plan := fs.Bool("plan", false, "print what the import would make of the backup")
	rollback := fs.Bool("rollback", false, "trash what AntennaPod imports added")
	dry := fs.Bool("dry-run", false, "report without writing")
	login := fs.String("login", "", "whose library")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if (*plan && *rollback) || *plan == (*login != "") || (*dry && (*plan || *rollback)) ||
		*rollback == (fs.NArg() == 1) || fs.NArg() > 1 {
		fs.Usage()
		return flag.ErrHelp
	}
	if *rollback {
		return antennapodRollback(ctx, cfg, *login, stdout)
	}
	feeds, err := antennapod.Read(ctx, fs.Arg(0))
	if err != nil {
		return err
	}
	p := antennapod.Assemble(feeds, time.Local)
	if *plan {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(p); err != nil {
			return err
		}
		fmt.Fprintf(stderr, "%d podcasts listened to, %d never listened to, %d local folders skipped (as of %s)\n",
			len(p.Podcasts), len(p.Unheard), len(p.NotWeb), p.AsOf.In(time.Local).Format(time.DateOnly))
		return nil
	}
	d, err := openForImport(ctx, cfg, !*dry, stdout)
	if err != nil {
		return err
	}
	defer d.Close()
	rep, err := (&store.Shared{DB: d}).ImportAntennaPodLogin(ctx, *login, p, *dry)
	if err != nil {
		return err
	}
	printAntennaPod(stdout, p, rep, *dry)
	return nil
}

func printAntennaPod(w io.Writer, p antennapod.Plan, rep store.AntennaPodReport, dry bool) {
	verb := "imported"
	if dry {
		verb = "would import (dry run)"
	}
	fmt.Fprintf(w, "%s: %d podcasts, as of %s\n", verb, len(rep.Podcasts), p.AsOf.In(time.Local).Format(time.DateOnly))
	for _, r := range rep.Podcasts {
		years := make([]string, len(r.Years))
		for i, y := range r.Years {
			years[i] = strconv.Itoa(y)
			if slices.Contains(r.NewYears, y) {
				years[i] += "+"
			}
		}
		fmt.Fprintf(w, "  %-11s %-26s %-8s %-8s %s\n", r.Status, strings.Join(years, " "), r.Found, r.Pass, r.Title)
	}
	fmt.Fprintf(w, "%d new entries, %d new passes, %d passes with empty dates filled, %d new years (marked +)\n",
		rep.NewEntries, rep.NewPasses, rep.Filled, rep.NewYears)
	if len(p.Unheard) > 0 {
		titles := make([]string, len(p.Unheard))
		for i, f := range p.Unheard {
			titles[i] = f.Title
		}
		fmt.Fprintf(w, "never listened to (skipped): %s\n", strings.Join(titles, "; "))
	}
	if len(p.NotWeb) > 0 {
		fmt.Fprintf(w, "%d local folders skipped\n", len(p.NotWeb))
	}
}

func antennapodRollback(ctx context.Context, cfg config, login string, stdout io.Writer) error {
	d, err := openForImport(ctx, cfg, false, stdout)
	if err != nil {
		return err
	}
	defer d.Close()
	id, err := export.UserID(ctx, d, login)
	if err == nil {
		err = snapshotOpen(ctx, cfg, d, stdout)
	}
	if err != nil {
		return err
	}
	entries, rows, kept, err := (&store.Store{DB: d}).RollbackAntennaPod(ctx, id)
	if err == nil {
		fmt.Fprintf(stdout, "moved %d imported entries to the Trash, and %d passes and activity rows the import added to entries that stay\n", entries, rows)
		if kept > 0 {
			fmt.Fprintf(stdout, "kept %d imported entries with passes or activity of your own\n", kept)
		}
	}
	return err
}

// openForImport opens the database for an import, refusing one that
// needs migrating, and snapshots it when asked.
func openForImport(ctx context.Context, cfg config, snapshot bool, stdout io.Writer) (*sql.DB, error) {
	d, err := openExisting(ctx, cfg.dbPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no database (run butaca migrate first): %w", err)
	}
	if err != nil {
		return nil, err
	}
	pending, err := db.Pending(ctx, d, db.Migrations)
	if err == nil && len(pending) > 0 {
		err = errors.New("the database needs migrating: run butaca migrate first")
	}
	if err == nil && snapshot {
		err = snapshotOpen(ctx, cfg, d, stdout)
	}
	if err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// snapshotOpen snapshots the open database before the command writes.
func snapshotOpen(ctx context.Context, cfg config, d *sql.DB, stdout io.Writer) error {
	path, err := db.Snapshot(ctx, d, cfg.BackupDir, time.Now())
	if err == nil {
		fmt.Fprintln(stdout, "snapshot", path)
	}
	return err
}
