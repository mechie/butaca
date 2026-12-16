package db

import (
	"context"
	"database/sql"
	"time"

	"github.com/ncruces/go-sqlite3/driver"
)

// Changes tells when a database has changed, so that what was read from
// it can be kept until then: Version returns a new value after any
// commit, by this process's pool or by another process (an import run
// beside the server). It asks PRAGMA data_version on a read-only
// connection of its own, which changes whenever a connection other than
// the asking one commits; this one never writes, so every commit counts.
type Changes struct {
	db   *sql.DB
	turn chan struct{} // holds one token while a Version or Close runs
	conn *sql.Conn
	n    int64 // connections taken so far
}

// versionTimeout bounds one Version's wait for its turn, and then its
// query, past the connection's busy_timeout.
const versionTimeout = 10 * time.Second

// Version is the state of the database as Changes last saw it. Two
// Versions are equal only if nothing was committed between them.
type Version struct {
	conn int64 // which of Changes's connections read data (their counts aren't comparable)
	data int64 // that connection's data_version
}

// WatchChanges watches the database at path, which must exist.
func WatchChanges(ctx context.Context, path string) (*Changes, error) {
	d, err := driver.Open(dsn(path, roParams), hardenReadOnly)
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	c := &Changes{db: d, turn: make(chan struct{}, 1)}
	if _, err := c.Version(ctx); err != nil {
		d.Close()
		return nil, err
	}
	return c, nil
}

// Version returns the database's state now. Read it before reading what
// is to be kept: whatever commits after that changes the next Version.
// It errs if the database can't be asked, and the next call starts over
// on a new connection, whose Versions differ from the old one's.
func (c *Changes) Version(ctx context.Context) (Version, error) {
	// Requests take turns on the one connection. One that gives up while
	// waiting leaves the line (and counts without it); one whose turn
	// came is not cut short: the connection serves every request, so one
	// request giving up must not close it (and with it every kept count),
	// though a stuck database still gives up.
	if err := c.wait(ctx); err != nil {
		return Version{}, err
	}
	defer func() { <-c.turn }()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), versionTimeout)
	defer cancel()
	if c.conn == nil {
		conn, err := c.db.Conn(ctx)
		if err != nil {
			return Version{}, err
		}
		c.conn = conn
		c.n++
	}
	v := Version{conn: c.n}
	if err := c.conn.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&v.data); err != nil {
		c.conn.Close()
		c.conn = nil
		return Version{}, err
	}
	return v, nil
}

// wait takes the turn: at once if it's free, even for a request that has
// given up, else when it frees, unless the request gives up or waits
// versionTimeout first.
func (c *Changes) wait(ctx context.Context) error {
	select {
	case c.turn <- struct{}{}:
		return nil
	default:
	}
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	select {
	case c.turn <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close closes the connection.
func (c *Changes) Close() error {
	c.turn <- struct{}{}
	defer func() { <-c.turn }()
	if c.conn != nil {
		c.conn.Close()
		c.conn = nil
	}
	return c.db.Close()
}
