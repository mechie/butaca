package refresh

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/openlibrary"
	"github.com/mechie/butaca/internal/store"
)

// brokenTMDB is a TMDB whose breaker is open.
type brokenTMDB struct{ fakeTMDB }

func (b *brokenTMDB) Status() provider.Status {
	return provider.Status{Name: "tmdb", BrokenUntil: time.Now().Add(time.Hour)}
}

func TestSweepAiringShows(t *testing.T) {
	r, st, d, now := setup(t, &fakeTMDB{})
	ctx := t.Context()
	airing := addShow(t, st, d, 201, 8)
	ended := addShow(t, st, d, 202, 8)
	recent := addShow(t, st, d, 203, 2)
	more := addShow(t, st, d, 204, 9)
	for _, x := range []struct {
		id   int64
		meta string
	}{
		{airing.WorkID, `{"id":201,"in_production":true,"status":"Returning Series"}`},
		{ended.WorkID, `{"id":202,"in_production":false,"status":"Ended"}`},
		{recent.WorkID, `{"id":203,"in_production":true}`},
		{more.WorkID, `{"id":204,"status":"Returning Series"}`},
	} {
		if _, err := d.Exec(`UPDATE works SET metadata = ? WHERE id = ?`, x.meta, x.id); err != nil {
			t.Fatal(err)
		}
	}
	// A slice of two a day, twelve hours apart.
	defer func(e time.Duration) { sweepEvery["tmdb"] = e }(sweepEvery["tmdb"])
	sweepEvery["tmdb"] = 12 * time.Hour
	if err := r.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := queryJobs(d, KindRefresh)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		workKey(more.WorkID):   now.UTC().Format("2006-01-02T15:04:05Z"), // stalest first
		workKey(airing.WorkID): now.Add(12 * time.Hour).UTC().Format("2006-01-02T15:04:05Z"),
	}
	if len(got) != len(want) {
		t.Fatalf("queued %v, want %v", got, want)
	}
	for k, at := range want {
		if got[k] != at {
			t.Errorf("%s at %q, want %q", k, got[k], at)
		}
	}
}

// Ended shows in someone's library are fetched again monthly: a cancelled
// show can come back.
func TestSweepEndedShows(t *testing.T) {
	t.Parallel()
	r, st, d, now := setup(t, &fakeTMDB{})
	stale := addShow(t, st, d, 211, 40)
	fresh := addShow(t, st, d, 212, 20)
	unwatched := addShow(t, st, d, 213, 40)
	if _, err := d.Exec(`UPDATE works SET metadata = '{"in_production":false,"status":"Ended"}' WHERE parent_id IS NULL`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE library_entries SET deleted_at = '2026-01-01T00:00:00Z' WHERE id = ?`, unwatched.EntryID); err != nil {
		t.Fatal(err)
	}
	if err := r.Schedule(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := queryJobs(d, KindRefresh)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[workKey(stale.WorkID)] != now.UTC().Format("2006-01-02T15:04:05Z") {
		t.Errorf("queued %v, want only work %d (not %d, too fresh, or %d, in no library)", got, stale.WorkID, fresh.WorkID, unwatched.WorkID)
	}
}

func TestSweepBackfillsTitles(t *testing.T) {
	src := &fakeTMDB{}
	r, st, d, now := setup(t, src)
	ctx := t.Context()
	var untitled []int64
	for i := range 3 {
		a := addShow(t, st, d, 301+i, 10)
		untitled = append(untitled, a.WorkID)
	}
	titled := addShow(t, st, d, 310, 10)
	noSnapshot := addShow(t, st, d, 311, 10)
	custom := addShow(t, st, d, 312, 10)
	trashed := addShow(t, st, d, 313, 10)
	for _, q := range []string{
		`UPDATE works SET titles = NULL WHERE parent_id IS NULL AND id <> ` + strconv.FormatInt(titled.WorkID, 10),
		`UPDATE works SET metadata = NULL WHERE id = ` + strconv.FormatInt(noSnapshot.WorkID, 10),
		`UPDATE works SET is_custom = 1 WHERE id = ` + strconv.FormatInt(custom.WorkID, 10),
		`UPDATE works SET deleted_at = '2026-01-01T00:00:00Z' WHERE id = ` + strconv.FormatInt(trashed.WorkID, 10),
	} {
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	got, err := (&store.Shared{DB: st.DB}).UntitledTMDBWorks(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ID != untitled[0] || got[2].ID != untitled[2] {
		t.Fatalf("untitled works %+v, want %v", got, untitled)
	}
	// A slice of two a day, twelve hours apart, oldest first.
	defer func(e time.Duration) { sweepEvery[titlesBackfill] = e }(sweepEvery[titlesBackfill])
	sweepEvery[titlesBackfill] = 12 * time.Hour
	if err := r.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	jobs, err := queryJobs(d, KindRefresh)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		workKey(untitled[0]): now.UTC().Format("2006-01-02T15:04:05Z"),
		workKey(untitled[1]): now.Add(12 * time.Hour).UTC().Format("2006-01-02T15:04:05Z"),
	}
	if len(jobs) != len(want) {
		t.Fatalf("queued %v, want %v", jobs, want)
	}
	for k, at := range want {
		if jobs[k] != at {
			t.Errorf("%s at %q, want %q", k, jobs[k], at)
		}
	}
	*now = now.Add(13 * time.Hour)
	runJobs(t, r)
	var titles string
	d.QueryRow(`SELECT titles FROM works WHERE id = ?`, untitled[0]).Scan(&titles)
	if titles != `{"ca":"Llunes de Paper"}` {
		t.Errorf("titles after the backfill: %q", titles)
	}
	if got, _ := (&store.Shared{DB: st.DB}).UntitledTMDBWorks(ctx, 10); len(got) != 1 || got[0].ID != untitled[2] {
		t.Errorf("still untitled: %+v", got)
	}
}

// fakeOpenLibrary fetches every book with its record.
type fakeOpenLibrary struct{}

func (fakeOpenLibrary) ID() string              { return "openlibrary" }
func (fakeOpenLibrary) Types() []string         { return []string{"book"} }
func (fakeOpenLibrary) Status() provider.Status { return provider.Status{} }
func (fakeOpenLibrary) Search(context.Context, string, string) ([]provider.Candidate, error) {
	return nil, nil
}

func (fakeOpenLibrary) Fetch(_ context.Context, typ, id string) (*provider.Work, error) {
	return &provider.Work{
		Candidate:   provider.Candidate{Source: "openlibrary", ID: id, Type: typ, Title: "Book " + id},
		ExternalIDs: map[string]any{"openlibrary": id},
		Raw:         []byte(`{"search":{"docs":[]},"work":{"description":"About ` + id + `."}}`),
	}, nil
}

// Open Library works fetched before Fetch kept the record are fetched
// again, once.
func TestSweepBackfillsOpenLibraryRecords(t *testing.T) {
	t.Parallel()
	r, st, d, _ := setup(t, nil)
	r.Sources = []provider.Source{fakeOpenLibrary{}}
	ctx := t.Context()
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	book := func(id, meta string) int64 {
		a, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: "book", Title: id, Source: "openlibrary",
			ExternalIDs: map[string]any{"openlibrary": id}, Metadata: json.RawMessage(meta)}, false)
		if err != nil {
			t.Fatal(err)
		}
		return a.WorkID
	}
	old := book("OL1W", `{"numFound":1,"docs":[{"key":"/works/OL1W"}]}`)
	book("OL2W", `{"search":{"docs":[]},"work":{}}`)
	if err := r.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := queryJobs(d, KindRefresh); len(got) != 1 || got[workKey(old)] == "" {
		t.Fatalf("queued %v, want only work %d", got, old)
	}
	runJobs(t, r)
	var meta string
	d.QueryRow(`SELECT metadata FROM works WHERE id = ?`, old).Scan(&meta)
	if got := openlibrary.Describe(json.RawMessage(meta)); got != "About OL1W." {
		t.Errorf("description after the backfill: %q", got)
	}
	if got, _ := (&store.Shared{DB: st.DB}).UnrecordedOpenLibraryWorks(ctx, 10); len(got) != 0 {
		t.Errorf("still to fetch: %+v", got)
	}
}

func TestSweepSkipsBrokenSource(t *testing.T) {
	t.Parallel()
	r, st, d, _ := setup(t, nil)
	r.Sources = []provider.Source{&brokenTMDB{}}
	a := addShow(t, st, d, 201, 8)
	if _, err := d.Exec(`UPDATE works SET metadata = '{"in_production":true}' WHERE id = ?`, a.WorkID); err != nil {
		t.Fatal(err)
	}
	if err := r.sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, _ := queryJobs(d, KindRefresh); len(got) != 0 {
		t.Errorf("queued %v while the breaker is open", got)
	}
}

// queryJobs returns the pending jobs of a kind: key → run_after.
func queryJobs(d *sql.DB, kind string) (map[string]string, error) {
	rows, err := d.Query(`SELECT key, run_after FROM jobs WHERE kind = ? AND done_at IS NULL`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, at string
		if err := rows.Scan(&k, &at); err != nil {
			return nil, err
		}
		out[k] = at
	}
	return out, rows.Err()
}
