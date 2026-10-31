package demo

import (
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/store"
)

func newStore(t *testing.T) (*store.Store, int64) {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(t.Context(), d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	s := &store.Store{DB: d}
	u, err := s.EnsureUser(t.Context(), "demo@example.com", "Demo")
	if err != nil {
		t.Fatal(err)
	}
	return s, u.ID
}

// dump lists what the library holds, leaving out timestamps.
func dump(t *testing.T, s *store.Store) string {
	t.Helper()
	rows, err := s.DB.QueryContext(t.Context(), `
		SELECT w.type || '|' || w.title || '|' || coalesce(w.release_date, '') || '|' || (e.deleted_at IS NOT NULL) || '|' ||
			coalesce((SELECT group_concat(p.status || ',' || coalesce(p.started, '') || ',' || coalesce(p.finished, '') || ',' ||
				coalesce(p.score, '') || ',' || p.is_repeat, ';') FROM passes p WHERE p.entry_id = e.id), '')
		FROM library_entries e JOIN works w ON w.id = e.work_id ORDER BY e.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		out = append(out, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

func TestSeed(t *testing.T) {
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	a, ua := newStore(t)
	if err := Seed(t.Context(), a, ua, now, ""); err != nil {
		t.Fatal(err)
	}
	b, ub := newStore(t)
	if err := Seed(t.Context(), b, ub, now, ""); err != nil {
		t.Fatal(err)
	}
	if da, db := dump(t, a), dump(t, b); da != db {
		t.Errorf("two seeds with the same now differ:\n%s\n---\n%s", da, db)
	}

	// Every work type is there.
	var types []string
	rows, err := a.DB.QueryContext(t.Context(), `SELECT DISTINCT w.type FROM library_entries e JOIN works w ON w.id = e.work_id WHERE w.parent_id IS NULL ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var typ string
		rows.Scan(&typ)
		types = append(types, typ)
	}
	rows.Close()
	want := slices.Clone(store.WorkTypes)
	slices.Sort(want)
	if !slices.Equal(types, want) {
		t.Errorf("types = %v, want %v", types, want)
	}

	// Nothing is dated after now.
	var late int
	if err := a.DB.QueryRowContext(t.Context(), `SELECT count(*) FROM passes WHERE coalesce(finished, started) > '2026-10-31'`).Scan(&late); err != nil {
		t.Fatal(err)
	}
	if late != 0 {
		t.Errorf("%d passes are dated after now", late)
	}
}

// The stand-in covers are files the app can serve, shrunk from each
// shape's size as a download would be, recorded on their works; podcasts
// get none.
func TestSeedCovers(t *testing.T) {
	s, u := newStore(t)
	dir := filepath.Join(t.TempDir(), "covers")
	if err := Seed(t.Context(), s, u, time.Now(), dir); err != nil {
		t.Fatal(err)
	}
	rows, err := s.DB.QueryContext(t.Context(), `SELECT title, type, coalesce(cover_path, '') FROM works WHERE parent_id IS NULL`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	covered := 0
	for rows.Next() {
		var title, typ, file string
		if err := rows.Scan(&title, &typ, &file); err != nil {
			t.Fatal(err)
		}
		shape, want := demoCovers[title]
		if !want {
			if file != "" {
				t.Errorf("%s has a cover, %s", title, file)
			}
			continue
		}
		if typ == "podcast" {
			t.Errorf("podcast %s has a stand-in", title)
		}
		covered++
		if !covers.FileName.MatchString(file) || !strings.HasSuffix(file, ".jpg") {
			t.Errorf("%s: cover %q, want a .jpg", title, file)
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, covers.Thumb(file))); err != nil {
			t.Errorf("%s: no thumbnail: %v", title, err)
		}
		f, err := os.Open(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		cfg, format, err := image.DecodeConfig(f)
		f.Close()
		if err != nil {
			t.Fatalf("%s: %v", title, err)
		}
		w := min(shape.w, 400)
		if cfg.Width != w || cfg.Height != shape.h*w/shape.w || format != "jpeg" {
			t.Errorf("%s: %dx%d %s, want %dx%d jpeg", title, cfg.Width, cfg.Height, format, w, shape.h*w/shape.w)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if covered != len(demoCovers) {
		t.Errorf("%d works have stand-ins, want %d", covered, len(demoCovers))
	}
}
