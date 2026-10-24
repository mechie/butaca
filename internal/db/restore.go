package db

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// ErrInUse means the database has -wal or -shm files next to it, so the app
// is probably running (SQLite removes them when the last connection closes
// cleanly).
var ErrInUse = errors.New("database looks in use (it has -wal/-shm files): stop the app first, or force if it crashed")

// Restore replaces the database at dbPath with a copy of snapshot. The
// snapshot is verified first. Nothing is deleted: the current database and
// its -wal/-shm files are moved into a replaced-<time> folder next to it,
// whose path is returned. Unless force is set, it refuses to run while
// -wal/-shm files exist.
func Restore(ctx context.Context, snapshot, dbPath string, force bool, now time.Time) (string, error) {
	if err := Verify(ctx, snapshot); err != nil {
		return "", err
	}
	companions := []string{dbPath, dbPath + "-wal", dbPath + "-shm"}
	if !force {
		for _, p := range companions[1:] {
			if _, err := os.Stat(p); err == nil {
				return "", ErrInUse
			}
		}
	}

	dir := filepath.Dir(dbPath)
	tmp := dbPath + ".restore.tmp"
	if err := copyFile(snapshot, tmp); err != nil {
		os.Remove(tmp)
		return "", err
	}

	var aside string
	for _, p := range companions {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if aside == "" {
			aside = filepath.Join(dir, "replaced-"+now.Format(snapshotLayout))
			if err := os.Mkdir(aside, 0o700); err != nil {
				os.Remove(tmp)
				return "", err
			}
		}
		if err := os.Rename(p, filepath.Join(aside, filepath.Base(p))); err != nil {
			os.Remove(tmp)
			return aside, fmt.Errorf("move %s aside: %w", p, err)
		}
	}
	if err := os.Rename(tmp, dbPath); err != nil {
		return aside, err
	}
	_ = syncFile(dir)
	return aside, Verify(ctx, dbPath)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
