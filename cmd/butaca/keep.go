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

Step one of the Keep migration: reads a Google Keep export (a Takeout Keep
folder, or its notes concatenated into one JSON file) and prints every
line of the yearly lists as JSON, one per line, for the extraction step.
Each line carries a stable ref (keep:<kind>:<year>:<hash>:<n>) and where
it came from. Lines that aren't imported (empty lines, trashed notes,
notes that aren't yearly lists) follow with a reason. A summary goes to
stderr. Nothing is written to the database.
`

func importCmd(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(fs.Output(), importUsage) }
	lines := fs.Bool("lines", false, "print the export's lines as JSON")
	if len(args) == 0 || args[0] != "keep" {
		fs.Usage()
		return flag.ErrHelp
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if !*lines || fs.NArg() != 1 {
		fs.Usage()
		return flag.ErrHelp
	}
	notes, err := readExport(fs.Arg(0))
	if err != nil {
		return err
	}
	res := keep.Parse(notes)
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
