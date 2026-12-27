package web

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/store"
)

// wholeShow sums up a show's passes on the whole show rather than a
// season, often old records ("watched it all in 2021"): the row above
// its seasons.
type wholeShow struct {
	Passes  []store.Pass // newest first
	Watched int          // how many are done
	Years   []int
	Score   int // the latest scored one's
}

func wholeShowOf(passes []store.Pass) *wholeShow {
	var w wholeShow
	for _, p := range passes {
		if p.SeasonID != 0 {
			continue
		}
		w.Passes = append(w.Passes, p)
		if p.Status == "done" {
			w.Watched++
		}
		if w.Score == 0 {
			w.Score = p.Score
		}
		d := p.Finished
		if d == "" {
			d = p.Started
		}
		if y := d.Year(); y != 0 && !slices.Contains(w.Years, y) {
			w.Years = append(w.Years, y)
		}
	}
	if len(w.Passes) == 0 {
		return nil
	}
	slices.Sort(w.Years)
	return &w
}

// splitPass looks up the whole-show pass in the path and its show, which
// must have seasons to split it into.
func (s *server) splitPass(w http.ResponseWriter, r *http.Request) (store.Pass, store.Entry, bool) {
	ctx, u := r.Context(), userID(r)
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return store.Pass{}, store.Entry{}, false
	}
	ps, err := s.store.Pass(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return ps, store.Entry{}, false
	}
	e, err := s.store.Entry(ctx, u, ps.EntryID)
	if err != nil {
		s.fail(w, r, err)
		return ps, e, false
	}
	if ps.SeasonID != 0 || len(e.Seasons) == 0 {
		s.notFound(w, r)
		return ps, e, false
	}
	return ps, e, true
}

// splitData is the page that splits a whole-show pass into seasons.
type splitData struct {
	Pass  store.Pass
	Entry store.Entry
}

// splitForm asks which seasons a whole-show pass covered.
func (s *server) splitForm(w http.ResponseWriter, r *http.Request) {
	ps, e, ok := s.splitPass(w, r)
	if !ok {
		return
	}
	s.render(w, r, http.StatusOK, "pass_split", "", "split.title", splitData{Pass: ps, Entry: e})
}

// split replaces a whole-show pass with passes on the seasons picked.
func (s *server) split(w http.ResponseWriter, r *http.Request) {
	ps, e, ok := s.splitPass(w, r)
	if !ok {
		return
	}
	var seasons []int64
	for _, v := range r.PostForm["season"] {
		if id, ok := s.IDs.Decode(strings.TrimSpace(v)); ok {
			seasons = append(seasons, id)
		}
	}
	err := s.withUndo(w, r, e.ID, "toast.split", func(ctx context.Context) error {
		_, err := s.store.SplitPass(ctx, userID(r), ps.ID, seasons)
		return err
	})
	if err != nil {
		s.formError(w, r, err, "pass_split", &page{Title: "split.title", Data: splitData{Pass: ps, Entry: e}})
		return
	}
	seeOther(w, r, s.entryURL(e.ID)+"#seasons")
}
