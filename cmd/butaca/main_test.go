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
	if c.DataDir != "/data" || c.BackupDir != "/backups" || c.Addr != ":8080" {
		t.Errorf("defaults: %+v", c)
	}
	if len(c.AllowedLogins) != 2 || c.AllowedLogins[1] != "sam@github" {
		t.Errorf("logins %q", c.AllowedLogins)
	}
	if c.SnapshotHour != 4 || c.SnapshotMin != 15 || c.LogLevel != slog.LevelDebug {
		t.Errorf("%+v", c)
	}
	for k, v := range map[string]string{
		"BUTACA_SNAPSHOT_TIME": "late",
		"BUTACA_LOG_LEVEL":     "loud",
		"BUTACA_ADDR":          "8080",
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

	code, out, errOut = runCmd(t, "sql", "SELECT version, name FROM schema_migrations")
	if code != 0 || !strings.Contains(out, "0001_init.sql") || !strings.Contains(out, "(1 rows)") {
		t.Errorf("sql: %d %q %q", code, out, errOut)
	}
	code, out, _ = runCmd(t, "sql", "-json", "-db", snap, "SELECT version FROM schema_migrations")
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
	t.Setenv("BUTACA_ADDR", ":"+port)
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

func TestUnknownCommand(t *testing.T) {
	if code, _, _ := runCmd(t, "frobnicate"); code != 2 {
		t.Errorf("got %d", code)
	}
	if code, _, _ := runCmd(t); code != 2 {
		t.Errorf("no args: %d", code)
	}
}
