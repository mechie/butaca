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
// -wal/-shm files exist. Remote MCP's sign-in codes in the snapshot
// expire at once: one exchanged since would work again.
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
	if err := expireCodes(ctx, dbPath, now); err != nil {
		return aside, err
	}
	return aside, Verify(ctx, dbPath)
}

// expireCodes ends the unredeemed remote MCP sign-in codes in the
// database at path, if it has them (older schemas don't).
func expireCodes(ctx context.Context, path string, now time.Time) error {
	d, err := Open(ctx, path)
	if err != nil {
		return err
	}
	defer d.Close()
	var has int
	if err := d.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = 'oauth_codes'`).Scan(&has); err != nil || has == 0 {
		return err
	}
	_, err = d.ExecContext(ctx, `UPDATE oauth_codes SET expires_at = min(expires_at, ?)`, Time(now))
	return err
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
