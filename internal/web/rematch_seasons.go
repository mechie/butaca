package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/mechie/butaca/internal/provider/registry"
	"github.com/mechie/butaca/internal/store"
)

// Fix match's second step, for a show with seasons logged that the one
// picked numbers its own way, or lacks: which season is which.

// matchSeasonsData is that step for the user's entry ID: To is the show
// picked, which is Source's Work, and the rest as entryMergeData has it.
type matchSeasonsData struct {
	ID           int64
	To           healthEntry
	Source, Work string
	Seasons      []mergeSeason
	SeasonsOf    []seasonOption
	Walking      bool
}

// matchSeasonsURL is the page that asks which season of source's show work
// each of an entry's is.
func (s *server) matchSeasonsURL(id int64, source, work string) string {
	return s.entryURL(id) + "/match/seasons?" + url.Values{"source": {source}, "work": {work}}.Encode()
}

// matchSeasons is what matching the entry to the show in the form f would
// do, its seasons going where f says or where they likeliest go, with the
// page for it, or the one to go to instead (next): the seasons may have
// been placed, or the two shows turned out to be one the user has.
func (s *server) matchSeasons(ctx context.Context, userID, id int64, f url.Values) (d matchSeasonsData, e store.Entry, next string, err error) {
	d = matchSeasonsData{ID: id, Source: f.Get("source"), Work: f.Get("work")}
	if e, err = s.store.Entry(ctx, userID, id); err != nil {
		return d, e, "", err
	}
	if registry.Lookup(d.Source).ID == "" {
		return d, e, "", store.ErrNotFound
	}
	m, err := likelySeasons(s.seasonPicks(f), func(picks map[int64]int64) (store.EntriesMerge, error) {
		return s.store.RematchSeasonsPreview(ctx, userID, id, d.Source, d.Work, picks)
	})
	switch {
	case err != nil:
		return d, e, "", err
	case m.Keep.ID == id:
		return d, e, s.entryURL(id), nil
	case m.Keep.ID != 0:
		return d, e, s.matchMergeURL(m.Keep.ID, id), nil
	case !m.Ask:
		return d, e, s.entryURL(id) + "/match", nil
	}
	d.To = healthEntryOf(m.Keep)
	d.Seasons, d.SeasonsOf = mergeSeasons(reqCtx(ctx).printer, m)
	d.Walking, err = s.mergeWalking(ctx, m)
	return d, e, "", err
}

func (s *server) rematchSeasonsForm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	d, _, next, err := s.matchSeasons(r.Context(), userID(r), id, r.URL.Query())
	switch {
	case err != nil:
		s.fail(w, r, err)
	case next != "":
		seeOther(w, r, next)
	default:
		s.render(w, r, http.StatusOK, "match_seasons", "", "merge.which_season", d)
	}
}

func (s *server) rematchSeasons(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, u, f := r.Context(), userID(r), r.PostForm
	d, e, next, err := s.matchSeasons(ctx, u, id, f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if d.Walking {
		next = s.matchSeasonsURL(id, d.Source, d.Work) // which waits for the seasons
	}
	if next != "" {
		seeOther(w, r, next)
		return
	}
	before, err := s.store.LastChange(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_, err = s.store.RematchSeasons(ctx, u, id, d.Source, d.Work, store.MergeChoices{Seasons: s.seasonPicks(f), KeepSeasons: s.keptSeasons(f)})
	if v := (*store.ValidationError)(nil); errors.As(err, &v) {
		// What it was refused for may have come after d was read.
		now, _, next, derr := s.matchSeasons(ctx, u, id, f)
		switch {
		case derr != nil:
			s.fail(w, r, derr)
		case next != "":
			seeOther(w, r, next)
		default:
			s.formError(w, r, err, "match_seasons", &page{Title: "merge.which_season", Data: now})
		}
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if s.rematchedToast(w, r, e, d.To.Work.Shown(), before) {
		seeOther(w, r, s.entryURL(id))
	}
}
