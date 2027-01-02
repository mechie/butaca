package match

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/store/storetest"
)

// has puts AniList's show id in the user's library, with the season it is,
// and returns the entry.
func (s *animeSetup) has(t *testing.T, id int64, title string) int64 {
	t.Helper()
	ids := map[string]any{"anilist": id}
	a, err := s.store.AddFromCatalog(t.Context(), s.user, store.CatalogWork{Type: "show", Title: title, Source: "anilist", ExternalIDs: ids,
		Seasons: []store.CatalogSeason{{Number: 1, Title: title, ExternalIDs: ids}}}, false)
	if err != nil {
		t.Fatal(err)
	}
	return a.EntryID
}

// imported adds works, queues their matches and returns the one of key.
func (s *animeSetup) imported(t *testing.T, key string, works ...storetest.ImportedWork) store.Match {
	t.Helper()
	for _, w := range works {
		if _, err := storetest.Add(t.Context(), s.store, s.user, w); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.m.QueueAll(t.Context(), s.user); err != nil {
		t.Fatal(err)
	}
	return s.byTitle(t)[key]
}

// The seasons the user places for a show they have are said of that show's,
// which has all of AniList's by then, and nothing merges.
func TestSeasonsIntoLibrary(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newAnimeSetup(t)
	had := s.has(t, 9101, "Star Garden")
	show, err := s.store.Entry(ctx, s.user, had)
	if err != nil {
		t.Fatal(err)
	}
	// One entered by hand, and one AniList has dropped, are numbered after
	// those it has.
	s.exec(t, `INSERT INTO works (type, title, parent_id, sort_index, is_custom, external_ids) VALUES ('show', 'Star Garden Zero', `+itoa(show.Work.ID)+`, 3, 0, '{"anilist": 9999}')`)
	s.exec(t, `INSERT INTO works (type, title, parent_id, sort_index, is_custom) VALUES ('show', 'Star Garden S2', `+itoa(show.Work.ID)+`, 2, 1)`)
	w := animeWork("show", "garden", "garden", nil, pass(1, "done", "2020"), pass(2, "done", "2021"), pass(3, "done", "2022"))
	w.Hints.Uncertain = true
	mt := s.imported(t, "show:garden", w)
	if err := s.m.PickAnimeShow(ctx, s.user, mt.ID, "9102", 0.7); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	mt = s.byTitle(t)["show:garden"]
	if mt.Proposal == nil || len(mt.Proposal.Seasons) != 3 {
		t.Fatalf("walked %+v", mt)
	}
	of := func(i int) int64 { return mt.Proposal.Seasons[i].WorkID }
	res, err := s.m.AcceptAnimeSeasons(ctx, s.user, mt.ID, 9102, map[int64]int64{of(0): 9104, of(1): 9101, of(2): 0})
	if err != nil || res.Into != had {
		t.Fatalf("accepting %+v, %v", res, err)
	}
	if show, err = s.store.Entry(ctx, s.user, had); err != nil || len(show.Seasons) != 5 || show.Seasons[3].IsCustom == show.Seasons[4].IsCustom {
		t.Fatalf("the show's seasons %+v, %v", show.Seasons, err)
	}
	if len(res.Seasons) != 3 || res.Seasons[of(0)] != show.Seasons[2].ID || res.Seasons[of(1)] != show.Seasons[0].ID || res.Seasons[of(2)] != 0 {
		t.Errorf("seasons %v, of %+v", res.Seasons, show.Seasons)
	}
	if got := s.byTitle(t)["show:garden"]; got.Status != store.MatchReview || got.EntryID != mt.EntryID {
		t.Errorf("match %+v", got)
	}
}

// What the walk found is kept for a library's show as for any, and a failure
// to queue what it needs next is the job's to try again.
func TestWalkIntoLibrary(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newAnimeSetup(t)
	had := s.has(t, 9101, "Star Garden")
	whole := animeWork("show", "garden", "garden", nil, pass(0, "done", "2020"))
	whole.Hints.Uncertain = true
	mt := s.imported(t, "show:garden", whole)
	// The library's doesn't say yet that it has this season.
	if into, err := s.m.WholeShowInto(ctx, s.user, mt, "9104"); err != nil || into != 0 {
		t.Fatalf("into %d, %v", into, err)
	}
	if got := s.byTitle(t)["show:garden"]; got.Status != store.MatchPending {
		t.Errorf("held for nothing: %+v", got)
	}
	if err := s.m.PickAnimeShow(ctx, s.user, mt.ID, "9104", 0.7); err != nil {
		t.Fatal(err)
	}
	ch, err := s.al.Walk(ctx, 9104)
	if err != nil {
		t.Fatal(err)
	}
	chain, err := json.Marshal(ch)
	if err != nil {
		t.Fatal(err)
	}
	walked := store.AnimeProposal{Seed: 9104, Chain: chain}
	s.exec(t, `CREATE TRIGGER broken BEFORE INSERT ON jobs BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	if err := s.m.proposed(ctx, s.user, mt, walked); err == nil || !strings.Contains(err.Error(), "broken") {
		t.Errorf("with no job to be queued: %v", err)
	}
	s.exec(t, `DROP TRIGGER broken`)
	s.runAll(t)
	got := s.byTitle(t)["show:garden"]
	if got.Status != store.MatchReview || got.EntryID != mt.EntryID || got.Proposal == nil || len(got.Proposal.Chain) == 0 {
		t.Errorf("match %+v", got)
	}
	if show, err := s.store.Entry(ctx, s.user, had); err != nil || len(show.Seasons) != 3 {
		t.Errorf("the show %+v, %v", show, err)
	}
	if into, err := s.m.WholeShowInto(ctx, s.user, got, "9104"); err != nil || into != had {
		t.Errorf("picked again: into %d, %v", into, err)
	}
}

// A walk that's stored but not accepted yet when the user is asked about a
// merge decides nothing after that: the job's own, or their earlier pick's.
func TestWalkWhileAsked(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newAnimeSetup(t)
	had := s.has(t, 9101, "Star Garden")
	walked := func(mt store.Match, seed int64, by string) store.AnimeProposal {
		t.Helper()
		if err := s.m.propose(ctx, s.user, mt.ID, itoa(seed), 1, by); err != nil {
			t.Fatal(err)
		}
		ch, err := s.al.Walk(ctx, seed)
		if err != nil {
			t.Fatal(err)
		}
		keep, err := s.store.KeepSeasons(ctx, s.user, mt.ID)
		if err != nil {
			t.Fatal(err)
		}
		p := store.AnimeProposal{Seed: seed, Sure: true}
		p.Seasons, _ = MapSeasons(mt.Title, keep, ch)
		if p.Chain, err = json.Marshal(ch); err != nil {
			t.Fatal(err)
		}
		if p, err = s.store.SetAnimeWalk(ctx, s.user, mt.ID, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	left := func(key string, mt store.Match, proposal bool) {
		t.Helper()
		if got := s.byTitle(t)[key]; got.Status != store.MatchReview || got.EntryID != mt.EntryID || (got.Proposal != nil) != proposal {
			t.Errorf("%s: %+v", key, got)
		}
	}

	seasons := s.imported(t, "show:seasons", animeWork("show", "seasons", "Star Garden", nil, pass(1, "done", "2020")))
	job := walked(seasons, 9101, "auto")
	if res, err := s.m.AcceptAnimeSeasons(ctx, s.user, seasons.ID, 9101, nil); err != nil || res.Into != had {
		t.Fatalf("placing seasons: %+v, %v", res, err)
	}
	if _, err := s.m.acceptAnime(ctx, s.user, seasons.ID, job, "auto"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the job's: %v", err)
	}
	left("show:seasons", seasons, true)

	whole := s.imported(t, "show:whole", animeWork("show", "whole", "whole", nil, pass(0, "done", "2020")))
	earlier := walked(whole, 9301, "user")
	if into, err := s.m.WholeShowInto(ctx, s.user, whole, "9101"); err != nil || into != had {
		t.Fatalf("picking again: %d, %v", into, err)
	}
	if _, err := s.m.acceptAnime(ctx, s.user, whole.ID, earlier, "user"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the earlier pick's: %v", err)
	}
	left("show:whole", whole, false)

	// Nor does one in the library that they've replaced with another.
	replaced := walked(whole, 9101, "user")
	if err := s.m.PickAnimeShow(ctx, s.user, whole.ID, "9201", 1); err != nil {
		t.Fatal(err)
	}
	if res, err := s.m.acceptAnime(ctx, s.user, whole.ID, replaced, "user"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the one replaced: %+v, %v", res, err)
	}
	left("show:whole", whole, true)
}

// meanwhile is a source that something happens during a fetch from.
type meanwhile struct {
	provider.Source
	do func()
}

func (m meanwhile) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	m.do()
	return m.Source.Fetch(ctx, typ, id)
}

// An import kept as entered while its pick is being fetched takes it no more.
func TestPickOfDecided(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newAnimeSetup(t)
	s.tmdb.works = append(s.tmdb.works, work("tmdb", "7", "movie", "Low Tide", "2020", ""))
	if _, err := s.store.AddFromCatalog(ctx, s.user, store.CatalogWork{Type: "movie", Title: "Low Tide", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 7}}, false); err != nil {
		t.Fatal(err)
	}
	mt := s.imported(t, "movie:tide", storetest.ImportedWork{NewEntry: store.NewEntry{Type: "movie", Title: "Tide"}, Hints: store.ImportHints{Key: "movie:tide"}})
	s.m.Sources = []provider.Source{meanwhile{s.tmdb, func() {
		if err := s.store.KeepCustom(ctx, s.user, mt.ID); err != nil {
			t.Error(err)
		}
	}}}
	if res, err := s.m.Accept(ctx, s.user, mt.ID, "tmdb", "7", "user", 1); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("picked: %+v, %v", res, err)
	}
	if got := s.byTitle(t)["movie:tide"]; got.Status != store.MatchKeptCustom || got.EntryID != mt.EntryID {
		t.Errorf("match %+v", got)
	}
}

// What the matching job is sure of merges by itself, but for an import kept
// apart, which is left to the user.
func TestJobIntoLibrary(t *testing.T) {
	t.Parallel()
	s := newAnimeSetup(t)
	had := s.has(t, 9101, "Star Garden")
	works := make([]storetest.ImportedWork, 2)
	for i, key := range []string{"sure", "apart"} {
		works[i] = animeWork("show", key, "Star Garden", nil, pass(1, "done", "2020"))
		works[i].Hints.KeepApart = key == "apart"
	}
	s.imported(t, "show:sure", works...)
	s.runAll(t)
	ms := s.byTitle(t)
	if m := ms["show:sure"]; m.Status != store.MatchAccepted || m.DecidedBy != "auto" || m.EntryID != had {
		t.Errorf("sure: %+v", m)
	}
	if m := ms["show:apart"]; m.Status != store.MatchReview || m.EntryID == had {
		t.Errorf("kept apart: %+v", m)
	}
}

func TestWholeShowInto(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newAnimeSetup(t)
	had := s.has(t, 9101, "Star Garden")
	ms := map[string]store.Match{}
	for key, p := range map[string]storetest.ImportedPass{"whole": pass(0, "done", "2020"), "seasons": pass(1, "done", "2020"), "trashed": pass(0, "done", "2021"), "kept": pass(0, "done", "2022")} {
		ms[key] = s.imported(t, "show:"+key, animeWork("show", key, key, nil, p))
	}
	if err := s.store.TrashEntry(ctx, s.user, ms["trashed"].EntryID); err != nil {
		t.Fatal(err)
	}
	if err := s.store.KeepCustom(ctx, s.user, ms["kept"].ID); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]int64{"whole": had, "seasons": 0, "trashed": 0, "kept": 0} {
		mt, err := s.store.Match(ctx, s.user, ms[key].ID)
		if err != nil {
			t.Fatal(err)
		}
		into, err := s.m.WholeShowInto(ctx, s.user, mt, "9101")
		if err != nil || into != want {
			t.Errorf("%s: into %d, %v, want %d", key, into, err, want)
		}
		held := store.MatchReview
		if want == 0 {
			held = mt.Status
		}
		if got, err := s.store.Match(ctx, s.user, mt.ID); err != nil || got.Status != held {
			t.Errorf("%s: then %s, %v", key, got.Status, err)
		}
	}
	mt, err := s.store.Match(ctx, s.user, ms["whole"].ID)
	if err != nil {
		t.Fatal(err)
	}
	if into, err := s.m.WholeShowInto(ctx, s.user, mt, "9201"); err != nil || into != 0 {
		t.Errorf("one not in the library: into %d, %v", into, err)
	}
}

// A work in the library with no cover gets the one fetched with the pick, and
// an import's own cover goes once the import is the provider's work, not
// while the user is asked.
func TestPickCovers(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newAnimeSetup(t)
	s.tmdb.works = append(s.tmdb.works, work("tmdb", "7", "movie", "Low Tide", "2020", ""), work("tmdb", "8", "movie", "High Tide", "2021", ""))
	for i := range s.tmdb.works {
		s.tmdb.works[i].CoverURL = "https://images.example.com/a.jpg"
	}
	a, err := s.store.AddFromCatalog(ctx, s.user, store.CatalogWork{Type: "movie", Title: "Low Tide", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 7}}, false)
	if err != nil {
		t.Fatal(err)
	}
	anime := animeWork("show", "garden", "garden", nil, pass(1, "done", "2020"))
	film := storetest.ImportedWork{NewEntry: store.NewEntry{Type: "movie", Title: "Tide", ReleaseDate: fuzzy.Date("2020")}, Hints: store.ImportHints{Key: "movie:tide"}}
	show, tide := s.imported(t, "show:garden", anime), s.imported(t, "movie:tide", film)
	own := func(mt store.Match) string {
		name := strings.Repeat("abcdefghijklmnopqrstuvwxyz"[mt.ID:mt.ID+1], 26) + ".jpg"
		file := filepath.Join(s.m.Refresh.Covers.Dir, name)
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		s.exec(t, `UPDATE works SET cover_path = '`+name+`' WHERE id = `+itoa(mt.WorkID))
		return file
	}
	there := func(file string) bool { _, err := os.Stat(file); return err == nil }

	file := own(tide)
	res, err := s.m.Accept(ctx, s.user, tide.ID, "tmdb", "7", "user", 1)
	if err != nil || res.Into != a.EntryID || !there(file) {
		t.Errorf("one in the library: %+v, %v, its cover there: %t", res, err, there(file))
	}
	if queued, err := s.queue.Pending(ctx, refresh.KindCover, "work:"+itoa(a.WorkID)); err != nil || !queued {
		t.Error("the library's has no cover queued")
	}
	if res, err = s.m.Accept(ctx, s.user, tide.ID, "tmdb", "8", "user", 1); err != nil || res.Into != 0 || there(file) {
		t.Errorf("one that isn't: %+v, %v, its cover there: %t", res, err, there(file))
	}

	file = own(show)
	if err := s.m.PickAnimeShow(ctx, s.user, show.ID, "9201", 1); err != nil {
		t.Fatal(err)
	}
	s.exec(t, `DELETE FROM jobs WHERE kind <> '`+KindAnimeWalk+`'`)
	s.runAll(t)
	if res, err = s.m.AcceptAnimeSeasons(ctx, s.user, show.ID, 9201, nil); err != nil || res.Into != 0 || there(file) {
		t.Errorf("an anime show: %+v, %v, its cover there: %t", res, err, there(file))
	}
}
