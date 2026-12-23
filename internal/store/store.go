// Package store reads and writes Butaca's data. Every Store method takes
// the acting user and only touches that user's rows (works are shared), so
// an ID from a URL can't reach someone else's data; Shared holds what no
// user owns, for background jobs. Writes run in one
// transaction each; the database's triggers add the change log.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/mechie/butaca/internal/db"
)

// Store is the data layer over an open database, acting for one user:
// every method takes the user's ID and touches only what's theirs (or
// shared works through their entries).
type Store struct {
	DB *sql.DB
	// Changes, when set, lets Waiting keep a user's counts until the
	// database changes; nil counts them each time.
	Changes *db.Changes
	waiting waitingCache
}

// Shared reads and writes what is no one user's: the catalog of provider
// works, the collections that come from provider series, and the users
// themselves. Its methods take no user ID, for the background jobs and
// for the few request handlers that pass it only IDs the store gave them
// (a work they just added or refreshed, the signed-in login).
type Shared struct {
	DB *sql.DB
}

// ErrNotFound means the row doesn't exist, is deleted, or belongs to
// another user.
var ErrNotFound = errors.New("not found")

// A ValidationError is a problem with user input; Field names the form
// field and Msg is a message ID.
type ValidationError struct {
	Field, Msg string
}

func (e *ValidationError) Error() string { return e.Field + ": " + e.Msg }

func invalid(field, msg string) error { return &ValidationError{Field: field, Msg: msg} }

// MaxNotes is how many characters a note can hold.
const MaxNotes = 10_000

// MaxPeople is how many people one field can name, and how many aliases
// a person can have.
const MaxPeople = 100

func checkPeople(field string, names []string) error {
	if len(names) > MaxPeople {
		return invalid(field, "error.people_many")
	}
	return nil
}

func checkNotes(notes string) error {
	if utf8.RuneCountInString(notes) > MaxNotes {
		return invalid("notes", "error.notes_long")
	}
	return nil
}

// nowSQL is the current UTC time in the schema's timestamp format.
const nowSQL = `strftime('%Y-%m-%dT%H:%M:%SZ', 'now')`

// tsLayout formats a time as the database's UTC timestamps.
const tsLayout = db.TimeLayout

var (
	WorkTypes   = []string{"movie", "show", "book", "comic", "game", "podcast", "live_event", "board_game", "other"}
	Statuses    = []string{"in_progress", "paused", "done", "dropped"}
	Completions = []string{"beaten", "100%", "endless"}
)

func (s *Store) tx(ctx context.Context, fn func(*sql.Tx) error) error { return inTx(ctx, s.DB, fn) }

func (s *Shared) tx(ctx context.Context, fn func(*sql.Tx) error) error { return inTx(ctx, s.DB, fn) }

// q is what a method reads and writes through: the transaction ctx
// carries (withTx), else the database.
func (s *Store) q(ctx context.Context) querier { return conn(ctx, s.DB) }

func (s *Shared) q(ctx context.Context) querier { return conn(ctx, s.DB) }

func conn(ctx context.Context, db *sql.DB) querier {
	if tx, ok := ctx.Value(txKey{}).(*sql.Tx); ok {
		return tx
	}
	return db
}

type txKey struct{}

// withTx runs fn in one transaction that every Store and Shared method
// called with fn's context joins, so they commit or roll back together.
func withTx(ctx context.Context, db *sql.DB, fn func(ctx context.Context, tx *sql.Tx) error) error {
	if tx, ok := ctx.Value(txKey{}).(*sql.Tx); ok {
		return fn(ctx, tx)
	}
	return inTx(ctx, db, func(tx *sql.Tx) error { return fn(context.WithValue(ctx, txKey{}, tx), tx) })
}

// Together runs fn in one transaction that every Store and Shared method
// called with fn's context joins, so that what fn reads can't change
// before it writes. An error from fn rolls everything back.
func (s *Shared) Together(ctx context.Context, fn func(ctx context.Context) error) error {
	return withTx(ctx, s.DB, func(ctx context.Context, _ *sql.Tx) error { return fn(ctx) })
}

func inTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	if tx, ok := ctx.Value(txKey{}).(*sql.Tx); ok {
		return fn(tx)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// mustAffect turns "no row matched" into ErrNotFound.
// notFound is err, with no rows as ErrNotFound.
func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func mustAffect(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func nullString(s string) any {
	if s = strings.TrimSpace(s); s == "" {
		return nil
	}
	return s
}

func nullInt(i int) any {
	if i == 0 {
		return nil
	}
	return i
}

func nullID(i int64) any {
	if i == 0 {
		return nil
	}
	return i
}

func nullFloat(f float64) any {
	if f == 0 {
		return nil
	}
	return f
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// placeholders returns "?, ?, ?" for n arguments.
func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

// Window is the part of a long list a page shows: Limit rows after the
// first Offset. A zero Limit is all of them.
type Window struct {
	Offset, Limit int
}

// sql is w's LIMIT clause and its arguments.
func (w Window) sql() (string, []any) {
	if w.Limit <= 0 {
		return "", nil
	}
	return ` LIMIT ? OFFSET ?`, []any{w.Limit, w.Offset}
}

// likeAny is a LIKE pattern finding q anywhere, its wildcards taken
// literally (ESCAPE '\').
func likeAny(q string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
}

// User is a person signed in through Tailscale.
type User struct {
	ID          int64
	DisplayName string
	Login       string
	Locale      string // "" = from the browser
	Theme       string // "light", "dark", or "" to follow the device
}

// EnsureUser returns the user with this login, creating it on first
// sight, and keeps the display name in step with Tailscale's.
func (s *Shared) EnsureUser(ctx context.Context, login, name string) (User, error) {
	var u User
	err := s.tx(ctx, func(tx *sql.Tx) (err error) {
		u, err = userFor(ctx, tx, login, name, true)
		return err
	})
	return u, err
}

// userFor returns the user with this login, creating it named name (or
// after the login, for "") on first sight. rename keeps an existing
// user's display name in step with name.
func userFor(ctx context.Context, tx *sql.Tx, login, name string, rename bool) (User, error) {
	if name == "" {
		name, _, _ = strings.Cut(login, "@")
	}
	var u User
	var locale, theme sql.NullString
	err := tx.QueryRowContext(ctx,
		`SELECT id, display_name, auth_subject, locale, theme FROM users WHERE auth_subject = ?`, login).
		Scan(&u.ID, &u.DisplayName, &u.Login, &locale, &theme)
	u.Locale, u.Theme = locale.String, theme.String
	if errors.Is(err, sql.ErrNoRows) {
		res, err := tx.ExecContext(ctx, `INSERT INTO users (display_name, auth_subject) VALUES (?, ?)`, name, login)
		if err != nil {
			return User{}, err
		}
		u = User{DisplayName: name, Login: login}
		u.ID, err = res.LastInsertId()
		return u, err
	}
	if err != nil {
		return User{}, err
	}
	if rename && u.DisplayName != name {
		u.DisplayName = name
		_, err = tx.ExecContext(ctx, `UPDATE users SET display_name = ?, updated_at = `+nowSQL+` WHERE id = ?`, name, u.ID)
	}
	return u, err
}

// SetLocale stores the user's language; "" goes back to the browser's.
func (s *Store) SetLocale(ctx context.Context, userID int64, locale string) error {
	return mustAffect(s.q(ctx).ExecContext(ctx,
		`UPDATE users SET locale = ?, updated_at = `+nowSQL+` WHERE id = ?`, nullString(locale), userID))
}

// SetTheme stores the user's colour theme; "" follows the device.
func (s *Store) SetTheme(ctx context.Context, userID int64, theme string) error {
	if theme != "" && theme != "light" && theme != "dark" {
		theme = ""
	}
	return mustAffect(s.q(ctx).ExecContext(ctx,
		`UPDATE users SET theme = ?, updated_at = `+nowSQL+` WHERE id = ?`, nullString(theme), userID))
}

// scanner is a *sql.Row or *sql.Rows.
type scanner interface {
	Scan(dest ...any) error
}

// scanOne scans a row of one column.
func scanOne[T any](r scanner) (T, error) {
	var v T
	return v, r.Scan(&v)
}

// querier is a *sql.DB or *sql.Tx.
type querier interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func queryList[T any](ctx context.Context, q querier, scan func(scanner) (T, error), query string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%w\n%s", err, query)
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
