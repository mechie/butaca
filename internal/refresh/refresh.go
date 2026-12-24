// Package refresh keeps provider data fresh in the background: it
// re-fetches works whose snapshot is getting old, retries cover downloads,
// and, for providers whose terms cap how long data may be kept (TMDB: 6
// months), drops what couldn't be refreshed in time. User data is never
// touched.
package refresh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
	"github.com/mechie/butaca/internal/provider/wikidata"
	"github.com/mechie/butaca/internal/store"
)

const (
	KindRefresh = "refresh_work"
	KindCover   = "cover"
)

// AniList is what refresh needs of anilist.Source.
type AniList interface {
	Walk(ctx context.Context, seed int64) (*anilist.Chain, error)
	provider.Health
}

type Refresher struct {
	Shared  *store.Shared
	Queue   *jobs.Queue
	Sources []provider.Source
	Covers  *covers.Store // nil: no covers
	// AniList walks anime shows' season chains; nil: no walks.
	AniList AniList
	// AnimeMoves queues the check for anime among TMDB works to run at
	// at (match.Matcher.QueueAnimeMoves); nil: no check.
	AnimeMoves func(ctx context.Context, at time.Time) error
	// Wikidata links anime works to TMDB and IMDb, and dates TMDB's
	// undated ones; nil: neither.
	Wikidata *wikidata.Linker
	Log      *slog.Logger
	// MaxAge caps how old a source's data may get, by source ID; 0 or
	// missing means no cap. Works are refreshed Lead before the cap.
	MaxAge map[string]time.Duration
	Lead   time.Duration
	Now    func() time.Time
}

func (r *Refresher) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Refresher) source(id string) provider.Source {
	for _, s := range r.Sources {
		if s.ID() == id {
			return s
		}
	}
	return nil
}

// Handlers returns the job handlers to register with a jobs.Runner.
func (r *Refresher) Handlers() map[string]jobs.Handler {
	return map[string]jobs.Handler{
		KindRefresh:  r.refresh,
		KindCover:    r.cover,
		KindWalk:     r.walk,
		KindLinks:    r.links,
		KindDates:    r.dates,
		KindSeries:   r.syncSeries,
		KindEpisodes: r.episodes,
	}
}

type refreshJob struct {
	WorkID int64  `json:"work_id"`
	Source string `json:"source"`
}

type coverJob struct {
	WorkID int64  `json:"work_id"`
	URL    string `json:"url"`
	Source string `json:"source"`
}

func workKey(id int64) string { return "work:" + strconv.FormatInt(id, 10) }

// QueueCover schedules a cover download (e.g. after one failed while the
// user waited).
func (r *Refresher) QueueCover(ctx context.Context, workID int64, url, source string) error {
	return r.Queue.Enqueue(ctx, KindCover, workKey(workID), coverJob{workID, url, source}, r.now().Add(time.Minute))
}

// Schedule queues the day's sweep (sweep.go), linking run (links.go),
// release days (dates.go) and anime moves, then refreshes works nearing their source's cap and
// drops the data of those past it. Each step runs even if another
// failed. Run it daily.
func (r *Refresher) Schedule(ctx context.Context) error {
	errs := []error{r.sweep(ctx)}
	if r.Wikidata != nil && r.available(r.Wikidata) {
		errs = append(errs, r.queueLinks(ctx, 0), r.queueDates(ctx, 0))
	}
	errs = append(errs, r.queueAnimeMoves(ctx, 0))
	now := r.now()
	for src, maxAge := range r.MaxAge {
		if maxAge <= 0 {
			continue
		}
		n, err := r.Shared.DropExpiredSeasons(ctx, src, now.Add(-maxAge))
		if n > 0 {
			r.Log.Warn("refresh: dropped seasons' provider data past its age limit", "source", src, "seasons", n)
		}
		errs = append(errs, err, r.expire(ctx, src, maxAge, now))
	}
	return errors.Join(errs...)
}

// expire queues refreshes for src's works nearing maxAge and drops the
// data of those past it.
func (r *Refresher) expire(ctx context.Context, src string, maxAge time.Duration, now time.Time) error {
	lead := min(r.Lead, maxAge/2)
	// Past the cap: drop, then fetch again with the rest.
	expired, err := r.Shared.ExpiredWorks(ctx, src, now.Add(-maxAge))
	if err != nil {
		return err
	}
	for _, w := range expired {
		if err := r.drop(ctx, w, src, now.Add(-maxAge)); errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			return err
		}
		r.Log.Warn("refresh: dropped provider data past its age limit", "source", src, "work", w.ID)
	}
	stale, err := r.Shared.ProviderWorks(ctx, src, now.Add(-(maxAge - lead)))
	if err != nil {
		return err
	}
	if r.source(src) == nil {
		if len(stale) > 0 {
			r.Log.Warn("refresh: provider not configured; its works aren't refreshed, and their data is dropped at the age limit", "source", src, "works", len(stale))
		}
		return nil
	}
	// Spread them out a little rather than all at once.
	for i, w := range stale {
		at := now.Add(time.Duration(i) * 10 * time.Second)
		if err := r.Queue.Enqueue(ctx, KindRefresh, workKey(w.ID), refreshJob{w.ID, src}, at); err != nil {
			return err
		}
	}
	if len(stale) > 0 {
		r.Log.Info("refresh: queued", "source", src, "works", len(stale))
	}
	return nil
}

func (r *Refresher) drop(ctx context.Context, w store.WorkRef, source string, cutoff time.Time) error {
	if err := r.Shared.DropProviderData(ctx, w.ID, source, cutoff); err != nil {
		return err
	}
	if w.Cover != "" && r.Covers != nil {
		return r.Covers.Remove(w.Cover)
	}
	return nil
}

func (r *Refresher) refresh(ctx context.Context, payload json.RawMessage) error {
	var j refreshJob
	if err := json.Unmarshal(payload, &j); err != nil {
		return jobs.Permanent(err)
	}
	src := r.source(j.Source)
	if src == nil {
		return jobs.Permanent(fmt.Errorf("source %q not configured", j.Source))
	}
	w, err := r.Shared.Work(ctx, j.WorkID, j.Source)
	if errors.Is(err, store.ErrNotFound) || (err == nil && w.SourceID == "") {
		return jobs.Permanent(fmt.Errorf("work %d gone or not from %s", j.WorkID, j.Source))
	}
	if err != nil {
		return err
	}
	asked := r.now()
	fetched, err := src.Fetch(provider.Fresh(ctx), w.Type, w.SourceID)
	if errors.Is(err, provider.ErrNotFound) {
		// The provider deleted it. Under a cap, what it sent before has
		// to go; a refresh that landed meanwhile stays.
		if r.MaxAge[j.Source] > 0 {
			if err := r.drop(ctx, w, j.Source, asked); !errors.Is(err, store.ErrNotFound) {
				return err
			}
			return nil
		}
		return jobs.Permanent(err)
	}
	if err != nil {
		return err
	}
	if err := r.Shared.RefreshWork(ctx, w.ID, store.CatalogFrom(w.Type, j.Source, fetched)); errors.Is(err, store.ErrIncomplete) {
		return jobs.Permanent(err) // sent without a title: tried again at its next refresh
	} else if err != nil {
		return err
	}
	if j.Source == "tmdb" && w.Type == "show" {
		if err := r.QueueEpisodes(ctx, w.ID); err != nil {
			return err
		}
	}
	// A cover dropped at the cap (or never fetched) comes back.
	if w.Cover == "" && fetched.CoverURL != "" && r.Covers != nil {
		return r.QueueCover(ctx, w.ID, fetched.CoverURL, j.Source)
	}
	return nil
}

func (r *Refresher) cover(ctx context.Context, payload json.RawMessage) error {
	var j coverJob
	if err := json.Unmarshal(payload, &j); err != nil {
		return jobs.Permanent(err)
	}
	if r.Covers == nil {
		return nil
	}
	if _, err := r.Shared.Work(ctx, j.WorkID, j.Source); errors.Is(err, store.ErrNotFound) {
		return nil // deleted or merged meanwhile: nothing needs the cover
	} else if err != nil {
		return err
	}
	name, err := r.Covers.Download(ctx, j.URL, j.Source)
	if errors.Is(err, covers.ErrHost) || errors.Is(err, covers.ErrImage) || errors.Is(err, provider.ErrNotFound) {
		return jobs.Permanent(err)
	}
	if err != nil {
		return err
	}
	old, err := r.Shared.SetCover(ctx, j.WorkID, name)
	if errors.Is(err, store.ErrNotFound) {
		return r.Covers.Remove(name)
	}
	if err != nil {
		return errors.Join(err, r.Covers.Remove(name))
	}
	if old != "" {
		return r.Covers.Remove(old)
	}
	return nil
}
