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
	Private   string      // storesync.ErrPrivate; "": the state says enough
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

// storeData is a store's page: the account there, or the file brought, and
// the form.
type storeData struct {
	Service, Name string
	Off           string // why the server can't read it; "": it can
	Line          storeLine
	Status        storesync.Status
	Synced        string       // when it was last read whole, if Line doesn't say
	Inbox         string       // the untracked games' page
	SignedOut     string       // why it needs the form again; "": it doesn't
	Problem       string       // what's wrong with what was read, or kept it from being; "": nothing to say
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

// storeStatuses are the stores the server can read.
func (s *server) storeStatuses(ctx context.Context, userID int64) ([]storesync.Status, error) {
	var out []storesync.Status
	if s.Steam != nil {
		st, err := s.steamStatus(ctx, userID)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	if s.Stores == nil {
		return out, nil
	}
	list, err := s.Stores.Statuses(ctx, userID)
	return append(out, list...), err
}

// storeStatus is one of them. storesync.ErrService: the server doesn't
// read it.
func (s *server) storeStatus(ctx context.Context, userID int64, service string) (storesync.Status, error) {
	if service == store.ServiceSteam && s.Steam != nil {
		return s.steamStatus(ctx, userID)
	}
	if s.Stores != nil {
		list, err := s.Stores.Statuses(ctx, userID)
		if err != nil {
			return storesync.Status{}, err
		}
		for _, st := range list {
			if st.Service == service {
				return st, nil
			}
		}
	}
	return storesync.Status{}, storesync.ErrService
}

func (s *server) canImport(service string) bool {
	return s.Stores != nil && s.Stores.CanImport(service)
}

// canConnect says whether a store has an account to connect.
func (s *server) canConnect(service string) bool {
	if service == store.ServiceSteam {
		return s.Steam != nil
	}
	return s.Stores != nil && s.Stores.CanConnect(service)
}

// storeLines are the stores as Settings lists them, by name.
func (s *server) storeLines(r *http.Request) ([]storeLine, error) {
	ctx, u := r.Context(), userID(r)
	list, err := s.storeStatuses(ctx, u)
	if err != nil {
		return nil, err
	}
	var lines []storeLine
	if s.Steam == nil {
		lines = append(lines, storeLine{Service: store.ServiceSteam, Text: reqCtx(ctx).printer.T("steam.disabled")})
	}
	for _, st := range list {
		lines = append(lines, s.storeLine(r, st))
	}
	name := func(l storeLine) string { return strings.ToLower(serviceName(reqCtx(ctx).printer, l.Service)) }
	slices.SortFunc(lines, func(a, b storeLine) int { return strings.Compare(name(a), name(b)) })
	return lines, nil
}

func (s *server) storeLine(r *http.Request, st storesync.Status) storeLine {
	p := reqCtx(r.Context()).printer
	l := storeLine{Service: st.Service}
	switch {
	case st.State == storesync.None && s.canImport(st.Service):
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
	if service == store.ServiceSteam && s.Steam == nil {
		d.Off, d.Status.State = p.T("steam.disabled"), storesync.None
		return d, nil
	}
	var err error
	if d.Status, err = s.storeStatus(ctx, u, service); err != nil {
		return d, err
	}
	form, file := storeForms[service], s.canImport(service)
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
		if synced == "" {
			d.Line.Class, d.Line.Text = "", p.T("steam.never_synced")
		}
	case storesync.Failed:
		d.Synced = synced
	case storesync.Private:
		d.Synced, d.Privacy = synced, form.Privacy
		if form.Private != "" {
			d.Problem = p.T(form.Private)
		}
	case storesync.SignedOut:
		d.Synced, d.SignedOut = synced, signedOutText(p, service)
	}
	if d.Status.NoWishlist {
		d.Problem, d.Privacy = p.T(cmp.Or(form.Unwished, "wish.unread")), form.Privacy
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
	case service == store.ServiceSteam && s.Steam != nil:
		if err = s.connectSteam(ctx, u, input); err != nil && !errors.Is(err, storesync.ErrInput) {
			s.fail(w, r, err)
			return
		}
	case s.canImport(service):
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
	service, u := r.PathValue("service"), userID(r)
	if !s.canConnect(service) {
		s.notFound(w, r)
		return
	}
	var err error
	if service == store.ServiceSteam {
		err = s.syncSteam(r.Context(), u)
	} else {
		err = s.Stores.SyncNow(r.Context(), u, service)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	seeOther(w, r, storeURL(service))
}

func (s *server) storeDisconnect(w http.ResponseWriter, r *http.Request) {
	service, u := r.PathValue("service"), userID(r)
	if !s.canConnect(service) && !s.canImport(service) {
		s.notFound(w, r)
		return
	}
	ended, err := true, error(nil)
	if service == store.ServiceSteam {
		err = s.store.SetSteamID(r.Context(), u, "")
	} else {
		ended, err = s.Stores.Disconnect(r.Context(), u, service)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	msg := "toast.store_disconnected"
	switch {
	case s.canImport(service):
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
		if !a.SignedOut || !s.canConnect(a.Service) {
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
