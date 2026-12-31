package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
)

// setup is a way to lay out Butaca's folders, made in a test's own folder.
type setup struct {
	name          string
	dirs          []string
	links         [][2]string // where, to what
	data, backups string      // the settings
	library       string      // where the database is, through any links
}

// setups are the ones Butaca supports. TestSetups does with each what its
// owner would: another one is a line here.
var setups = []setup{
	{name: "ordinary folders", dirs: []string{"data", "backups"},
		data: "data", backups: "backups", library: "data/butaca.db"},
	{name: "folders not made yet",
		data: "srv/data", backups: "state/backups", library: "srv/data/butaca.db"},
	{name: "a linked data folder", dirs: []string{"disk/data", "backups"}, links: [][2]string{{"data", "/disk/data"}},
		data: "data", backups: "backups", library: "disk/data/butaca.db"},
	{name: "a data folder linked by a relative path", dirs: []string{"disk/data", "home", "backups"}, links: [][2]string{{"home/data", "../disk/data"}},
		data: "home/data", backups: "backups", library: "disk/data/butaca.db"},
	{name: "a linked folder above both", dirs: []string{"disk/data", "disk/backups"}, links: [][2]string{{"home", "/disk"}},
		data: "home/data", backups: "home/backups", library: "disk/data/butaca.db"},
	{name: "a linked database file", dirs: []string{"data", "disk", "backups"}, links: [][2]string{{"data/butaca.db", "/disk/library.db"}},
		data: "data", backups: "backups", library: "disk/library.db"},
	{name: "backups on another disk", dirs: []string{"data", "disk/backups"}, links: [][2]string{{"backups", "/disk/backups"}},
		data: "data", backups: "backups", library: "data/butaca.db"},
	{name: "settings that go up from a linked folder", dirs: []string{"disk/app", "home"}, links: [][2]string{{"home/app", "/disk/app"}},
		data: "home/app/../data", backups: "home/app/../backups/", library: "home/data/butaca.db"},
}

// TestSetups starts Butaca, backs up, restores and starts again in every
// setup, then again after a restore cut off with the backups' disk not
// mounted: the library is always the one file, where it was.
func TestSetups(t *testing.T) {
	for _, s := range setups {
		t.Run(s.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			in := func(path string) string { return root + "/" + path }
			for _, dir := range s.dirs {
				if err := os.MkdirAll(in(dir), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			links := map[string]string{}
			for _, l := range s.links {
				to := l[1]
				if filepath.IsAbs(to) {
					to = root + to
				}
				if err := os.Symlink(to, in(l[0])); err != nil {
					t.Fatal(err)
				}
				links[in(l[0])] = to
			}
			sock, err := os.MkdirTemp("", "butaca") // a socket's path is short
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(sock)
			t.Setenv("TMPDIR", os.TempDir()) // which serve changes
			t.Setenv("BUTACA_ADDR", "unix:"+sock+"/s")
			t.Setenv("BUTACA_DATA_DIR", in(s.data))
			t.Setenv("BUTACA_BACKUP_DIR", in(s.backups))
			library, backups := in(s.library), filepath.Clean(in(s.backups))

			do := func(args ...string) string {
				t.Helper()
				code, out, errOut := runCmd(t, args...)
				if code != 0 {
					t.Fatalf("%v: %d %s", args, code, errOut)
				}
				return strings.TrimSpace(out)
			}
			add := func(name string) {
				t.Helper()
				d, err := db.Open(t.Context(), library)
				if err != nil {
					t.Fatal(err)
				}
				defer d.Close()
				if _, err := d.ExecContext(t.Context(), `INSERT INTO users (display_name, auth_subject) VALUES (?1, ?1)`, name); err != nil {
					t.Fatal(err)
				}
			}
			holds := func(when string, want ...string) {
				t.Helper()
				out := do("sql", "-json", "SELECT json_group_array(display_name ORDER BY id) AS names FROM users")
				if names := `["` + strings.Join(want, `","`) + `"]`; !strings.Contains(strings.ReplaceAll(out, `\`, ""), names) {
					t.Fatalf("%s, the library holds %s, want %s", when, out, names)
				}
			}

			stop := start(t)
			// The first start backs up on its own, and would prune one of ours
			// made meanwhile.
			for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if made, err := filepath.Glob(filepath.Join(backups, "*.sqlite3")); err != nil || len(made) > 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("no snapshot in %s", backups)
				}
			}
			add("Alex")
			snap, _, _ := strings.Cut(do("snapshot"), "\n") // then what it pruned
			if filepath.Dir(snap) != backups {
				t.Errorf("the snapshot is %s, want it in %s", snap, backups)
			}
			add("Sam")
			holds("with one more than the snapshot", "Alex", "Sam")
			if code, _, errOut := runCmd(t, "restore", filepath.Base(snap)); code != 1 || !strings.Contains(errOut, db.ErrInUse.Error()) {
				t.Errorf("restoring while it runs: %d %s", code, errOut)
			}
			stop()
			if out := do("restore", filepath.Base(snap)); !strings.Contains(out, "moved to "+filepath.Join(filepath.Dir(library), "replaced-")) {
				t.Errorf("restore: %s", out)
			}
			start(t)()
			holds("restored", "Alex")

			// A restore cut off before the new database was in place: neither
			// command starts an empty library, nor makes a backup folder, as
			// the library's may be on a disk that isn't mounted.
			aside := filepath.Join(filepath.Dir(library), "replaced-99991231-120000Z")
			files, err := filepath.Glob(library + "*") // with those SQLite keeps beside it
			if err := errors.Join(err, os.Mkdir(aside, 0o700), os.Rename(backups, backups+".unmounted")); err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				if err := os.Rename(f, filepath.Join(aside, filepath.Base(f))); err != nil {
					t.Fatal(err)
				}
			}
			stopped, cancel := context.WithCancel(t.Context())
			cancel() // so that serve ends if it starts
			for _, cmd := range []string{"serve", "migrate"} {
				var errOut bytes.Buffer
				if code := run(stopped, []string{cmd}, io.Discard, &errOut); code != 1 || !strings.Contains(errOut.String(), aside) {
					t.Errorf("%s: %d %q", cmd, code, &errOut)
				}
				for _, p := range []string{library, backups} {
					if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("%s made %s: %v", cmd, p, err)
					}
				}
			}
			if err := os.Rename(backups+".unmounted", backups); err != nil {
				t.Fatal(err)
			}
			do("restore", snap)
			start(t)()
			holds("restored again", "Alex")

			for link, to := range links {
				if got, err := os.Readlink(link); got != to || err != nil {
					t.Errorf("%s leads to %q now, not %q: %v", link, got, to, err)
				}
			}
			// Nothing was left where the library isn't.
			var found []string
			if err := filepath.WalkDir(root, func(path string, f fs.DirEntry, err error) error {
				if err == nil && f.Type().IsRegular() && strings.HasSuffix(path, ".db") && !strings.Contains(path, "/replaced-") {
					found = append(found, path)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(found, []string{library}) {
				t.Errorf("databases at %v, want %s alone", found, library)
			}
		})
	}
}

// start runs serve until stop, once it answers as healthy.
func start(t *testing.T) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	var errOut bytes.Buffer
	ended := make(chan int, 1)
	go func() { ended <- run(ctx, []string{"serve"}, io.Discard, &errOut) }()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		select {
		case code := <-ended:
			t.Fatalf("serve ended: %d %s", code, &errOut)
		default:
		}
		code, _, why := runCmd(t, "healthcheck")
		if code == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("serve isn't healthy: %s", why)
		}
	}
	return func() {
		t.Helper()
		cancel()
		if code := <-ended; code != 0 {
			t.Fatalf("serve: %d %s", code, &errOut)
		}
	}
}

// A relative data or backup folder is refused by every command that reads
// the settings, before it makes anything.
func TestRelativeFolders(t *testing.T) {
	for _, name := range []string{"BUTACA_DATA_DIR", "BUTACA_BACKUP_DIR"} {
		for _, dir := range []string{"data", "./data", "../data", "~/data"} {
			testEnv(t)
			wd := filepath.Join(t.TempDir(), "app")
			if err := os.Mkdir(wd, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Chdir(wd)
			t.Setenv(name, dir)
			for _, cmd := range []string{"serve", "migrate", "snapshot", "restore", "sql", "export", "import", "mcp", "healthcheck"} {
				want := "butaca: " + name + `: want a full path, starting with /, not "` + dir + "\"\n"
				if code, _, errOut := runCmd(t, cmd); code != 2 || errOut != want {
					t.Errorf("%s with %s=%s: %d %q, want %q", cmd, name, dir, code, errOut, want)
				}
			}
			if made, err := filepath.Glob(filepath.Join(filepath.Dir(wd), "*", "*")); err != nil || len(made) > 0 {
				t.Errorf("made %v, %v", made, err)
			}
		}
	}
}

// From a folder reached through a link, a file named by a relative path is
// the one other programs see, not one beside the link.
func TestRelativeFileFromLinkedFolder(t *testing.T) {
	testEnv(t)
	root := t.TempDir()
	real, home := filepath.Join(root, "real"), filepath.Join(root, "home")
	if err := errors.Join(os.MkdirAll(filepath.Join(real, "app"), 0o700), os.Mkdir(home, 0o700),
		os.Symlink(filepath.Join(real, "app"), filepath.Join(home, "app"))); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := runCmd(t, "migrate"); code != 0 {
		t.Fatal(errOut)
	}
	_, out, _ := runCmd(t, "snapshot")
	if err := os.Rename(strings.TrimSpace(out), filepath.Join(home, "s.sqlite3")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "s.sqlite3"), []byte("not a snapshot"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(home, "app"))
	if code, out, _ := runCmd(t, "restore", "../s.sqlite3"); code != 1 {
		t.Errorf("restored another file than the one named: %s", out)
	}
	if code, out, _ := runCmd(t, "sql", "-db", "../s.sqlite3", "SELECT 1"); code != 1 {
		t.Errorf("read another file than the one named: %s", out)
	}
}
