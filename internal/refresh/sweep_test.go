package refresh

import (
	"database/sql"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider"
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

func TestSweepSkipsBrokenSource(t *testing.T) {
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
