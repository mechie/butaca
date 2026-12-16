package web

import (
	"cmp"
	"net/http"
	"slices"

	"github.com/mechie/butaca/internal/export"
	"github.com/mechie/butaca/internal/store"
)

// homeData is the home page, for one Type or all. AllInProgress is how
// many are in progress when InProgress shows only the first.
type homeData struct {
	Type          string
	Types         []string
	InProgress    []store.Row
	AllInProgress int
	UpNext        []store.Row
	Recent        []store.RecentPass
	ToReview      int
	Unscored      int
	RateURL       string
	Importable    bool // a brand-new library, which can take an export
}

func (s *server) home(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	typ := r.URL.Query().Get("type")
	if !slices.Contains(store.WorkTypes, typ) {
		typ = ""
	}
	types, err := s.store.HomeTypes(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// As on the backlog, the type shown keeps its tab even once empty.
	if typ != "" && !slices.Contains(types, typ) {
		types = append(types, typ)
		slices.SortFunc(types, func(a, b string) int {
			return cmp.Compare(slices.Index(store.WorkTypes, a), slices.Index(store.WorkTypes, b))
		})
	}
	inProgress, err := s.store.InProgress(ctx, u, typ)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// On All, In progress shows two rows of covers and links to the rest;
	// a type shows all of its own.
	more := 0
	if typ == "" && len(inProgress) > 6 {
		more = len(inProgress)
		inProgress = inProgress[:6]
	}
	upNext, err := s.store.Backlog(ctx, u, typ, 3)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	recent, err := s.store.Recent(ctx, u, typ, 6)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	matches, err := s.store.MatchCounts(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rateFilter := store.RateFilter{Type: typ, Unscored: true}
	unscored, err := s.store.RateQueue(ctx, u, rateFilter)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// Only a library with nothing on Home can be brand-new.
	importable := false
	if len(types) == 0 && len(inProgress) == 0 && len(upNext) == 0 && len(recent) == 0 {
		if importable, err = export.Empty(ctx, s.DB, u); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	s.render(w, r, http.StatusOK, "home", "home", "", homeData{
		Type: typ, Types: types,
		InProgress: inProgress, AllInProgress: more, UpNext: upNext, Recent: recent, ToReview: matches[store.MatchReview],
		Unscored: unscored.Total, RateURL: rateURL(rateFilter, "", ""),
		Importable: importable,
	})
}
