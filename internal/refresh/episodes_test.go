package refresh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider"
)

// fakeEpisodes is a TMDB whose season 2 is gone.
type fakeEpisodes struct {
	*fakeTMDB
	asked []string
	stale bool // a request came from the cache's side
	down  int  // a season TMDB fails on
}

func (f *fakeEpisodes) Episodes(ctx context.Context, id string, n int) (json.RawMessage, error) {
	f.asked = append(f.asked, fmt.Sprintf("%s/%d", id, n))
	f.stale = f.stale || !provider.IsFresh(ctx)
	switch n {
	case 2:
		return nil, provider.ErrNotFound
	case f.down:
		return nil, errors.New("tmdb: 503")
	}
	return json.RawMessage(`{"episodes":[{"episode_number":1,"air_date":"2022-04-01","runtime":50}]}`), nil
}

func withEpisodes(t *testing.T, r *Refresher) *fakeEpisodes {
	t.Helper()
	f := &fakeEpisodes{fakeTMDB: &fakeTMDB{}}
	r.Sources = []provider.Source{f}
	return f
}

func seasonLengths(t *testing.T, r *Refresher, showID int64) []string {
	t.Helper()
	rows, err := r.Shared.DB.QueryContext(t.Context(), `SELECT sort_index, coalesce(minutes, -1), coalesce(episodes, -1)
		FROM works WHERE parent_id = ? ORDER BY sort_index`, showID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n, minutes, episodes int
		if err := rows.Scan(&n, &minutes, &episodes); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%d:%d/%d", n, minutes, episodes))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// A TMDB show's episodes are fetched once it's added; a season TMDB no
// longer has is stored with none, so it isn't asked for again.
func TestEpisodesAfterAdd(t *testing.T) {
	t.Parallel()
	r, st, d, _ := setup(t, nil)
	src := withEpisodes(t, r)
	show := addShow(t, st, d, 201, 0)
	if err := r.AfterAdd(t.Context(), "tmdb", "show", show.WorkID); err != nil {
		t.Fatal(err)
	}
	runJobs(t, r)
	if !slices.Equal(src.asked, []string{"201/1", "201/2"}) || src.stale {
		t.Errorf("asked %v, stale %v", src.asked, src.stale)
	}
	if got := seasonLengths(t, r, show.WorkID); !slices.Equal(got, []string{"1:50/1", "2:-1/0"}) {
		t.Errorf("seasons %v", got)
	}
	if got, err := r.Shared.TMDBShowsWithoutEpisodes(t.Context(), 10); err != nil || len(got) != 0 {
		t.Errorf("still without episodes: %v %v", got, err)
	}
}

// Shows fetched before episodes were get them from the sweep; a refresh
// fetches them again, its new seasons' too.
func TestEpisodesBackfillAndRefresh(t *testing.T) {
	t.Parallel()
	r, st, d, now := setup(t, nil)
	src := withEpisodes(t, r)
	recent := addShow(t, st, d, 200, 10)
	if err := r.Schedule(t.Context()); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Hour)
	runJobs(t, r)
	if !slices.Equal(src.asked, []string{"200/1", "200/2"}) {
		t.Errorf("backfill asked %v", src.asked)
	}
	if got := seasonLengths(t, r, recent.WorkID); !slices.Equal(got, []string{"1:50/1", "2:-1/0"}) {
		t.Errorf("seasons %v", got)
	}

	src.asked = nil
	old := addShow(t, st, d, 201, 160)
	if _, err := d.Exec(`UPDATE works SET metadata = '{"episodes":[]}' WHERE parent_id = ?`, old.WorkID); err != nil {
		t.Fatal(err)
	}
	if err := r.Schedule(t.Context()); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Hour)
	runJobs(t, r)
	if !slices.Equal(src.asked, []string{"201/1", "201/2", "201/3"}) || src.stale {
		t.Errorf("after the refresh asked %v, stale %v", src.asked, src.stale)
	}
}

// A season that fails doesn't keep the show's others from their episodes.
func TestEpisodesPastAFailedSeason(t *testing.T) {
	t.Parallel()
	r, st, d, _ := setup(t, nil)
	src := withEpisodes(t, r)
	src.down = 1
	show := addShow(t, st, d, 201, 160)
	if err := r.episodes(t.Context(), json.RawMessage(fmt.Sprintf(`{"work_id":%d}`, show.WorkID))); err == nil {
		t.Error("no error for the failed season")
	}
	if got := seasonLengths(t, r, show.WorkID); !slices.Equal(got, []string{"1:-1/-1", "2:-1/0"}) {
		t.Errorf("seasons %v", got)
	}
}
