package refresh

import (
	"context"
	"database/sql"
	"strconv"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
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
		// Not a titles backfill: a work without a snapshot is fetched again.
		workKey(noSnapshot.WorkID): now.UTC().Format("2006-01-02T15:04:05Z"),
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

// fakeIGDB answers fetches with a game's genres.
type fakeIGDB struct {
	broken bool
	gone   string // an ID it no longer has
}

func (f *fakeIGDB) ID() string      { return "igdb" }
func (f *fakeIGDB) Types() []string { return []string{"game"} }
func (f *fakeIGDB) Status() provider.Status {
	if f.broken {
		return provider.Status{BrokenUntil: time.Now().Add(time.Hour)}
	}
	return provider.Status{}
}
func (f *fakeIGDB) Search(context.Context, string, string) ([]provider.Candidate, error) {
	return nil, nil
}
func (f *fakeIGDB) Fetch(_ context.Context, typ, id string) (*provider.Work, error) {
	if id == f.gone {
		return nil, provider.ErrNotFound
	}
	return &provider.Work{
		Candidate:   provider.Candidate{Source: "igdb", ID: id, Type: typ, Title: "Tidewalker"},
		ExternalIDs: map[string]any{"igdb": 7001},
		Raw:         []byte(`[{"id":7001,"genres":[{"id":12,"name":"Role-playing (RPG)"}]}]`),
	}, nil
}

// Games fetched before genres were asked for are fetched again, a slice
// of IGDB's budget a day, unless its breaker is open; one IGDB no longer
// has is tried once, not every day.
// Games in a library are fetched again weekly until they're out, and so
// is one whose stored day may stand for a whole month or more.
func TestSweepGamesToCome(t *testing.T) {
	t.Parallel()
	src := &fakeIGDB{}
	r, st, d, now := setup(t, nil)
	r.Sources = []provider.Source{src}
	ctx := t.Context()
	u, err := (&store.Shared{DB: d}).EnsureUser(ctx, "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	date := func(days int, layout string) string { return now.AddDate(0, 0, days).UTC().Format(layout) }
	const dated = `[{"first_release_date":1,"release_dates":[{"date_format":0}],"genres":[]}]`
	var want []string
	var ungenred string
	for i, g := range []struct {
		name, release, meta string
		days                int // since it was fetched
		due                 bool
	}{
		{"undated", "", dated, 8, true},
		{"fetched this week", "", dated, 6, false},
		{"out today", date(0, time.DateOnly), dated, 9, true},
		{"out yesterday", date(-1, time.DateOnly), dated, 8, false},
		{"this month", date(0, "2006-01"), dated, 10, true},
		{"this year", date(0, "2006"), dated, 11, true},
		{"last year", date(-366, "2006"), dated, 8, false},
		{"a year's last day, taken for a day", "2020-12-31", `[{"first_release_date":1,"genres":[]}]`, 12, true},
		{"a quarter's last day, known to be a day", "2020-06-30", dated, 8, false},
		{"another day, no formats", "2020-06-29", `[{"first_release_date":1,"genres":[]}]`, 8, false},
		{"dated by hand, IGDB has no date", "2020-05", `[{"genres":[]}]`, 13, true},
		{"in the Trash", "", dated, 8, false},
		{"out, its genres never asked for", "2020-03-03", `[{"first_release_date":1,"release_dates":[{"date_format":0}]}]`, 8, false},
	} {
		a, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: "game", Title: g.name, Source: "igdb",
			ReleaseDate: fuzzy.Date(g.release), ExternalIDs: map[string]any{"igdb": 7100 + i}, Metadata: []byte(g.meta)}, false)
		if err != nil {
			t.Fatal(err)
		}
		if g.name == "in the Trash" {
			if _, err := d.Exec(`UPDATE library_entries SET deleted_at = '2026-01-01T00:00:00Z' WHERE id = ?`, a.EntryID); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := d.Exec(`UPDATE works SET metadata_at = ? WHERE id = ?`, date(-g.days, tsFormat), a.WorkID); err != nil {
			t.Fatal(err)
		}
		if g.due {
			want = append(want, workKey(a.WorkID))
		}
		ungenred = workKey(a.WorkID) // the last one
	}
	src.broken = true
	if err := r.sweep(ctx); err != nil {
		t.Fatal(err)
	}
	wantJobs(t, d, KindRefresh, map[string]string{})
	src.broken = false
	if err := r.sweep(ctx); err != nil {
		t.Fatal(err)
	}
	// Stalest first: undated 8 days, out today 9, this month 10, this
	// year 11, the made-up day 12, the one
	// dated by hand 13.
	// The sweep goes on to the genres after them.
	jobs := map[string]string{ungenred: now.UTC().Format(tsFormat)}
	for i, k := range want {
		jobs[k] = now.Add(time.Duration(len(want)-1-i) * sweepEvery["igdb"]).UTC().Format(tsFormat)
	}
	wantJobs(t, d, KindRefresh, jobs)
}

func TestSweepBackfillsGenres(t *testing.T) {
	t.Parallel()
	src := &fakeIGDB{gone: "7002"}
	r, st, d, now := setup(t, nil)
	r.Sources = []provider.Source{src}
	ctx := t.Context()
	u, err := (&store.Shared{DB: d}).EnsureUser(ctx, "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	a, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: "game", Title: "Tidewalker", Source: "igdb",
		ExternalIDs: map[string]any{"igdb": 7001}, Metadata: []byte(`[{"id":7001}]`)}, false)
	if err != nil {
		t.Fatal(err)
	}
	gone, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: "game", Title: "Lost Signal", Source: "igdb",
		ExternalIDs: map[string]any{"igdb": 7002}, Metadata: []byte(`[{"id":7002}]`)}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE works SET metadata_at = '2025-01-01T00:00:00Z' WHERE id IN (?, ?)`, a.WorkID, gone.WorkID); err != nil {
		t.Fatal(err)
	}
	src.broken = true
	if err := r.sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := queryJobs(d, KindRefresh); len(got) != 0 {
		t.Errorf("queued %v while the breaker is open", got)
	}
	src.broken = false
	if err := r.sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := queryJobs(d, KindRefresh); len(got) != 2 || got[workKey(a.WorkID)] != now.UTC().Format("2006-01-02T15:04:05Z") {
		t.Fatalf("queued %v, want works %d now and %d", got, a.WorkID, gone.WorkID)
	}
	if _, err := d.Exec(`UPDATE jobs SET run_after = ?`, now.UTC().Format("2006-01-02T15:04:05Z")); err != nil { // the second one is due later in the day
		t.Fatal(err)
	}
	runJobs(t, r)
	var genres string
	d.QueryRow(`SELECT genres FROM works WHERE id = ?`, a.WorkID).Scan(&genres)
	if genres != `["role_playing"]` {
		t.Errorf("genres after the backfill: %q", genres)
	}
	// The one IGDB no longer has is asked again, with room in the slice;
	// the one it filled isn't.
	if err := r.sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := queryJobs(d, KindRefresh); len(got) != 1 || got[workKey(gone.WorkID)] == "" {
		t.Errorf("queued again: %v, want work %d alone", got, gone.WorkID)
	}
}
