package web

import (
	"context"
	"net/http"

	"github.com/mechie/butaca/internal/store"
)

// healthStore says which store a playthrough was on, one of those the
// user owns its game on.
func (s *server) healthStore(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	ps, err := s.store.Pass(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	err = s.withUndo(w, r, ps.EntryID, "toast.store_filled", func(ctx context.Context) error {
		return s.store.FillStore(ctx, userID(r), id, r.PostForm.Get("service"))
	})
	if s.goneFromHealth(w, r, ps.EntryID, err) {
		return
	}
	s.healthBack(w, r)
}

// healthStores says it of every playthrough that can only have been on
// one.
func (s *server) healthStores(w http.ResponseWriter, r *http.Request) {
	done, err := s.store.FillStores(r.Context(), userID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.filledToast(w, r, "toast.stores_filled", done)
	s.healthBack(w, r)
}

// filledToast says how many playthroughs Fill in all changed, with one
// Undo for them all.
func (s *server) filledToast(w http.ResponseWriter, r *http.Request, msg string, done store.Changed) {
	if done.Entries > 0 {
		s.setToast(w, toast{Msg: msg, Title: reqCtx(r.Context()).printer.N("health.playthroughs", done.Entries), From: done.From, To: done.To})
	}
}
