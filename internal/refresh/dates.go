package refresh

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider/wikidata"
	"github.com/mechie/butaca/internal/store"
)

// KindDates looks up on Wikidata the day a film or show came out when
// TMDB dates it to a 1 January, its way of writing a year alone. It runs
// daily, and a few minutes after a film or show is added; Wikidata's
// answers are cached, so a run with nothing new asks nothing.
const KindDates = "wikidata_dates"

const datesKey = "tmdb"

func (r *Refresher) queueDates(ctx context.Context, delay time.Duration) error {
	if r.Wikidata == nil {
		return nil
	}
	return r.Queue.Enqueue(ctx, KindDates, datesKey, struct{}{}, r.now().Add(delay))
}

func (r *Refresher) dates(ctx context.Context, _ json.RawMessage) error {
	if r.Wikidata == nil {
		return jobs.Permanent(errors.New("wikidata not configured"))
	}
	works, err := r.Shared.UndatedTMDBWorks(ctx)
	if err != nil {
		return err
	}
	for batch := range slices.Chunk(works, wikidata.MaxBatch) {
		var movies, shows []string
		for _, w := range batch {
			if w.Type == "movie" {
				movies = append(movies, w.TMDB)
			} else {
				shows = append(shows, w.TMDB)
			}
		}
		found, err := r.Wikidata.ReleaseDays(ctx, movies, shows)
		if err != nil {
			return err
		}
		for _, w := range batch {
			if err := r.Shared.SetUndatedRelease(ctx, w, releaseIn(w, found)); err != nil {
				return err
			}
		}
	}
	return nil
}

// releaseIn is the first day of its year a work came out on, or the year.
func releaseIn(w store.UndatedWork, found wikidata.TMDBDates) fuzzy.Date {
	days := found.Shows[w.TMDB]
	if w.Type == "movie" {
		days = found.Movies[w.TMDB]
	}
	for _, d := range days {
		if string(d[:4]) == w.Year {
			return d
		}
	}
	return fuzzy.Date(w.Year)
}
