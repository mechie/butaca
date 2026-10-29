package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/keep"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/store"
)

const importUsage = `usage: butaca import keep -lines EXPORT
       butaca import keep -check [-kind KIND] EXPORT EXTRACTED...
       butaca import keep -plan EXPORT EXTRACTED...
       butaca import keep -commit [-dry-run] [-all] -login LOGIN [-people FILE] EXPORT EXTRACTED...
       butaca import keep -reconcile [-all] -login LOGIN EXPORT EXTRACTED...
       butaca import keep -rollback -login LOGIN
       butaca import keep -match -login LOGIN

The Keep migration's steps, run on a Google Keep export (a Takeout Keep
folder, or its notes concatenated into one JSON file). Only -commit and
-rollback write to the database.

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

-commit: writes the plan into LOGIN's library (the user is created if
new), in one transaction, after a snapshot. Every work is added as a
custom work; matching to providers comes later. -people seeds people and
aliases first: one per line, "alias<TAB>name; name" (an alias may name a
group). Rows carry where they came from, so running it again only adds
what's new. -dry-run reports without writing. Ends with the
reconciliation, as -reconcile prints it.

-reconcile: accounts for every line of the extraction against LOGIN's
library as it is now: imported (what the line describes is there),
merged (there, on an entry a match merged the imported one into),
skipped (the extraction says the line describes nothing, and why) or
failed (something it describes is missing or in the Trash). Prints
counts per list, then each failed, merged and skipped line with what
became of it; -all lists the imported lines too. Exits non-zero if any
line failed. Writes nothing.

-rollback: moves every entry a Keep import created to the Trash, after a
snapshot.

-match: queues a match job for each custom work LOGIN's Keep and
AntennaPod imports created that isn't matched yet (movies, shows, books, games, comics,
podcasts; failed ones are retried). The running app works through them
in the background, each provider at its own pace: a confident match is
accepted, anything else waits in the review queue (/review). Works the
extraction marked as anime are matched on AniList, the rest on TMDB.

butaca import antennapod imports podcast history from an AntennaPod
backup: see butaca import antennapod -h.
`

func importCmd(ctx context.Context, cfg config, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(fs.Output(), importUsage) }
	lines := fs.Bool("lines", false, "print the export's lines as JSON")
	check := fs.Bool("check", false, "validate extraction files against the export")
	plan := fs.Bool("plan", false, "print what the import would create")
	kind := fs.String("kind", "", "with -check: expect only this list kind's lines")
	commit := fs.Bool("commit", false, "write the plan into the database")
	reconcile := fs.Bool("reconcile", false, "account for every line against the library")
	all := fs.Bool("all", false, "with -commit and -reconcile: list imported lines too")
	rollback := fs.Bool("rollback", false, "trash everything a Keep import created")
	matchFlag := fs.Bool("match", false, "queue imported works for matching to providers")
	dry := fs.Bool("dry-run", false, "with -commit: report without writing")
	login := fs.String("login", "", "with -commit, -reconcile, -rollback and -match: whose library")
	peopleFile := fs.String("people", "", "with -commit: people and aliases to seed")
	if len(args) > 0 && args[0] == "antennapod" {
		return antennapodCmd(ctx, cfg, args[1:], stdout, stderr)
	}
	if len(args) == 0 || args[0] != "keep" {
		fs.Usage()
		return flag.ErrHelp
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	modes := 0
	for _, m := range []bool{*lines, *check, *plan, *commit, *reconcile, *rollback, *matchFlag} {
		if m {
			modes++
		}
	}
	needLogin := *commit || *reconcile || *rollback || *matchFlag
	if modes != 1 || needLogin != (*login != "") || (*dry && !*commit) || (*all && !*commit && !*reconcile) {
		fs.Usage()
		return flag.ErrHelp
	}
	if *rollback {
		if fs.NArg() != 0 {
			fs.Usage()
			return flag.ErrHelp
		}
		return keepRollback(ctx, cfg, *login, stdout)
	}
	if *matchFlag {
		if fs.NArg() != 0 {
			fs.Usage()
			return flag.ErrHelp
		}
		return keepMatch(ctx, cfg, *login, stdout)
	}
	if fs.NArg() < 1 || *lines != (fs.NArg() == 1) {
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
		if !*check {
			out = stderr
		}
		if err := checkExtracted(expected, recs, out); err != nil || *check {
			return err
		}
		p := keep.Assemble(expected, recs)
		r := reconciliation{lines: expected, skipped: res.Skipped, all: *all}
		if *kind != "" {
			r.skipped = nil // the parser's skips aren't by kind
		}
		switch {
		case *commit:
			return keepCommit(ctx, cfg, p, *login, *peopleFile, *dry, r, stdout)
		case *reconcile:
			return keepReconcile(ctx, cfg, p, *login, r, stdout)
		}
		return printPlan(p, stdout, stderr)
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

// openForImport opens the database for an import, refusing one that
// needs migrating, and snapshots it first unless dry.
func openForImport(ctx context.Context, cfg config, dry bool, stdout io.Writer) (*sql.DB, error) {
	if _, err := os.Stat(cfg.dbPath()); err != nil {
		return nil, fmt.Errorf("no database (run butaca migrate first): %w", err)
	}
	d, err := db.Open(ctx, cfg.dbPath())
	if err != nil {
		return nil, err
	}
	pending, err := db.Pending(ctx, d, db.Migrations)
	if err == nil && len(pending) > 0 {
		err = errors.New("the database needs migrating: run butaca migrate first")
	}
	if err == nil && !dry {
		var path string
		if path, err = db.Snapshot(ctx, d, cfg.BackupDir, time.Now()); err == nil {
			fmt.Fprintln(stdout, "snapshot", path)
		}
	}
	if err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

func keepCommit(ctx context.Context, cfg config, p keep.Plan, login, peopleFile string, dry bool, r reconciliation, stdout io.Writer) error {
	aliases := map[string][]string{}
	if peopleFile != "" {
		var err error
		if aliases, err = readPeople(peopleFile); err != nil {
			return err
		}
	}
	d, err := openForImport(ctx, cfg, dry, stdout)
	if err != nil {
		return err
	}
	defer d.Close()
	st := &store.Store{DB: d}
	u, err := st.EnsureUser(ctx, login, "")
	if err != nil {
		return err
	}
	rep, err := st.ImportKeep(ctx, u.ID, p, aliases, dry)
	if err != nil {
		return err
	}
	verb := "imported"
	if dry {
		verb = "would import (dry run)"
	}
	fmt.Fprintf(stdout, "%s: %d lines (%d skipped)\n", verb, rep.Lines, rep.SkippedLines)
	for _, c := range []struct {
		name     string
		all, new int
	}{
		{"works", rep.Works, rep.NewWorks}, {"passes", rep.Passes, rep.NewPasses}, {"activity rows", rep.Activity, rep.NewActivity},
		{"plays", rep.Plays, rep.NewPlays}, {"recommendations", rep.Recommendations, rep.NewRecs}, {"people", rep.People, rep.NewPeople},
	} {
		fmt.Fprintf(stdout, "  %-16s %5d, %5d new\n", c.name, c.all, c.new)
	}
	fmt.Fprintf(stdout, "  %-16s %5d new\n", "on the backlog", rep.Backlog)
	if len(rep.Gone) > 0 {
		fmt.Fprintf(stdout, "imported before, not in this extraction (left alone): %s\n", strings.Join(rep.Gone, ", "))
	}
	fmt.Fprintln(stdout)
	r.print(stdout, rep.Reconciled)
	return nil
}

func keepReconcile(ctx context.Context, cfg config, p keep.Plan, login string, r reconciliation, stdout io.Writer) error {
	d, err := openForImport(ctx, cfg, true, stdout)
	if err != nil {
		return err
	}
	defer d.Close()
	st := &store.Store{DB: d}
	u, err := st.EnsureUser(ctx, login, "")
	if err != nil {
		return err
	}
	results, err := st.ReconcileKeep(ctx, u.ID, p)
	if err != nil {
		return err
	}
	if failed := r.print(stdout, results); failed > 0 {
		return fmt.Errorf("%d lines failed", failed)
	}
	return nil
}

// reconciliation prints what became of every line, readably.
type reconciliation struct {
	lines   []keep.Line
	skipped []keep.Skipped // what the parser left out: other notes, empty lines
	all     bool
}

// print writes the report and returns how many lines failed.
func (r reconciliation) print(w io.Writer, results []store.LineResult) int {
	byRef := make(map[string]keep.Line, len(r.lines))
	for _, l := range r.lines {
		byRef[l.Ref] = l
	}
	fates := []string{store.LineFailed, store.LineMerged, store.LineSkipped, store.LineImported}
	counts := func(c map[string]int) string {
		var parts []string
		for _, f := range []string{store.LineImported, store.LineMerged, store.LineSkipped, store.LineFailed} {
			if c[f] > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", c[f], f))
			}
		}
		return strings.Join(parts, ", ")
	}
	var lists []string
	perList := map[string]map[string]int{}
	total := map[string]int{}
	groups := map[string][]store.LineResult{}
	for _, res := range results {
		l := byRef[res.Ref]
		name := fmt.Sprintf("%s %d", l.Kind, l.Year)
		if perList[name] == nil {
			perList[name] = map[string]int{}
			lists = append(lists, name)
		}
		perList[name][res.Fate]++
		perList[name][""]++
		total[res.Fate]++
		groups[res.Fate] = append(groups[res.Fate], res)
	}
	sort.Strings(lists)
	fmt.Fprintf(w, "reconciliation: %d lines: %s\n", len(results), counts(total))
	for _, name := range lists {
		fmt.Fprintf(w, "  %-15s %4d lines: %s\n", name, perList[name][""], counts(perList[name]))
	}
	if len(r.skipped) > 0 {
		notes, empty := 0, 0
		for _, s := range r.skipped {
			if s.Index < 0 {
				notes++
			} else {
				empty++
			}
		}
		var parts []string
		if notes > 0 {
			parts = append(parts, fmt.Sprintf("%d notes that aren't yearly lists (or are trashed)", notes))
		}
		if empty > 0 {
			parts = append(parts, fmt.Sprintf("%d empty lines", empty))
		}
		fmt.Fprintf(w, "  not extracted: %s\n", strings.Join(parts, ", "))
	}
	for _, f := range fates {
		if len(groups[f]) == 0 || f == store.LineImported && !r.all {
			continue
		}
		fmt.Fprintf(w, "\n%s (%d):\n", f, len(groups[f]))
		for _, res := range groups[f] {
			l := byRef[res.Ref]
			fmt.Fprintf(w, "  %s %d, line %d: %s\n    %s", l.Kind, l.Year, l.Index+1, l.Text, res.Ref)
			if res.Reason != "" {
				fmt.Fprintf(w, ": %s", res.Reason)
			}
			fmt.Fprintln(w)
			for _, lw := range res.Works {
				fmt.Fprintf(w, "    %s%s\n", lw.Key, describeWork(lw))
			}
		}
	}
	return total[store.LineFailed]
}

// describeWork says where a line's work is now and which of the line's
// rows are there.
func describeWork(lw store.LineWork) string {
	var b strings.Builder
	switch {
	case lw.Title == "":
	case lw.Merged:
		b.WriteString(" → merged into " + lw.Title)
	case lw.Custom:
		b.WriteString(" → " + lw.Title + " (custom)")
	default:
		b.WriteString(" → " + lw.Title + " (matched)")
	}
	var rows []string
	for _, c := range []struct {
		n          int
		one, other string
	}{{lw.Passes, "pass", "passes"}, {lw.Activity, "activity row", "activity rows"}, {lw.Plays, "play", "plays"}} {
		switch {
		case c.n == 1:
			rows = append(rows, "1 "+c.one)
		case c.n > 1:
			rows = append(rows, fmt.Sprintf("%d %s", c.n, c.other))
		}
	}
	switch {
	case len(lw.Missing) > 0:
		rows = append(rows, lw.Missing...)
	case len(rows) == 0:
		rows = append(rows, "listed only") // its work's backlog place or notes
	}
	b.WriteString(": " + strings.Join(rows, ", "))
	return b.String()
}

func keepRollback(ctx context.Context, cfg config, login string, stdout io.Writer) error {
	d, err := openForImport(ctx, cfg, false, stdout)
	if err != nil {
		return err
	}
	defer d.Close()
	st := &store.Store{DB: d}
	u, err := st.EnsureUser(ctx, login, "")
	if err != nil {
		return err
	}
	n, err := st.RollbackKeep(ctx, u.ID)
	if err == nil {
		fmt.Fprintf(stdout, "moved %d imported entries to the Trash\n", n)
	}
	return err
}

// keepMatch queues the user's imported works for matching. It only adds
// match rows and jobs, so it takes no snapshot.
func keepMatch(ctx context.Context, cfg config, login string, stdout io.Writer) error {
	d, err := openForImport(ctx, cfg, true, stdout)
	if err != nil {
		return err
	}
	defer d.Close()
	st := &store.Store{DB: d}
	u, err := st.EnsureUser(ctx, login, "")
	if err != nil {
		return err
	}
	m := &match.Matcher{Store: st, Queue: &jobs.Queue{DB: d}}
	n, err := m.QueueAll(ctx, u.ID)
	if err != nil {
		return err
	}
	counts, err := st.MatchCounts(ctx, u.ID)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%d works queued for matching; the running app matches them in the background (see /review)\n", n)
	for _, status := range store.MatchStatuses {
		fmt.Fprintf(stdout, "  %-12s %5d\n", status, counts[status])
	}
	return nil
}

// readPeople reads "alias<TAB>name; name" lines; # starts a comment.
func readPeople(path string) (map[string][]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for i, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		alias, names, ok := strings.Cut(line, "\t")
		if !ok {
			return nil, fmt.Errorf("%s:%d: want alias<TAB>names", path, i+1)
		}
		for n := range strings.SplitSeq(names, ";") {
			if n = strings.TrimSpace(n); n != "" {
				out[strings.TrimSpace(alias)] = append(out[strings.TrimSpace(alias)], n)
			}
		}
	}
	return out, nil
}
