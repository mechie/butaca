package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/i18n"
)

// testEnv points the config at temp folders and returns them.
func testEnv(t *testing.T) (dataDir, backupDir string) {
	t.Helper()
	dataDir, backupDir = t.TempDir(), t.TempDir()
	t.Setenv("BUTACA_DATA_DIR", dataDir)
	t.Setenv("BUTACA_BACKUP_DIR", backupDir)
	return dataDir, backupDir
}

func runCmd(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(context.Background(), args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestLoadConfig(t *testing.T) {
	env := map[string]string{
		"BUTACA_ALLOWED_LOGINS": " alex@example.com, sam@github ,,",
		"BUTACA_SNAPSHOT_TIME":  "04:15",
		"BUTACA_LOG_LEVEL":      "debug",
	}
	c, err := loadConfig(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if c.DataDir != "/data" || c.BackupDir != "/backups" || c.Addr != "127.0.0.1:8080" {
		t.Errorf("defaults: %+v", c)
	}
	if len(c.AllowedLogins) != 2 || c.AllowedLogins[1] != "sam@github" {
		t.Errorf("logins %q", c.AllowedLogins)
	}
	if c.SnapshotHour != 4 || c.SnapshotMin != 15 || c.LogLevel != slog.LevelDebug {
		t.Errorf("%+v", c)
	}
	if c.TMDBMaxAge != 180*24*time.Hour {
		t.Errorf("TMDB max age default %v", c.TMDBMaxAge)
	}
	env["BUTACA_TMDB_MAX_AGE_DAYS"] = "0"
	if c, err := loadConfig(func(k string) string { return env[k] }); err != nil || c.TMDBMaxAge != 0 {
		t.Errorf("TMDB max age 0: %v %v", c.TMDBMaxAge, err)
	}
	for k, v := range map[string]string{
		"BUTACA_SNAPSHOT_TIME":     "late",
		"BUTACA_LOG_LEVEL":         "loud",
		"BUTACA_ADDR":              "8080",
		"BUTACA_TMDB_MAX_AGE_DAYS": "-1",
	} {
		if _, err := loadConfig(func(key string) string {
			if key == k {
				return v
			}
			return ""
		}); err == nil {
			t.Errorf("%s=%s accepted", k, v)
		}
	}
}

func TestMigrateSnapshotSQL(t *testing.T) {
	dataDir, backupDir := testEnv(t)

	if code, _, errOut := runCmd(t, "snapshot"); code == 0 {
		t.Error("snapshot of a missing database succeeded")
	} else if _, err := os.Stat(filepath.Join(dataDir, "butaca.db")); err == nil {
		t.Errorf("snapshot created the database (%s)", errOut)
	}

	code, out, errOut := runCmd(t, "migrate")
	if code != 0 || !strings.Contains(out, "applied 0001_init.sql") {
		t.Fatalf("migrate: %d %q %q", code, out, errOut)
	}
	// A new database is not snapshotted before its first migration.
	if snaps, _ := db.ListSnapshots(backupDir, time.Local); len(snaps) != 0 {
		t.Errorf("%d snapshots after first migrate", len(snaps))
	}
	if _, out, _ := runCmd(t, "migrate"); !strings.Contains(out, "up to date") {
		t.Errorf("second migrate: %q", out)
	}

	code, out, errOut = runCmd(t, "snapshot")
	if code != 0 {
		t.Fatalf("snapshot: %d %q", code, errOut)
	}
	snap := strings.TrimSpace(out)
	if filepath.Dir(snap) != backupDir {
		t.Errorf("snapshot at %q", snap)
	}

	code, out, errOut = runCmd(t, "sql", "SELECT version, name FROM schema_migrations WHERE version = 1")
	if code != 0 || !strings.Contains(out, "0001_init.sql") || !strings.Contains(out, "(1 rows)") {
		t.Errorf("sql: %d %q %q", code, out, errOut)
	}
	code, out, _ = runCmd(t, "sql", "-json", "-db", snap, "SELECT version FROM schema_migrations WHERE version = 1")
	var rows []map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 1 || rows[0]["version"] != 1.0 {
		t.Errorf("sql -json on snapshot: %d %q", code, out)
	}
	if code, _, errOut := runCmd(t, "sql", "DELETE FROM schema_migrations"); code != 1 || !strings.Contains(errOut, "butaca:") {
		t.Errorf("write allowed: %d %q", code, errOut)
	}
	if code, _, _ := runCmd(t, "sql"); code != 2 {
		t.Errorf("sql without a query: %d", code)
	}
}

func TestRestoreCmd(t *testing.T) {
	dataDir, _ := testEnv(t)
	if code, _, errOut := runCmd(t, "migrate"); code != 0 {
		t.Fatal(errOut)
	}
	_, out, _ := runCmd(t, "snapshot")
	snap := filepath.Base(strings.TrimSpace(out))

	code, out, errOut := runCmd(t, "restore", snap)
	if code != 0 || !strings.Contains(out, "previous database moved to "+filepath.Join(dataDir, "replaced-")) {
		t.Fatalf("restore: %d %q %q", code, out, errOut)
	}
	if code, out, _ := runCmd(t, "sql", "SELECT count(*) AS n FROM schema_migrations"); code != 0 || !strings.Contains(out, "1") {
		t.Errorf("restored database: %d %q", code, out)
	}
	if code, _, _ := runCmd(t, "restore", "butaca-19990101-000000.sqlite3"); code != 1 {
		t.Errorf("missing snapshot: %d", code)
	}
}

func TestWriteTable(t *testing.T) {
	var b bytes.Buffer
	writeTable(&b, &db.Result{
		Columns: []string{"id", "title", "score", "cover", "notes"},
		Rows: [][]any{
			{int64(1), "Dune", 8.5, []byte{0xca, 0xfe}, nil},
			{int64(22), "two\nlines\tand tab", nil, nil, "x"},
		},
	})
	want := "id  title                score  cover    notes\n" +
		"1   Dune                 8.5    x'cafe'  NULL\n" +
		`22  two\nlines\tand tab  NULL   NULL     x` + "\n" +
		"(2 rows)\n"
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
}

func TestWriteJSON(t *testing.T) {
	var b bytes.Buffer
	writeJSON(&b, &db.Result{
		Columns: []string{"z", "a"},
		Rows:    [][]any{{int64(1), "x"}, {nil, []byte("hi")}},
	})
	want := "[\n  {\"z\": 1, \"a\": \"x\"},\n  {\"z\": null, \"a\": \"aGk=\"}\n]\n"
	if b.String() != want {
		t.Errorf("got %q", b.String())
	}
	b.Reset()
	writeJSON(&b, &db.Result{Columns: []string{"a"}})
	if b.String() != "[]\n" {
		t.Errorf("empty: %q", b.String())
	}
}

func TestHealthcheck(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	status := http.StatusOK
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
	}))
	srv.Listener = ln
	srv.Start()
	defer srv.Close()

	_, port, _ := net.SplitHostPort(ln.Addr().String())
	testEnv(t)
	t.Setenv("BUTACA_ADDR", "127.0.0.1:"+port)
	if code, _, errOut := runCmd(t, "healthcheck"); code != 0 {
		t.Errorf("healthy: %d %s", code, errOut)
	}
	status = http.StatusServiceUnavailable
	if code, _, _ := runCmd(t, "healthcheck"); code != 1 {
		t.Errorf("unhealthy: %d", code)
	}
	srv.Close()
	if code, _, _ := runCmd(t, "healthcheck"); code != 1 {
		t.Errorf("down: %d", code)
	}
}

// A port other machines can reach is a login for anyone: refused unless
// asked for.
func TestLoadConfigExposedAddr(t *testing.T) {
	env := map[string]string{"BUTACA_ADDR": ":8080"}
	getenv := func(k string) string { return env[k] }
	if _, err := loadConfig(getenv); err == nil || !strings.Contains(err.Error(), "BUTACA_INSECURE_TCP") {
		t.Errorf(":8080 without BUTACA_INSECURE_TCP: %v", err)
	}
	env["BUTACA_INSECURE_TCP"] = "1"
	if c, err := loadConfig(getenv); err != nil || c.Addr != ":8080" {
		t.Errorf("with BUTACA_INSECURE_TCP=1: %v", err)
	}
	env["BUTACA_INSECURE_TCP"] = "maybe"
	if _, err := loadConfig(getenv); err == nil {
		t.Error("BUTACA_INSECURE_TCP=maybe accepted")
	}
	env["BUTACA_ADDR"] = "127.0.0.1:8080"
	if _, err := loadConfig(getenv); err == nil {
		t.Error("an invalid BUTACA_INSECURE_TCP is an error whatever the address")
	}
}

func TestLoadConfigUnixAddr(t *testing.T) {
	for addr, ok := range map[string]bool{
		"unix:/run/butaca/butaca.sock": true,
		"unix:butaca.sock":             false,
		"127.0.0.1:8080":               true,
	} {
		_, err := loadConfig(func(k string) string {
			if k == "BUTACA_ADDR" {
				return addr
			}
			return ""
		})
		if (err == nil) != ok {
			t.Errorf("%s: err %v", addr, err)
		}
	}
}

func TestExposedTCP(t *testing.T) {
	for addr, want := range map[string]bool{
		"unix:/run/butaca/butaca.sock": false,
		"127.0.0.1:8080":               false,
		"[::1]:8080":                   false,
		"localhost:8080":               false,
		":8080":                        true,
		"0.0.0.0:8080":                 true,
		"[::]:8080":                    true,
		"192.0.2.10:8080":              true,
		"butaca.example:8080":          true,
	} {
		if got := exposedTCP(addr); got != want {
			t.Errorf("exposedTCP(%q) = %v", addr, got)
		}
	}
}

func TestListenUnix(t *testing.T) {
	path := filepath.Join(t.TempDir(), "butaca.sock")
	// A socket left behind by a crash.
	stale, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	stale.(*net.UnixListener).SetUnlinkOnClose(false)
	stale.Close()

	ln, err := listen("unix:" + path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})}
	go srv.Serve(ln)
	defer srv.Close()

	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o660 {
		t.Errorf("socket mode %v, err %v", fi.Mode(), err)
	}
	testEnv(t)
	t.Setenv("BUTACA_ADDR", "unix:"+path)
	if code, _, errOut := runCmd(t, "healthcheck"); code != 0 {
		t.Errorf("healthcheck over the socket: %d %s", code, errOut)
	}

	// Not a socket: refuse rather than delete someone's file.
	file := filepath.Join(t.TempDir(), "file")
	os.WriteFile(file, []byte("keep"), 0o644)
	if _, err := listen("unix:" + file); err == nil {
		t.Error("listened over a regular file")
	}
	if b, _ := os.ReadFile(file); string(b) != "keep" {
		t.Error("regular file was replaced")
	}
}

func TestUnknownCommand(t *testing.T) {
	if code, _, _ := runCmd(t, "frobnicate"); code != 2 {
		t.Errorf("got %d", code)
	}
	if code, _, _ := runCmd(t); code != 2 {
		t.Errorf("no args: %d", code)
	}
}

// Every provider has a display name for the add page and settings.
func TestProviderNames(t *testing.T) {
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	cfg := config{TMDBToken: "x", HardcoverToken: "x", IGDBClientID: "x", IGDBClientSecret: "x",
		ComicVineKey: "x", PodcastIndexKey: "x", PodcastIndexSecret: "x", BGGToken: "x"}
	sources := providers(cfg, d, slog.New(slog.DiscardHandler))
	if len(sources) != 8 {
		t.Errorf("%d providers", len(sources))
	}
	p := i18n.For(i18n.Default)
	for _, s := range sources {
		if !p.Has("provider." + s.ID()) {
			t.Errorf("no message provider.%s", s.ID())
		}
	}
}

func TestImportKeepLines(t *testing.T) {
	code, out, errOut := runCmd(t, "import", "keep", "-lines", "../../internal/keep/testdata/export.json")
	if code != 0 {
		t.Fatalf("%d %s", code, errOut)
	}
	if n := strings.Count(out, "\n"); n != 15 {
		t.Errorf("%d output lines, want 10 lines + 5 skipped", n)
	}
	if !strings.Contains(errOut, "5 notes, 10 lines, 5 skipped") || !strings.Contains(errOut, "watch 2024") {
		t.Errorf("summary %q", errOut)
	}
	if code, _, _ := runCmd(t, "import", "keep", "missing.json"); code != 2 {
		t.Errorf("without -lines: %d", code)
	}
	if code, _, _ := runCmd(t, "import", "keep", "-lines", "missing.json"); code != 1 {
		t.Errorf("missing file: %d", code)
	}
}

func TestImportKeepCheck(t *testing.T) {
	export := "../../internal/keep/testdata/export.json"
	extracted := "../../internal/keep/testdata/export.extracted.jsonl"
	code, out, errOut := runCmd(t, "import", "keep", "-check", export, extracted)
	if code != 0 || !strings.Contains(out, "10 lines, 10 records, 8 items, 2 skipped lines, 0 problems") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	bad := filepath.Join(t.TempDir(), "bad.jsonl")
	os.WriteFile(bad, []byte(`{"ref":"keep:read:2025:04778d62e5ad:1","skip":"summary"}`+"\n"), 0o644)
	code, out, _ = runCmd(t, "import", "keep", "-check", "-kind", "read", export, bad)
	if code != 1 || !strings.Contains(out, "no record") || !strings.Contains(out, "2 lines, 1 records") {
		t.Errorf("%d %q", code, out)
	}
	for _, args := range [][]string{
		{"-lines", "-check", export, bad},
		{"-check", export},
		{"-lines", export, bad},
	} {
		if code, _, _ := runCmd(t, append([]string{"import", "keep"}, args...)...); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
	// -plan refuses an extraction with problems, and prints the plan of a good one.
	if code, _, _ := runCmd(t, "import", "keep", "-plan", export, bad); code != 1 {
		t.Errorf("plan of a bad extraction: %d", code)
	}
	code, out, errOut = runCmd(t, "import", "keep", "-plan", export, extracted)
	if code != 0 || !strings.Contains(out, `"key": "movie:northbound"`) ||
		!strings.Contains(errOut, "6 works (0 on the backlog), 5 passes") {
		t.Errorf("plan: %d %q", code, errOut)
	}
}

func TestImportKeepReconcile(t *testing.T) {
	testEnv(t)
	export := "../../internal/keep/testdata/export.json"
	extracted := "../../internal/keep/testdata/export.extracted.jsonl"
	login := []string{"-login", "alex@example.com"}
	for _, args := range [][]string{
		{"-reconcile", export, extracted},            // no login
		{"-plan", "-all", export, extracted},         // -all only with -commit and -reconcile
		{"-reconcile", "-commit", export, extracted}, // two modes
	} {
		if code, _, _ := runCmd(t, append([]string{"import", "keep"}, args...)...); code != 2 {
			t.Errorf("%v: exit %d", args, code)
		}
	}
	if code, _, errOut := runCmd(t, "migrate"); code != 0 {
		t.Fatal(errOut)
	}
	// Before the import, every line that describes something failed.
	code, out, errOut := runCmd(t, append(append([]string{"import", "keep", "-reconcile"}, login...), export, extracted)...)
	if code != 1 || !strings.Contains(out, "reconciliation: 10 lines: 2 skipped, 8 failed") ||
		!strings.Contains(out, "movie:northbound: not in the library") || !strings.Contains(errOut, "8 lines failed") {
		t.Errorf("before: %d\n%s\n%s", code, out, errOut)
	}
	// The import ends with the reconciliation.
	code, out, errOut = runCmd(t, append(append([]string{"import", "keep", "-commit"}, login...), export, extracted)...)
	if code != 0 || !strings.Contains(out, "reconciliation: 10 lines: 8 imported, 2 skipped") ||
		!strings.Contains(out, "keep:watch:2024:7294c22aa6b1:2: duplicate") || strings.Contains(out, "imported (8)") {
		t.Errorf("commit: %d\n%s\n%s", code, out, errOut)
	}
	code, out, errOut = runCmd(t, append(append([]string{"import", "keep", "-reconcile", "-all"}, login...), export, extracted)...)
	if code != 0 || !strings.Contains(out, "imported (8):") || !strings.Contains(out, "watch 2024, line 4: Northbound (w/ Sam)") ||
		!strings.Contains(out, "movie:northbound → Northbound (custom): 1 pass, 1 activity row") ||
		!strings.Contains(out, "show:paper-moons → Paper Moons (custom): listed only") ||
		!strings.Contains(out, "not extracted: 2 notes") {
		t.Errorf("after: %d\n%s\n%s", code, out, errOut)
	}
}

// The rest of a Keep import's life from the command line: -people seeds
// people and aliases, -match queues the works, -rollback trashes it all
// (after a snapshot).
func TestImportKeepPeopleMatchRollback(t *testing.T) {
	_, backupDir := testEnv(t)
	export := "../../internal/keep/testdata/export.json"
	extracted := "../../internal/keep/testdata/export.extracted.jsonl"
	login := []string{"-login", "alex@example.com"}
	if code, _, errOut := runCmd(t, "migrate"); code != 0 {
		t.Fatal(errOut)
	}
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.txt")
	os.WriteFile(bad, []byte("Sam Jordan\n"), 0o600)
	if code, _, errOut := runCmd(t, append(append([]string{"import", "keep", "-commit", "-people", bad}, login...), export, extracted)...); code != 1 || !strings.Contains(errOut, "bad.txt:1: want alias<TAB>names") {
		t.Errorf("a people file without a tab: %d %q", code, errOut)
	}
	people := filepath.Join(dir, "people.txt")
	os.WriteFile(people, []byte("# alias<TAB>names\n\nSam\tSam Rivera\nS&J\tSam Rivera; Jordan Lee ;\n"), 0o600)
	code, out, errOut := runCmd(t, append(append([]string{"import", "keep", "-commit", "-people", people}, login...), export, extracted)...)
	if code != 0 {
		t.Fatalf("commit: %d %s %s", code, out, errOut)
	}
	_, out, _ = runCmd(t, "sql", `SELECT p.name || ':' || coalesce(group_concat(a.alias, ','), '') AS who FROM people p
		LEFT JOIN person_aliases a ON a.person_id = p.id GROUP BY p.id ORDER BY p.name`)
	if !strings.Contains(out, "Jordan Lee:") || !strings.Contains(out, "Sam Rivera:S&J,Sam") {
		t.Errorf("people after the import:\n%s", out)
	}

	code, out, errOut = runCmd(t, append([]string{"import", "keep", "-match"}, login...)...)
	if code != 0 || !strings.Contains(out, "works queued for matching") || !strings.Contains(out, "pending") {
		t.Errorf("match: %d %q %q", code, out, errOut)
	}
	if code, _, _ := runCmd(t, append([]string{"import", "keep", "-match", "extra"}, login...)...); code != 2 {
		t.Errorf("-match with a file: %d", code)
	}

	snaps, _ := db.ListSnapshots(backupDir, time.UTC)
	code, out, errOut = runCmd(t, append([]string{"import", "keep", "-rollback"}, login...)...)
	if code != 0 || !strings.Contains(out, "imported entries to the Trash") {
		t.Fatalf("rollback: %d %q %q", code, out, errOut)
	}
	if after, _ := db.ListSnapshots(backupDir, time.UTC); len(after) <= len(snaps) {
		t.Error("rollback took no snapshot first")
	}
	if _, out, _ := runCmd(t, "sql", "SELECT count(*) AS live FROM library_entries WHERE deleted_at IS NULL"); !strings.Contains(out, "\n0") {
		t.Errorf("live entries after the rollback:\n%s", out)
	}
	if code, _, _ := runCmd(t, append([]string{"import", "keep", "-rollback", "extra"}, login...)...); code != 2 {
		t.Errorf("-rollback with a file: %d", code)
	}
}
