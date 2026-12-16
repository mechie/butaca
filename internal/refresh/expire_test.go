package refresh

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/jobs"
)

const day = 24 * time.Hour

// runJob queues one job, runs it and says whether it gave up.
func runJob(t *testing.T, r *Refresher, kind, key string, payload any) (failed bool) {
	t.Helper()
	return jobState(t, r, kind, key, payload).Failed
}

// jobState queues one job, runs it and returns how it stands.
func jobState(t *testing.T, r *Refresher, kind, key string, payload any) jobs.State {
	t.Helper()
	if err := r.Queue.Enqueue(t.Context(), kind, key, payload, time.Time{}); err != nil {
		t.Fatal(err)
	}
	runner := &jobs.Runner{Queue: r.Queue, Handlers: r.Handlers(), Log: r.Log}
	if ran, err := runner.RunOne(t.Context()); !ran || err != nil {
		t.Fatalf("%s %s: ran %v, %v", kind, key, ran, err)
	}
	s, ok, err := r.Queue.Latest(t.Context(), kind, key)
	if err != nil || !ok {
		t.Fatalf("%s %s: %v %v", kind, key, ok, err)
	}
	return s
}

// seasonsKept lists, by number, whether each of a show's seasons still
// has its snapshot.
func seasonsKept(t *testing.T, d *sql.DB, showID int64) []bool {
	t.Helper()
	rows, err := d.Query(`SELECT metadata IS NOT NULL FROM works WHERE parent_id = ? ORDER BY sort_index`, showID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []bool
	for rows.Next() {
		var kept bool
		if err := rows.Scan(&kept); err != nil {
			t.Fatal(err)
		}
		out = append(out, kept)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// ageSeasons gives a show's seasons snapshots fetched ages[i] ago.
func ageSeasons(t *testing.T, r *Refresher, d *sql.DB, showID int64, ages ...time.Duration) {
	t.Helper()
	for i, age := range ages {
		at := r.now().Add(-age).Format(tsFormat)
		if _, err := d.Exec(`UPDATE works SET metadata = '{"episodes":[]}', metadata_at = ? WHERE parent_id = ? AND sort_index = ?`, at, showID, i+1); err != nil {
			t.Fatal(err)
		}
	}
}

// With a 40-day cap, works are refreshed from 20 days (half the cap, as
// the lead is longer) on, one every ten seconds, those past the cap
// first; a season fetched since the cap's cutoff keeps its snapshot.
func TestExpireQueuesAheadOfTheCap(t *testing.T) {
	t.Parallel()
	r, st, d, now := setup(t, &fakeTMDB{})
	r.Lead = 30 * day
	past := addShow(t, st, d, 201, 45)
	late := addShow(t, st, d, 202, 35)
	nearing := addShow(t, st, d, 203, 25)
	fresh := addShow(t, st, d, 204, 15)
	ageSeasons(t, r, d, past.WorkID, 45*day, day)
	if _, err := d.Exec(`UPDATE works SET cover_path = NULL`); err != nil {
		t.Fatal(err)
	}

	if err := r.expire(t.Context(), "tmdb", 40*day, *now); err != nil {
		t.Fatal(err)
	}
	at := func(after time.Duration) string { return now.Add(after).UTC().Format(tsFormat) }
	want := map[string]string{
		workKey(past.WorkID):    at(0), // its snapshot dropped, so first
		workKey(late.WorkID):    at(10 * time.Second),
		workKey(nearing.WorkID): at(20 * time.Second),
	}
	got, err := queryJobs(d, KindRefresh)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("queued %v, want %v (not %s)", got, want, workKey(fresh.WorkID))
	}
	for k, a := range want {
		if got[k] != a {
			t.Errorf("%s at %q, want %q", k, got[k], a)
		}
	}
	var meta sql.NullString
	if err := d.QueryRow(`SELECT metadata FROM works WHERE id = ?`, past.WorkID).Scan(&meta); err != nil || meta.Valid {
		t.Errorf("past the cap: metadata %v, %v", meta, err)
	}
	if got := seasonsKept(t, d, past.WorkID); len(got) != 2 || got[0] || !got[1] {
		t.Errorf("seasons kept %v, want only the one fetched a day ago", got)
	}
}

// No cap, no drop: a source with a zero cap loses nothing.
func TestScheduleWithoutACap(t *testing.T) {
	t.Parallel()
	r, st, d, _ := setup(t, &fakeTMDB{})
	r.MaxAge = map[string]time.Duration{"tmdb": 0}
	a := addShow(t, st, d, 201, 500)
	ageSeasons(t, r, d, a.WorkID, 500*day, 400*day)
	if err := r.Schedule(t.Context()); err != nil {
		t.Fatal(err)
	}
	var meta sql.NullString
	if err := d.QueryRow(`SELECT metadata FROM works WHERE id = ?`, a.WorkID).Scan(&meta); err != nil || !meta.Valid {
		t.Errorf("metadata %v, %v", meta, err)
	}
	if got := seasonsKept(t, d, a.WorkID); len(got) != 2 || !got[0] || !got[1] {
		t.Errorf("seasons kept %v", got)
	}
}

// A season's snapshot goes at the cap, not before.
func TestScheduleDropsExpiredSeasons(t *testing.T) {
	t.Parallel()
	r, st, d, _ := setup(t, &fakeTMDB{})
	a := addShow(t, st, d, 201, 10)
	ageSeasons(t, r, d, a.WorkID, 200*day, 10*day)
	if err := r.Schedule(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := seasonsKept(t, d, a.WorkID); len(got) != 2 || got[0] || !got[1] {
		t.Errorf("seasons kept %v, want only the second", got)
	}
}

// A refresh job gives up on a work that is gone or isn't the source's,
// without asking the provider.
func TestRefreshGivesUpOnWorksNotTheirs(t *testing.T) {
	t.Parallel()
	src := &fakeTMDB{}
	r, st, _, _ := setup(t, src)
	anime, _ := addAnime(t, st, 5, "Hoshi")
	for name, id := range map[string]int64{"gone": 9999, "another source's": anime.WorkID} {
		if !runJob(t, r, KindRefresh, workKey(id), refreshJob{id, "tmdb"}) {
			t.Errorf("%s work: the job didn't give up", name)
		}
	}
	if src.fetches != 0 {
		t.Errorf("%d fetches", src.fetches)
	}
}

// Without a cap, a work the provider deleted is left as it was.
func TestProviderDeletedWorkWithoutACap(t *testing.T) {
	t.Parallel()
	r, st, d, _ := setup(t, &fakeTMDB{gone: true})
	r.MaxAge = nil
	a := addShow(t, st, d, 201, 10)
	if !runJob(t, r, KindRefresh, workKey(a.WorkID), refreshJob{a.WorkID, "tmdb"}) {
		t.Error("the job didn't give up")
	}
	var meta sql.NullString
	if err := d.QueryRow(`SELECT metadata FROM works WHERE id = ?`, a.WorkID).Scan(&meta); err != nil || !meta.Valid {
		t.Errorf("metadata %v, %v", meta, err)
	}
}

// A refresh queues a show's episodes, and the cover of a work with none.
func TestRefreshQueuesEpisodesAndCover(t *testing.T) {
	t.Parallel()
	r, st, d, _ := setup(t, nil)
	src := withEpisodes(t, r)
	src.cover = "https://image.tmdb.org/cover.png"
	for _, c := range []struct {
		name             string
		typ              string
		hasCover         bool
		url              string
		noCovers         bool
		episodes, coverQ bool // queued
	}{
		{"show without a cover", "show", false, src.cover, false, true, true},
		{"film with a cover", "movie", true, src.cover, false, false, false},
		{"film sent no cover", "movie", false, "", false, false, false},
		{"no cover store", "movie", false, src.cover, true, false, false},
	} {
		a := addShow(t, st, d, 300, 10)
		cover := "NULL"
		if c.hasCover {
			cover = "'a.jpg'"
		}
		if _, err := d.Exec(`UPDATE works SET type = ?, cover_path = `+cover+` WHERE id = ?`, c.typ, a.WorkID); err != nil {
			t.Fatal(err)
		}
		src.cover = c.url
		covers := r.Covers
		if c.noCovers {
			r.Covers = nil
		}
		payload, _ := json.Marshal(refreshJob{a.WorkID, "tmdb"})
		if err := r.refresh(t.Context(), payload); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		r.Covers = covers
		for kind, want := range map[string]bool{KindEpisodes: c.episodes, KindCover: c.coverQ} {
			if got, _ := queryJobs(d, kind); (got[workKey(a.WorkID)] != "") != want {
				t.Errorf("%s: %s queued %t, want %t", c.name, kind, !want, want)
			}
		}
	}
}
