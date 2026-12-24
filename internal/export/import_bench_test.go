package export

import (
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
)

// A library of 20,000 catalog titles imports on the server that has them
// (each found among the server's works) in a few seconds, not minutes:
// the import holds the write lock throughout.
func BenchmarkImportLarge(b *testing.B) {
	d := dbtest.Migrated(b)
	const n = 20000
	for _, q := range []string{
		`INSERT INTO users (id, display_name, auth_subject) VALUES (1, 'Alex', 'alex@example.com'), (2, 'Copy', 'copy@example.com')`,
		`WITH RECURSIVE i(k) AS (SELECT 1 UNION ALL SELECT k + 1 FROM i WHERE k < 20000)
		INSERT INTO works (type, title, external_ids) SELECT 'movie', 'Movie ' || k, json_object('tmdb', k) FROM i`,
		`INSERT INTO library_entries (user_id, work_id) SELECT 1, id FROM works`,
	} {
		if _, err := d.ExecContext(b.Context(), q); err != nil {
			b.Fatal(err)
		}
	}
	data, err := readBytes(exportBytes(b, d, 1, false))
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for b.Loop() {
		rep, err := Import(b.Context(), d, 2, data, nil, true)
		if err != nil || rep.WorksReused != n || rep.Entries() != n {
			b.Fatalf("%+v, %v", rep.WorksReused, err)
		}
	}
}
