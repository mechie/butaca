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
       butaca import keep -check [-kind KIND] EXPORT EXTRACTED...
       butaca import keep -plan EXPORT EXTRACTED...

The Keep migration's steps, run on a Google Keep export (a Takeout Keep
folder, or its notes concatenated into one JSON file). Nothing is written
to the database.

-lines: step one. Prints every line of the yearly lists as JSON, one per
line, for the extraction step. Each line carries a stable ref
(keep:<kind>:<year>:<hash>:<n>) and where it came from. Lines that aren't
imported (empty lines, trashed notes, notes that aren't yearly lists)
follow with a reason. A summary goes to stderr.

-check: validates the extraction step's output (JSON lines, one record
per line ref; "-" reads stdin) against the export's lines: every line has
exactly one record and every field is well formed. -kind limits the lines
expected to one list kind (watch, read, games, boardgame). Prints the
problems and a summary; exits non-zero if there are any.

-plan: the dry run. Checks the extraction, then prints what the import
would make of it as JSON: every work with its passes, sightings
(activity rows) and plays, and what became of every line. A summary goes
to stderr.
`

func importCmd(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(fs.Output(), importUsage) }
	lines := fs.Bool("lines", false, "print the export's lines as JSON")
	check := fs.Bool("check", false, "validate extraction files against the export")
	plan := fs.Bool("plan", false, "print what the import would create")
	kind := fs.String("kind", "", "with -check: expect only this list kind's lines")
	if len(args) == 0 || args[0] != "keep" {
		fs.Usage()
		return flag.ErrHelp
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	modes := 0
	for _, m := range []bool{*lines, *check, *plan} {
		if m {
			modes++
		}
	}
	if modes != 1 || fs.NArg() < 1 || *lines != (fs.NArg() == 1) {
		fs.Usage()
		return flag.ErrHelp
	}
	notes, err := readExport(fs.Arg(0))
	if err != nil {
		return err
	}
	res := keep.Parse(notes)
	if !*lines {
		expected := res.Lines
		if *kind != "" {
			expected = nil
			for _, l := range res.Lines {
				if l.Kind == *kind {
					expected = append(expected, l)
				}
			}
			if len(expected) == 0 {
				return fmt.Errorf("no %s lines in the export", *kind)
			}
		}
		recs, err := readExtracted(fs.Args()[1:], os.Stdin)
		if err != nil {
			return err
		}
		out := stdout
		if *plan {
			out = stderr
		}
		if err := checkExtracted(expected, recs, out); err != nil || *check {
			return err
		}
		return printPlan(keep.Assemble(expected, recs), stdout, stderr)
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

// readExtracted reads extraction files ("-" for stdin) one after another.
func readExtracted(paths []string, stdin io.Reader) ([]keep.Extracted, error) {
	var all []keep.Extracted
	for _, path := range paths {
		r := stdin
		if path != "-" {
			f, err := os.Open(path)
			if err != nil {
				return nil, err
			}
			defer f.Close()
			r = f
		}
		recs, err := keep.ReadExtracted(r)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		all = append(all, recs...)
	}
	return all, nil
}

func checkExtracted(lines []keep.Line, recs []keep.Extracted, out io.Writer) error {
	probs := keep.Check(lines, recs)
	for _, p := range probs {
		fmt.Fprintln(out, p)
	}
	items, skips := 0, 0
	for _, e := range recs {
		items += len(e.Items)
		if e.Skip != "" {
			skips++
		}
	}
	fmt.Fprintf(out, "%d lines, %d records, %d items, %d skipped lines, %d problems\n",
		len(lines), len(recs), items, skips, len(probs))
	if len(probs) > 0 {
		return fmt.Errorf("extraction has %d problems", len(probs))
	}
	return nil
}

func printPlan(p keep.Plan, stdout, stderr io.Writer) error {
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(p); err != nil {
		return err
	}
	passes, sightings, plays, backlog := 0, 0, 0, 0
	status := map[string]int{}
	for _, w := range p.Works {
		passes += len(w.Passes)
		plays += len(w.Plays)
		if w.Backlog {
			backlog++
		}
		for _, ps := range w.Passes {
			sightings += len(ps.Seen)
			status[ps.Status]++
		}
	}
	fmt.Fprintf(stderr, "%d works (%d on the backlog), %d passes (%d done, %d dropped, %d in progress, %d paused), %d activity rows, %d plays\n",
		len(p.Works), backlog, passes, status["done"], status["dropped"], status["in_progress"], status["paused"], sightings, plays)
	return nil
}
