package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/export"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/pid"
)

const importExportUsage = `usage: butaca import export -login LOGIN [-dry-run] FILE

Imports a Butaca export (butaca export, or Settings, Your data: the JSON
file or the CSV zip) into LOGIN's library, which must be brand-new
(nothing ever added, trashed rows included); a login with no user yet
gets one. Every row gets a new ID; works the server already has from a
provider, and shared series, are used rather than copied. Covers and
photos aren't in an export: provider works fetch theirs again, others
need theirs again by hand. LOGIN's own settings are only filled where
unset. docs/schema.md, "Import", says the rest.

One transaction, after a snapshot (restoring it is the undo); -dry-run
reports without writing anything, a new user included. Imported titles
still waiting for a provider match are matched by the server, in the
background, once it runs.
`

func importExportCmd(ctx context.Context, cfg config, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("import export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(fs.Output(), importExportUsage) }
	dry := fs.Bool("dry-run", false, "report without writing")
	login := fs.String("login", "", "whose library")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *login == "" || fs.NArg() != 1 {
		fs.Usage()
		return flag.ErrHelp
	}
	f, data, err := readExport(fs.Arg(0))
	if err != nil {
		return err
	}
	defer f.Close()
	d, err := openForImport(ctx, cfg, !*dry, stdout)
	if err != nil {
		return err
	}
	defer d.Close()
	ids, err := pid.Load(ctx, d)
	if err != nil {
		return err
	}
	rep, err := export.ImportLogin(ctx, d, *login, data, ids, *dry)
	if err != nil {
		return err
	}
	printImport(stdout, rep, *dry)
	if rep.PendingMatches > 0 && !*dry {
		if err := match.QueueStuck(ctx, &jobs.Queue{DB: d}); err != nil {
			fmt.Fprintf(stderr, "imported, but the matching couldn't be queued (%v): the server does it within a day, or when it starts\n", err)
		}
	}
	return nil
}

// readExport opens an export file and parses it; the caller closes it
// once it's imported.
func readExport(path string) (*os.File, *export.Data, error) {
	f, err := os.Open(path) // #nosec G304 -- the operator's own file, named on the command line
	if err != nil {
		return nil, nil, err
	}
	data, err := parseExport(f)
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, data, nil
}

func parseExport(f *os.File) (*export.Data, error) {
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Mode().IsRegular() {
		return export.Read(f, st.Size())
	}
	// A pipe (docker exec -i … /dev/stdin) can only be read once.
	b, err := io.ReadAll(io.LimitReader(f, export.MaxSize+1))
	if err != nil {
		return nil, err
	}
	return export.Read(bytes.NewReader(b), int64(len(b)))
}

func printImport(w io.Writer, rep export.Report, dry bool) {
	verb := "imported"
	if dry {
		verb = "would import (dry run)"
	}
	fmt.Fprintf(w, "%s: %d titles\n", verb, rep.Entries())
	if rep.NewUser {
		fmt.Fprintln(w, "the login had no user: added with the import")
	}
	tables := make([]string, 0, len(rep.Rows))
	for t, n := range rep.Rows {
		if n > 0 {
			tables = append(tables, t)
		}
	}
	slices.Sort(tables)
	for _, t := range tables {
		fmt.Fprintf(w, "  %-20s %d\n", t, rep.Rows[t])
	}
	fmt.Fprintf(w, "works: %d already on this server, %d added (%d entered by hand)\n",
		rep.WorksReused, rep.Rows["works"], rep.CustomWorks)
	if rep.CollectionsReused > 0 {
		fmt.Fprintf(w, "shared series already on this server: %d\n", rep.CollectionsReused)
	}
	if len(rep.Settings) > 0 {
		fmt.Fprintf(w, "settings filled: %s\n", strings.Join(rep.Settings, ", "))
	}
	if rep.FiltersDropped > 0 {
		fmt.Fprintf(w, "saved view filters dropped (tags or people from another server): %d\n", rep.FiltersDropped)
	}
	if rep.PendingMatches > 0 {
		fmt.Fprintf(w, "titles waiting for a provider match (the server does it, in the background): %d\n", rep.PendingMatches)
	}
}
