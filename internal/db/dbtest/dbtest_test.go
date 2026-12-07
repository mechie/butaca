package dbtest

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mechie/butaca/internal/db"
)

func TestCopyMatchesFreshMigration(t *testing.T) {
	fresh, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "fresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fresh.Close() })
	if _, err := db.Migrate(t.Context(), fresh, db.Migrations); err != nil {
		t.Fatal(err)
	}
	copied := Migrated(t)
	for _, q := range []string{
		`PRAGMA application_id`,
		`PRAGMA user_version`,
		`PRAGMA foreign_keys`,
		`PRAGMA journal_mode`,
		`PRAGMA busy_timeout`,
		`SELECT type || ' ' || name || ' ' || coalesce(sql, '') FROM sqlite_schema ORDER BY type, name`,
		`SELECT version || ' ' || name FROM schema_migrations ORDER BY version`,
	} {
		want, got := rows(t, fresh, q), rows(t, copied, q)
		if len(want) == 0 || !slices.Equal(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", q, got, want)
		}
	}
}

func TestCopiesAreIndependent(t *testing.T) {
	a, b := Migrated(t), Migrated(t)
	if _, err := a.Exec(`INSERT INTO users (display_name, auth_subject) VALUES ('Alex', 'alex@example.com')`); err != nil {
		t.Fatal(err)
	}
	if got := rows(t, b, `SELECT count(*) FROM users`); got[0] != "0" {
		t.Errorf("users in the other copy: %s", got[0])
	}
}

func rows(t *testing.T, d *sql.DB, q string) []string {
	t.Helper()
	rs, err := d.QueryContext(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var out []string
	for rs.Next() {
		var s string
		if err := rs.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
