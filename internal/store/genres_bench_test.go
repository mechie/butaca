package store

import (
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
)

// BenchmarkGenres times the library filter's genres on a library of
// 50,000 works with one or two genres each, next to the library's own
// first page and counts for scale.
func BenchmarkGenres(b *testing.B) {
	s := &Store{DB: dbtest.Migrated(b)}
	ctx := b.Context()
	u, err := shared(s).EnsureUser(ctx, "bench@example.com", "")
	if err != nil {
		b.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 50000),
		g(k, id) AS (SELECT row_number() OVER (ORDER BY genre) - 1, genre FROM (SELECT DISTINCT genre FROM genre_names))
		INSERT INTO works (type, title, is_custom, custom_genres)
		SELECT 'movie', 'Work ' || i, 1, json_array(a.id, b.id)
		FROM n JOIN g a ON a.k = i % 49 JOIN g b ON b.k = (i * 7 + 3) % 49`); err != nil {
		b.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO library_entries (user_id, work_id) SELECT ?, id FROM works`, u.ID); err != nil {
		b.Fatal(err)
	}
	b.Run("genres", func(b *testing.B) {
		for b.Loop() {
			if g, err := s.Genres(ctx, u.ID); err != nil || len(g) != len(GenreIDs) {
				b.Fatal(g, err)
			}
		}
	})
	b.Run("counts", func(b *testing.B) {
		for b.Loop() {
			if _, err := s.LibraryCounts(ctx, u.ID, Filter{}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("page", func(b *testing.B) {
		for b.Loop() {
			if _, err := s.Library(ctx, u.ID, Filter{Window: Window{Limit: 50}}); err != nil {
				b.Fatal(err)
			}
		}
	})
}
