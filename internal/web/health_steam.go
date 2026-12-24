package web

import (
	"errors"
	"net/http"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/store"
)

// healthFill gives the playthroughs with no hours Steam's playtime, all
// at once.
func (s *server) healthFill(w http.ResponseWriter, r *http.Request) {
	done, err := s.store.FillSteamHours(r.Context(), userID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if done.Entries > 0 {
		s.setToast(w, toast{Msg: "toast.hours_filled", Title: reqCtx(r.Context()).printer.N("health.playthroughs", done.Entries), From: done.From, To: done.To})
	}
	s.healthBack(w, r)
}

// undoRange is the Undo of a tap that changed several entries.
func (s *server) undoRange(w http.ResponseWriter, r *http.Request) {
	from, to := s.formID(r.PostForm, "from"), s.formID(r.PostForm, "to")
	if from == 0 || to < from {
		s.notFound(w, r)
		return
	}
	if err := s.store.UndoRange(r.Context(), userID(r), from, to); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, "/health")
}

// healthDates gives a playthrough the months Steam knows it lacks.
func (s *server) healthDates(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	err := s.withUndo(w, r, id, "toast.steam_dates", func() error {
		return s.store.FillSteamDates(r.Context(), userID(r), id, store.SteamDates{Started: fuzzy.Date(r.PostForm.Get("started")), Finished: fuzzy.Date(r.PostForm.Get("finished"))})
	})
	if errors.Is(err, store.ErrStale) {
		s.steamChanged(w, r, id, func() { s.healthBack(w, r) })
		return
	}
	if s.goneFromHealth(w, r, id, err) {
		return
	}
	s.healthBack(w, r)
}

// steamChanged shows a form again, with back, when what it said isn't so
// any more and so wasn't done.
func (s *server) steamChanged(w http.ResponseWriter, r *http.Request, id int64, back func()) {
	e, err := s.store.Entry(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.setToast(w, toast{Msg: "toast.steam_changed", Title: e.Work.Shown()})
	back()
}

// goneFromHealth answers for a fix that failed: an error page, or back to
// the health page when the user's game has nothing to fix any more
// (pressed twice, or changed meanwhile).
func (s *server) goneFromHealth(w http.ResponseWriter, r *http.Request, id int64, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, store.ErrNotFound) {
		if _, err := s.store.Entry(r.Context(), userID(r), id); err == nil {
			seeOther(w, r, "/health")
			return true
		}
	}
	s.fail(w, r, err)
	return true
}

type playSplitData struct {
	Entry store.Entry
	Split store.PlaySplit
	Bars  []splitBar
	Width int
}

// splitBar is a month's bar in a drawing splitBarHeight high.
type splitBar struct {
	X, Y, Height int
	New          bool
}

const (
	splitBarStep   = 28
	splitBarHeight = 60
)

func splitBars(months []store.SplitMonth) []splitBar {
	var most int64
	for _, m := range months {
		most = max(most, m.Minutes)
	}
	var bars []splitBar
	for i, m := range months {
		if m.Minutes > 0 {
			h := max(int(m.Minutes*splitBarHeight/most), 2)
			bars = append(bars, splitBar{X: i * splitBarStep, Y: splitBarHeight - h, Height: h, New: m.New})
		}
	}
	return bars
}

// playSplit shows a playthrough with a long break as the two it may be.
func (s *server) playSplit(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, u := r.Context(), userID(r)
	split, err := s.store.SteamSplit(ctx, u, id)
	if s.goneFromHealth(w, r, id, err) {
		return
	}
	e, err := s.store.Entry(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderPage(w, r, http.StatusOK, "play_split", &page{Title: "play.split", Data: playSplitData{
		Entry: e, Split: split, Bars: splitBars(split.Months), Width: len(split.Months) * splitBarStep}})
}

func (s *server) playSplitDo(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	err := s.withUndo(w, r, id, "toast.play_split", func() error {
		return s.store.SplitPlaythrough(r.Context(), userID(r), id, r.PostForm.Get("shown"))
	})
	if errors.Is(err, store.ErrStale) {
		s.steamChanged(w, r, id, func() { seeOther(w, r, s.entryURL(id)+"/split") })
		return
	}
	if s.goneFromHealth(w, r, id, err) {
		return
	}
	seeOther(w, r, s.entryURL(id))
}
