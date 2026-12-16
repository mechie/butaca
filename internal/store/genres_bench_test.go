package store

import (
	"encoding/json"
	"fmt"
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
	types, err := json.Marshal(WorkTypes)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 50000),
		g(k, id) AS (SELECT row_number() OVER (ORDER BY genre) - 1, genre FROM (SELECT DISTINCT genre FROM genre_names)),
		c(n) AS (SELECT count(*) FROM g)
		INSERT INTO works (type, title, is_custom, custom_genres)
		SELECT ?1 ->> (i % json_array_length(?1)), 'Work ' || i, 1, json_array(a.id, b.id)
		FROM n, c JOIN g a ON a.k = i % c.n JOIN g b ON b.k = (i * 7 + 3) % c.n`, string(types)); err != nil {
		b.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO library_entries (user_id, work_id) SELECT ?, id FROM works`, u.ID); err != nil {
		b.Fatal(err)
	}
	b.Run("genres", func(b *testing.B) {
		for b.Loop() {
			if g, err := s.Genres(ctx, u.ID, nil); err != nil || len(g) != len(GenreIDs) {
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

// BenchmarkWorkGenres times the genre triggers on a catalog of 10,000
// works with TMDB, IGDB and Hardcover metadata: each write works out
// its own work's genres, never every work's; and the migration's first
// fill of the whole catalog.
func BenchmarkWorkGenres(b *testing.B) {
	s := &Store{DB: dbtest.Migrated(b)}
	ctx := b.Context()
	if _, err := s.DB.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 10000)
		INSERT INTO works (type, title, metadata) SELECT CASE i % 3 WHEN 0 THEN 'movie' WHEN 1 THEN 'game' ELSE 'book' END, 'Work ' || i,
		CASE i % 3
			WHEN 0 THEN '{"genres":[{"id":18,"name":"Drama"},{"id":878,"name":"Science Fiction"}]}'
			WHEN 1 THEN '[{"id":1,"genres":[{"id":12,"name":"Role-playing (RPG)"}],"themes":[{"id":17,"name":"Fantasy"}]}]'
			ELSE '{"books":[{"cached_tags":{"Genre":[{"tag":"Fantasy","count":9},{"tag":"Romance","count":3}]}}]}' END
		FROM n`); err != nil {
		b.Fatal(err)
	}
	i := 0
	b.Run("refresh", func(b *testing.B) {
		for b.Loop() {
			i++
			if _, err := s.DB.ExecContext(ctx, `UPDATE works SET metadata = ? WHERE id = ?`,
				fmt.Sprintf(`{"genres":[{"id":%d,"name":"x"}]}`, []int{18, 35, 27}[i%3]), 1+i%10000); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("insert", func(b *testing.B) {
		for b.Loop() {
			if _, err := s.DB.ExecContext(ctx, `INSERT INTO works (type, title, metadata) VALUES ('movie', 'New', '{"genres":[{"id":18,"name":"Drama"}]}')`); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("fill", func(b *testing.B) {
		for b.Loop() {
			if _, err := s.DB.ExecContext(ctx, `UPDATE works SET genres = NULL WHERE parent_id IS NULL AND NOT is_custom AND genres IS NOT NULL;
				UPDATE works SET genres = g.genres FROM v_work_genres g
				WHERE g.work_id = works.id AND works.parent_id IS NULL AND NOT works.is_custom`); err != nil {
				b.Fatal(err)
			}
		}
	})
}
