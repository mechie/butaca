package refresh

import (
	"testing"

	"github.com/mechie/butaca/internal/provider/anilist"
	"github.com/mechie/butaca/internal/provider/anilist/anilisttest"
	"github.com/mechie/butaca/internal/store"
)

const animeCover = "https://s4.anilist.co/file/1.png"

// A stored chain queues its show's cover when the show needs one and the
// chain has one, and a fetch of each film it has no snapshot of.
func TestAfterChain(t *testing.T) {
	t.Parallel()
	r, _, d, _ := setup(t, nil)
	season := []anilist.Entry{{ID: 1, Cover: animeCover}}
	for i, c := range []struct {
		name     string
		noCovers bool
		needs    bool
		seasons  []anilist.Entry
		cover    bool // queued
	}{
		{"needs a cover", false, true, season, true},
		{"has a cover", false, false, season, false},
		{"no cover store", true, true, season, false},
		{"no seasons", false, true, nil, false},
		{"season without a cover", false, true, []anilist.Entry{{ID: 1}}, false},
	} {
		id := int64(100 + i)
		covers := r.Covers
		if c.noCovers {
			r.Covers = nil
		}
		err := r.AfterChain(t.Context(), store.ChainApplied{ShowID: id, NeedsCover: c.needs}, &anilist.Chain{Seasons: c.seasons})
		r.Covers = covers
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := queryJobs(d, KindCover); (got[workKey(id)] != "") != c.cover {
			t.Errorf("%s: cover queued %t, want %t", c.name, !c.cover, c.cover)
		}
	}

	// Each film without a snapshot is fetched; one with is not.
	res := store.ChainApplied{ShowID: 200, Unfetched: map[int64]int64{11: 501, 12: 502}}
	chain := &anilist.Chain{Films: []anilist.Entry{{ID: 11}, {ID: 12}, {ID: 13}}}
	if err := r.AfterChain(t.Context(), res, chain); err != nil {
		t.Fatal(err)
	}
	got, _ := queryJobs(d, KindRefresh)
	if len(got) != 2 || got[workKey(501)] == "" || got[workKey(502)] == "" {
		t.Errorf("film fetches %v, want works 501 and 502", got)
	}

	// A chain with no show applied queues nothing.
	if err := r.AfterChain(t.Context(), store.ChainApplied{NeedsCover: true, Unfetched: map[int64]int64{14: 503}},
		&anilist.Chain{Seasons: season, Films: []anilist.Entry{{ID: 14}}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := queryJobs(d, KindRefresh); len(got) != 2 {
		t.Errorf("film fetches %v for a chain with no show", got)
	}
	if got, _ := queryJobs(d, KindCover); got[workKey(0)] != "" {
		t.Errorf("cover queued for no show: %v", got)
	}
}

// A show matched to a chain gets its cover, its films' fetches and its
// links, the last a few minutes on.
func TestAfterAnimeMatch(t *testing.T) {
	t.Parallel()
	r, _, d, now := setup(t, nil)
	linker, _ := fakeWikidata(t)
	r.Wikidata = linker
	res := store.ChainApplied{ShowID: 7, NeedsCover: true, Unfetched: map[int64]int64{11: 501}}
	chain := &anilist.Chain{Seasons: []anilist.Entry{{ID: 1, Cover: animeCover}}, Films: []anilist.Entry{{ID: 11}}}
	if err := r.AfterAnimeMatch(t.Context(), res, chain); err != nil {
		t.Fatal(err)
	}
	if got, _ := queryJobs(d, KindCover); got[workKey(7)] == "" {
		t.Errorf("no cover queued: %v", got)
	}
	if got, _ := queryJobs(d, KindRefresh); got[workKey(501)] == "" {
		t.Errorf("no film fetch queued: %v", got)
	}
	want := now.Add(linksAfterAdd).UTC().Format(tsFormat)
	if got, _ := queryJobs(d, KindLinks); got[linksKey] != want {
		t.Errorf("links at %q, want %q", got[linksKey], want)
	}
}

// Adding an anime show walks its chain; a film, or a show with no
// AniList to walk it, doesn't.
func TestAfterAddWalksAnimeShows(t *testing.T) {
	t.Parallel()
	r, _, _, _ := setup(t, nil)
	ctx := t.Context()
	walking := func(id int64) bool {
		t.Helper()
		w, err := r.Walking(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	if err := r.AfterAdd(ctx, "anilist", "show", 1); err != nil || walking(1) {
		t.Errorf("walk queued with no AniList (%v)", err)
	}
	r.AniList = anilisttest.New()
	if err := r.AfterAdd(ctx, "anilist", "movie", 2); err != nil || walking(2) {
		t.Errorf("walk queued for a film (%v)", err)
	}
	if err := r.AfterAdd(ctx, "anilist", "show", 3); err != nil || !walking(3) {
		t.Errorf("no walk queued for a show (%v)", err)
	}
}

// A walk gives up on a work that isn't an AniList show.
func TestWalkGivesUpOnWorksNotAnimeShows(t *testing.T) {
	t.Parallel()
	r, st, d, _ := setup(t, nil)
	src := fakeAniList()
	r.AniList = src
	ctx := t.Context()
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	film, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{
		Type: "movie", Title: "Hoshi 2", Source: "anilist", ExternalIDs: map[string]any{"anilist": 2},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	tmdb := addShow(t, st, d, 201, 10)
	for name, id := range map[string]int64{"film": film.WorkID, "TMDB show": tmdb.WorkID} {
		if !runJob(t, r, KindWalk, workKey(id), walkJob{WorkID: id}) {
			t.Errorf("%s: the walk didn't give up", name)
		}
	}
	if len(src.Walks) != 0 {
		t.Errorf("walked %v", src.Walks)
	}
}

// An episodes job gives up on a work that is gone or isn't a TMDB show,
// without asking TMDB.
func TestEpisodesGiveUpOnWorksNotTMDBShows(t *testing.T) {
	t.Parallel()
	r, st, d, _ := setup(t, nil)
	src := withEpisodes(t, r)
	film := addShow(t, st, d, 201, 10)
	if _, err := d.Exec(`UPDATE works SET type = 'movie' WHERE id = ?`, film.WorkID); err != nil {
		t.Fatal(err)
	}
	anime, _ := addAnime(t, st, 5, "Hoshi")
	for name, id := range map[string]int64{"gone": 9999, "film": film.WorkID, "anime": anime.WorkID} {
		if !runJob(t, r, KindEpisodes, workKey(id), episodesJob{id}) {
			t.Errorf("%s: the job didn't give up", name)
		}
	}
	if len(src.asked) != 0 {
		t.Errorf("asked TMDB for %v", src.asked)
	}
}
