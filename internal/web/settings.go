package web

import (
	"net/http"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/provider"
)

func (s *server) trash(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.Trash(r.Context(), userID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "trash", "more", "trash.title", map[string]any{"Items": items})
}

func (s *server) restore(w http.ResponseWriter, r *http.Request) {
	f := r.PostForm
	if err := s.store.Restore(r.Context(), userID(r), f.Get("kind"), s.formID(f, "id")); err != nil {
		items, terr := s.store.Trash(r.Context(), userID(r))
		if terr != nil {
			s.fail(w, r, terr)
			return
		}
		s.formError(w, r, err, "trash", &page{Nav: "more", Title: "trash.title", Data: map[string]any{"Items": items}})
		return
	}
	seeOther(w, r, "/trash")
}

func (s *server) settings(w http.ResponseWriter, r *http.Request) {
	s.renderSettings(w, r, http.StatusOK, "", "")
}

// renderSettings draws the settings page, with a message ID and the
// field it's about when a form on it was refused.
func (s *server) renderSettings(w http.ResponseWriter, r *http.Request, code int, problem, field string) {
	type credit struct {
		provider.Status
		providerInfo
	}
	var status []credit
	for _, src := range s.Sources {
		st := credit{Status: provider.Status{Name: src.ID()}, providerInfo: providers[src.ID()]}
		if c, ok := src.(interface{ Status() provider.Status }); ok {
			st.BrokenUntil = c.Status().BrokenUntil
		}
		status = append(status, st)
	}
	if s.Wikidata != nil {
		status = append(status, credit{Status: s.Wikidata.Status(), providerInfo: providers["wikidata"]})
	}
	pr := reqCtx(r.Context()).printer
	slices.SortFunc(status, func(a, b credit) int {
		return strings.Compare(strings.ToLower(pr.T("provider."+a.Name)), strings.ToLower(pr.T("provider."+b.Name)))
	})
	steam, err := s.steamSettings(r.Context(), r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	remote, err := s.remoteSettings(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := &page{Nav: "more", Title: "settings.title", Field: field, Data: map[string]any{
		"Locales": i18n.Locales(), "Providers": status, "Steam": steam,
		"Remote": remote,
	}}
	if problem != "" {
		p.Error = reqCtx(r.Context()).printer.T(problem)
	}
	s.renderPage(w, r, code, "settings", p)
}

func (s *server) settingsSave(w http.ResponseWriter, r *http.Request) {
	locale := r.PostForm.Get("locale")
	if locale != "" && !i18n.Supported(locale) {
		locale = ""
	}
	if err := s.store.SetLocale(r.Context(), userID(r), locale); err != nil {
		s.fail(w, r, err)
		return
	}
	if r.PostForm.Has("theme") {
		if err := s.store.SetTheme(r.Context(), userID(r), r.PostForm.Get("theme")); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	seeOther(w, r, "/settings")
}
