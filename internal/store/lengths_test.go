package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"
)

type lengths struct{ Minutes, Episodes, Aired any }

func lengthsOf(t *testing.T, s *Store, workID int64) lengths {
	t.Helper()
	var l lengths
	check(t, s.DB.QueryRowContext(t.Context(), `SELECT minutes, episodes, aired_episodes FROM works WHERE id = ?`, workID).
		Scan(&l.Minutes, &l.Episodes, &l.Aired))
	return l
}

func wantLengths(t *testing.T, s *Store, what string, workID int64, minutes, episodes, aired any) {
	t.Helper()
	if got, want := lengthsOf(t, s, workID), (lengths{minutes, episodes, aired}); got != want {
		t.Errorf("%s: %+v, want %+v", what, got, want)
	}
}

// Lengths follow provider data by trigger, however it's written, and
// stay out of the change log.
func TestWorkLengths(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	var logged int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM change_log`).Scan(&logged))

	film := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "movie", Title: "Northbound", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 101}, Metadata: json.RawMessage(`{"runtime":132}`)}, false))
	wantLengths(t, s, "TMDB film", film.WorkID, int64(132), nil, nil)
	unknown := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "movie", Title: "Lantern Drift", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 102}, Metadata: json.RawMessage(`{"runtime":0}`)}, false))
	wantLengths(t, s, "TMDB film of no known runtime", unknown.WorkID, nil, nil, nil)
	animeFilm := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "movie", Title: "Wind", Source: "anilist",
		ExternalIDs: map[string]any{"anilist": 20}, Metadata: json.RawMessage(`{"Media":{"duration":95}}`)}, false))
	wantLengths(t, s, "AniList film", animeFilm.WorkID, int64(95), nil, nil)
	ova := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "movie", Title: "Rain", Source: "anilist",
		ExternalIDs: map[string]any{"anilist": 22}, Metadata: json.RawMessage(`{"Media":{"episodes":4,"duration":30}}`)}, false))
	wantLengths(t, s, "AniList OVA, a film of four episodes", ova.WorkID, int64(120), nil, nil)

	// A TMDB show: each season's episodes, the show's totals.
	show := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "show", Title: "Paper Moons", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 201}, Metadata: json.RawMessage(`{}`),
		Seasons: []CatalogSeason{{Number: 1, Title: "Season 1", ExternalIDs: map[string]any{"tmdb": 3001}}, {Number: 2, Title: "Season 2", ExternalIDs: map[string]any{"tmdb": 3002}},
			{Number: 3, Title: "Season 3", ExternalIDs: map[string]any{"tmdb": 3003}}}}, false))
	wantLengths(t, s, "show before its episodes", show.WorkID, nil, nil, nil)
	sh := shared(s)
	check(t, sh.SetSeasonEpisodes(ctx, show.Seasons[0], json.RawMessage(`{"episodes":[
		{"episode_number":1,"air_date":"2022-04-01","runtime":59},{"episode_number":2,"air_date":"2022-04-08","runtime":49}]}`)))
	check(t, sh.SetSeasonEpisodes(ctx, show.Seasons[1], json.RawMessage(`{"episodes":[
		{"episode_number":1,"air_date":"2024-05-10","runtime":52},{"episode_number":2,"air_date":"2099-01-10","runtime":45}]}`)))
	check(t, sh.SetSeasonEpisodes(ctx, show.Seasons[2], json.RawMessage(`{"episodes":[]}`)))
	wantLengths(t, s, "aired season", show.Seasons[0], int64(108), int64(2), int64(2))
	wantLengths(t, s, "airing season", show.Seasons[1], int64(52), int64(2), int64(1))
	wantLengths(t, s, "announced season", show.Seasons[2], nil, int64(0), int64(0))
	wantLengths(t, s, "TMDB show", show.WorkID, int64(160), int64(4), int64(3))
	// A season taken away leaves the totals.
	check(t, mustAffect(s.DB.ExecContext(ctx, `UPDATE works SET deleted_at = '2026-01-01T00:00:00Z' WHERE id = ?`, show.Seasons[1])))
	wantLengths(t, s, "show without season 2", show.WorkID, int64(108), int64(2), int64(2))

	// An AniList show: its seasons' lengths are in the show's walk.
	an := anime(t, s, u, 10)
	c := chain([]int64{10, 11, 12})
	c.Snapshot = json.RawMessage(`{"Seasons":[{"id":10,"episodes":12,"aired":12,"duration":24},{"id":11,"aired":5,"duration":23},{"id":12,"episodes":10,"duration":24}]}`)
	must[ChainApplied](t)(sh.ApplyAnimeChain(ctx, an.WorkID, c))
	if got := must[[]SeasonRef](t)(sh.Seasons(ctx, an.WorkID)); len(got) != 0 {
		t.Errorf("AniList seasons to fetch from TMDB: %+v", got)
	}
	seasons := must[[]SeasonRef](t)(queryList(ctx, s.DB, func(r scanner) (SeasonRef, error) {
		var se SeasonRef
		return se, r.Scan(&se.WorkID, &se.Number)
	}, `SELECT id, sort_index FROM works WHERE parent_id = ? ORDER BY sort_index`, an.WorkID))
	wantLengths(t, s, "AniList season", seasons[0].WorkID, int64(288), int64(12), int64(12))
	wantLengths(t, s, "AniList season airing, of no known total", seasons[1].WorkID, int64(115), nil, int64(5))
	wantLengths(t, s, "AniList season airing, nothing out known", seasons[2].WorkID, nil, int64(10), nil)
	wantLengths(t, s, "AniList show, a season of no known total", an.WorkID, int64(403), nil, int64(17))

	// Refreshed since it was picked to drop: kept.
	if err := sh.DropProviderData(ctx, show.WorkID, "tmdb", time.Now().Add(-time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Errorf("dropped a fresh show: %v", err)
	}
	wantLengths(t, s, "fresh show's season", show.Seasons[0], int64(108), int64(2), int64(2))

	// Dropped at TMDB's age limit: the show's seasons go with it.
	later := time.Now().Add(time.Hour)
	check(t, sh.DropProviderData(ctx, show.WorkID, "tmdb", later))
	wantLengths(t, s, "dropped show", show.WorkID, nil, nil, nil)
	wantLengths(t, s, "dropped show's season", show.Seasons[0], nil, nil, nil)
	check(t, sh.DropProviderData(ctx, film.WorkID, "tmdb", later))
	wantLengths(t, s, "dropped film", film.WorkID, nil, nil, nil)

	var leaked int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM change_log WHERE id > ?
		AND (coalesce(before, '') || coalesce(after, '')) GLOB '*"minutes"*'`, logged).Scan(&leaked))
	if leaked != 0 {
		t.Errorf("%d change_log rows hold lengths", leaked)
	}
	var n int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM change_log`).Scan(&n))
	check(t, sh.SetSeasonEpisodes(ctx, show.Seasons[0], json.RawMessage(`{"episodes":[{"episode_number":1,"runtime":60}]}`)))
	var m int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM change_log`).Scan(&m))
	if m != n {
		t.Errorf("storing episodes logged %d rows", m-n)
	}
}

func TestLengthBackfills(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	sh := shared(s)
	show := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "show", Title: "Paper Moons", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 201}, Metadata: json.RawMessage(`{}`),
		Seasons: []CatalogSeason{{Number: 1, Title: "Season 1", ExternalIDs: map[string]any{"tmdb": 3001}}, {Number: 2, Title: "Season 2", ExternalIDs: map[string]any{"tmdb": 3002}}}}, false))
	if got := must[[]WorkRef](t)(sh.TMDBShowsWithoutEpisodes(ctx, 10)); len(got) != 1 || got[0].ID != show.WorkID || got[0].SourceID != "201" {
		t.Errorf("without episodes: %+v", got)
	}
	if got := must[[]SeasonRef](t)(sh.Seasons(ctx, show.WorkID)); len(got) != 2 || got[1] != (SeasonRef{show.Seasons[1], 2}) {
		t.Errorf("seasons: %+v", got)
	}
	for _, id := range show.Seasons {
		check(t, sh.SetSeasonEpisodes(ctx, id, json.RawMessage(`{"episodes":[]}`)))
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO works (type, title, parent_id, sort_index, is_custom, created_by)
		VALUES ('show', 'Season 3', ?, 3, 1, ?)`, show.WorkID, u)
	check(t, err)
	if got := must[[]WorkRef](t)(sh.TMDBShowsWithoutEpisodes(ctx, 10)); len(got) != 0 {
		t.Errorf("with episodes and a custom season: %+v", got)
	}
	if n := must[int64](t)(sh.DropExpiredSeasons(ctx, "tmdb", time.Now().Add(-time.Hour))); n != 0 {
		t.Errorf("dropped %d fresh seasons", n)
	}
	if n := must[int64](t)(sh.DropExpiredSeasons(ctx, "tmdb", time.Now().Add(time.Hour))); n != 2 {
		t.Errorf("dropped %d expired seasons, want 2", n)
	}

	old := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "movie", Title: "Wind", Source: "anilist",
		ExternalIDs: map[string]any{"anilist": 20}, Metadata: json.RawMessage(`{"Media":{"id":20}}`)}, false))
	must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "movie", Title: "Rain", Source: "anilist",
		ExternalIDs: map[string]any{"anilist": 21}, Metadata: json.RawMessage(`{"Media":{"id":21,"duration":null}}`)}, false))
	if got := must[[]WorkRef](t)(sh.AniListFilmsWithoutDuration(ctx, 10)); len(got) != 1 || got[0].ID != old.WorkID {
		t.Errorf("films without durations: %+v", got)
	}
}

// Time watched counts done passes by when they finished: films whole,
// shows by season or whole; rewatches again; unknown lengths as nothing.
func TestWatched(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	film := func(id int, title string, runtime int) int64 {
		return must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "movie", Title: title, Source: "tmdb",
			ExternalIDs: map[string]any{"tmdb": id}, Metadata: json.RawMessage(fmt.Sprintf(`{"runtime":%d}`, runtime))}, false)).EntryID
	}
	long, short, unknown := film(1, "Long", 150), film(2, "Short", 90), film(3, "Unknown", 0)
	show := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "show", Title: "Paper Moons", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 201}, Metadata: json.RawMessage(`{}`),
		Seasons: []CatalogSeason{{Number: 1, Title: "Season 1", ExternalIDs: map[string]any{"tmdb": 3001}}, {Number: 2, Title: "Season 2", ExternalIDs: map[string]any{"tmdb": 3002}}}}, false))
	sh := shared(s)
	check(t, sh.SetSeasonEpisodes(ctx, show.Seasons[0], json.RawMessage(`{"episodes":[{"episode_number":1,"air_date":"2022-04-01","runtime":50},{"episode_number":2,"air_date":"2022-04-08","runtime":50}]}`)))
	check(t, sh.SetSeasonEpisodes(ctx, show.Seasons[1], json.RawMessage(`{"episodes":[{"episode_number":1,"air_date":"2024-05-10","runtime":40}]}`)))
	pass := func(entry int64, in PassInput) { must[int64](t)(s.AddPass(ctx, u, entry, in)) }
	pass(long, PassInput{Status: "done", Finished: "2024-03"})
	pass(long, PassInput{Status: "done", Finished: "2025"}) // a rewatch
	pass(short, PassInput{Status: "done", Finished: "2025-06-01"})
	pass(short, PassInput{Status: "dropped", Finished: "2025"})
	pass(unknown, PassInput{Status: "done", Finished: "2025"})
	pass(show.EntryID, PassInput{Status: "done", SeasonID: show.Seasons[0], Finished: "2025"})
	pass(show.EntryID, PassInput{Status: "in_progress", SeasonID: show.Seasons[1], Started: "2025"})

	w := must[Watched](t)(s.Watched(ctx, u, 2025))
	if w.Movies != 240 || w.Shows != 100 || w.Episodes != 2 || w.Minutes() != 340 {
		t.Errorf("2025: %+v", w)
	}
	if w.Longest.EntryID != long || w.Longest.Title != "Long" || w.Longest.Minutes != 150 {
		t.Errorf("2025's longest: %+v", w.Longest)
	}
	if w := must[Watched](t)(s.Watched(ctx, u, 0)); w.Movies != 390 || w.Shows != 100 {
		t.Errorf("all time: %+v", w)
	}
	if w := must[Watched](t)(s.Watched(ctx, u, 2023)); w.Minutes() != 0 || w.Longest.EntryID != 0 {
		t.Errorf("2023: %+v", w)
	}
	// A pass on the whole show counts all of it.
	pass(show.EntryID, PassInput{Status: "done", Finished: "2026"})
	if w := must[Watched](t)(s.Watched(ctx, u, 2026)); w.Shows != 140 || w.Episodes != 3 {
		t.Errorf("whole show: %+v", w)
	}
}
