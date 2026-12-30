package main

import (
	"bytes"
	"database/sql"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/demo"
	"github.com/mechie/butaca/internal/export"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/web"
)

// TestRestoreDrill is the restore drill of docs/self-hosting.md, end to end, on the
// demo library: the nightly job's snapshot, a change made after it, a
// lost cover, a photo replaced before the next night's, then `butaca
// restore` of the first. Everything the snapshot held must come back
// exactly, and nothing the restore replaced may be deleted.
func TestRestoreDrill(t *testing.T) {
	ctx := t.Context()
	dataDir, backupDir := testEnv(t)
	if code, _, errOut := runCmd(t, "migrate"); code != 0 {
		t.Fatal(errOut)
	}
	const login = "alex@example.com"
	now := time.Date(2026, 11, 1, 3, 0, 0, 0, time.UTC)
	dbPath := filepath.Join(dataDir, "butaca.db")
	coversDir := filepath.Join(dataDir, "covers")
	log := slog.New(slog.DiscardHandler)

	// The app's library: the demo's, with two covers (the demo's own
	// covers take long to draw).
	d, err := db.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	st := &store.Store{DB: d}
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, login, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := demo.Seed(ctx, st, u.ID, now, ""); err != nil {
		t.Fatal(err)
	}
	var coverFiles []string
	for i, title := range []string{"Velvet Tide", "Night Ferry"} {
		name := drillCover(t, coversDir, uint8(i*90))
		if _, err := d.ExecContext(ctx, `UPDATE works SET cover_path = ? WHERE id = (
			SELECT w.id FROM works w JOIN library_entries e ON e.work_id = w.id WHERE e.user_id = ? AND w.title = ?)`, name, u.ID, title); err != nil {
			t.Fatal(err)
		}
		coverFiles = append(coverFiles, name)
	}
	// And a person's photo, which only Butaca has.
	person, err := st.AddPerson(ctx, u.ID, "Robin")
	if err != nil {
		t.Fatal(err)
	}
	setPhoto := func(shade uint8) (name, old string) {
		name = drillCover(t, coversDir, shade)
		old, err := st.SetPersonPhoto(ctx, u.ID, person, name)
		if err != nil {
			t.Fatal(err)
		}
		return name, old
	}
	photo, _ := setPhoto(200)
	coverFiles = append(coverFiles, photo)
	before := drillState(t, d, coversDir, u.ID, now)

	// The nightly job's catch-up snapshot: there is none yet.
	night := now
	n := &jobs.Nightly{DB: d, Dir: backupDir, Hour: 4, Retention: db.DefaultRetention, CoversDir: coversDir, Log: log,
		Now: func() time.Time { return night }}
	n.Start(ctx)
	snaps, err := db.ListSnapshots(backupDir, time.UTC)
	if err != nil || len(snaps) != 1 {
		t.Fatalf("snapshots after the nightly job: %v %v", snaps, err)
	}

	// Then: an entry added after the snapshot, another photo, and another
	// night, whose cleanup of the backup knows the first snapshot needs the
	// old one. A cover is lost, and the app stopped.
	if _, err := st.AddEntry(ctx, u.ID, store.NewEntry{Type: "movie", Title: "After The Snapshot"}); err != nil {
		t.Fatal(err)
	}
	newPhoto, oldPhoto := setPhoto(250)
	if oldPhoto != photo {
		t.Fatalf("the new photo replaced %q, want %q", oldPhoto, photo)
	}
	if err := covers.New(coversDir, "", log).Remove(oldPhoto); err != nil {
		t.Fatal(err)
	}
	night = now.AddDate(0, 0, 1)
	n.Start(ctx)
	if err := errors.Join(os.Remove(filepath.Join(coversDir, coverFiles[0])), os.Remove(filepath.Join(coversDir, newPhoto))); err != nil {
		t.Fatal(err)
	}
	d.Close()

	code, out, errOut := runCmd(t, "restore", filepath.Base(snaps[0].Path))
	if code != 0 {
		t.Fatalf("restore: %d %s %s", code, out, errOut)
	}
	// The cover lost, and the old photo with its thumbnail; not the new one,
	// which this library doesn't have.
	if !strings.Contains(out, "restored 3 covers") {
		t.Errorf("restore output: %s", out)
	}
	if _, err := os.Stat(filepath.Join(coversDir, newPhoto)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the photo from after the snapshot was restored: %v", err)
	}

	// The previous database is kept, with the entry made after the
	// snapshot.
	replaced, err := filepath.Glob(filepath.Join(dataDir, "replaced-*", "butaca.db"))
	if err != nil || len(replaced) != 1 {
		t.Fatalf("replaced database: %v %v", replaced, err)
	}
	old, err := db.OpenReadOnly(ctx, replaced[0])
	if err != nil {
		t.Fatal(err)
	}
	var kept int
	if err := old.QueryRowContext(ctx, `SELECT count(*) FROM works WHERE title = 'After The Snapshot'`).Scan(&kept); err != nil || kept != 1 {
		t.Errorf("replaced database lacks the later entry: %d %v", kept, err)
	}
	old.Close()

	// The restored one is the snapshot, to the byte of every export.
	d, err = db.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	after := drillState(t, d, coversDir, u.ID, now)
	if after.export != before.export {
		t.Error("the restored export differs from the one before the snapshot")
	}
	for table, n := range before.rows {
		if after.rows[table] != n {
			t.Errorf("%s: %d rows restored, %d before", table, after.rows[table], n)
		}
	}
	if !bytes.Equal(after.pidKey, before.pidKey) {
		t.Error("the opaque-ID key changed: every link would break")
	}
	for _, name := range coverFiles {
		b, err := os.ReadFile(filepath.Join(coversDir, name))
		if err != nil {
			t.Errorf("cover %s: %v", name, err)
			continue
		}
		if !bytes.Equal(b, before.covers[name]) {
			t.Errorf("cover %s differs", name)
		}
	}

	// The stores with a secret are signed out, their games still there.
	accounts, err := (&store.Store{DB: d}).StoreAccounts(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	signedOut := map[string]bool{}
	for _, a := range accounts {
		signedOut[a.Service] = a.SignedOut
	}
	if want := map[string]bool{"gog": false, "epic": true, "itch": true, "battlenet": false}; !maps.Equal(signedOut, want) {
		t.Errorf("signed out after restoring: %v, want %v", signedOut, want)
	}

	// And the app serves it: an entry's old URL still opens.
	ids, err := pid.Load(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	h := web.New(web.Config{DB: d, IDs: ids, AllowedLogins: []string{login}, Log: log, Version: "test",
		Now: func() time.Time { return now }, Covers: covers.New(coversDir, "", log)})
	var entryID int64
	if err := d.QueryRowContext(ctx, `SELECT e.id FROM library_entries e JOIN works w ON w.id = e.work_id WHERE w.title = 'Velvet Tide' AND e.user_id = ?`, u.ID).Scan(&entryID); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/entries/" + before.entryURL, "/covers/" + coverFiles[0]} {
		r := httptest.NewRequest(http.MethodGet, "https://butaca.example.ts.net"+path, nil)
		r.Header.Set("Tailscale-User-Login", login)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("GET %s after restoring: %d", path, w.Code)
		}
	}
	if ids.Encode(entryID) != before.entryURL {
		t.Error("the entry's URL changed")
	}
}

// drillCover writes a small cover to dir and returns its name.
func drillCover(t *testing.T, dir string, shade uint8) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 40, 60))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.RGBA{shade, 60, 120, 255}}, image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	name, err := covers.Save(dir, buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return name
}

type drillSnapshot struct {
	export   string
	rows     map[string]int
	pidKey   []byte
	covers   map[string][]byte
	entryURL string // Velvet Tide's entry, as its URL shows it
}

func drillState(t *testing.T, d *sql.DB, coversDir string, userID int64, now time.Time) drillSnapshot {
	t.Helper()
	ctx := t.Context()
	var s drillSnapshot
	var buf bytes.Buffer
	if err := export.JSON(ctx, d, userID, now, &buf); err != nil {
		t.Fatal(err)
	}
	s.export = buf.String()
	s.rows = map[string]int{}
	rows, err := d.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		var n int
		if err := d.QueryRowContext(ctx, `SELECT count(*) FROM "`+table+`"`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		s.rows[table] = n
	}
	if err := d.QueryRowContext(ctx, `SELECT value FROM app_secrets WHERE name = 'pid'`).Scan(&s.pidKey); err != nil {
		t.Fatal(err)
	}
	s.covers = map[string][]byte{}
	names, err := d.QueryContext(ctx, `SELECT cover_path FROM works WHERE cover_path IS NOT NULL
		UNION SELECT photo_path FROM people WHERE photo_path IS NOT NULL`)
	if err != nil {
		t.Fatal(err)
	}
	defer names.Close()
	for names.Next() {
		var name string
		if err := names.Scan(&name); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(coversDir, name))
		if err != nil {
			t.Fatal(err)
		}
		s.covers[name] = b
	}
	if err := names.Err(); err != nil {
		t.Fatal(err)
	}
	ids, err := pid.Load(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	var entryID int64
	if err := d.QueryRowContext(ctx, `SELECT e.id FROM library_entries e JOIN works w ON w.id = e.work_id WHERE w.title = 'Velvet Tide' AND e.user_id = ?`, userID).Scan(&entryID); err != nil {
		t.Fatal(err)
	}
	s.entryURL = ids.Encode(entryID)
	return s
}
