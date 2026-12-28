package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/registry"
	"github.com/mechie/butaca/internal/store"
)

func (s *server) trash(w http.ResponseWriter, r *http.Request) {
	data, err := s.trashData(r, r.URL.Query())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "trash", "more", "trash.title", data)
}

// trashData is the Trash as q (or a form sent from it) asks to show it.
func (s *server) trashData(r *http.Request, q url.Values) (trashData, error) {
	g := s.growing(q)
	items, total, err := s.store.Trash(r.Context(), userID(r), g.window())
	return trashData{Items: items, Grow: s.grown(g, total, "/trash", nil)}, err
}

func (s *server) restore(w http.ResponseWriter, r *http.Request) {
	f := r.PostForm
	if err := s.store.Restore(r.Context(), userID(r), f.Get("kind"), s.formID(f, "id")); err != nil {
		data, terr := s.trashData(r, url.Values{"n": f["n"]})
		if terr != nil {
			s.fail(w, r, terr)
			return
		}
		s.formError(w, r, err, "trash", &page{Nav: "more", Title: "trash.title", Data: data})
		return
	}
	seeOther(w, r, s.growURL("/trash", url.Values{}, f))
}

// settingsData is the settings page: the languages, each provider's
// credit and state, the game stores, and the remote MCP section (Remote
// nil when remote access isn't configured).
type settingsData struct {
	Locales   []string
	Providers []credit
	Stores    []storeLine
	Remote    *remoteData
}

// credit is a provider as the settings page credits it.
type credit struct {
	provider.Status
	Home string
}

// trashData is the Trash: Grow of what was deleted.
type trashData struct {
	Items []store.TrashItem
	Grow  growth
}

func (s *server) settings(w http.ResponseWriter, r *http.Request) {
	// Each provider is credited by name and home page. Only TMDB requires
	// a logo (unmodified, less prominent than Butaca's own mark): the page
	// shows it with TMDB's notice. No other logos: the rest ask for at
	// most a link, and a lone icon would leave the list misaligned
	// (docs/research/providers.md).
	var status []credit
	for _, src := range s.Sources {
		st := credit{Status: provider.Status{Name: src.ID(), BrokenUntil: src.Status().BrokenUntil}, Home: registry.Lookup(src.ID()).Home}
		status = append(status, st)
	}
	if s.Wikidata != nil {
		status = append(status, credit{Status: s.Wikidata.Status(), Home: registry.Lookup("wikidata").Home})
	}
	pr := reqCtx(r.Context()).printer
	slices.SortFunc(status, func(a, b credit) int {
		return strings.Compare(strings.ToLower(pr.T("provider."+a.Name)), strings.ToLower(pr.T("provider."+b.Name)))
	})
	stores, err := s.storeLines(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	remote, err := s.remoteSettings(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "settings", "more", "settings.title", settingsData{
		Locales: i18n.Locales(), Providers: status, Stores: stores, Remote: remote,
	})
}

func (s *server) settingsSave(w http.ResponseWriter, r *http.Request) {
	locale := r.PostForm.Get("locale")
	if locale != "" && !i18n.Supported(locale) {
		locale = ""
	}
	err := s.shared.Together(r.Context(), func(ctx context.Context) error {
		if err := s.store.SetLocale(ctx, userID(r), locale); err != nil || !r.PostForm.Has("theme") {
			return err
		}
		return s.store.SetTheme(ctx, userID(r), r.PostForm.Get("theme"))
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	seeOther(w, r, "/settings")
}
