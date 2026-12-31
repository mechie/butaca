// Package db opens Butaca's SQLite database, applies migrations and takes
// snapshots.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"

	"github.com/mechie/butaca/internal/titles"
)

// ApplicationID is written to the database header by the first migration,
// so a snapshot can be recognised as a Butaca database ("BTCA").
const ApplicationID = 0x42544341

// TimeLayout is how the schema stores times: UTC text, so that times
// compare as strings.
const TimeLayout = "2006-01-02T15:04:05Z"

// Time formats t as the schema stores times.
func Time(t time.Time) string { return t.UTC().Format(TimeLayout) }

// rwParams is the connection setup for the app's own pool. _txlock=immediate
// plus busy_timeout means concurrent writers queue instead of failing with
// SQLITE_BUSY. Pragmas run in order, so busy_timeout comes first: setting
// journal_mode needs a lock and would otherwise fail at once if another
// connection holds one.
const rwParams = "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_txlock=immediate"

// roParams is the connection setup for read-only access to a live database.
const roParams = "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)"

func dsn(path, params string) string {
	u := url.URL{Scheme: "file", OmitHost: true, Path: path, RawQuery: params}
	return u.String()
}

// modeOf has the -wal and journals beside the database at path, which hold
// what was last written, be for the same accounts as it is: the driver
// makes them for everyone (as it does the -shm, which holds no data).
func modeOf(path string) string {
	return "&modeof=" + strings.ReplaceAll(url.QueryEscape(path), "+", "%20")
}

// Open opens the database read-write, creating it if needed.
func Open(ctx context.Context, path string) (*sql.DB, error) {
	// SQLite would let every account on the host read a new one (0644), as
	// snapshots don't. An empty file is a new database to it, and any
	// trouble making one is for it to report.
	if f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o600); err == nil {
		f.Close()
	}
	db, err := driver.Open(dsn(path, rwParams+modeOf(path)), Functions)
	if err != nil {
		return nil, err
	}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return db, nil
}

// Functions adds the SQL functions the app's queries call to a
// connection:
//
//   - holds(text, search): whether text holds what someone typed into a
//     list's search (titles.NewSearch);
//   - holds_phrase(text, phrase): whether it holds the words together
//     (titles.NewPhrase);
//   - same_but_case(text, title): whether it's that title or name but for
//     its capitals (titles.Caseless);
//   - same_title(text, title): whether it's that title or name, however
//     it's typed (titles.Same).
//
// All are 0 for a NULL text.
// Only queries may call them, not the schema: a snapshot must open in any
// SQLite.
func Functions(c *sqlite3.Conn) error {
	find := func(name string, read func(string) func(string) bool) error {
		return c.CreateFunction(name, 2, sqlite3.DETERMINISTIC|sqlite3.DIRECTONLY, func(ctx sqlite3.Context, arg ...sqlite3.Value) {
			// The search is the same on every row: read once per statement.
			in, ok := ctx.GetAuxData(1).(func(string) bool)
			if !ok {
				in = read(arg[1].Text())
				ctx.SetAuxData(1, in)
			}
			ctx.ResultBool(arg[0].Type() != sqlite3.NULL && in(arg[0].Text()))
		})
	}
	return errors.Join(
		find("holds", func(q string) func(string) bool { return titles.NewSearch(q).In }),
		find("holds_phrase", func(q string) func(string) bool { return titles.NewPhrase(q).In }),
		find("same_but_case", func(q string) func(string) bool {
			q = titles.Caseless(q)
			return func(title string) bool { return titles.Caseless(title) == q }
		}),
		find("same_title", titles.Same),
	)
}

// Optimize refreshes the query planner's statistics (sqlite_stat1) of
// tables that have none or have grown a lot since: without them, SQLite
// may join through a whole library to find a few rows. Cheap enough to
// run at startup and daily, as SQLite advises for long-lived processes.
func Optimize(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `PRAGMA optimize=0x10002`)
	return err
}

// OpenReadOnly opens an existing database for queries only. Besides mode=ro
// and query_only, every connection refuses ATTACH (which read-only mode
// still allows, and which can create files or read other databases) and is
// limited by an authorizer to reading.
func OpenReadOnly(ctx context.Context, path string) (*sql.DB, error) {
	db, err := driver.Open(dsn(path, roParams+modeOf(path)), func(c *sqlite3.Conn) error {
		return errors.Join(Functions(c), hardenReadOnly(c))
	})
	if err != nil {
		return nil, err
	}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s read-only: %w", path, err)
	}
	return db, nil
}

// OpenImmutable opens a SQLite file that isn't Butaca's (an import's
// source, untrusted) for reading only, hardened as OpenReadOnly, and
// immutable: SQLite takes no locks and creates nothing next to it (no
// -journal, -wal or -shm), so the file is never touched.
func OpenImmutable(ctx context.Context, path string) (*sql.DB, error) {
	db, err := driver.Open(dsn(path, "mode=ro&immutable=1&_pragma=query_only(1)"), hardenReadOnly)
	if err != nil {
		return nil, err
	}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s read-only: %w", path, err)
	}
	return db, nil
}

func hardenReadOnly(c *sqlite3.Conn) error {
	c.Limit(sqlite3.LIMIT_ATTACHED, 0)
	return c.SetAuthorizer(readOnlyAuthorizer)
}

// readOnlyPragmas may be called with an argument on a read-only connection;
// all of them only report. Any other pragma with an argument is a write.
var readOnlyPragmas = map[string]bool{
	"foreign_key_check": true,
	"foreign_key_list":  true,
	"index_info":        true,
	"index_list":        true,
	"index_xinfo":       true,
	"integrity_check":   true,
	"quick_check":       true,
	"table_info":        true,
	"table_list":        true,
	"table_xinfo":       true,
}

// sideEffectPragmas do work even without an argument.
var sideEffectPragmas = map[string]bool{
	"incremental_vacuum": true,
	"optimize":           true,
	"shrink_memory":      true,
	"wal_checkpoint":     true,
}

// readOnlyAuthorizer allows reading tables (but what users sign in to
// stores with, which works elsewhere), calling functions and read-only
// pragmas, and denies everything else (writes, DDL, ATTACH/DETACH, ...).
func readOnlyAuthorizer(action sqlite3.AuthorizerActionCode, name3rd, name4th, _, _ string) sqlite3.AuthorizerReturnCode {
	switch action {
	case sqlite3.AUTH_READ:
		if name3rd == "store_accounts" && name4th == "secret" {
			return sqlite3.AUTH_DENY
		}
		return sqlite3.AUTH_OK
	case sqlite3.AUTH_SELECT, sqlite3.AUTH_FUNCTION,
		sqlite3.AUTH_RECURSIVE, sqlite3.AUTH_TRANSACTION, sqlite3.AUTH_SAVEPOINT:
		return sqlite3.AUTH_OK
	case sqlite3.AUTH_PRAGMA:
		name3rd = strings.ToLower(name3rd)
		if sideEffectPragmas[name3rd] {
			return sqlite3.AUTH_DENY
		}
		if name4th == "" || readOnlyPragmas[name3rd] {
			return sqlite3.AUTH_OK
		}
	}
	return sqlite3.AUTH_DENY
}
