package refresh

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider/wikidata"
	"github.com/mechie/butaca/internal/store"
)

// KindLinks looks up AniList anime works' TMDB and IMDb IDs on Wikidata
// (works.links), in batches: one query for up to wikidata.MaxBatch
// AniList IDs. It runs daily, and a few minutes after an anime is added
// (the walk has usually stored its seasons by then).
const KindLinks = "wikidata_links"

const (
	linksKey      = "anime"
	linksEvery    = 90 * 24 * time.Hour // Wikidata gains IDs over time
	linksAfterAdd = 10 * time.Minute
	linksWorks    = 100 // works per query (their seasons' IDs come along)
	linksBatches  = 5   // queries per run
)

func (r *Refresher) queueLinks(ctx context.Context, delay time.Duration) error {
	if r.Wikidata == nil {
		return nil
	}
	return r.Queue.Enqueue(ctx, KindLinks, linksKey, struct{}{}, r.now().Add(delay))
}

func (r *Refresher) links(ctx context.Context, _ json.RawMessage) error {
	if r.Wikidata == nil {
		return jobs.Permanent(errors.New("wikidata not configured"))
	}
	for range linksBatches {
		works, err := r.Shared.AnimeWorksToLink(ctx, r.now().Add(-linksEvery), linksWorks)
		if err != nil {
			return err
		}
		fetched := len(works)
		var ids []string
		for i, w := range works {
			if len(ids)+len(w.AniList) > wikidata.MaxBatch {
				if i == 0 {
					w.AniList = w.AniList[:wikidata.MaxBatch]
					works[0] = w
				} else {
					works = works[:i]
					break
				}
			}
			ids = append(ids, w.AniList...)
		}
		if len(works) == 0 {
			return nil
		}
		more := fetched == linksWorks || len(works) < fetched
		found, err := r.Wikidata.Anime(ctx, ids)
		if err != nil {
			return err
		}
		linked := 0
		for _, w := range works {
			l := animeLinks(w, found)
			if len(l) > 0 {
				linked++
			}
			if err := r.Shared.SetLinks(ctx, w.ID, l); err != nil {
				return err
			}
		}
		r.Log.Info("wikidata: linked anime", "works", len(works), "with_links", linked)
		if !more {
			return nil
		}
	}
	return nil
}

// animeLinks gathers what Wikidata knows of a work's AniList IDs, the
// work's own first: a show's TMDB TV IDs, a film's TMDB movie IDs.
func animeLinks(w store.LinkWork, found map[string]wikidata.AnimeLinks) store.Links {
	var items, imdb []string
	var tmdb []int64
	for _, id := range w.AniList {
		f, ok := found[id]
		if !ok {
			continue
		}
		items = appendNew(items, f.Items...)
		imdb = appendNew(imdb, f.IMDb...)
		if w.Type == "movie" {
			tmdb = appendNew(tmdb, f.TMDBMovie...)
		} else {
			tmdb = appendNew(tmdb, f.TMDBTV...)
		}
	}
	l := store.Links{}
	for k, v := range map[string][]any{"wikidata": anys(items), "tmdb": anys(tmdb), "imdb": anys(imdb)} {
		if len(v) > 0 {
			l[k] = v
		}
	}
	return l
}

func appendNew[T comparable](list []T, vs ...T) []T {
	for _, v := range vs {
		if !slices.Contains(list, v) {
			list = append(list, v)
		}
	}
	return list
}

func anys[T any](list []T) []any {
	out := make([]any, len(list))
	for i, v := range list {
		out[i] = v
	}
	return out
}
