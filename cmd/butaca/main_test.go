package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider/registry"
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
	if c.HealthBackupAge != 36*time.Hour || c.HealthMinFree != 256<<20 {
		t.Errorf("health defaults: %v, %d", c.HealthBackupAge, c.HealthMinFree)
	}
	env["BUTACA_HEALTH_BACKUP_HOURS"], env["BUTACA_HEALTH_MIN_FREE_MB"] = "48", "1024"
	if c, err := loadConfig(func(k string) string { return env[k] }); err != nil || c.HealthBackupAge != 48*time.Hour || c.HealthMinFree != 1<<30 {
		t.Errorf("health 48h, 1024 MB: %v %d %v", c.HealthBackupAge, c.HealthMinFree, err)
	}
	env["BUTACA_HEALTH_BACKUP_HOURS"] = "8760"
	if c, err := loadConfig(func(k string) string { return env[k] }); err != nil || c.HealthBackupAge != 8760*time.Hour {
		t.Errorf("health a year: %v %v", c.HealthBackupAge, err)
	}
	env["BUTACA_HEALTH_BACKUP_HOURS"], env["BUTACA_HEALTH_MIN_FREE_MB"] = "0", "0"
	if c, err := loadConfig(func(k string) string { return env[k] }); err != nil || c.HealthBackupAge != 0 || c.HealthMinFree != 0 {
		t.Errorf("health checks off: %v %d %v", c.HealthBackupAge, c.HealthMinFree, err)
	}
	env["BUTACA_TMDB_MAX_AGE_DAYS"] = "0"
	if c, err := loadConfig(func(k string) string { return env[k] }); err != nil || c.TMDBMaxAge != 0 {
		t.Errorf("TMDB max age 0: %v %v", c.TMDBMaxAge, err)
	}
	for k, v := range map[string]string{
		"BUTACA_SNAPSHOT_TIME":       "late",
		"BUTACA_LOG_LEVEL":           "loud",
		"BUTACA_ADDR":                "8080",
		"BUTACA_TMDB_MAX_AGE_DAYS":   "-1",
		"BUTACA_HEALTH_BACKUP_HOURS": "-1",
		"BUTACA_HEALTH_MIN_FREE_MB":  "lots",
		"BUTACA_DEMO_STORES":         "maybe",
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

// The health check has to know where the app listens.
func TestLoadConfigPort(t *testing.T) {
	for addr, ok := range map[string]bool{
		"127.0.0.1:80": true, "[::1]:http": true, "127.0.0.1:0": false, "127.0.0.1:": false, "127.0.0.1:00": false, "[::1]:+0": false,
	} {
		_, err := loadConfig(func(k string) string {
			if k == "BUTACA_ADDR" {
				return addr
			}
			return ""
		})
		if ok != (err == nil) {
			t.Errorf("%s: %v", addr, err)
		}
	}
}

func TestLoadConfigHealthBackupHoursCap(t *testing.T) {
	// Past a year, hours overflow a Duration toward negative, which would
	// turn the check off without a word.
	for _, v := range []string{"8761", "9999999999999"} {
		if _, err := loadConfig(func(k string) string {
			if k == "BUTACA_HEALTH_BACKUP_HOURS" {
				return v
			}
			return ""
		}); err == nil {
			t.Errorf("BUTACA_HEALTH_BACKUP_HOURS=%s accepted", v)
		}
	}
}

// Help and version don't need a config, so a bad one doesn't hide them.
func TestHelpWithBadConfig(t *testing.T) {
	t.Setenv("BUTACA_LOG_LEVEL", "loud")
	if code, _, _ := runCmd(t, "migrate"); code != 2 {
		t.Fatalf("bad config accepted: exit %d", code)
	}
	if code, out, _ := runCmd(t, "version"); code != 0 || strings.TrimSpace(out) != version {
		t.Errorf("version: exit %d, %q", code, out)
	}
	if code, out, _ := runCmd(t, "help"); code != 0 || out != usage {
		t.Errorf("help: exit %d, %q", code, out)
	}
}

// Asked to explain itself, or given something it doesn't take, a command
// does nothing else.
func TestCommandsWithoutArguments(t *testing.T) {
	dataDir, backupDir := testEnv(t)
	for _, cmd := range []string{"serve", "migrate", "snapshot", "healthcheck"} {
		for _, arg := range []string{"-h", "--help", "-nope", "extra"} {
			code, out, errOut := runCmd(t, cmd, arg)
			if code != 2 || out != "" || !strings.Contains(errOut, "usage: butaca "+cmd+"\n\n"+bare[cmd]) {
				t.Errorf("%s %s: exit %d, %q, %q", cmd, arg, code, out, errOut)
			}
		}
	}
	for _, dir := range []string{dataDir, backupDir} {
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Errorf("wrote %v, %v", entries, err)
		}
	}
}

type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) { return 0, errors.New("no space left") }

func TestVersionNotWritten(t *testing.T) {
	var errOut bytes.Buffer
	if code := run(t.Context(), []string{"version"}, fullDisk{}, &errOut); code != 1 || !strings.Contains(errOut.String(), "no space left") {
		t.Errorf("exit %d, %q", code, errOut.String())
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

// An update that fails leaves no snapshot, however often it's tried; one
// that works, if only in part, leaves the snapshot to go back to.
func TestMigrateSnapshots(t *testing.T) {
	_, backupDir := testEnv(t)
	if code, _, errOut := runCmd(t, "migrate"); code != 0 {
		t.Fatal(errOut)
	}
	shipped := db.Migrations
	t.Cleanup(func() { db.Migrations = shipped })
	next := fstest.MapFS{}
	names, err := fs.Glob(shipped, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		b, err := fs.ReadFile(shipped, name)
		if err != nil {
			t.Fatal(err)
		}
		next[name] = &fstest.MapFile{Data: b}
	}
	db.Migrations = next
	file := func(n int, sql string) {
		next[fmt.Sprintf("%04d_update.sql", len(names)+n)] = &fstest.MapFile{Data: []byte(sql)}
	}
	migrated := func(what string, wantCode, wantSnaps int) {
		t.Helper()
		if code, _, errOut := runCmd(t, "migrate"); code != wantCode || strings.Contains(errOut, "removing the snapshot") {
			t.Errorf("%s: %d %s", what, code, errOut)
		}
		snaps, err := db.ListSnapshots(backupDir, time.UTC)
		if err != nil || len(snaps) != wantSnaps {
			t.Errorf("%s left %v (%v), want %d", what, snaps, err, wantSnaps)
		}
		for _, s := range snaps {
			if !s.BeforeUpdate {
				t.Errorf("%s left %s, which Prune takes for any other", what, s.Path)
			}
		}
	}
	file(1, "CREATE TABLE broken(")
	migrated("a broken update", 1, 0)
	file(1, "DROP TABLE provider_cache")
	migrated("an update", 0, 1)
	migrated("nothing to do", 0, 1)
	file(2, "DROP TABLE provider_state")
	file(3, "CREATE TABLE broken(")
	migrated("an update that stops halfway", 1, 2)
	migrated("trying it again", 1, 2)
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

// After a restore cut off before the new database was in place, neither
// serve nor migrate starts an empty library, and restoring again works.
func TestRestoreCutOff(t *testing.T) {
	t.Setenv("TMPDIR", os.TempDir()) // which serve changes
	dataDir, backupDir := testEnv(t)
	if code, _, errOut := runCmd(t, "migrate"); code != 0 {
		t.Fatal(errOut)
	}
	_, out, _ := runCmd(t, "snapshot")
	unmounted := backupDir + ".unmounted"
	if err := os.Rename(backupDir, unmounted); err != nil {
		t.Fatal(err)
	}
	dbPath, aside := filepath.Join(dataDir, "butaca.db"), filepath.Join(dataDir, "replaced-20261024-120000Z")
	if err := errors.Join(os.Mkdir(aside, 0o700), os.Rename(dbPath, filepath.Join(aside, "butaca.db"))); err != nil {
		t.Fatal(err)
	}
	stopped, cancel := context.WithCancel(t.Context())
	cancel() // so that serve ends if it starts
	for _, cmd := range []string{"serve", "migrate"} {
		var errOut bytes.Buffer
		if code := run(stopped, []string{cmd}, io.Discard, &errOut); code != 1 || !strings.Contains(errOut.String(), aside) {
			t.Errorf("%s: %d %q", cmd, code, &errOut)
		}
		// Nor a backup folder: the library had one, on a disk that may not
		// be mounted.
		for _, p := range []string{dbPath, backupDir} {
			if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("%s made %s: %v", cmd, p, err)
			}
		}
	}
	if err := os.Rename(unmounted, backupDir); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := runCmd(t, "restore", strings.TrimSpace(out)); code != 0 {
		t.Fatalf("restore again: %s", errOut)
	}
	if code, out, errOut := runCmd(t, "migrate"); code != 0 || out != "up to date\n" {
		t.Errorf("migrate after that: %d %q %q", code, out, errOut)
	}
}

func TestWriteTable(t *testing.T) {
	var b bytes.Buffer
	writeTable(&b, &db.Result{
		Columns: []string{"id", "title", "score", "cover", "a\tb\nc"},
		Rows: [][]any{
			{int64(1), "Dune", 8.5, []byte{0xca, 0xfe}, nil},
			{int64(22), "two\nlines\tand tab", nil, nil, "x"},
		},
	})
	want := `id  title                score  cover    a\tb\nc` + "\n" +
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
	if err := writeJSON(&b, &db.Result{Columns: []string{"a", "b", "a"}, Rows: [][]any{{int64(1), nil, int64(2)}}}); err == nil || !strings.Contains(err.Error(), `"a"`) || b.Len() > 0 {
		t.Errorf("two columns of one name: %v, %q", err, b.String())
	}
	writeJSON(&b, &db.Result{Columns: []string{"a"}})
	if b.String() != "[]\n" {
		t.Errorf("empty: %q", b.String())
	}
}

// Servers stop at once: a slow request on one doesn't keep another taking
// new ones, nor use up its time.
func TestShutdown(t *testing.T) {
	other := make(chan struct{})
	failed := errors.New("failed")
	err := shutdown(time.Minute, func(ctx context.Context) error {
		select {
		case <-other:
			return failed
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Second):
			return errors.New("the other still listens")
		}
	}, func(context.Context) error { close(other); return nil }, (*remoteMCP)(nil).shutdown)
	if !errors.Is(err, failed) || errors.Is(err, context.DeadlineExceeded) || err.Error() != "failed" {
		t.Errorf("stopping: %v", err)
	}
	err = shutdown(time.Millisecond, func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("one that takes too long: %v", err)
	}
}

// The health check asks where the app listens.
func TestHealthcheckAddresses(t *testing.T) {
	testEnv(t)
	t.Setenv("BUTACA_INSECURE_TCP", "1")
	for _, c := range []struct{ listens, addr string }{
		{"127.0.0.1", "127.0.0.1"}, {"127.0.0.1", ""}, {"127.0.0.1", "0.0.0.0"}, {"127.0.0.2", "127.0.0.2"},
		{"::1", "::1"}, {"127.0.0.1", "::"},
	} {
		ln, err := net.Listen("tcp", net.JoinHostPort(c.listens, "0"))
		if err != nil {
			t.Logf("%s: %v", c.listens, err) // a machine without IPv6
			continue
		}
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Linux takes 0.0.0.0 for this machine; not every system does.
			if host, _, _ := net.SplitHostPort(r.Host); host != c.listens {
				http.Error(w, "asked for "+host, http.StatusBadRequest)
			}
		})}
		go srv.Serve(ln)
		_, port, _ := net.SplitHostPort(ln.Addr().String())
		t.Setenv("BUTACA_ADDR", net.JoinHostPort(c.addr, port))
		if code, _, errOut := runCmd(t, "healthcheck"); code != 0 {
			t.Errorf("listening on %q: exit %d, %s", c.addr, code, errOut)
		}
		srv.Close()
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
		if status != http.StatusOK {
			http.Error(w, "unhealthy: backups", status)
		}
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
	// Docker's health log keeps what the command prints: which check.
	if code, _, errOut := runCmd(t, "healthcheck"); code != 1 || !strings.Contains(errOut, "503 Service Unavailable: unhealthy: backups (") {
		t.Errorf("unhealthy: %d %q", code, errOut)
	}
	srv.Close()
	if code, _, _ := runCmd(t, "healthcheck"); code != 1 {
		t.Errorf("down: %d", code)
	}
}

// Large uploads go to a folder of their own in the data folder, which
// starts without what a crash left there, the data beside it untouched.
func TestUploadDir(t *testing.T) {
	t.Setenv("TMPDIR", os.TempDir()) // put back after
	c := config{DataDir: filepath.Join(t.TempDir(), "data")}
	if err := useUploadDir(c.uploadDir()); err != nil {
		t.Fatal(err)
	}
	f, err := os.CreateTemp("", "multipart-")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := os.WriteFile(c.dbPath(), []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	files := func() []string {
		got, _ := filepath.Glob(filepath.Join(c.DataDir, "upload-tmp", "*"))
		return got
	}
	// Another process starting may yet find this one running.
	if err := useUploadDir(c.uploadDir()); err != nil || !slices.Equal(files(), []string{f.Name()}) {
		t.Errorf("an upload under way: %v, %v; want %s", files(), err, f.Name())
	}
	if err := os.WriteFile(filepath.Join(c.uploadDir(), "multipart-0"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := clearUploads(c.uploadDir()); err != nil || len(files()) != 0 {
		t.Errorf("cleared, there's %v (%v)", files(), err)
	}
	if b, _ := os.ReadFile(c.dbPath()); string(b) != "kept" {
		t.Error("the data beside it is gone")
	}
	if err := useUploadDir(filepath.Join(c.dbPath(), "upload-tmp")); err == nil {
		t.Error("a folder that can't be made is used")
	}
	if err := clearUploads(c.dbPath()); err == nil {
		t.Error("a file is cleared as a folder")
	}
}

func TestServeUsesUploadDir(t *testing.T) {
	t.Setenv("TMPDIR", os.TempDir()) // put back after
	dataDir, backupDir := testEnv(t)
	os.Remove(backupDir) // serve makes it
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	run(ctx, []string{"serve"}, io.Discard, io.Discard) // which ends at once
	if got, want := os.TempDir(), filepath.Join(dataDir, "upload-tmp"); got != want {
		t.Errorf("uploads go to %s, not %s", got, want)
	}
	if _, err := os.Stat(backupDir); err != nil {
		t.Errorf("serve didn't run: %v", err)
	}
}

// A standalone run has nobody to make the backup folder for it.
func TestServeMakesTheBackupFolder(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cfg := config{DataDir: filepath.Join(t.TempDir(), "data"), BackupDir: filepath.Join(t.TempDir(), "state", "backups")}
	var log bytes.Buffer
	serve(ctx, cfg, slog.New(slog.NewTextHandler(&log, nil))) // which ends at once
	if fi, err := os.Stat(cfg.BackupDir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("the backup folder: %v, %v", fi, err)
	}
	const failed = "creating the backup folder"
	if strings.Contains(log.String(), failed) {
		t.Errorf("made, but the log says\n%s", &log)
	}
	// One that can't be made is logged.
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg = config{DataDir: filepath.Join(t.TempDir(), "data"), BackupDir: filepath.Join(file, "backups")}
	serve(ctx, cfg, slog.New(slog.NewTextHandler(&log, nil)))
	if !strings.Contains(log.String(), failed) {
		t.Errorf("not made, but the log says\n%s", &log)
	}
	// Missing later, it may be a disk that isn't mounted.
	cfg.BackupDir = filepath.Join(t.TempDir(), "backups")
	if err := os.WriteFile(cfg.dbPath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	serve(ctx, cfg, slog.New(slog.NewTextHandler(&log, nil)))
	if _, err := os.Stat(cfg.BackupDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("made for a library that had one: %v", err)
	}
}

func TestHealthChecks(t *testing.T) {
	cfg := config{DataDir: t.TempDir(), BackupDir: t.TempDir(), HealthBackupAge: time.Hour, HealthMinFree: 1}
	log := slog.New(slog.DiscardHandler)
	names := func(c config) []string {
		var out []string
		for _, ch := range healthChecks(c, &jobs.Runner{}, log).Checks {
			out = append(out, ch.Name)
		}
		return out
	}
	if got := names(cfg); !slices.Equal(got, []string{"backups", "covers", "disk", "jobs"}) {
		t.Errorf("all on: %q", got)
	}
	cfg.HealthBackupAge, cfg.HealthMinFree = 0, 0
	if got := names(cfg); !slices.Equal(got, []string{"jobs"}) {
		t.Errorf("thresholds 0: %q", got)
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

	// Something listens on it: leave it be, there and working.
	if ln, err := listen("unix:" + path); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Errorf("a second listener on the socket: %v, %v", ln, err)
	}
	if code, _, errOut := runCmd(t, "healthcheck"); code != 0 {
		t.Errorf("healthcheck after a second listener: %d %s", code, errOut)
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

// Every provider is built from its variables and has a display name for
// the add page and settings.
func TestProviderNames(t *testing.T) {
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	cfg, err := loadConfig(func(k string) string {
		for _, p := range registry.Sources {
			if slices.Contains(p.Env, k) {
				return "x"
			}
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	sources := providers(cfg, d, slog.New(slog.DiscardHandler))
	if len(sources) != len(registry.Sources) {
		t.Errorf("%d providers", len(sources))
	}
	p := i18n.For(i18n.Default)
	for i, s := range sources {
		if s.ID() != registry.Sources[i].ID {
			t.Errorf("source %d is %s, its Info says %s", i, s.ID(), registry.Sources[i].ID)
		}
	}
	for _, info := range registry.All {
		if !p.Has("provider." + info.ID) {
			t.Errorf("no message provider.%s", info.ID)
		}
	}
}
