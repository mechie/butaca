package refresh

import (
	"context"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// The sweep keeps long-lived works current beyond what the TMDB age cap
// forces: anime shows are walked again (weekly while something in them
// airs or is announced, monthly otherwise, so a sequel announced years
// later turns up), and TMDB shows still in production are re-fetched
// weekly for new seasons, ended ones in someone's library monthly (a
// cancelled show can come back). Films, books and games don't change enough to
// spend requests on. TMDB works added before titles in other languages
// were fetched, and Open Library works before descriptions were, get an
// ordinary refresh too, a bounded number a day, until none are left
// (titlesBackfill, "openlibrary").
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
)

// sweepEvery spaces a source's sweep jobs: AniList walks take a few
// requests each (budget: one request per 3 s), TMDB refreshes one or two.
var sweepEvery = map[string]time.Duration{
	"anilist": 20 * time.Minute, // ≤ 72 walks a day
	"tmdb":    5 * time.Minute,  // ≤ 288 refreshes a day
	// TMDB works with no titles in other languages yet: 2 requests each.
	titlesBackfill: 24 * time.Hour / 200, // ≤ 200 refreshes a day
	// Open Library works with no record yet: 2 requests each.
	"openlibrary": 24 * time.Hour / 100, // ≤ 100 refreshes a day
}

// titlesBackfill names the backfill's slice of the TMDB budget.
const titlesBackfill = "tmdb-titles"

// sweep queues today's slice for each source.
func (r *Refresher) sweep(ctx context.Context) error {
	now := r.now()
	if r.AniList != nil && r.available(r.AniList) {
		shows, err := r.Store.AnimeShowsToWalk(ctx, now.Add(-animeOpenEvery), now.Add(-animeAllEvery))
		if err != nil {
			return err
		}
		err = r.spread(ctx, "anilist", shows, func(w store.WorkRef) (string, any) {
			return KindWalk, walkJob{WorkID: w.ID, Fresh: true}
		})
		if err != nil {
			return err
		}
	}
	if src := r.source("tmdb"); src != nil && r.available(src) {
		shows, err := r.Store.TMDBShowsToRefresh(ctx, now.Add(-airingEvery), now.Add(-endedEvery))
		if err != nil {
			return err
		}
		err = r.spread(ctx, "tmdb", shows, func(w store.WorkRef) (string, any) {
			return KindRefresh, refreshJob{w.ID, "tmdb"}
		})
		if err != nil {
			return err
		}
		untitled, err := r.Store.UntitledTMDBWorks(ctx, int(24*time.Hour/sweepEvery[titlesBackfill]))
		if err != nil {
			return err
		}
		err = r.spread(ctx, titlesBackfill, untitled, func(w store.WorkRef) (string, any) {
			return KindRefresh, refreshJob{w.ID, "tmdb"}
		})
		if err != nil {
			return err
		}
	}
	if src := r.source("openlibrary"); src != nil && r.available(src) {
		works, err := r.Store.UnrecordedOpenLibraryWorks(ctx, int(24*time.Hour/sweepEvery["openlibrary"]))
		if err != nil {
			return err
		}
		err = r.spread(ctx, "openlibrary", works, func(w store.WorkRef) (string, any) {
			return KindRefresh, refreshJob{w.ID, "openlibrary"}
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// spread queues jobs for the first works that fit in a day of source's
// slice, one per interval from now.
func (r *Refresher) spread(ctx context.Context, source string, works []store.WorkRef, job func(store.WorkRef) (string, any)) error {
	every := sweepEvery[source]
	works = works[:min(len(works), int(24*time.Hour/every))]
	now := r.now()
	for i, w := range works {
		kind, payload := job(w)
		if err := r.Queue.Enqueue(ctx, kind, workKey(w.ID), payload, now.Add(time.Duration(i)*every)); err != nil {
			return err
		}
	}
	if len(works) > 0 {
		r.Log.Info("refresh: sweep queued", "source", source, "works", len(works))
	}
	return nil
}

// available reports whether a source's breaker is closed. Sources that
// can't tell are assumed fine.
func (r *Refresher) available(src any) bool {
	s, ok := src.(interface{ Status() provider.Status })
	return !ok || s.Status().BrokenUntil.IsZero()
}
