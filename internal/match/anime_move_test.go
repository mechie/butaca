package match

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
	al "github.com/mechie/butaca/internal/provider/anilist/anilisttest"
	"github.com/mechie/butaca/internal/provider/wikidata"
	"github.com/mechie/butaca/internal/store"
)

// animeSnapshot and drama are TMDB snapshots: Japanese animation, and
// not.
var (
	animeSnapshot = json.RawMessage(`{"genres": [{"id": 16, "name": "Animation"}], "original_language": "ja", "origin_country": ["JP"]}`)
	drama         = json.RawMessage(`{"genres": [{"id": 18, "name": "Drama"}], "original_language": "en", "origin_country": ["US"]}`)
)

// tmdbShow is a TMDB show with seasons named as TMDB names them.
func tmdbShow(id int, title string, snapshot json.RawMessage, seasons ...string) store.CatalogWork {
	w := store.CatalogWork{Type: "show", Title: title, Source: "tmdb", ExternalIDs: map[string]any{"tmdb": id, "imdb": "tt0000001"},
		Metadata: snapshot}
	for i, name := range seasons {
		w.Seasons = append(w.Seasons, store.CatalogSeason{Number: i + 1, Title: name, ExternalIDs: map[string]any{"tmdb": id*10 + i + 1}})
	}
	return w
}

// wikidataKnows answers a show lookup for TMDB 5001 with AniList 9101.
func wikidataKnows(t *testing.T) *wikidata.Linker {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rows string
		if strings.Contains(r.FormValue("query"), `"5001"`) {
			rows = `{"al": {"type": "literal", "value": "9101"}, "date": {"type": "literal", "value": "2019-04-01T00:00:00Z"}}`
		}
		w.Write([]byte(`{"results": {"bindings": [` + rows + `]}}`))
	}))
	t.Cleanup(srv.Close)
	l := wikidata.New(provider.NewClient("wikidata", "test", provider.Limits{}, nil, slog.New(slog.DiscardHandler)))
	l.Endpoint = srv.URL
	return l
}

func TestAnimeMovedOffTMDB(t *testing.T) {
	t.Parallel()
	s := newAnimeSetup(t)
	s.m.Wikidata = wikidataKnows(t)
	ctx := t.Context()
	add := func(user int64, w store.CatalogWork) store.Added {
		t.Helper()
		a, err := s.store.AddFromCatalog(ctx, user, w, false)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	// Star Garden: Wikidata knows it, and TMDB's three seasons are the
	// chain's three. Alex watched the first two.
	garden := add(s.user, tmdbShow(5001, "Star Garden", animeSnapshot, "Season 1", "Season 2", "Season 3"))
	sh := &store.Shared{DB: s.store.DB}
	if err := sh.SetSeasonEpisodes(ctx, garden.Seasons[0], json.RawMessage(`{"episodes":[{"episode_number":1,"runtime":24}]}`)); err != nil {
		t.Fatal(err)
	}
	for i, year := range []string{"2020", "2021"} {
		d, _ := fuzzy.Parse(year)
		if _, err := s.store.AddPass(ctx, s.user, garden.EntryID, store.PassInput{SeasonID: garden.Seasons[i], Status: "done",
			Started: d, Finished: d}); err != nil {
			t.Fatal(err)
		}
	}
	// Long River: Wikidata doesn't know it; TMDB names its first season
	// after the arc AniList has as its second entry.
	river := add(s.user, tmdbShow(5002, "Long River", animeSnapshot, "Kaigan Arc", "Season 2"))
	// Paper Sky: a film both have, found by its title.
	sky := store.CatalogWork{Type: "movie", Title: "Paper Sky", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 7001},
		Metadata: animeSnapshot}
	skyAlex := add(s.user, sky)
	skyRobin := add(s.robin, sky)
	// Not anime.
	drama := add(s.user, tmdbShow(5003, "Paper Moons", drama, "Season 1"))

	if err := s.queue.Enqueue(ctx, KindAnimeMoves, "tmdb", struct{}{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)

	// Star Garden moved on its own, its seasons and passes kept.
	var ids, links string
	var meta, cover *string
	if err := s.store.DB.QueryRowContext(ctx, `SELECT external_ids, coalesce(links, ''), metadata ->> '$.tmdb', cover_path FROM works WHERE id = ?`,
		garden.WorkID).Scan(&ids, &links, &meta, &cover); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ids, `"anilist":9101`) || strings.Contains(ids, `"tmdb"`) || links != `{"tmdb":[5001]}` || meta != nil {
		t.Errorf("Star Garden: ids %s, links %s", ids, links)
	}
	seasons, passes := s.seasonsOf(t, garden.WorkID)
	if seasons[1] != 9101 || seasons[2] != 9102 || seasons[3] != 9104 || len(seasons) != 3 {
		t.Errorf("Star Garden seasons %v", seasons)
	}
	if !slices.Equal(passes[9101], []string{"done 2020"}) || !slices.Equal(passes[9102], []string{"done 2021"}) {
		t.Errorf("Star Garden passes %v", passes)
	}
	if w, err := sh.Work(ctx, garden.WorkID, "tmdb"); err != nil || w.SourceID != "" {
		t.Errorf("Star Garden still refreshes from TMDB: %+v, %v", w, err)
	}
	// Its seasons' TMDB episodes went with it, and a fetch under way
	// can't store them again.
	var tmdbSeasons int
	if err := s.store.DB.QueryRowContext(ctx, `SELECT count(*) FROM works WHERE parent_id = ? AND json_type(metadata, '$.episodes') = 'array'`,
		garden.WorkID).Scan(&tmdbSeasons); err != nil || tmdbSeasons != 0 {
		t.Errorf("Star Garden keeps %d seasons' TMDB episodes (%v)", tmdbSeasons, err)
	}
	if err := sh.SetSeasonEpisodes(ctx, garden.Seasons[0], json.RawMessage(`{"episodes":[]}`)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("stored TMDB episodes on a moved season: %v", err)
	}
	late := store.CatalogWork{Type: "show", Title: "Star Garden", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 1}}
	if err := sh.RefreshWork(ctx, garden.WorkID, late); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a TMDB refresh landed on a moved show: %v", err)
	}

	// Long River's arc maps by its name, but TMDB split it differently:
	// review, with the proposal.
	byWork := map[int64]store.Match{}
	for _, st := range store.MatchStatuses {
		for _, u := range []int64{s.user, s.robin} {
			ms, err := s.store.Matches(ctx, u, st, store.Window{Limit: 100})
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range ms {
				if m.WorkID != skyRobin.WorkID || u == s.robin {
					byWork[m.WorkID] = m
				}
			}
		}
	}
	rm := byWork[river.WorkID]
	if rm.Status != store.MatchReview || rm.Proposal == nil || rm.Proposal.Seed != 9301 || rm.Proposal.Sure {
		t.Fatalf("Long River %+v %+v", rm, rm.Proposal)
	}
	if len(rm.Proposal.Seasons) != 2 || rm.Proposal.Seasons[0].AniList != 9302 || rm.Proposal.Seasons[0].How != "title" {
		t.Errorf("Long River mapping %+v", rm.Proposal.Seasons)
	}
	// Accepted with TMDB's season 2 mapped to none: with no passes, it
	// goes.
	res, err := s.m.AcceptAnimeSeasons(ctx, s.user, rm.ID, 9301, map[int64]int64{river.Seasons[1]: 0})
	if err != nil || res.WorkID != river.WorkID {
		t.Fatalf("accept Long River: %+v, %v", res, err)
	}
	if seasons, _ := s.seasonsOf(t, river.WorkID); len(seasons) != 2 || seasons[1] != 9301 || seasons[2] != 9302 {
		t.Errorf("Long River seasons %v", seasons)
	}

	// Paper Sky moved for both users; robin's row closed with alex's.
	if skyAlex.WorkID != skyRobin.WorkID {
		t.Fatal("the film isn't shared")
	}
	if err := s.store.DB.QueryRowContext(ctx, `SELECT external_ids FROM works WHERE id = ?`, skyAlex.WorkID).Scan(&ids); err != nil ||
		ids != `{"anilist":9401}` {
		t.Errorf("Paper Sky ids %s, %v", ids, err)
	}
	if m := byWork[skyAlex.WorkID]; m.Status != store.MatchAccepted || m.Source != "anilist" {
		t.Errorf("Paper Sky (robin's row) %+v", m)
	}

	// Paper Moons stays TMDB's, with no match row.
	if _, ok := byWork[drama.WorkID]; ok {
		t.Error("a drama was matched")
	}

	// Nothing is proposed twice.
	if err := s.queue.Enqueue(ctx, KindAnimeMoves, "tmdb", struct{}{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	moves, err := (&store.Shared{DB: s.store.DB}).QueueAnimeMoves(ctx, 10)
	if err != nil || len(moves) != 0 {
		t.Errorf("moves again: %+v, %v", moves, err)
	}
}

func TestMoveBySeed(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newAnimeSetup(t)
	add := func(w store.CatalogWork) {
		t.Helper()
		if _, err := s.store.AddFromCatalog(ctx, s.user, w, false); err != nil {
			t.Fatal(err)
		}
	}
	add(tmdbShow(5001, "Star Garden", animeSnapshot, "Season 1"))
	add(store.CatalogWork{Type: "movie", Title: "Paper Sky", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 7001}, Metadata: animeSnapshot})
	add(store.CatalogWork{Type: "movie", Title: "Gone Film", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 7002}, Metadata: animeSnapshot})
	add(store.CatalogWork{Type: "movie", Title: "Paper Sky (import)", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 7003}, Metadata: animeSnapshot})
	moves, err := (&store.Shared{DB: s.store.DB}).QueueAnimeMoves(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	matchOf := map[string]store.UserMatch{}
	for _, mv := range moves {
		matchOf[mv.TMDB] = mv.Matches[0]
	}
	if len(matchOf) != 4 {
		t.Fatalf("moves %+v", moves)
	}

	t.Run("a show is proposed and walked later", func(t *testing.T) {
		um := matchOf["5001"]
		done, err := s.m.moveBySeed(ctx, um, "show", "9101")
		if err != nil || !done {
			t.Fatalf("done %v, %v", done, err)
		}
		mt, err := s.store.Match(ctx, um.UserID, um.MatchID)
		if err != nil || mt.Proposal == nil || mt.Proposal.Seed != 9101 || mt.Proposal.By != "auto" {
			t.Errorf("match %+v, %v", mt, err)
		}
		if walking, err := s.m.Walking(ctx, um.MatchID, 9101); err != nil || !walking {
			t.Errorf("walking %v, %v", walking, err)
		}
	})

	t.Run("a film AniList has is accepted", func(t *testing.T) {
		um := matchOf["7001"]
		done, err := s.m.moveBySeed(ctx, um, "movie", "9401")
		if err != nil || !done {
			t.Fatalf("done %v, %v", done, err)
		}
		mt, err := s.store.Match(ctx, um.UserID, um.MatchID)
		if err != nil || mt.Status != store.MatchAccepted || mt.Source != "anilist" {
			t.Errorf("match %+v, %v", mt, err)
		}
	})

	t.Run("a film kept apart that would merge is left to the search", func(t *testing.T) {
		// The user has the AniList film already (accepted above too).
		if _, err := s.m.moveBySeed(ctx, matchOf["7001"], "movie", "9401"); err != nil {
			t.Fatal(err)
		}
		um := matchOf["7003"]
		if _, err := s.store.DB.Exec(`UPDATE matches SET hints = json_set(coalesce(hints, '{}'), '$.keep_apart', json('true')) WHERE id = ?`, um.MatchID); err != nil {
			t.Fatal(err)
		}
		done, err := s.m.moveBySeed(ctx, um, "movie", "9401")
		if err != nil || done {
			t.Errorf("done %v, %v; want false, nil", done, err)
		}
		if mt, err := s.store.Match(ctx, um.UserID, um.MatchID); err != nil || mt.Status == store.MatchAccepted {
			t.Errorf("match %+v, %v", mt, err)
		}
	})

	t.Run("a film AniList lost is left to the search", func(t *testing.T) {
		um := matchOf["7002"]
		done, err := s.m.moveBySeed(ctx, um, "movie", "9999")
		if err != nil || done {
			t.Errorf("done %v, %v; want false, nil", done, err)
		}
		if mt, err := s.store.Match(ctx, um.UserID, um.MatchID); err != nil || mt.Status == store.MatchAccepted {
			t.Errorf("match %+v, %v", mt, err)
		}
	})

	t.Run("a film AniList sends without a title is left to the search", func(t *testing.T) {
		e := al.Entry(9402, "MOVIE", "", "", "2016-08-01")
		s.al.Entries[9402] = &e
		um := matchOf["7002"]
		done, err := s.m.moveBySeed(ctx, um, "movie", "9402")
		if err != nil || done {
			t.Errorf("done %v, %v; want false, nil", done, err)
		}
	})

	t.Run("a match dealt with meanwhile is done", func(t *testing.T) {
		gone := store.UserMatch{UserID: s.user, MatchID: 987654}
		for _, typ := range []string{"show", "movie"} {
			if done, err := s.m.moveBySeed(ctx, gone, typ, "9401"); err != nil || !done {
				t.Errorf("%s: done %v, %v", typ, done, err)
			}
		}
	})
}

// moveShow adds a TMDB anime show to a fresh setup and returns the user's
// match for it after the moves job ran.
func moveShow(t *testing.T, s *animeSetup, w store.CatalogWork) store.Match {
	t.Helper()
	ctx := t.Context()
	a, err := s.store.AddFromCatalog(ctx, s.user, w, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.queue.Enqueue(ctx, KindAnimeMoves, "tmdb", struct{}{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	s.runAll(t)
	for _, st := range store.MatchStatuses {
		ms, err := s.store.Matches(ctx, s.user, st, store.Window{Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ms {
			if m.WorkID == a.WorkID {
				return m
			}
		}
	}
	t.Fatal("no match for the moved show")
	return store.Match{}
}

// Wikidata names the entry whatever the show is called: AniList's search
// for this title finds nothing.
func TestWikidataNamesTheEntry(t *testing.T) {
	t.Parallel()
	s := newAnimeSetup(t)
	s.m.Wikidata = wikidataKnows(t)
	mt := moveShow(t, s, tmdbShow(5001, "Nameless Wonder", animeSnapshot, "Season 1"))
	if mt.Proposal == nil || mt.Proposal.Seed != 9101 || mt.Proposal.By != "auto" {
		t.Errorf("proposal %+v", mt.Proposal)
	}
	for _, q := range s.al.Batches {
		for _, query := range q {
			t.Errorf("AniList was searched for %q", query.Text)
		}
	}
}

// Without Wikidata, or when it can't answer, the title is searched.
func TestMoveSearchesWithoutWikidata(t *testing.T) {
	t.Parallel()
	failing := func(t *testing.T) *wikidata.Linker {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "no", http.StatusBadRequest)
		}))
		t.Cleanup(srv.Close)
		l := wikidata.New(provider.NewClient("wikidata", "test", provider.Limits{}, nil, slog.New(slog.DiscardHandler)))
		l.Endpoint = srv.URL
		return l
	}
	for name, linker := range map[string]*wikidata.Linker{"not configured": nil, "failing": failing(t)} {
		s := newAnimeSetup(t)
		s.m.Wikidata = linker
		mt := moveShow(t, s, tmdbShow(5001, "Star Garden", animeSnapshot, "Season 1", "Season 2", "Season 3"))
		if mt.Proposal == nil || mt.Proposal.Seed != 9101 {
			t.Errorf("%s: proposal %+v", name, mt.Proposal)
		}
		if len(s.al.Batches) == 0 {
			t.Errorf("%s: AniList wasn't searched", name)
		}
	}
}

func TestQueueAnimeMoves(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := newAnimeSetup(t)
	if err := s.m.QueueAnimeMoves(ctx, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if pending, err := s.queue.Pending(ctx, KindAnimeMoves, "tmdb"); err != nil || !pending {
		t.Errorf("pending %v, %v", pending, err)
	}
	none := newAnimeSetup(t)
	none.m.Sources = []provider.Source{none.tmdb}
	if err := none.m.QueueAnimeMoves(ctx, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if pending, err := none.queue.Pending(ctx, KindAnimeMoves, "tmdb"); err != nil || pending {
		t.Errorf("without AniList: pending %v, %v", pending, err)
	}
}
