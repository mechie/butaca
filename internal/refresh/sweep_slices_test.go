package refresh

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist/anilisttest"
	"github.com/mechie/butaca/internal/store"
)

// fullTMDB is a TMDB that has episodes and collections.
type fullTMDB struct{ *fakeEpisodes }

func (fullTMDB) Series(context.Context, string) (*provider.Series, error) {
	return nil, provider.ErrNotFound
}

func wantJobs(t *testing.T, d *sql.DB, kind string, want map[string]string) {
	t.Helper()
	got, err := queryJobs(d, kind)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(got, want) {
		t.Errorf("%s jobs %v, want %v", kind, got, want)
	}
}

// Each slice's jobs come in a day at most, a whole one at least.
func TestSweepEveryFitsADay(t *testing.T) {
	t.Parallel()
	for slice, every := range sweepEvery {
		if every <= 0 || every > 24*time.Hour || perDay(slice) < 1 {
			t.Errorf("%s: a job every %v, %d a day", slice, every, perDay(slice))
		}
	}
}

// The day's sweep queues, in each slice, what is due: anime shows a
// week after a walk while something is open and a month after
// otherwise, films without lengths, TMDB shows in production a week
// after a fetch, shows without episodes, works without titles and
// series, one job per interval of the slice from now.
func TestSweepQueuesEverySlice(t *testing.T) {
	t.Parallel()
	r, st, d, now := setup(t, nil)
	r.Sources = []provider.Source{fullTMDB{&fakeEpisodes{fakeTMDB: &fakeTMDB{}}}, &fakeSeries{}}
	r.AniList = anilisttest.New()
	ctx := t.Context()
	at := func(after time.Duration) string { return now.Add(after).UTC().Format(tsFormat) }

	walked := func(id int64, open bool, age time.Duration) int64 {
		t.Helper()
		a, _ := addAnime(t, st, id, "Hoshi")
		chain, _ := json.Marshal(map[string]any{"anilist_chain": map[string]any{"description": "d", "duration": 24, "genres": []string{}}, "open": open})
		if _, err := d.Exec(`UPDATE works SET metadata = ?, metadata_at = ? WHERE id = ?`, string(chain), now.Add(-age).Format(tsFormat), a.WorkID); err != nil {
			t.Fatal(err)
		}
		return a.WorkID
	}
	walked(11, true, 3*day)
	openDue := walked(12, true, 8*day)
	walked(13, false, 10*day)
	closedDue := walked(14, false, 31*day)

	u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	film, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: "movie", Title: "Hoshi: The Film", Source: "anilist",
		ExternalIDs: map[string]any{"anilist": 21}, Metadata: []byte(`{"Media":{"id":21}}`), Titles: map[string]string{}}, false)
	if err != nil {
		t.Fatal(err)
	}

	airing := addShow(t, st, d, 201, 8)
	recent := addShow(t, st, d, 202, 2)
	untitled := addShow(t, st, d, 203, 10)
	for id, meta := range map[int64]string{airing.WorkID: `{"in_production":true}`, recent.WorkID: `{"in_production":true}`} {
		if _, err := d.Exec(`UPDATE works SET metadata = ? WHERE id = ?`, meta, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.Exec(`UPDATE works SET titles = NULL WHERE id = ?`, untitled.WorkID); err != nil {
		t.Fatal(err)
	}

	for _, w := range []store.CatalogWork{
		{Type: "book", Title: "The Long Orbit", Source: "hardcover", ExternalIDs: map[string]any{"hardcover": 501, "hardcover_series": 77}, Metadata: []byte(`{}`)},
		{Type: "movie", Title: "Paper Moons: Origins", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 401, "tmdb_collection": 9}},
	} {
		if _, err := st.AddFromCatalog(ctx, u.ID, w, false); err != nil {
			t.Fatal(err)
		}
	}

	if err := r.sweep(ctx); err != nil {
		t.Fatal(err)
	}
	wantJobs(t, d, KindWalk, map[string]string{
		workKey(closedDue): at(0),
		workKey(openDue):   at(sweepEvery["anilist"]),
	})
	wantJobs(t, d, KindRefresh, map[string]string{
		workKey(film.WorkID):     at(0),
		workKey(airing.WorkID):   at(0),
		workKey(untitled.WorkID): at(0),
	})
	wantJobs(t, d, KindEpisodes, map[string]string{
		workKey(airing.WorkID):   at(0),
		workKey(recent.WorkID):   at(sweepEvery[episodesBackfill]),
		workKey(untitled.WorkID): at(2 * sweepEvery[episodesBackfill]),
	})
	wantJobs(t, d, KindSeries, map[string]string{
		seriesKey("hardcover", "77"): at(0),
		seriesKey("tmdb", "9"):       at(0),
	})
}

// A series is read again a week after its last read while one of its
// entries is undated or to come, a month after otherwise.
func TestSweepSeriesCadence(t *testing.T) {
	t.Parallel()
	r, st, d, now := setup(t, nil)
	r.Sources = []provider.Source{&fakeSeries{}}
	ctx := t.Context()
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: "book", Title: "The Long Orbit", Source: "hardcover",
		ExternalIDs: map[string]any{"hardcover": 501, "hardcover_series": 77}, Metadata: []byte(`{}`)}, false); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(seriesJob{"hardcover", "77"})
	if err := r.syncSeries(ctx, payload); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		stage string
		age   time.Duration
		due   bool
	}{
		{"an entry undated", 3 * day, false},
		{"an entry undated", 8 * day, true},
		{"all dated", 10 * day, false},
		{"all dated", 31 * day, true},
	} {
		if c.stage == "all dated" {
			if _, err := d.Exec(`UPDATE works SET release_date = '2020' WHERE release_date IS NULL`); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := d.Exec(`DELETE FROM jobs`); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Exec(`UPDATE collections SET synced_at = ? WHERE user_id IS NULL`, now.Add(-c.age).Format(tsFormat)); err != nil {
			t.Fatal(err)
		}
		if err := r.sweepSeries(ctx); err != nil {
			t.Fatal(err)
		}
		got, _ := queryJobs(d, KindSeries)
		if (len(got) == 1) != c.due || len(got) > 1 {
			t.Errorf("%s, read %v ago: queued %v, want due %t", c.stage, c.age, got, c.due)
		}
	}
}
