package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"

	"github.com/mechie/butaca/internal/keep"
)

const importUsage = `usage: butaca import keep -lines EXPORT
       butaca import keep -check EXTRACTED [-kind KIND] EXPORT

-lines: step one of the Keep migration: reads a Google Keep export (a Takeout Keep
folder, or its notes concatenated into one JSON file) and prints every
line of the yearly lists as JSON, one per line, for the extraction step.
Each line carries a stable ref (keep:<kind>:<year>:<hash>:<n>) and where
it came from. Lines that aren't imported (empty lines, trashed notes,
notes that aren't yearly lists) follow with a reason. A summary goes to
stderr.

-check: validates the extraction step's output (JSON lines, one record
per line ref; "-" reads stdin) against the export's lines: every line has
exactly one record and every field is well formed. -kind limits the lines
expected to one list kind (watch, read, games, boardgame). Prints the
problems and a summary; exits non-zero if there are any.

Nothing is written to the database.
`

func importCmd(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(fs.Output(), importUsage) }
	lines := fs.Bool("lines", false, "print the export's lines as JSON")
	check := fs.String("check", "", "validate an extraction file against the export")
	kind := fs.String("kind", "", "with -check: expect only this list kind's lines")
	if len(args) == 0 || args[0] != "keep" {
		fs.Usage()
		return flag.ErrHelp
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *lines == (*check != "") || fs.NArg() != 1 {
		fs.Usage()
		return flag.ErrHelp
	}
	notes, err := readExport(fs.Arg(0))
	if err != nil {
		return err
	}
	res := keep.Parse(notes)
	if *check != "" {
		return checkExtracted(res.Lines, *check, *kind, stdout, os.Stdin)
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	for _, l := range res.Lines {
		if err := enc.Encode(l); err != nil {
			return err
		}
	}
	for _, s := range res.Skipped {
		if err := enc.Encode(s); err != nil {
			return err
		}
	}
	counts := map[string]int{}
	for _, l := range res.Lines {
		counts[fmt.Sprintf("%s %d", l.Kind, l.Year)]++
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(stderr, "%-16s %4d lines\n", k, counts[k])
	}
	fmt.Fprintf(stderr, "%d notes, %d lines, %d skipped\n", len(notes), len(res.Lines), len(res.Skipped))
	return nil
}

func readExport(path string) ([]keep.Note, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		return keep.ReadDir(os.DirFS(path))
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return keep.ReadNotes(f)
}

func checkExtracted(all []keep.Line, path, kind string, stdout io.Writer, stdin io.Reader) error {
	var lines []keep.Line
	for _, l := range all {
		if kind == "" || l.Kind == kind {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return fmt.Errorf("no %s lines in the export", kind)
	}
	r := stdin
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		r = f
	}
	recs, err := keep.ReadExtracted(r)
	if err != nil {
		return err
	}
	probs := keep.Check(lines, recs)
	for _, p := range probs {
		fmt.Fprintln(stdout, p)
	}
	items, skips := 0, 0
	for _, e := range recs {
		items += len(e.Items)
		if e.Skip != "" {
			skips++
		}
	}
	fmt.Fprintf(stdout, "%d lines, %d records, %d items, %d skipped lines, %d problems\n",
		len(lines), len(recs), items, skips, len(probs))
	if len(probs) > 0 {
		return fmt.Errorf("extraction has %d problems", len(probs))
	}
	return nil
}
