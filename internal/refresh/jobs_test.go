package refresh

import (
	"errors"
	"os"
	"testing"

	"github.com/mechie/butaca/internal/provider"
)

// A job gives up at once on a payload it can't read and on a provider it
// isn't set up for; one a provider failed for is tried again.
func TestJobsGiveUpOrRetry(t *testing.T) {
	t.Parallel()
	r, st, d, _ := setup(t, nil)
	a := addShow(t, st, d, 201, 10)
	key := workKey(a.WorkID)
	for _, kind := range []string{KindRefresh, KindCover, KindWalk, KindEpisodes, KindSeries} {
		if !runJob(t, r, kind, "unreadable", "not a job") {
			t.Errorf("%s: gave a job it can't read another go", kind)
		}
	}
	for _, c := range []struct {
		kind    string
		key     string
		payload any
	}{
		{KindRefresh, key, refreshJob{a.WorkID, "tmdb"}},
		{KindWalk, key, walkJob{WorkID: a.WorkID}},
		{KindLinks, linksKey, struct{}{}},
		{KindDates, datesKey, struct{}{}},
		{KindEpisodes, key, episodesJob{a.WorkID}},
		{KindSeries, "series", seriesJob{"hardcover", "77"}},
	} {
		if !runJob(t, r, c.kind, c.key, c.payload) {
			t.Errorf("%s: kept trying with nothing to ask", c.kind)
		}
	}

	src := &fakeTMDB{err: errors.New("tmdb: 503")}
	r.Sources = []provider.Source{src}
	al := fakeAniList()
	al.Err = errors.New("anilist: 503")
	r.AniList = al
	anime, _ := addAnime(t, st, 5, "Hoshi")
	for _, c := range []struct {
		kind    string
		key     string
		payload any
	}{
		{KindRefresh, key, refreshJob{a.WorkID, "tmdb"}},
		{KindWalk, workKey(anime.WorkID), walkJob{WorkID: anime.WorkID}},
	} {
		if s := jobState(t, r, c.kind, c.key, c.payload); s.Failed || !s.Pending {
			t.Errorf("%s: %+v, want it tried again", c.kind, s)
		}
	}
}

// A cover downloaded for a work with none is set, with nothing to remove.
func TestCoverJobForAWorkWithoutOne(t *testing.T) {
	t.Parallel()
	r, st, d, _ := setup(t, nil)
	a := addShow(t, st, d, 201, 0)
	if _, err := d.Exec(`UPDATE works SET cover_path = NULL WHERE id = ?`, a.WorkID); err != nil {
		t.Fatal(err)
	}
	if runJob(t, r, KindCover, workKey(a.WorkID), coverJob{a.WorkID, "https://image.tmdb.org/cover.png", "tmdb"}) {
		t.Fatal("the cover job gave up")
	}
	var name string
	if err := d.QueryRow(`SELECT coalesce(cover_path, '') FROM works WHERE id = ?`, a.WorkID).Scan(&name); err != nil || name == "" {
		t.Errorf("cover %q, %v", name, err)
	}
	if ents, err := os.ReadDir(r.Covers.Dir); err != nil || len(ents) != 2 {
		t.Errorf("cover files %v, %v; want the cover and its thumbnail", ents, err)
	}
}
