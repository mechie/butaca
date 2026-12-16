package refresh

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider/anilist"
	"github.com/mechie/butaca/internal/provider/anilist/anilisttest"
	"github.com/mechie/butaca/internal/store"
)

// fakeAniList holds a three-entry chain: season → film → airing season.
func fakeAniList() *anilisttest.Fake {
	f := anilisttest.New(
		anilisttest.Entry(1, "TV", "", "Hoshi 1", "2020-04-02", anilisttest.Sequel(2)),
		anilisttest.Entry(2, "MOVIE", "", "Hoshi 2", "2021-01-15", anilisttest.Prequel(1), anilisttest.Sequel(3)),
		anilisttest.Entry(3, "TV", "", "Hoshi 3", "2026-10-03", anilisttest.Prequel(2)),
	)
	for _, e := range f.Entries {
		e.Description = "About " + e.Romaji + "."
	}
	f.Entries[3].Status = "RELEASING"
	return f
}

func TestAnimeWalk(t *testing.T) {
	t.Parallel()
	r, st, _, now := setup(t, nil)
	src := fakeAniList()
	r.AniList = src
	ctx := t.Context()
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	// Picked at the airing season.
	added, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{
		Type: "show", Title: "Hoshi 3", Source: "anilist", ExternalIDs: map[string]any{"anilist": 3},
		Seasons: []store.CatalogSeason{{Number: 1, Title: "Hoshi 3", ExternalIDs: map[string]any{"anilist": 3}}},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AfterAdd(ctx, "anilist", "show", added.WorkID); err != nil {
		t.Fatal(err)
	}
	if w, _ := r.Walking(ctx, added.WorkID); !w {
		t.Fatal("walk not queued")
	}
	runner := &jobs.Runner{Queue: r.Queue, Handlers: r.Handlers(), Log: r.Log}
	if ran, err := runner.RunOne(ctx); !ran || err != nil {
		t.Fatal(ran, err)
	}
	if w, _ := r.Walking(ctx, added.WorkID); w {
		t.Error("still walking")
	}
	e, err := st.Entry(ctx, u.ID, added.EntryID)
	if err != nil {
		t.Fatal(err)
	}
	if e.Work.Title != "Hoshi 1" || e.Work.ExternalIDs["anilist"] != 1.0 || len(e.Seasons) != 2 ||
		e.Seasons[0].Title != "Hoshi 1" || e.Seasons[1].Title != "Hoshi 3" || e.Seasons[1].ID != added.Season {
		t.Errorf("show %+v seasons %+v", e.Work, e.Seasons)
	}
	cs, err := st.WorkCollections(ctx, u.ID, added.WorkID)
	if err != nil || len(cs) != 1 || cs[0].Total != 2 {
		t.Errorf("collections %+v %v", cs, err)
	}
	// The show is described as its root.
	var meta string
	r.Queue.DB.QueryRowContext(ctx, `SELECT metadata FROM works WHERE id = ?`, added.WorkID).Scan(&meta)
	if got := anilist.Describe(json.RawMessage(meta)); got != "About Hoshi 1." {
		t.Errorf("description %q", got)
	}
	// The show's cover (now keyed by its root), and a fetch of the new
	// film, which brings its own.
	var covers, fetches int
	r.Queue.DB.QueryRowContext(ctx, `SELECT count(*) FROM jobs WHERE kind = ? AND done_at IS NULL AND payload LIKE '%s4.anilist.co%'`, KindCover).Scan(&covers)
	r.Queue.DB.QueryRowContext(ctx, `SELECT count(*) FROM jobs WHERE kind = ? AND done_at IS NULL AND payload ->> '$.source' = 'anilist'`, KindRefresh).Scan(&fetches)
	if covers != 1 || fetches != 1 {
		t.Errorf("%d cover jobs, %d fetches", covers, fetches)
	}
	if len(src.Walks) != 1 {
		t.Errorf("walked %v", src.Walks)
	}

	// Something airs: a week later it's walked again, fresh.
	*now = now.Add(8 * 24 * time.Hour)
	if err := r.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	if w, _ := r.Walking(ctx, added.WorkID); !w {
		t.Error("no weekly walk queued")
	}
}

// addAnime adds a show picked at an AniList entry and returns it.
func addAnime(t *testing.T, st *store.Store, id int64, title string) (store.Added, int64) {
	t.Helper()
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(t.Context(), "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	added, err := st.AddFromCatalog(t.Context(), u.ID, store.CatalogWork{
		Type: "show", Title: title, Source: "anilist", ExternalIDs: map[string]any{"anilist": id},
		Seasons: []store.CatalogSeason{{Number: 1, Title: title, ExternalIDs: map[string]any{"anilist": id}}},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	return added, u.ID
}

// A film picked as a show isn't a season of its chain: it stays a show
// of its own, as picked, and keeps the chain it was walked with.
func TestAnimeWalkNotASeason(t *testing.T) {
	t.Parallel()
	r, st, _, _ := setup(t, nil)
	r.AniList = fakeAniList()
	ctx := t.Context()
	added, userID := addAnime(t, st, 2, "Hoshi 2")
	if err := r.Queue.Enqueue(ctx, KindWalk, workKey(added.WorkID), walkJob{WorkID: added.WorkID}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	runner := &jobs.Runner{Queue: r.Queue, Handlers: r.Handlers(), Log: r.Log}
	if ran, err := runner.RunOne(ctx); !ran || err != nil {
		t.Fatal(ran, err)
	}
	if s, _, _ := r.Queue.Latest(ctx, KindWalk, workKey(added.WorkID)); s.Pending || s.Failed {
		t.Errorf("walk %+v", s)
	}
	e, err := st.Entry(ctx, userID, added.EntryID)
	if err != nil {
		t.Fatal(err)
	}
	if e.Work.Title != "Hoshi 2" || e.Work.ExternalIDs["anilist"] != 2.0 || len(e.Seasons) != 1 || e.Seasons[0].ID != added.Season {
		t.Errorf("show %+v seasons %+v", e.Work, e.Seasons)
	}
	var meta string
	var shows, collections int
	r.Queue.DB.QueryRowContext(ctx, `SELECT metadata FROM works WHERE id = ?`, added.WorkID).Scan(&meta)
	r.Queue.DB.QueryRowContext(ctx, `SELECT count(*) FROM works WHERE type = 'show' AND parent_id IS NULL`).Scan(&shows)
	r.Queue.DB.QueryRowContext(ctx, `SELECT count(*) FROM collections`).Scan(&collections)
	if got := anilist.Describe(json.RawMessage(meta)); got != "About Hoshi 2." {
		t.Errorf("description %q", got)
	}
	if shows != 1 || collections != 0 {
		t.Errorf("%d shows, %d collections: the chain was applied", shows, collections)
	}
}

// Rewalk's walk asks AniList past the cache; the weekly one doesn't.
func TestAnimeRewalkIsFresh(t *testing.T) {
	t.Parallel()
	r, st, _, _ := setup(t, nil)
	src := fakeAniList()
	r.AniList = src
	ctx := t.Context()
	added, _ := addAnime(t, st, 3, "Hoshi 3")
	runner := &jobs.Runner{Queue: r.Queue, Handlers: r.Handlers(), Log: r.Log}
	if err := r.Queue.Enqueue(ctx, KindWalk, workKey(added.WorkID), walkJob{WorkID: added.WorkID}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if ran, err := runner.RunOne(ctx); !ran || err != nil {
		t.Fatal(ran, err)
	}
	// Only the walks matter here, not the cover and film fetches queued.
	if _, err := r.Queue.DB.ExecContext(ctx, `DELETE FROM jobs WHERE kind != ?`, KindWalk); err != nil {
		t.Fatal(err)
	}
	if err := r.Rewalk(ctx, added.WorkID); err != nil {
		t.Fatal(err)
	}
	if ran, err := runner.RunOne(ctx); !ran || err != nil {
		t.Fatal(ran, err)
	}
	if len(src.Fresh) != 2 || src.Fresh[0] || !src.Fresh[1] {
		t.Errorf("walks %v, fresh %v; want a cached walk, then a fresh one", src.Walks, src.Fresh)
	}
}

// A walk whose show was merged away meanwhile is done; one whose entry
// AniList no longer has gives up rather than retrying for days.
func TestAnimeWalkGone(t *testing.T) {
	t.Parallel()
	r, st, _, _ := setup(t, nil)
	r.AniList = fakeAniList()
	ctx := t.Context()
	runner := &jobs.Runner{Queue: r.Queue, Handlers: r.Handlers(), Log: r.Log}
	if err := r.Queue.Enqueue(ctx, KindWalk, workKey(999), walkJob{WorkID: 999}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if ran, err := runner.RunOne(ctx); !ran || err != nil {
		t.Fatal(ran, err)
	}
	if s, _, _ := r.Queue.Latest(ctx, KindWalk, workKey(999)); s.Pending || s.Failed {
		t.Errorf("walk of a merged show: %+v", s)
	}

	added, _ := addAnime(t, st, 404, "Lost Signal")
	if err := r.Queue.Enqueue(ctx, KindWalk, workKey(added.WorkID), walkJob{WorkID: added.WorkID}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if ran, err := runner.RunOne(ctx); !ran || err != nil {
		t.Fatal(ran, err)
	}
	if s, _, _ := r.Queue.Latest(ctx, KindWalk, workKey(added.WorkID)); s.Pending || !s.Failed {
		t.Errorf("walk of an entry AniList lacks: %+v", s)
	}
}
