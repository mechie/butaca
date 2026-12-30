package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/export"
)

func TestImportExportCmd(t *testing.T) {
	dataDir, backups := testEnv(t)
	if code, _, errOut := runCmd(t, "migrate"); code != 0 {
		t.Fatal(errOut)
	}
	d, err := db.Open(t.Context(), filepath.Join(dataDir, "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.ExecContext(t.Context(), `
		INSERT INTO users (id, display_name, auth_subject, theme) VALUES (1, 'Alex', 'alex@example.com', 'dark');
		INSERT INTO users (id, display_name, auth_subject) VALUES (2, 'Jo Rivers', 'jo@example.com');
		INSERT INTO works (id, type, title, is_custom) VALUES (1, 'book', 'The Long Orbit', 1);
		INSERT INTO library_entries (user_id, work_id) VALUES (1, 1);`)
	d.Close()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "export.json")
	if code, _, errOut := runCmd(t, "export", "-login", "alex@example.com", "-o", file); code != 0 {
		t.Fatal(errOut)
	}

	for _, args := range [][]string{{file}, {"-login", "robin@example.com"}, {"-login", "robin@example.com", file, file}} {
		if code, _, _ := runCmd(t, append([]string{"import", "export"}, args...)...); code != 2 {
			t.Errorf("import export %v: exit %d", args, code)
		}
	}
	for _, args := range [][]string{{"import"}, {"import", "nothing"}} {
		code, _, errOut := runCmd(t, args...)
		if code != 2 || !strings.Contains(errOut, "import export -login") || !strings.Contains(errOut, "import antennapod") {
			t.Errorf("%v: exit %d\n%s", args, code, errOut)
		}
	}

	code, out, errOut := runCmd(t, "import", "export", "-login", "robin@example.com", "-dry-run", file)
	if code != 0 || !strings.Contains(out, "would import (dry run): 1 titles") || !strings.Contains(out, "settings filled: theme") ||
		!strings.Contains(out, "added with the import") {
		t.Fatalf("dry run: %d\n%s\n%s", code, out, errOut)
	}
	if snaps, _ := os.ReadDir(backups); len(snaps) != 0 {
		t.Errorf("dry run took a snapshot: %v", snaps)
	}
	if n := query(t, dataDir, `SELECT count(*) FROM users WHERE auth_subject = 'robin@example.com'`); n != "0" {
		t.Error("the dry run added robin")
	}
	// A user who has one keeps their name.
	code, out, errOut = runCmd(t, "import", "export", "-login", "jo@example.com", file)
	if code != 0 || strings.Contains(out, "added with the import") {
		t.Fatalf("import for jo: %d\n%s\n%s", code, out, errOut)
	}
	if n := query(t, dataDir, `SELECT display_name FROM users WHERE auth_subject = 'jo@example.com'`); n != "Jo Rivers" {
		t.Errorf("jo is called %q now", n)
	}
	code, out, errOut = runCmd(t, "import", "export", "-login", "robin@example.com", file)
	if code != 0 || !strings.Contains(out, "imported: 1 titles") || !strings.Contains(out, "snapshot ") ||
		!strings.Contains(out, "1 added (1 entered by hand)") || !strings.Contains(out, "added with the import") {
		t.Fatalf("import: %d\n%s\n%s", code, out, errOut)
	}
	if n := query(t, dataDir, `SELECT count(*) FROM jobs`); n != "0" {
		t.Errorf("no title waits for a match, but %s jobs were queued", n)
	}
	// Robin's library isn't empty any more.
	code, _, errOut = runCmd(t, "import", "export", "-login", "robin@example.com", "-dry-run", file)
	if code != 1 || !strings.Contains(errOut, "not_empty") {
		t.Errorf("second import: %d %s", code, errOut)
	}
	if err := os.WriteFile(file, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runCmd(t, "import", "export", "-login", "sam@example.com", "-dry-run", file)
	if code != 1 || !strings.Contains(errOut, "not_export") {
		t.Errorf("not an export: %d %s", code, errOut)
	}
}

// A file of export.MaxSize bytes is read; one byte more is refused.
func TestReadExportSize(t *testing.T) {
	t.Parallel()
	for size, code := range map[int]string{export.MaxSize: export.CodeNotExport, export.MaxSize + 1: export.CodeTooLarge} {
		file := filepath.Join(t.TempDir(), "big.json")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(file, int64(size)); err != nil {
			t.Fatal(err)
		}
		_, _, err := readExport(file)
		var ie *export.Error
		if !errors.As(err, &ie) || ie.Code != code {
			t.Errorf("%d bytes: %v, want %s", size, err, code)
		}
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// An export can come through a pipe, up to the same size.
func TestReadExportPipe(t *testing.T) { // not parallel: it takes much memory
	for name, c := range map[string]struct {
		in   io.Reader
		code string
	}{
		"an export": {strings.NewReader(`{"format": "butaca-export", "version": 1, "tables": {}}`), ""},
		"the most":  {io.LimitReader(zeros{}, export.MaxSize), export.CodeNotExport},
		"too large": {io.LimitReader(zeros{}, export.MaxSize+1), export.CodeTooLarge},
	} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			io.Copy(w, c.in)
			w.Close()
		}()
		_, err = parseExport(r)
		r.Close()
		var ie *export.Error
		if c.code == "" && err != nil || c.code != "" && (!errors.As(err, &ie) || ie.Code != c.code) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPrintImport(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	printImport(&buf, export.Report{Rows: map[string]int{"library_entries": 2, "tags": 0}}, false)
	if want := "imported: 2 titles\n  library_entries      2\nworks: 0 already on this server, 0 added (0 entered by hand)\n"; buf.String() != want {
		t.Errorf("got\n%s\nwant\n%s", buf.String(), want)
	}
	buf.Reset()
	printImport(&buf, export.Report{CollectionsReused: 1, Settings: []string{"theme"}, FiltersDropped: 1, PendingMatches: 1}, true)
	for _, line := range []string{"would import (dry run): 0 titles", "shared series already on this server: 1",
		"settings filled: theme", "filters dropped (tags or people from another server): 1", "provider match (the server does it, in the background): 1"} {
		if !strings.Contains(buf.String(), line) {
			t.Errorf("no %q in\n%s", line, buf.String())
		}
	}
}

// query runs a one-value query on the server's database.
func query(t *testing.T, dataDir, q string) string {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(dataDir, "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var v string
	if err := d.QueryRowContext(t.Context(), q).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// Titles still waiting for a match are looked for by the server, which a
// job tells it to.
func TestImportExportQueuesMatches(t *testing.T) {
	dataDir, _ := testEnv(t)
	if code, _, errOut := runCmd(t, "migrate"); code != 0 {
		t.Fatal(errOut)
	}
	d, err := db.Open(t.Context(), filepath.Join(dataDir, "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.ExecContext(t.Context(), `
		INSERT INTO users (id, display_name, auth_subject) VALUES (1, 'Alex', 'alex@example.com');
		INSERT INTO works (id, type, title, is_custom, created_by) VALUES (1, 'book', 'The Long Orbit', 1, 1);
		INSERT INTO library_entries (user_id, work_id) VALUES (1, 1);
		INSERT INTO matches (user_id, work_id) VALUES (1, 1);`)
	d.Close()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "export.json")
	if code, _, errOut := runCmd(t, "export", "-login", "alex@example.com", "-o", file); code != 0 {
		t.Fatal(errOut)
	}
	exec := func(q string) {
		t.Helper()
		d, err := db.Open(t.Context(), filepath.Join(dataDir, "butaca.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		if _, err := d.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	const notQueued = "the matching couldn't be queued"
	// Imported all the same when the job can't be queued.
	exec(`CREATE TRIGGER broken BEFORE INSERT ON jobs BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	if code, out, errOut := runCmd(t, "import", "export", "-login", "sam@example.com", file); code != 0 || !strings.Contains(out, "imported: 1 titles") || !strings.Contains(errOut, notQueued) {
		t.Errorf("without the job: %d\n%s\n%s", code, out, errOut)
	}
	exec(`DROP TRIGGER broken`)
	for _, c := range []struct{ dry, jobs string }{{"-dry-run", ""}, {"-dry-run=false", "match_stuck"}} {
		code, out, errOut := runCmd(t, "import", "export", "-login", "robin@example.com", c.dry, file)
		if code != 0 || !strings.Contains(out, "waiting for a provider match") || strings.Contains(errOut, notQueued) {
			t.Fatalf("%s: %d\n%s\n%s", c.dry, code, out, errOut)
		}
		if got := query(t, dataDir, `SELECT coalesce(group_concat(kind), '') FROM jobs`); got != c.jobs {
			t.Errorf("%s: jobs %q, want %q", c.dry, got, c.jobs)
		}
	}
}
