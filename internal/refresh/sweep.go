package refresh

import (
	"context"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// The sweep keeps long-lived works current beyond what the TMDB age cap
// forces: anime shows are walked again (weekly while something in them
// airs or is announced, monthly otherwise, so a sequel announced years
// later turns up), and TMDB shows still in production are re-fetched
// weekly for new seasons, ended ones in someone's library monthly (a
// cancelled show can come back). Series (Hardcover's, TMDB collections)
// of works in someone's library are read again weekly while an entry is
// undated or to come, monthly otherwise (series.go). Games in someone's
// library are re-fetched weekly until they're out. Films, books and games
// that are out don't change enough to spend requests on. TMDB works with
// no titles in other languages yet get an ordinary refresh too, a
// bounded number a day (titlesBackfill), and so do works fetched before
// their lengths were asked for (episodesBackfill, durationsBackfill), or
// their genres (genresBackfill).
//
// Each source gets a small, steady slice of its budget: at most one job
// per its interval, spread over the day, so background work never comes
// in bursts and searches made while the user waits stay quick. A source
// whose breaker is open gets nothing that day.
const (
	animeOpenEvery = 7 * 24 * time.Hour  // something airing, announced or unknown
	animeAllEvery  = 30 * 24 * time.Hour // everything else
	airingEvery    = 7 * 24 * time.Hour  // TMDB shows in production
	endedEvery     = 30 * 24 * time.Hour // ended TMDB shows in a library
	toComeEvery    = 7 * 24 * time.Hour  // games not out yet in a library
)

// sweepEvery spaces a source's sweep jobs: AniList walks take a few
// requests each (budget: one request per 3 s), TMDB refreshes one or two.
var sweepEvery = map[string]time.Duration{
	"anilist": 20 * time.Minute, // ≤ 72 walks a day
	"tmdb":    5 * time.Minute,  // ≤ 288 refreshes a day
	"igdb":    10 * time.Minute, // ≤ 144 games a day
	// TMDB works with no titles in other languages yet: 2 requests each.
	titlesBackfill: 24 * time.Hour / 200, // ≤ 200 refreshes a day
	// Series: 1 request each, plus a fetch of each new entry (series.go).
	seriesSlice("hardcover"): 10 * time.Minute, // ≤ 144 a day
	seriesSlice("tmdb"):      30 * time.Minute, // ≤ 48 a day
	// Backfills of lengths for works fetched before they were asked for:
	// TMDB shows' episodes (a request per season), AniList films.
	episodesBackfill:  2 * time.Minute,  // ≤ 720 shows a day
	durationsBackfill: 10 * time.Minute, // ≤ 144 films a day
	// Works fetched before genres were asked for: a request each.
	genresBackfill("anilist"):   10 * time.Minute, // ≤ 144 a day
	genresBackfill("hardcover"): 10 * time.Minute, // ≤ 144 a day, of 5000
	genresBackfill("igdb"):      2 * time.Minute,  // ≤ 720 a day
}

// genresBackfill is the slice of source's budget refreshing works
// fetched before genres were asked for.
func genresBackfill(source string) string { return source + "-genres" }

// The backfills' slices of their source's budget.
const (
	titlesBackfill    = "tmdb-titles"
	episodesBackfill  = "tmdb-episodes"
	durationsBackfill = "anilist-durations"
)

func (r *Refresher) sweep(ctx context.Context) error {
	now := r.now()
	if r.AniList != nil && r.available(r.AniList) {
		shows, err := r.Shared.AnimeShowsToWalk(ctx, now.Add(-animeOpenEvery), now.Add(-animeAllEvery))
		if err != nil {
			return err
		}
		err = spread(ctx, r, "anilist", shows, func(w store.WorkRef) (string, string, any) {
			return KindWalk, workKey(w.ID), walkJob{WorkID: w.ID, Fresh: true}
		})
		if err != nil {
			return err
		}
		films, err := r.Shared.AniListFilmsWithoutDuration(ctx, perDay(durationsBackfill))
		if err != nil {
			return err
		}
		err = spread(ctx, r, durationsBackfill, films, func(w store.WorkRef) (string, string, any) {
			return KindRefresh, workKey(w.ID), refreshJob{w.ID, "anilist"}
		})
		if err != nil {
			return err
		}
	}
	if src := r.source("tmdb"); src != nil && r.available(src) {
		shows, err := r.Shared.TMDBShowsToRefresh(ctx, now.Add(-airingEvery), now.Add(-endedEvery))
		if err != nil {
			return err
		}
		err = spread(ctx, r, "tmdb", shows, func(w store.WorkRef) (string, string, any) {
			return KindRefresh, workKey(w.ID), refreshJob{w.ID, "tmdb"}
		})
		if err != nil {
			return err
		}
		if r.episodesSource() != nil {
			shows, err := r.Shared.TMDBShowsWithoutEpisodes(ctx, perDay(episodesBackfill))
			if err != nil {
				return err
			}
			err = spread(ctx, r, episodesBackfill, shows, func(w store.WorkRef) (string, string, any) {
				return KindEpisodes, workKey(w.ID), episodesJob{w.ID}
			})
			if err != nil {
				return err
			}
		}
		untitled, err := r.Shared.UntitledTMDBWorks(ctx, perDay(titlesBackfill))
		if err != nil {
			return err
		}
		err = spread(ctx, r, titlesBackfill, untitled, func(w store.WorkRef) (string, string, any) {
			return KindRefresh, workKey(w.ID), refreshJob{w.ID, "tmdb"}
		})
		if err != nil {
			return err
		}
	}
	if src := r.source("igdb"); src != nil && r.available(src) {
		games, err := r.Shared.GamesToCome(ctx, fuzzy.DayOf(now), now.Add(-toComeEvery))
		if err != nil {
			return err
		}
		err = spread(ctx, r, "igdb", games, func(w store.WorkRef) (string, string, any) {
			return KindRefresh, workKey(w.ID), refreshJob{w.ID, "igdb"}
		})
		if err != nil {
			return err
		}
	}
	for _, id := range store.GenreSources {
		if src := r.source(id); src != nil && r.available(src) {
			works, err := r.Shared.WorksWithoutGenres(ctx, id, perDay(genresBackfill(id)))
			if err != nil {
				return err
			}
			err = spread(ctx, r, genresBackfill(id), works, func(w store.WorkRef) (string, string, any) {
				return KindRefresh, workKey(w.ID), refreshJob{w.ID, id}
			})
			if err != nil {
				return err
			}
		}
	}
	return r.sweepSeries(ctx)
}

// perDay is how many jobs a slice of sweepEvery runs in a day.
func perDay(slice string) int { return int(24 * time.Hour / sweepEvery[slice]) }

// spread queues jobs for the first items that fit in a day of a slice
// of sweepEvery, one per interval from now.
func spread[T any](ctx context.Context, r *Refresher, slice string, items []T, job func(T) (kind, key string, payload any)) error {
	every := sweepEvery[slice]
	items = items[:min(len(items), perDay(slice))]
	now := r.now()
	for i, it := range items {
		kind, key, payload := job(it)
		if err := r.Queue.Enqueue(ctx, kind, key, payload, now.Add(time.Duration(i)*every)); err != nil {
			return err
		}
	}
	if len(items) > 0 {
		r.Log.Info("refresh: sweep queued", "slice", slice, "jobs", len(items))
	}
	return nil
}

// available reports whether a source's breaker is closed.
func (r *Refresher) available(src provider.Health) bool {
	return src.Status().BrokenUntil.IsZero()
}
