package refresh

import (
	"context"
	"database/sql"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// fakeTMDB returns a show that has grown a third season since it was added.
type fakeTMDB struct {
	gone    bool
	broken  bool   // its breaker open, so the sweep skips it
	during  func() // runs while a fetch is out
	fetches int
	fresh   bool
	cover   string // the CoverURL it sends
	err     error  // fails every fetch, if set
	blank   bool   // sends a title of spaces alone
}

func (f *fakeTMDB) ID() string      { return "tmdb" }
func (f *fakeTMDB) Types() []string { return []string{"show"} }
func (f *fakeTMDB) Status() provider.Status {
	if f.broken {
		return provider.Status{BrokenUntil: time.Now().Add(time.Hour)}
	}
	return provider.Status{}
}
func (f *fakeTMDB) Search(context.Context, string, string) ([]provider.Candidate, error) {
	return nil, nil
}

func (f *fakeTMDB) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	f.fetches++
	f.fresh = provider.IsFresh(ctx)
	if f.err != nil {
		return nil, f.err
	}
	if f.during != nil {
		f.during()
	}
	if f.gone {
		return nil, provider.ErrNotFound
	}
	title := "Paper Moons (renamed)"
	if f.blank {
		title = "  "
	}
	return &provider.Work{
		Candidate:   provider.Candidate{Source: "tmdb", ID: id, Type: typ, Title: title, ReleaseDate: "2022-04-01", CoverURL: f.cover},
		ExternalIDs: map[string]any{"tmdb": 201, "imdb": "tt0000201"},
		Seasons: []provider.Season{
			{Number: 1, Title: "Season 1", ExternalIDs: map[string]any{"tmdb": 3001}},
			{Number: 2, Title: "Season 2", ExternalIDs: map[string]any{"tmdb": 3002}},
			{Number: 3, Title: "Season 3", ExternalIDs: map[string]any{"tmdb": 3003}},
		},
		Raw:    []byte(`{"id":201,"v":2}`),
		Titles: map[string]string{"ca": "Llunes de Paper"},
	}, nil
}

func setup(t *testing.T, src *fakeTMDB) (*Refresher, *store.Store, *sql.DB, *time.Time) {
	t.Helper()
	d := dbtest.Migrated(t)
	now := time.Now().UTC()
	st := &store.Store{DB: d}
	r := &Refresher{
		Shared: &store.Shared{DB: d}, Queue: &jobs.Queue{DB: d, Now: func() time.Time { return now }},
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
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(t.Context(), "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	a, err := st.AddFromCatalog(t.Context(), u.ID, store.CatalogWork{
		Type: "show", Title: "Paper Moons", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": tmdbID},
		Metadata: []byte(`{"id":201}`), Titles: map[string]string{},
		Seasons: []store.CatalogSeason{
			{Number: 1, Title: "Season 1", ExternalIDs: map[string]any{"tmdb": 3001}},
			{Number: 2, Title: "Season 2", ExternalIDs: map[string]any{"tmdb": 3002}},
		},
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
	t.Parallel()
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
	t.Parallel()
	r, st, d, _ := setup(t, nil) // TMDB not configured: nothing can refresh
	a := addShow(t, st, d, 201, 200)
	const name = "abcdefghijklmnopqrstuvwxyz.jpg"
	cover := filepath.Join(r.Covers.Dir, name)
	os.WriteFile(cover, []byte("jpg"), 0o600)
	if _, err := (&store.Shared{DB: st.DB}).SetCover(t.Context(), a.WorkID, name); err != nil {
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

// A show past the cap is dropped and fetched again, even when the
// day's sweep skipped TMDB.
func TestDroppedShowComesBack(t *testing.T) {
	t.Parallel()
	for _, broken := range []bool{false, true} {
		src := &fakeTMDB{broken: broken}
		r, st, d, _ := setup(t, src)
		a := addShow(t, st, d, 201, 200)
		if _, err := d.Exec(`UPDATE works SET cover_path = NULL`); err != nil {
			t.Fatal(err)
		}
		if err := r.Schedule(t.Context()); err != nil {
			t.Fatal(err)
		}
		src.broken = false
		runJobs(t, r)
		var meta sql.NullString
		if err := d.QueryRow(`SELECT metadata FROM works WHERE id = ?`, a.WorkID).Scan(&meta); err != nil || !meta.Valid {
			t.Errorf("sweep skipped TMDB %t: metadata after the cap %v, %v", broken, meta, err)
		}
	}
}

// A work TMDB deleted loses what TMDB sent before it was asked, even
// with no snapshot of its own left: a cover back from a pending
// download, its seasons' episodes.
func TestProviderDeletedDroppedWork(t *testing.T) {
	t.Parallel()
	r, st, d, now := setup(t, &fakeTMDB{gone: true})
	a := addShow(t, st, d, 201, 10)
	const name = "abcdefghijklmnopqrstuvwxyz.jpg"
	cover := filepath.Join(r.Covers.Dir, name)
	if err := os.WriteFile(cover, []byte("jpg"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := now.Add(-time.Hour).Format("2006-01-02T15:04:05Z")
	for _, q := range []string{
		`UPDATE works SET metadata = NULL, metadata_at = NULL, cover_path = '` + name + `' WHERE parent_id IS NULL`,
		`UPDATE works SET metadata = '{"episodes":[]}', metadata_at = '` + old + `' WHERE parent_id IS NOT NULL`,
	} {
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Queue.Enqueue(t.Context(), KindRefresh, workKey(a.WorkID), refreshJob{a.WorkID, "tmdb"}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	runJobs(t, r)
	var covered, seasons int
	d.QueryRow(`SELECT count(cover_path) FROM works WHERE id = ?`, a.WorkID).Scan(&covered)
	d.QueryRow(`SELECT count(metadata) FROM works WHERE parent_id = ?`, a.WorkID).Scan(&seasons)
	if covered != 0 || seasons != 0 {
		t.Errorf("after TMDB deleted it: %d covers, %d seasons' episodes", covered, seasons)
	}
	if _, err := os.Stat(cover); !os.IsNotExist(err) {
		t.Error("cover file kept")
	}
}

// A refresh that lands while a fetch waits on its not-found is newer
// than what TMDB deleted, and stays.
func TestProviderDeletedWorkRefreshedMeanwhile(t *testing.T) {
	t.Parallel()
	src := &fakeTMDB{gone: true}
	r, st, d, now := setup(t, src)
	a := addShow(t, st, d, 201, 10)
	if _, err := d.Exec(`UPDATE works SET cover_path = NULL`); err != nil {
		t.Fatal(err)
	}
	src.during = func() {
		at := now.Add(time.Minute).Format("2006-01-02T15:04:05Z")
		if _, err := d.Exec(`UPDATE works SET metadata = '{"id":201,"v":3}', metadata_at = ? WHERE id = ?`, at, a.WorkID); err != nil {
			t.Error(err)
		}
	}
	if err := r.Queue.Enqueue(t.Context(), KindRefresh, workKey(a.WorkID), refreshJob{a.WorkID, "tmdb"}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	runJobs(t, r)
	var meta sql.NullString
	if err := d.QueryRow(`SELECT metadata FROM works WHERE id = ?`, a.WorkID).Scan(&meta); err != nil || !meta.Valid {
		t.Errorf("a refresh from during the fetch: metadata %v, %v", meta, err)
	}
}

func TestProviderDeletedWork(t *testing.T) {
	t.Parallel()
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

// A work sent without a title keeps its own, and isn't fetched again
// until its next refresh.
func TestRefreshUntitled(t *testing.T) {
	t.Parallel()
	src := &fakeTMDB{blank: true}
	r, st, d, now := setup(t, src)
	a := addShow(t, st, d, 201, 170)
	if err := r.Schedule(t.Context()); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Hour)
	runJobs(t, r)
	*now = now.Add(24 * time.Hour)
	runJobs(t, r)
	var title string
	if err := d.QueryRow(`SELECT title FROM works WHERE id = ?`, a.WorkID).Scan(&title); err != nil || title != "Paper Moons" {
		t.Errorf("title %q, %v", title, err)
	}
	if src.fetches != 1 {
		t.Errorf("%d fetches, want 1", src.fetches)
	}
}
