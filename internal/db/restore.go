package db

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
)

// ErrInUse means another connection has the database open: the app is
// running.
var ErrInUse = errors.New("the database is in use: stop the app first")

// Restore replaces the database at dbPath with a copy of snapshot. The
// snapshot is verified first, and the copy is ready before it takes the
// database's place. Nothing is deleted: the current database and its
// companions are moved into a replaced-<time> folder next to it, whose
// path is returned; if the swap fails they are moved back. It refuses with
// ErrInUse while another connection has the database open, and when it
// can't tell because the database doesn't open; force skips that check.
// Remote MCP's sign-in codes in the snapshot expire at once: one exchanged
// since would work again. A snapshot from before they left out the sign-ins
// at stores loses them here.
func Restore(ctx context.Context, snapshot, dbPath string, force bool, now time.Time) (string, error) {
	dbPath, err := behindLinks(dbPath)
	if err != nil {
		return "", err
	}
	if err := Verify(ctx, snapshot); err != nil {
		return "", err
	}
	if !force {
		if err := alone(ctx, dbPath); err != nil {
			return "", err
		}
	}
	tmp, err := copyBeside(ctx, snapshot, dbPath, now)
	if err != nil {
		return "", err
	}
	drop := func() {
		os.Remove(tmp)
		for _, p := range companions(tmp) {
			os.Remove(p)
		}
	}
	err = expireCodes(ctx, tmp, now)
	if err == nil {
		err = Verify(ctx, tmp)
	}
	if err == nil {
		err = dropWAL(tmp)
	}
	if err == nil {
		err = syncFile(tmp)
	}
	var aside string
	if err == nil {
		aside, err = swap(ctx, tmp, dbPath, force, now)
	}
	if err != nil {
		drop()
	}
	return aside, err
}

// asidePrefix starts the name of the folder a restore moves the current
// database into.
const asidePrefix = "replaced-"

// MovedAside is an error when there's no database at dbPath but a folder
// beside it holds the one a restore moved aside: a restore cut off just
// then leaves that, and opening dbPath would start an empty library. It
// names the folder, the latest if there are several.
func MovedAside(dbPath string) error {
	dbPath, err := behindLinks(dbPath)
	if err != nil {
		return err
	}
	if there, err := exists(dbPath); there || err != nil {
		return err
	}
	dir, name := filepath.Dir(dbPath), filepath.Base(dbPath)
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, f := range slices.Backward(files) { // by name, so by time
		if !f.IsDir() || !strings.HasPrefix(f.Name(), asidePrefix) {
			continue
		}
		aside := filepath.Join(dir, f.Name())
		there, err := exists(filepath.Join(aside, name))
		if err != nil {
			return err
		}
		if there {
			return fmt.Errorf("there's no database at %s, but a restore moved one into %s: "+
				"if it was cut off, run it again or move that folder's files back; "+
				"to start an empty library, move the folder elsewhere", dbPath, aside)
		}
	}
	return nil
}

// behindLinks is the file that path leads to through any links, there or
// not: SQLite keeps a database's companions beside that file, not beside a
// link to it. A folder on the way that isn't there is taken for one still
// to be made, as serve may make it for the backups, but nothing leads up
// from it.
func behindLinks(path string) (string, error) {
	real, err := filepath.EvalSymlinks(path)
	if errors.Is(err, os.ErrNotExist) && !filepath.IsAbs(path) {
		if path, err = filepath.Abs(path); err != nil {
			return "", err
		}
		real, err = filepath.EvalSymlinks(path)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return real, err
	}
	// A name at a time, as the system does: ".." is the parent of where a
	// link led, not of the link. It ends, as EvalSymlinks did: links that go
	// round are another error.
	const sep = string(filepath.Separator)
	at, names, missing := sep, strings.Split(path, sep), false
	for len(names) > 0 {
		if missing && names[0] == ".." {
			return "", fmt.Errorf("%s: a link leads up from %s, which isn't there", path, at)
		}
		at, names = filepath.Join(at, names[0]), names[1:]
		f, err := os.Lstat(at)
		if errors.Is(err, os.ErrNotExist) {
			missing = true
			continue
		}
		if err != nil {
			return "", err
		}
		if f.Mode()&os.ModeSymlink == 0 {
			continue
		}
		to, err := os.Readlink(at)
		if err != nil {
			return "", err
		}
		names = append(strings.Split(to, sep), names...)
		if at = filepath.Dir(at); filepath.IsAbs(to) {
			at = sep
		}
	}
	return at, nil
}

// swap puts the database at tmp in the place of the one at dbPath, which
// it moves aside as Restore says. It looks at what is there again: the app
// may have started while tmp was made.
func swap(ctx context.Context, tmp, dbPath string, force bool, now time.Time) (string, error) {
	if !force {
		if err := alone(ctx, dbPath); err != nil {
			return "", err
		}
	}
	var current []string
	for _, p := range append([]string{dbPath}, companions(dbPath)...) {
		there, err := exists(p)
		if err != nil {
			return "", err
		}
		if there {
			current = append(current, p)
		}
	}
	dir := filepath.Dir(dbPath)
	var aside string
	if len(current) > 0 {
		aside = filepath.Join(dir, asidePrefix+now.UTC().Format(snapshotLayout))
		if err := os.Mkdir(aside, 0o700); err != nil {
			return "", err
		}
	}
	for i, p := range current {
		if err := os.Rename(p, filepath.Join(aside, filepath.Base(p))); err != nil {
			return putBack(aside, current[:i], fmt.Errorf("move %s aside: %w", p, err))
		}
	}
	if err := os.Rename(tmp, dbPath); err != nil {
		return putBack(aside, current, err)
	}
	_ = syncFile(dir)
	return aside, nil
}

// putBack undoes a swap that failed with err once it had moved the files
// at moved into aside. If one can't go back, the others stay aside with
// it, as a database without its -wal lacks changes, and it returns aside.
func putBack(aside string, moved []string, err error) (string, error) {
	if aside == "" {
		return "", err
	}
	for i, p := range moved {
		back := os.Rename(filepath.Join(aside, filepath.Base(p)), p)
		if back == nil {
			continue
		}
		err = errors.Join(err, back)
		for _, p := range moved[:i] {
			if again := os.Rename(p, filepath.Join(aside, filepath.Base(p))); again != nil {
				err = errors.Join(err, again)
				break // the rest stay with this one
			}
		}
		return aside, err
	}
	if left := os.Remove(aside); left != nil {
		return aside, errors.Join(err, left)
	}
	return "", err
}

// alone is ErrInUse when another connection has the database at path open.
// Its companions don't say: a crash leaves them, and so does
// having read the database with the app stopped. Only a connection on its
// own can turn WAL mode off, which also puts what they hold into the
// database. It's turned on again, as without it the next to have the
// database open would leave no file to tell by; the exclusive lock keeps
// everyone out until then.
func alone(ctx context.Context, path string) error {
	there, err := exists(path)
	if err != nil {
		return err
	}
	left := false
	for _, p := range companions(path) {
		is, err := exists(p)
		if err != nil {
			return err
		}
		left = left || is
	}
	if !there || !left {
		return nil
	}
	d, err := driver.Open(dsn(path, "mode=rw&_pragma=busy_timeout(1000)&_pragma=locking_mode(exclusive)"))
	if err != nil {
		return err
	}
	defer d.Close()
	var mode string
	err = d.QueryRowContext(ctx, `PRAGMA journal_mode = DELETE`).Scan(&mode)
	if errors.Is(err, sqlite3.BUSY) {
		return ErrInUse
	}
	if err == nil {
		err = d.QueryRowContext(context.WithoutCancel(ctx), `PRAGMA journal_mode = WAL`).Scan(&mode)
	}
	if err != nil {
		return fmt.Errorf("can't tell whether the current database is in use (-force replaces it anyway): %w", err)
	}
	return nil
}

// companions are the files SQLite may keep beside the database at path. A
// journal or -wal goes with the database it was written for: it would
// corrupt another.
func companions(path string) []string {
	return []string{path + "-wal", path + "-shm", path + "-journal"}
}

// exists tells a missing file from one that can't be looked at.
func exists(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// dropWAL deletes the -wal and -shm files that reading the closed
// database at path left behind. The last to write to it should have put
// everything in the database itself; if not, that is an error.
func dropWAL(path string) error {
	fi, err := os.Stat(path + "-wal")
	if err == nil && fi.Size() > 0 {
		return fmt.Errorf("%s-wal still holds changes", path)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	os.Remove(path + "-wal")
	os.Remove(path + "-shm")
	return nil
}

// expireCodes ends the unredeemed remote MCP sign-in codes in the
// database at path, if it has them (older schemas don't).
func expireCodes(ctx context.Context, path string, now time.Time) error {
	d, err := Open(ctx, path)
	if err != nil {
		return err
	}
	defer d.Close()
	has, err := hasTable(ctx, d, "oauth_codes")
	if err != nil || !has {
		return err
	}
	_, err = d.ExecContext(ctx, `UPDATE oauth_codes SET expires_at = min(expires_at, ?)`, Time(now))
	return err
}

// copyBeside copies the database at src, with what its -wal holds but not
// the sign-ins at stores, into a file of its own next to path, and returns
// its name.
func copyBeside(ctx context.Context, src, path string, now time.Time) (string, error) {
	in, err := driver.Open(dsn(src, "mode=ro"))
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".restore-*.tmp")
	if err != nil {
		return "", err
	}
	if err = out.Close(); err == nil {
		err = copySignedOut(ctx, in, path, out.Name(), now)
	}
	if err != nil {
		os.Remove(out.Name())
		return "", fmt.Errorf("copy %s: %w", src, err)
	}
	return out.Name(), nil
}
