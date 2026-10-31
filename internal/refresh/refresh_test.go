package refresh

import (
	"bytes"
	"context"
	"database/sql"
	"image"
	"image/png"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// fakeTMDB returns a show that has grown a third season since it was added.
type fakeTMDB struct {
	gone    bool
	fetches int
	fresh   bool
}

func (f *fakeTMDB) ID() string      { return "tmdb" }
func (f *fakeTMDB) Types() []string { return []string{"show"} }
func (f *fakeTMDB) Search(context.Context, string, string) ([]provider.Candidate, error) {
	return nil, nil
}

func (f *fakeTMDB) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	f.fetches++
	f.fresh = provider.IsFresh(ctx)
	if f.gone {
		return nil, provider.ErrNotFound
	}
	return &provider.Work{
		Candidate:   provider.Candidate{Source: "tmdb", ID: id, Type: typ, Title: "Paper Moons (renamed)", ReleaseDate: "2022-04-01"},
		ExternalIDs: map[string]any{"tmdb": 201, "imdb": "tt0000201"},
		Seasons: []provider.Season{
			{Number: 1, Title: "Season 1"}, {Number: 2, Title: "Season 2"}, {Number: 3, Title: "Season 3"},
		},
		Raw:    []byte(`{"id":201,"v":2}`),
		Titles: map[string]string{"ca": "Llunes de Paper"},
	}, nil
}

func setup(t *testing.T, src *fakeTMDB) (*Refresher, *store.Store, *sql.DB, *time.Time) {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(t.Context(), d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	st := &store.Store{DB: d}
	r := &Refresher{
		Store: st, Queue: &jobs.Queue{DB: d, Now: func() time.Time { return now }},
		Covers: covers.New(t.TempDir(), "test", slog.New(slog.DiscardHandler)),
		Log:    slog.New(slog.DiscardHandler), MaxAge: map[string]time.Duration{"tmdb": 180 * 24 * time.Hour},
		Lead: 30 * 24 * time.Hour, Now: func() time.Time { return now },
	}
	if src != nil {
		r.Sources = []provider.Source{src}
	}
	return r, st, d, &now
}

func addShow(t *testing.T, st *store.Store, d *sql.DB, tmdbID, ageDays int) store.Added {
	t.Helper()
	u, err := st.EnsureUser(t.Context(), "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	a, err := st.AddFromCatalog(t.Context(), u.ID, store.CatalogWork{
		Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": tmdbID},
		Metadata: []byte(`{"id":201}`), Titles: map[string]string{},
		Seasons: []store.CatalogSeason{{Number: 1, Title: "Season 1"}, {Number: 2, Title: "Season 2"}},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-time.Duration(ageDays) * 24 * time.Hour).Format("2006-01-02T15:04:05Z")
	if a.Existed {
		t.Fatal("work already added")
	}
	if _, err := d.Exec(`UPDATE works SET metadata_at = ?, cover_path = ? WHERE id = ?`, at, strconv.FormatInt(a.WorkID, 10)+".jpg", a.WorkID); err != nil {
		t.Fatal(err)
	}
	return a
}

func runJobs(t *testing.T, r *Refresher) {
	t.Helper()
	runner := &jobs.Runner{Queue: r.Queue, Handlers: r.Handlers(), Log: r.Log}
	for {
		ran, err := runner.RunOne(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !ran {
			return
		}
	}
}

func TestRefreshBeforeTheCap(t *testing.T) {
	src := &fakeTMDB{}
	r, st, d, now := setup(t, src)
	addShow(t, st, d, 200, 10)
	old := addShow(t, st, d, 201, 160)
	if err := r.Schedule(t.Context()); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Hour)
	runJobs(t, r)
	if src.fetches != 1 {
		t.Fatalf("%d fetches, want 1 (only the 160-day-old work)", src.fetches)
	}
	if !src.fresh {
		t.Error("refresh didn't skip the response cache")
	}
	var title, ids, meta, titles string
	var seasons int
	d.QueryRow(`SELECT title, external_ids, metadata, titles, (SELECT count(*) FROM works s WHERE s.parent_id = w.id) FROM works w WHERE id = ?`,
		old.WorkID).Scan(&title, &ids, &meta, &titles, &seasons)
	if title != "Paper Moons (renamed)" || seasons != 3 || meta != `{"id":201,"v":2}` || ids != `{"tmdb":201,"imdb":"tt0000201"}` ||
		titles != `{"ca":"Llunes de Paper"}` {
		t.Errorf("after refresh: %q %s %s %s, %d seasons", title, ids, meta, titles, seasons)
	}
	// Refreshing again right away queues nothing.
	if err := r.Schedule(t.Context()); err != nil {
		t.Fatal(err)
	}
	runJobs(t, r)
	if src.fetches != 1 {
		t.Errorf("fresh work refetched: %d fetches", src.fetches)
	}
}

func TestDropPastTheCap(t *testing.T) {
	r, st, d, _ := setup(t, nil) // TMDB not configured: nothing can refresh
	a := addShow(t, st, d, 201, 200)
	const name = "abcdefghijklmnopqrstuvwxyz.jpg"
	cover := filepath.Join(r.Covers.Dir, name)
	os.WriteFile(cover, []byte("jpg"), 0o600)
	if _, err := st.SetCover(t.Context(), a.WorkID, name); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE works SET titles = '{"ca":"Llunes de Paper"}' WHERE id = ?`, a.WorkID); err != nil {
		t.Fatal(err)
	}
	if err := r.Schedule(t.Context()); err != nil {
		t.Fatal(err)
	}
	var meta, path, titles sql.NullString
	var title string
	d.QueryRow(`SELECT metadata, cover_path, title, titles FROM works WHERE id = ?`, a.WorkID).Scan(&meta, &path, &title, &titles)
	if meta.Valid || path.Valid || titles.Valid || title != "Paper Moons" {
		t.Errorf("after the cap: metadata %v cover %v titles %v title %q", meta, path, titles, title)
	}
	if _, err := os.Stat(cover); !os.IsNotExist(err) {
		t.Error("cover file kept")
	}
	// The user's entry is untouched.
	if e, err := st.Entry(t.Context(), 1, a.EntryID); err != nil || len(e.Seasons) != 2 {
		t.Errorf("entry after drop: %+v %v", e, err)
	}
}

func TestProviderDeletedWork(t *testing.T) {
	src := &fakeTMDB{gone: true}
	r, st, d, now := setup(t, src)
	a := addShow(t, st, d, 201, 170)
	r.Schedule(t.Context())
	*now = now.Add(time.Hour)
	runJobs(t, r)
	var meta sql.NullString
	d.QueryRow(`SELECT metadata FROM works WHERE id = ?`, a.WorkID).Scan(&meta)
	if meta.Valid {
		t.Error("data kept for a work TMDB deleted")
	}
}

// Covers saved before shrinking are shrunk from their files, and ones
// still named by work ID get a random name; a work whose cover changed
// meanwhile keeps the new one.
func TestShrinkCovers(t *testing.T) {
	r, st, d, _ := setup(t, nil)
	a := addShow(t, st, d, 201, 10) // addShow names its cover by work ID
	b := addShow(t, st, d, 202, 10)
	c := addShow(t, st, d, 203, 10)
	var buf bytes.Buffer
	png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 800, 1200)))
	byID := strconv.FormatInt(a.WorkID, 10) + ".jpg"
	os.WriteFile(filepath.Join(r.Covers.Dir, byID), buf.Bytes(), 0o600)
	const old = "abcdefghijklmnopqrstuvwxyz.png"
	os.WriteFile(filepath.Join(r.Covers.Dir, old), buf.Bytes(), 0o600)
	if _, err := st.SetCover(t.Context(), c.WorkID, old); err != nil {
		t.Fatal(err)
	}
	// b's cover is already shrunk.
	shrunk, err := covers.Save(r.Covers.Dir, buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetCover(t.Context(), b.WorkID, shrunk); err != nil {
		t.Fatal(err)
	}
	if err := r.ShrinkCovers(t.Context()); err != nil {
		t.Fatal(err)
	}
	cover := func(id int64) string {
		var name string
		d.QueryRow(`SELECT cover_path FROM works WHERE id = ?`, id).Scan(&name)
		return name
	}
	for _, w := range []store.Added{a, c} {
		if name := cover(w.WorkID); !covers.FileName.MatchString(name) || !strings.HasSuffix(name, ".jpg") {
			t.Errorf("work %d's cover after shrinking: %s", w.WorkID, name)
		}
	}
	if got := cover(b.WorkID); got != shrunk {
		t.Errorf("shrunk cover replaced: %s", got)
	}
	files, _ := os.ReadDir(r.Covers.Dir)
	if len(files) != 6 { // three covers, three thumbnails; the old files are gone
		t.Errorf("%d files in the covers folder, want 6", len(files))
	}
	for _, f := range []string{byID, old} {
		if _, err := os.Stat(filepath.Join(r.Covers.Dir, f)); !os.IsNotExist(err) {
			t.Errorf("old cover %s kept", f)
		}
	}
	// A cover that changed after it was listed is left alone.
	if ok, err := st.ReplaceCover(t.Context(), c.WorkID, old, "zzcdefghijklmnopqrstuvwxyz.jpg"); ok || err != nil {
		t.Errorf("replaced a cover that had changed: %v %v", ok, err)
	}
}
