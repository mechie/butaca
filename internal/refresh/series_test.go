package refresh

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

const tsFormat = "2006-01-02T15:04:05Z"

// fakeSeries is a Hardcover with one series: a book in the library, a
// novella and an announced sequel.
type fakeSeries struct{ reads int }

func (f *fakeSeries) ID() string              { return "hardcover" }
func (f *fakeSeries) Types() []string         { return []string{"book"} }
func (f *fakeSeries) Status() provider.Status { return provider.Status{} }
func (f *fakeSeries) Search(context.Context, string, string) ([]provider.Candidate, error) {
	return nil, nil
}
func (f *fakeSeries) Fetch(context.Context, string, string) (*provider.Work, error) {
	return nil, provider.ErrNotFound
}

func (f *fakeSeries) Series(_ context.Context, id string) (*provider.Series, error) {
	f.reads++
	if id == "79" {
		return &provider.Series{Name: " "}, nil
	}
	if id != "77" {
		return nil, provider.ErrNotFound
	}
	m := func(id, n, title, rel string) provider.SeriesMember {
		return provider.SeriesMember{Number: n, Candidate: provider.Candidate{Source: "hardcover", ID: id, Type: "book", Title: title, ReleaseDate: provider.Date(rel)}}
	}
	return &provider.Series{Name: "Orbit Cycle", Members: []provider.SeriesMember{
		m("501", "1", "The Long Orbit", "2019-09-10"), m("514", "1.5", "Between Stations", "2022"), m("502", "2", "Wide Orbit", ""),
	}}, nil
}

func TestSeriesSync(t *testing.T) {
	t.Parallel()
	r, st, d, now := setup(t, nil)
	ctx := t.Context()
	src := &fakeSeries{}
	r.Sources = []provider.Source{src}
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	a, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: "book", Title: "The Long Orbit", Source: "hardcover",
		ExternalIDs: map[string]any{"hardcover": 501, "hardcover_series": 77}, Metadata: []byte(`{}`)}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AfterAdd(ctx, "hardcover", "book", a.WorkID); err != nil {
		t.Fatal(err)
	}
	got, err := queryJobs(d, KindSeries)
	if err != nil || len(got) != 1 || got[seriesKey("hardcover", "77")] == "" {
		t.Fatalf("after the add: %v %v", got, err)
	}

	payload, _ := json.Marshal(seriesJob{"hardcover", "77"})
	if err := r.syncSeries(ctx, payload); err != nil {
		t.Fatal(err)
	}
	refreshes, err := queryJobs(d, KindRefresh)
	if err != nil || len(refreshes) != 2 {
		t.Fatalf("member fetches: %v %v", refreshes, err)
	}
	var times []string
	for _, at := range refreshes {
		times = append(times, at)
	}
	if times[0] == times[1] {
		t.Errorf("member fetches all at %v", times[0])
	}
	if first, second := now.Format(tsFormat), now.Add(memberGap).Format(tsFormat); !(times[0] == first && times[1] == second || times[1] == first && times[0] == second) {
		t.Errorf("member fetches at %v", times)
	}
	if err := r.AfterAdd(ctx, "hardcover", "book", a.WorkID); err != nil {
		t.Fatal(err)
	}
	if got, _ := queryJobs(d, KindSeries); len(got) != 1 {
		t.Errorf("a series already read, queued again: %v", got)
	}
	if _, err := d.Exec(`DELETE FROM jobs`); err != nil {
		t.Fatal(err)
	}

	// Read just now: not due. A week later, with an undated entry: due.
	if err := r.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := queryJobs(d, KindSeries); len(got) != 0 {
		t.Errorf("just read, queued %v", got)
	}
	*now = now.Add(8 * 24 * time.Hour)
	if err := r.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := queryJobs(d, KindSeries); len(got) != 1 {
		t.Errorf("a week on, queued %v", got)
	}

	payload, _ = json.Marshal(seriesJob{"hardcover", "78"})
	if err := r.syncSeries(ctx, payload); err == nil {
		t.Error("a missing series succeeded")
	}
}

// A series sent with no name isn't read again until its next sync.
func TestSeriesSyncUnnamed(t *testing.T) {
	t.Parallel()
	r, _, _, now := setup(t, nil)
	src := &fakeSeries{}
	r.Sources = []provider.Source{src}
	if err := r.Queue.Enqueue(t.Context(), KindSeries, seriesKey("hardcover", "79"), seriesJob{"hardcover", "79"}, *now); err != nil {
		t.Fatal(err)
	}
	runJobs(t, r)
	*now = now.Add(24 * time.Hour)
	runJobs(t, r)
	if src.reads != 1 {
		t.Errorf("%d reads, want 1", src.reads)
	}
}
