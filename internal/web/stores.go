package web

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/steamsync"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/storesync"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

// storeForms are how each store's form differs from the plain one, which
// asks for an account; a store's own file adds to it.
var storeForms = map[string]storeForm{}

// storeForm is what a store's form asks for. The words are message IDs.
type storeForm struct {
	Open      []storeLink // what to copy from or set there first
	Label     string      // the field's; "": Account
	Hint      string      // under the field; "": none
	Invalid   string      // storesync.ErrInput; "": the store doesn't take that
	SignedOut string      // storesync.ErrSignedOut; "": the store signed the user out
	NotEnded  string      // the toast when disconnecting didn't end the sign-in there; "": to sign out everywhere
	Privacy   string      // where the store's games are made public; "": nowhere
	Area      bool        // whole pages are pasted
	Unwished  string      // the wishlist wasn't read; "": no reason known
	Bookmark  string      // the page where a bookmark can read them too (app.js); "": it has none
	// Shown: what's typed is no secret, so a refused form has it again.
	Shown bool
}

// storeLink is a page of the store's; no Label: Open and its name.
type storeLink struct{ URL, Label string }

// connectTimeout is how long a store has to answer when connecting.
const connectTimeout = 30 * time.Second

// storeLine is how a store is doing, in a few words.
type storeLine struct {
	Service string
	Class   string // the dot's: status-…; "": none
	Syncing bool
	Text    string
	Action  string // a message ID: what a store not in use offers
	URL     string // where Action goes
}

// storeData is a store's page: Steam's own settings, or the account there
// (or the file brought) and the form.
type storeData struct {
	Service, Name string
	Steam         *steamSettings
	Line          storeLine
	Status        storesync.Status
	Synced        string       // when it was last read whole, if Line doesn't say
	Inbox         string       // the untracked games' page
	SignedOut     string       // why it needs the form again; "": it doesn't
	NoWishlist    string       // why the wishlist is missing; "": it isn't
	Privacy       string       // where to make its games public; "": they are, or nowhere
	Form          *storeFields // nil: nothing to fill in
	Again         bool         // the form brings another file
}

// Counted says whether there are games to count: it has been read.
func (d storeData) Counted() bool { return !d.Status.Synced.IsZero() }

// storeFields is a store's form with its words found.
type storeFields struct {
	Open                 []storeLink
	Label, Hint, Privacy string
	Action               string // a message ID
	Area, File           bool
	Sends                bool // a paste is all there is to bring
	Value                string
	SignIn               string // where to sign in on the store's site, in place of the fields; "": nowhere
	Bookmark, BookmarkAt string // the key its bookmark sends back, and where to tap it; "": it has none
}

func (f storeForm) fields(p *i18n.Printer, name string, file bool, value string) *storeFields {
	out := &storeFields{Label: p.T(cmp.Or(f.Label, "settings.account")), Privacy: f.Privacy, Action: "stores.connect", Area: f.Area, File: file, Sends: len(f.Open) < 2}
	if file {
		out.Action = "import.action"
	}
	if f.Hint != "" {
		out.Hint = p.T(f.Hint)
	}
	if f.Shown {
		out.Value = value
	}
	for _, l := range f.Open {
		if l.Label == "" {
			l.Label = p.T("stores.open", name)
		} else {
			l.Label = p.T(l.Label)
		}
		out.Open = append(out.Open, l)
	}
	return out
}

func storeURL(service string) string { return "/settings/stores/" + url.PathEscape(service) }

// storeStatuses are the stores the server can read, but Steam.
func (s *server) storeStatuses(ctx context.Context, userID int64) ([]storesync.Status, error) {
	if s.Stores == nil {
		return nil, nil
	}
	return s.Stores.Statuses(ctx, userID)
}

// storeLines are the stores as Settings lists them, by name.
func (s *server) storeLines(r *http.Request) ([]storeLine, error) {
	ctx, u := r.Context(), userID(r)
	steam, err := s.steamLine(ctx, reqCtx(ctx).printer, u)
	if err != nil {
		return nil, err
	}
	list, err := s.storeStatuses(ctx, u)
	if err != nil {
		return nil, err
	}
	lines := []storeLine{steam}
	for _, st := range list {
		lines = append(lines, s.storeLine(r, st))
	}
	name := func(l storeLine) string { return strings.ToLower(serviceName(reqCtx(ctx).printer, l.Service)) }
	slices.SortFunc(lines, func(a, b storeLine) int { return strings.Compare(name(a), name(b)) })
	return lines, nil
}

func (s *server) steamLine(ctx context.Context, p *i18n.Printer, userID int64) (storeLine, error) {
	l := storeLine{Service: store.ServiceSteam}
	if s.Steam == nil {
		l.Text = p.T("steam.disabled")
		return l, nil
	}
	id, err := s.store.SteamID(ctx, userID)
	if err != nil {
		return l, err
	}
	if id == "" {
		l.Action, l.URL = "stores.connect", storeURL(l.Service)
		return l, nil
	}
	st, err := s.Steam.Status(ctx, userID)
	if err != nil {
		return l, err
	}
	counts, err := s.store.StoreCounts(ctx, userID)
	if err != nil {
		return l, err
	}
	state := steamState(st)
	l.Class, l.Text = stateWords(p, state)
	l.Syncing = state == storesync.Syncing
	if state == storesync.OK {
		l.Text = p.N("steam.count", counts[store.ServiceSteam].Games)
	}
	return l, nil
}

// steamState is how the Steam account is doing, as at other stores. A sync
// that failed stays so while it waits to be tried again.
func steamState(st steamsync.Status) storesync.State {
	switch {
	case st.Problem == "steam.private":
		return storesync.Private
	case st.Problem != "":
		return storesync.Failed
	case st.Pending:
		return storesync.Syncing
	}
	return storesync.OK
}

func (s *server) storeLine(r *http.Request, st storesync.Status) storeLine {
	p := reqCtx(r.Context()).printer
	l := storeLine{Service: st.Service}
	switch {
	case st.State == storesync.None && s.Stores.CanImport(st.Service):
		l.Action, l.URL = "import.action", storeURL(st.Service)
		return l
	case st.State == storesync.None:
		l.Action, l.URL = "stores.connect", storeURL(st.Service)
		if s.signIn(st.Service) != nil { // its page would only have the same button
			l.URL += signInPath
		}
		return l
	}
	l.Class, l.Text = stateWords(p, st.State)
	l.Syncing = st.State == storesync.Syncing
	if st.State == storesync.OK {
		if st.Account {
			l.Text = p.N("steam.count", st.Games)
		} else {
			l.Text = p.T("stores.imported", p.Date(s.localDay(r, st.Synced)))
		}
	}
	return l
}

func stateWords(p *i18n.Printer, state storesync.State) (class, text string) {
	switch state {
	case storesync.Syncing:
		return "status-backlog", p.T("stores.syncing")
	case storesync.Failed:
		return "status-paused", p.T("stores.failed")
	case storesync.SignedOut:
		return "status-failed", p.T("stores.signed_out")
	case storesync.Private:
		return "status-failed", p.T("stores.private")
	}
	return "status-done", ""
}

func (s *server) storePage(w http.ResponseWriter, r *http.Request) {
	s.renderStore(w, r, http.StatusOK, r.PathValue("service"), "", "", "")
}

// renderStore draws a store's page, with what's wrong and the field it's
// about when its form was refused, and what was typed in it.
func (s *server) renderStore(w http.ResponseWriter, r *http.Request, code int, service, problem, field, typed string) {
	data, err := s.storeData(r, service, typed, problem != "")
	if errors.Is(err, storesync.ErrService) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderPage(w, r, code, "store", &page{Nav: "more", Data: data, Error: problem, Field: field})
}

// storeData is a store's page, with what was typed in its form if it was
// refused. ErrService: there's no such store.
func (s *server) storeData(r *http.Request, service, typed string, refused bool) (storeData, error) {
	ctx, u := r.Context(), userID(r)
	p := reqCtx(ctx).printer
	d := storeData{Service: service, Name: serviceName(p, service)}
	if service == store.ServiceSteam {
		st, err := s.steamSettings(ctx, r)
		d.Steam = &st
		return d, err
	}
	list, err := s.storeStatuses(ctx, u)
	if err != nil {
		return d, err
	}
	found := false
	for _, st := range list {
		if st.Service == service {
			d.Status, found = st, true
		}
	}
	if !found {
		return d, storesync.ErrService
	}
	form, file := storeForms[service], s.Stores.CanImport(service)
	d.Line = s.storeLine(r, d.Status)
	synced := ""
	if d.Counted() {
		synced = p.T("stores.synced", p.Date(s.localDay(r, d.Status.Synced)))
	}
	state := d.Status.State
	switch state {
	case storesync.OK:
		if d.Status.Account {
			d.Line.Text = synced
		}
	case storesync.Failed:
		d.Synced = synced
	case storesync.Private:
		d.Synced, d.Privacy = synced, form.Privacy
	case storesync.SignedOut:
		d.Synced, d.SignedOut = synced, signedOutText(p, service)
	}
	if d.Status.NoWishlist {
		d.NoWishlist, d.Privacy = p.T(cmp.Or(form.Unwished, "wish.unread")), form.Privacy
	}
	d.Again = file && state != storesync.None
	if file || refused || !d.Status.Account || state == storesync.SignedOut {
		d.Form = form.fields(p, d.Name, file, typed)
		if s.signIn(service) != nil {
			d.Form.SignIn = storeURL(service) + signInPath
		}
		if form.Bookmark != "" {
			d.Form.BookmarkAt = form.Bookmark
			d.Form.Bookmark = s.IDs.Token("bookmark "+service, u)
		}
	}
	if d.Status.Untracked > 0 {
		games, err := s.store.UntrackedGames(ctx, u, service)
		if err != nil {
			return d, err
		}
		show := store.SteamUnplayed
		if store.CountUntracked(games)[show] == 0 {
			show = store.SteamPlayed
		}
		d.Inbox = gamesURL(show, service)
	}
	return d, nil
}

// storeSave connects an account with what was typed or pasted, or reads
// the pages or files brought.
func (s *server) storeSave(w http.ResponseWriter, r *http.Request) {
	service, input := r.PathValue("service"), strings.TrimSpace(r.PostForm.Get("input"))
	ctx, u := r.Context(), userID(r)
	p := reqCtx(ctx).printer
	name, form := serviceName(p, service), storeForms[service]
	var err error
	switch {
	case s.Stores != nil && s.Stores.CanImport(service):
		var data []byte
		if data, err = broughtFiles(r, input); err == nil {
			_, err = s.Stores.Import(ctx, u, service, data)
		}
		if err != nil && !errors.Is(err, storesync.ErrInput) && !errors.Is(err, storesync.ErrNothing) {
			s.fail(w, r, err)
			return
		}
	case s.Stores != nil && s.Stores.CanType(service):
		err = storesync.ErrInput
		if input != "" {
			limited, cancel := context.WithTimeout(ctx, connectTimeout)
			defer cancel()
			err = s.Stores.Connect(limited, u, service, input)
		}
	default:
		s.notFound(w, r)
		return
	}
	switch {
	case errors.Is(err, storesync.ErrNothing):
		s.renderStore(w, r, http.StatusUnprocessableEntity, service, p.T("stores.nothing", name), "input", input)
	case errors.Is(err, storesync.ErrInput):
		problem := p.T("stores.refused", name)
		if form.Invalid != "" {
			problem = p.T(form.Invalid)
		}
		s.renderStore(w, r, http.StatusUnprocessableEntity, service, problem, "input", input)
	case err != nil:
		s.Log.Warn("connecting a store", "service", service, "user", u, "err", err)
		s.renderStore(w, r, http.StatusBadGateway, service, p.T("stores.no_answer", name), "", input)
	default:
		seeOther(w, r, storeURL(service))
	}
}

// broughtFiles is what was pasted and the files picked, one after another,
// each file as UTF-8, whatever byte order mark it starts with.
func broughtFiles(r *http.Request, input string) ([]byte, error) {
	var parts [][]byte
	if input != "" {
		parts = append(parts, []byte(input))
	}
	if r.MultipartForm != nil {
		for _, fh := range r.MultipartForm.File["file"] {
			f, err := fh.Open()
			if err != nil {
				return nil, err
			}
			b, err := io.ReadAll(f)
			f.Close()
			if err != nil {
				return nil, err
			}
			if utf8, _, err := transform.Bytes(unicode.BOMOverride(encoding.Nop.NewDecoder()), b); err == nil {
				b = utf8
			}
			parts = append(parts, b)
		}
	}
	return bytes.Join(parts, []byte("\n")), nil
}

func (s *server) storeSync(w http.ResponseWriter, r *http.Request) {
	service := r.PathValue("service")
	if s.Stores == nil || !s.Stores.CanConnect(service) {
		s.notFound(w, r)
		return
	}
	if err := s.Stores.SyncNow(r.Context(), userID(r), service); err != nil {
		s.fail(w, r, err)
		return
	}
	seeOther(w, r, storeURL(service))
}

func (s *server) storeDisconnect(w http.ResponseWriter, r *http.Request) {
	service := r.PathValue("service")
	if s.Stores == nil || !s.Stores.CanConnect(service) && !s.Stores.CanImport(service) {
		s.notFound(w, r)
		return
	}
	ended, err := s.Stores.Disconnect(r.Context(), userID(r), service)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	msg := "toast.store_disconnected"
	switch {
	case s.Stores.CanImport(service):
		msg = "toast.removed"
	case !ended:
		msg = cmp.Or(storeForms[service].NotEnded, "toast.store_not_ended")
	}
	s.setToast(w, toast{Msg: msg, Title: serviceName(reqCtx(r.Context()).printer, service)})
	seeOther(w, r, "/settings#stores")
}

// signedOutText says that a store no longer takes the account.
func signedOutText(p *i18n.Printer, service string) string {
	if id := storeForms[service].SignedOut; id != "" {
		return p.T(id)
	}
	return p.T("stores.signed_you_out", serviceName(p, service))
}

// signedOutStore is a store that no longer lets the sync in, which would
// otherwise stop without a word.
type signedOutStore struct{ URL, Text string }

func (s *server) signedOutStores(p *i18n.Printer, accounts []store.StoreAccount) []signedOutStore {
	var out []signedOutStore
	for _, a := range accounts {
		if !a.SignedOut || s.Stores == nil || !s.Stores.CanConnect(a.Service) {
			continue
		}
		out = append(out, signedOutStore{URL: storeURL(a.Service), Text: signedOutText(p, a.Service)})
	}
	return out
}

// gamesURL is an inbox tab of games, a store's alone if there's one.
func gamesURL(show, service string) string {
	q := url.Values{"show": {show}}
	if service != "" {
		q.Set("store", service)
	}
	return "/inbox?" + q.Encode()
}
