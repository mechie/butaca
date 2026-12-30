package jobs

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/db/dbtest"
)

func writeFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func fileNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestCopyCovers(t *testing.T) {
	t.Parallel()
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "covers")
	// No covers yet is fine.
	if n, err := copyCovers(filepath.Join(src, "missing"), dst, nil); err != nil || n != 0 {
		t.Errorf("missing source: %d copied, %v", n, err)
	}
	writeFiles(t, src, "1.jpg", "2.png", ".cover-123")
	if n, err := copyCovers(src, dst, nil); err != nil || n != 2 {
		t.Errorf("first copy: %d copied, %v", n, err)
	}
	if n, err := copyCovers(src, dst, nil); err != nil || n != 0 {
		t.Errorf("unchanged: %d copied, %v", n, err)
	}
	if err := os.Truncate(filepath.Join(dst, "2.png"), 1); err != nil {
		t.Fatal(err)
	}
	if n, err := copyCovers(src, dst, nil); err != nil || n != 1 {
		t.Errorf("one cut short: %d copied, %v", n, err)
	}
	if got := fileNames(t, dst); !slices.Equal(got, []string{"1.jpg", "2.png"}) {
		t.Errorf("backup holds %v", got)
	}
}

func TestCopyCoversGoesOnPastAFailure(t *testing.T) {
	t.Parallel()
	src, dst := t.TempDir(), t.TempDir()
	writeFiles(t, src, "1.jpg", "2.jpg", "3.jpg", "4.jpg")
	// Folders where the temporary files would go.
	if err := errors.Join(os.Mkdir(filepath.Join(dst, "1.jpg.tmp"), 0o700), os.Mkdir(filepath.Join(dst, "3.jpg.tmp"), 0o700)); err != nil {
		t.Fatal(err)
	}
	n, err := copyCovers(src, dst, nil)
	if n != 2 || err == nil || !strings.HasPrefix(err.Error(), "2 not copied, the first: ") || !strings.Contains(err.Error(), "1.jpg") {
		t.Errorf("%d copied, %v", n, err)
	}
	if got := fileNames(t, dst); !slices.Equal(got, []string{"1.jpg.tmp", "2.jpg", "3.jpg.tmp", "4.jpg"}) {
		t.Errorf("backup holds %v", got)
	}
}

// A cover deleted after the folder was listed is no failure.
func TestCopyNewSkipsDeleted(t *testing.T) {
	t.Parallel()
	src, dst := t.TempDir(), t.TempDir()
	writeFiles(t, src, "1.jpg")
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	if copied, err := copyNew(entries[0], src, filepath.Join(dst, "missing")); copied || err == nil {
		t.Errorf("into a missing folder: %v, %v", copied, err)
	}
	if err := os.Remove(filepath.Join(src, "1.jpg")); err != nil {
		t.Fatal(err)
	}
	if copied, err := copyNew(entries[0], src, dst); copied || err != nil {
		t.Errorf("deleted since: %v, %v", copied, err)
	}
}

func TestPruneCovers(t *testing.T) {
	t.Parallel()
	src, backup := t.TempDir(), t.TempDir()
	const a, b = "aaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbb"
	writeFiles(t, src, "here.jpg")
	writeFiles(t, backup, "here.jpg")
	if err := os.Mkdir(filepath.Join(backup, "folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	unasked := func() (map[string]bool, error) {
		t.Error("asked what to keep with nothing to delete")
		return nil, nil
	}
	if n, err := pruneCovers(src, backup, unasked); n != 0 || err != nil {
		t.Errorf("nothing gone: %d deleted, %v", n, err)
	}

	writeFiles(t, backup, a+".jpg", a+"-t.jpg", b+".jpg", b+"-t.jpg", "1.jpg", "2.jpg", "2.jpg.tmp")
	unknown := errors.New("unreadable")
	if n, err := pruneCovers(src, backup, func() (map[string]bool, error) { return nil, unknown }); n != 0 || !errors.Is(err, unknown) {
		t.Errorf("not knowing what to keep: %d deleted, %v", n, err)
	}
	named := map[string]bool{a + ".jpg": true, "1.jpg": true, "2.jpg": false}
	if n, err := pruneCovers(src, backup, func() (map[string]bool, error) { return named, unknown }); n != 1 || !errors.Is(err, unknown) {
		t.Errorf("knowing only 2.jpg isn't the user's: %d deleted, %v", n, err)
	}
	n, err := pruneCovers(src, backup, func() (map[string]bool, error) { return named, nil })
	if n != 3 || err != nil {
		t.Errorf("%d deleted, %v", n, err)
	}
	if got, want := fileNames(t, backup), []string{"1.jpg", a + "-t.jpg", a + ".jpg", "folder", "here.jpg"}; !slices.Equal(got, want) {
		t.Errorf("backup holds %v, want %v", got, want)
	}

	// A covers folder that can't be read isn't an empty one.
	file := filepath.Join(src, "here.jpg")
	if n, err := pruneCovers(file, backup, unasked); n != 0 || err == nil {
		t.Errorf("unreadable covers: %d deleted, %v", n, err)
	}
	if n, err := pruneCovers(src, file, unasked); n != 0 || err == nil {
		t.Errorf("unreadable backup: %d deleted, %v", n, err)
	}
}

// Every column that names a file is known, or its pictures would be
// neither kept nor restored.
func TestPictureColumns(t *testing.T) {
	t.Parallel()
	rows, err := dbtest.Migrated(t).Query(`SELECT m.name || '.' || c.name FROM sqlite_schema m, pragma_table_info(m.name) c
		WHERE m.type = 'table' AND c.name LIKE '%\_path' ESCAPE '\' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got, want []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		got = append(got, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, c := range pictureColumns {
		want = append(want, c.table+"."+c.column)
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the schema has %v, pictureColumns %v", got, want)
	}
}

// pictured fills a library with a picture of every kind, named by letter:
// a and b are the user's own (a custom title's cover, a person's photo),
// c to h providers'.
func pictured(t *testing.T, d *sql.DB) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO users (id, display_name, auth_subject) VALUES (1, 'Alex', 'alex@example.com')`,
		`INSERT INTO works (type, title, is_custom, cover_path, deleted_at) VALUES ('movie', 'Home Video', 1, '` + pic("a") + `', '2026-10-01T00:00:00Z')`,
		`INSERT INTO works (type, title, is_custom) VALUES ('movie', 'No Cover', 1)`,
		`INSERT INTO people (user_id, name, photo_path) VALUES (1, 'Sam', '` + pic("b") + `')`,
		`INSERT INTO works (type, title, is_custom, cover_path) VALUES ('movie', 'Night Ferry', 0, '` + pic("c") + `')`,
		`INSERT INTO steam_games (user_id, app_id, name, synced_at, cover_path) VALUES (1, 1, 'Tallow Street', '', '` + pic("d") + `')`,
		`INSERT INTO steam_wishlist (user_id, steam_id, app_id, seen_at, synced_at, cover_path) VALUES (1, '1', 2, '', '', '` + pic("e") + `')`,
		`INSERT INTO steam_achievements (app_id, key, name, fetched_at, icon_path) VALUES (1, 'k', 'First Light', '', '` + pic("f") + `')`,
		`INSERT INTO store_games (user_id, service, game_id, name, cover_path) VALUES (1, 'gog', '1', 'Vesper Rail', '` + pic("g") + `')`,
		`INSERT INTO store_wishes (user_id, service, game_id, name, seen_at, synced_at, cover_path) VALUES (1, 'gog', '2', 'Vesper Rail 2', '', '', '` + pic("h") + `')`,
	} {
		if _, err := d.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func pic(letter string) string { return strings.Repeat(letter, 26) + ".jpg" }

func pics(letters string) []string {
	var out []string
	for _, l := range strings.Split(letters, "") {
		out = append(out, covers.Thumb(pic(l)), pic(l))
	}
	return out
}

func TestPictures(t *testing.T) {
	t.Parallel()
	d, path := dbtest.MigratedFile(t)
	pictured(t, d)
	want := map[string]bool{pic("a"): true, pic("b"): true}
	for _, l := range strings.Split("cdefgh", "") {
		want[pic(l)] = false
	}
	if got, err := pictures(t.Context(), path); err != nil || !maps.Equal(got, want) {
		t.Errorf("got %v, %v", got, err)
	}
	// A snapshot from before people had photos, or stores were read.
	for _, q := range []string{`ALTER TABLE people RENAME COLUMN photo_path TO face`, `DROP TABLE store_wishes`} {
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	delete(want, pic("b"))
	delete(want, pic("h"))
	if got, err := pictures(t.Context(), path); err != nil || !maps.Equal(got, want) {
		t.Errorf("an older snapshot: %v, %v", got, err)
	}
	if _, err := pictures(t.Context(), filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("a missing snapshot names none")
	}
}

// Replaced pictures go from the backup: a provider's that night, the
// user's own with the last snapshot that names them.
func TestNightlyKeepsPicturesSnapshotsName(t *testing.T) {
	t.Parallel()
	clock := time.Date(2026, 10, 24, 3, 30, 0, 0, time.UTC)
	n := newNightly(t, &clock)
	n.Retention = db.Retention{Daily: 2}
	n.CoversDir = t.TempDir()
	var log bytes.Buffer
	n.Log = slog.New(slog.NewTextHandler(&log, nil))
	backup := filepath.Join(n.Dir, "covers")
	pictured(t, n.DB)
	writeFiles(t, n.CoversDir, pics("abcdefgh")...)
	n.run(t.Context(), clock)
	if got := fileNames(t, backup); !slices.Equal(got, pics("abcdefgh")) {
		t.Fatalf("first night: backup holds %v", got)
	}

	// All are replaced, and there's a snapshot that can't be read. Those the
	// other one knows for a provider's go; one that none names may be the
	// user's, and stays until that snapshot is gone.
	broken := filepath.Join(n.Dir, db.SnapshotName(clock.Add(time.Hour)))
	writeFiles(t, n.Dir, filepath.Base(broken))
	for _, name := range pics("abcdefgh") {
		if err := os.Remove(filepath.Join(n.CoversDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	writeFiles(t, n.CoversDir, pics("z")...)
	writeFiles(t, backup, pics("y")...)
	if _, err := n.DB.Exec(`UPDATE works SET cover_path = NULL; UPDATE people SET photo_path = NULL`); err != nil {
		t.Fatal(err)
	}
	log.Reset()
	n.mirrorCovers(t.Context(), true)
	if got := fileNames(t, backup); !slices.Equal(got, pics("abyz")) {
		t.Errorf("with a broken snapshot: backup holds %v", got)
	}
	if got := log.String(); !strings.Contains(got, `msg="covers backup failed" err="which pictures `+broken+` needs: `) ||
		!strings.Contains(got, `msg="covers backed up" copied=2 deleted=12`) {
		t.Errorf("with a broken snapshot:\n%s", got)
	}
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"abz", "z"} { // the first snapshot is one of 2, then gone
		clock = clock.AddDate(0, 0, 1)
		n.run(t.Context(), clock)
		if got := fileNames(t, backup); !slices.Equal(got, pics(want)) {
			t.Errorf("on %s: backup holds %v, want %s", clock.Format(time.DateOnly), got, want)
		}
	}
}

func TestRestoreCovers(t *testing.T) {
	t.Parallel()
	d, path := dbtest.MigratedFile(t)
	pictured(t, d)
	backup, dir := t.TempDir(), filepath.Join(t.TempDir(), "covers")
	writeFiles(t, backup, pics("abcdefghz")...)
	if n, err := RestoreCovers(t.Context(), path, backup, dir); err != nil || n != 16 {
		t.Errorf("%d restored, %v", n, err)
	}
	if got := fileNames(t, dir); !slices.Equal(got, pics("abcdefgh")) {
		t.Errorf("restored %v", got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if n, err := RestoreCovers(ctx, path, backup, t.TempDir()); err == nil || n != 0 {
		t.Errorf("without knowing which: %d restored, %v", n, err)
	}
}
