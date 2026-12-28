package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3/driver"
)

// NoSignIn stands in store_accounts.secret for what a user signed in to a
// store with, once a snapshot has left it out: the account stays, signed
// out. No store gives a secret with spaces.
const NoSignIn = "left out of the backup"

// publicSecrets are the stores whose secret is none, so that snapshots keep
// it: GOG's is the name of a public profile. Any other store's is left out.
const publicSecrets = `'gog'`

// signOutStores takes what users sign in to stores with out of d, a copy of
// the database, if it has any (older schemas don't).
func signOutStores(ctx context.Context, d *sql.DB, now time.Time) error {
	has, err := hasTable(ctx, d, "store_accounts")
	if err != nil || !has {
		return err
	}
	// secret <> … is also false for NULL: no account, only a file's games.
	_, err = d.ExecContext(ctx, `UPDATE store_accounts SET secret = ?1, signed_out_at = coalesce(signed_out_at, ?2)
		WHERE secret <> ?1 AND service NOT IN (`+publicSecrets+`)`, NoSignIn, Time(now))
	return err
}

func hasTable(ctx context.Context, d *sql.DB, name string) (has bool, err error) {
	err = d.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sqlite_schema WHERE type = 'table' AND name = ?)`, name).Scan(&has)
	return has, err
}

// copySignedOut writes a copy of d to path, an empty file, without what
// users sign in to stores with. That is taken out of a first copy, in a
// file next to beside, the live database. path's is then made from it:
// SQLite leaves what a row held in the file until something else needs the
// space, and secure_delete misses some of it.
func copySignedOut(ctx context.Context, d *sql.DB, beside, path string, now time.Time) error {
	first, err := firstCopy(ctx, d, beside)
	if err != nil {
		return err
	}
	defer func() {
		os.Remove(first)
		for _, p := range companions(first) {
			os.Remove(p)
		}
	}()
	c, err := driver.Open(dsn(first, "mode=rw"+modeOf(first)))
	if err != nil {
		return err
	}
	defer c.Close()
	if err := signOutStores(ctx, c, now); err != nil {
		return fmt.Errorf("leaving out the sign-ins at stores: %w", err)
	}
	if _, err := c.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		return fmt.Errorf("vacuum into %s: %w", path, err)
	}
	return nil
}

// firstCopySuffix ends the names of copySignedOut's first copies, after the
// database's name and a random part.
const firstCopySuffix = ".snapshot.tmp"

// firstCopy writes a copy of d into a file of its own next to live, and
// returns its name. It removes those a crash left.
func firstCopy(ctx context.Context, d *sql.DB, live string) (string, error) {
	dir, name := filepath.Dir(live), filepath.Base(live)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, name+".*"+firstCopySuffix)
	if err != nil {
		return "", err
	}
	now, err := f.Stat() // by the files' own clock, which isn't always this one's
	if err = errors.Join(err, f.Close()); err == nil {
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), name+".") || !strings.Contains(e.Name(), firstCopySuffix) {
				continue
			}
			if info, err := e.Info(); err == nil && now.ModTime().Sub(info.ModTime()) > staleTmpAge {
				os.Remove(filepath.Join(dir, e.Name()))
			}
		}
		_, err = d.ExecContext(ctx, `VACUUM INTO ?`, f.Name())
	}
	if err != nil {
		os.Remove(f.Name())
		return "", fmt.Errorf("copy the database beside it: %w", err)
	}
	return f.Name(), nil
}

// fileOf is the file d is in.
func fileOf(ctx context.Context, d *sql.DB) (path string, err error) {
	err = d.QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path)
	if err == nil && path == "" {
		err = errors.New("a database in memory has no snapshots")
	}
	return path, err
}
