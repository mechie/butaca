package jobs

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db"
)

// RestoreCovers copies the pictures the database at path names from backup
// to dir, which lacks them, and returns how many. The backup also holds
// some that only other snapshots name, which nothing would ever delete
// from dir.
func RestoreCovers(ctx context.Context, path, backup, dir string) (int, error) {
	named, err := pictures(ctx, path)
	if err != nil {
		return 0, err
	}
	return copyCovers(backup, dir, named)
}

// copyCovers copies src's new or changed files into dst (through a
// temporary name): those only has, unless it's nil. Covers are written once
// and never edited, so a size match means unchanged. One it can't copy
// doesn't stop the others.
func copyCovers(src, dst string, only map[string]bool) (copied int, err error) {
	entries, err := readDir(src)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return 0, err
	}
	failed := 0
	for _, e := range entries {
		if !Mirrored(e) {
			continue
		}
		if _, named := lookUp(only, e.Name()); !named && only != nil {
			continue
		}
		did, copyErr := copyNew(e, src, dst)
		if did {
			copied++
		}
		if copyErr != nil {
			failed++
			err = cmp.Or(err, copyErr)
		}
	}
	if err != nil {
		err = fmt.Errorf("%d not copied, the first: %w", failed, err)
	}
	return copied, err
}

// copyNew copies one of src's entries unless dst has it. One deleted since
// src was listed is no error.
func copyNew(e os.DirEntry, src, dst string) (copied bool, err error) {
	from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
	si, err := e.Info()
	if err == nil {
		if di, err := os.Stat(to); err == nil && di.Size() == si.Size() {
			return false, nil
		}
		err = copyFile(from, to)
	}
	if err != nil {
		if _, gone := os.Lstat(from); errors.Is(gone, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// pruneCovers deletes the files of backup that src no longer has, so a
// cover dropped under a provider's terms doesn't live on in the backups,
// but for the users' own that named, asked only when there are any to
// delete, says a snapshot has. If it fails, those it doesn't know stay too:
// they may be the users'.
func pruneCovers(src, backup string, named func() (map[string]bool, error)) (deleted int, err error) {
	entries, err := readDir(src)
	if err != nil {
		return 0, err
	}
	there := map[string]bool{}
	for _, e := range entries {
		there[e.Name()] = Mirrored(e)
	}
	copies, err := readDir(backup)
	if err != nil {
		return 0, err
	}
	copies = slices.DeleteFunc(copies, func(e os.DirEntry) bool { return !e.Type().IsRegular() || there[e.Name()] })
	if len(copies) == 0 {
		return 0, nil
	}
	files, err := named()
	for _, e := range copies {
		own, known := lookUp(files, e.Name())
		if own || !known && err != nil {
			continue
		}
		if rmErr := os.Remove(filepath.Join(backup, e.Name())); rmErr != nil {
			return deleted, errors.Join(err, rmErr)
		}
		deleted++
	}
	return deleted, err
}

// readDir is os.ReadDir, for a folder that may not be there yet.
func readDir(dir string) ([]os.DirEntry, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return entries, err
}

// pictureColumns are the columns that name files of the covers folder.
// own is an SQL condition for the rows whose picture the user uploaded:
// no provider has it, so while a snapshot names it its copy stays, to be
// restored with it. No file is one's own in one snapshot and a provider's
// in another: a custom work drops its cover as it becomes a provider's
// (store.dropCover), and a season, which wouldn't, takes no upload.
// A test fails on a *_path column that isn't here.
var pictureColumns = []struct{ table, column, own string }{
	{"works", "cover_path", "is_custom = 1"},
	{"people", "photo_path", "true"},
	{"steam_games", "cover_path", "false"},
	{"steam_wishlist", "cover_path", "false"},
	{"steam_achievements", "icon_path", "false"},
	{"store_games", "cover_path", "false"},
	{"store_wishes", "cover_path", "false"},
}

// pictures returns the files the database at path names, each with whether
// it's a user's own. The database may be from before some of the columns.
func pictures(ctx context.Context, path string) (map[string]bool, error) {
	d, err := db.OpenReadOnly(ctx, path)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	files := map[string]bool{}
	for _, c := range pictureColumns {
		var there bool
		if err := d.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pragma_table_info(?) WHERE name = ?)`, c.table, c.column).Scan(&there); err != nil {
			return nil, err
		}
		if !there {
			continue
		}
		if err := addFiles(ctx, d, files, `SELECT `+c.column+`, `+c.own+` FROM `+c.table+` WHERE `+c.column+` <> ''`); err != nil {
			return nil, err
		}
	}
	return files, nil
}

func addFiles(ctx context.Context, d *sql.DB, files map[string]bool, query string) error {
	rows, err := d.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var f string
		var own bool
		if err := rows.Scan(&f, &own); err != nil {
			return err
		}
		files[f] = files[f] || own
	}
	return rows.Err()
}

// snapshotPictures is pictures for all the snapshots in dir together. One
// it can't read is an error, returned with what the others name.
func snapshotPictures(ctx context.Context, dir string) (map[string]bool, error) {
	snaps, err := db.ListSnapshots(dir, time.UTC)
	if err != nil {
		return nil, err
	}
	all := map[string]bool{}
	for _, s := range snaps {
		files, readErr := pictures(ctx, s.Path)
		if readErr != nil {
			err = errors.Join(err, fmt.Errorf("which pictures %s needs: %w", s.Path, readErr))
			continue
		}
		for f, own := range files {
			all[f] = all[f] || own
		}
	}
	return all, err
}

// lookUp finds a file, or the cover it is the thumbnail of, in what
// pictures returned.
func lookUp(files map[string]bool, name string) (own, known bool) {
	if own, known = files[name]; !known {
		own, known = files[covers.CoverOf(name)]
	}
	return own, known
}

// Mirrored reports whether the backup takes a file of the covers
// folder: not one still being written.
func Mirrored(e os.DirEntry) bool {
	return e.Type().IsRegular() && !strings.HasPrefix(e.Name(), ".")
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	// On disk before it takes its name, or a power cut could leave a
	// damaged copy that its size says is whole.
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}
