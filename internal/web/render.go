package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"time"

	"github.com/mechie/butaca/internal/export"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

// page is what every template gets: the request's user and locale plus
// the handler's data.
type page struct {
	User    store.User
	Login   string
	Name    string
	Lang    string
	Version string
	Assets  string        // cache-busting key for static files
	Nav     string        // the active tab
	Waiting store.Waiting // the More menu's badges
	Toast   *toast        // what the last tap did, shown once
	Title   string        // already translated
	Today   fuzzy.Date    // the user's date, in their time zone
	Year    int
	// TZ is the time zone Today was computed in, for app.js to check on
	// pages it may redraw (GETs); empty otherwise.
	TZ    string
	URL   *url.URL
	Data  any    // the page's own data, of the type pageData gives
	Error string // a translated message for the whole form
	Field string // the form field the error is about
	Form  url.Values
}

// pageData is the type of each page template's Data (nil for none), so
// that writePage and TestPageData can hold the two together.
var pageData = map[string]reflect.Type{
	"add":            reflect.TypeFor[*addData](),
	"add_local":      reflect.TypeFor[addLocalData](),
	"backlog":        reflect.TypeFor[backlogData](),
	"surprise":       reflect.TypeFor[surpriseData](),
	"collection":     reflect.TypeFor[collectionData](),
	"collection_add": reflect.TypeFor[collectionAddData](),
	"collection_new": reflect.TypeFor[collectionNewData](),
	"collections":    reflect.TypeFor[collectionsData](),
	"confirm":        reflect.TypeFor[confirmData](),
	"consent":        reflect.TypeFor[consentData](),
	"connection":     reflect.TypeFor[connectionData](),
	"import":         reflect.TypeFor[importData](),
	"token_new":      reflect.TypeFor[tokenNewData](),
	"token_shown":    reflect.TypeFor[tokenShownData](),
	"entry_merge":    reflect.TypeFor[entryMergeData](),
	"entry":          reflect.TypeFor[*entryData](),
	"entry_edit":     reflect.TypeFor[entryEditData](),
	"entry_form":     reflect.TypeFor[entryFormData](),
	"error":          reflect.TypeFor[errorPage](),
	"play_edit":      reflect.TypeFor[*playEditData](),
	"finish":         reflect.TypeFor[*finishData](),
	"health":         reflect.TypeFor[healthData](),
	"history":        reflect.TypeFor[historyData](),
	"home":           reflect.TypeFor[homeData](),
	"inbox":          reflect.TypeFor[inboxData](),
	"library":        reflect.TypeFor[libraryData](),
	"match_seasons":  reflect.TypeFor[matchSeasonsData](),
	"message":        reflect.TypeFor[messageData](),
	"pass_form":      reflect.TypeFor[*passData](),
	"pass_split":     reflect.TypeFor[splitData](),
	"play_split":     reflect.TypeFor[playSplitData](),
	"play_choose":    reflect.TypeFor[playChooserData](),
	"people":         reflect.TypeFor[peopleData](),
	"person":         reflect.TypeFor[*personData](),
	"person_new":     nil,
	"ranking":        reflect.TypeFor[rankingData](),
	"rate":           reflect.TypeFor[rateData](),
	"rematch":        reflect.TypeFor[rematchData](),
	"review":         reflect.TypeFor[reviewData](),
	"review_item":    reflect.TypeFor[reviewItemData](),
	"settings":       reflect.TypeFor[settingsData](),
	"share":          reflect.TypeFor[shareData](),
	"store":          reflect.TypeFor[storeData](),
	"stats_all":      reflect.TypeFor[statsAllData](),
	"stats_year":     reflect.TypeFor[statsYearData](),
	"wrapped":        reflect.TypeFor[wrappedData](),
	"trash":          reflect.TypeFor[trashData](),
	"view_save":      reflect.TypeFor[viewSaveData](),
}

// render writes a page with the request's locale. Rendering goes to a
// buffer first, so a template error becomes a clean 500.
func (s *server) render(w http.ResponseWriter, r *http.Request, status int, name, nav, title string, data any) {
	s.renderPage(w, r, status, name, &page{Nav: nav, Title: title, Data: data})
}

func (s *server) renderPage(w http.ResponseWriter, r *http.Request, status int, name string, p *page) {
	if err := s.writePage(w, r, status, name, p); err != nil {
		s.serverError(w, r, err)
	}
}

// writePage writes a page, or nothing and why it couldn't.
func (s *server) writePage(w http.ResponseWriter, r *http.Request, status int, name string, p *page) error {
	rc := reqCtx(r.Context())
	p.User = rc.user
	p.Login = rc.identity.Login
	p.Name = rc.identity.Name
	p.Lang = rc.printer.Lang
	if rc.user.ID != 0 {
		w, err := s.store.Waiting(r.Context(), rc.user.ID, fuzzy.DayOf(s.today(r)), s.today(r).Location())
		if err != nil {
			s.Log.Warn("waiting counts", "err", err)
		}
		p.Waiting = w
	}
	if r.Method == http.MethodGet {
		p.Toast = s.takeToast(w, r)
	}
	p.Version = s.Version
	p.Assets = assetVersion
	now := s.today(r)
	p.Today = fuzzy.DayOf(now)
	p.Year = now.Year()
	if r.Method == http.MethodGet {
		p.TZ = now.Location().String()
	}
	p.URL = r.URL
	if p.Form == nil && r.Method == http.MethodPost {
		p.Form = r.PostForm
	}
	if want := pageData[name]; reflect.TypeOf(p.Data) != want {
		return fmt.Errorf("render %s: data is %T, want %v", name, p.Data, want)
	}
	if p.Title != "" {
		p.Title = rc.printer.T(p.Title)
	}
	tmpl, ok := pages[name]
	if !ok {
		return fmt.Errorf("no template %q", name)
	}
	t, err := tmpl.Clone()
	if err != nil {
		return err
	}
	var photos map[int64]string
	// A person's photo file, if they have one: read for the whole page
	// the first time an avatar asks.
	photo := func(id int64) (string, error) {
		if photos == nil {
			var err error
			if photos, err = s.store.PeoplePhotos(r.Context(), rc.user.ID); err != nil {
				return "", err
			}
		}
		return photos[id], nil
	}
	var buf bytes.Buffer
	if err := t.Funcs(funcsFor(rc.printer, s.IDs, s.Covers, photo)).ExecuteTemplate(&buf, "layout", p); err != nil {
		return fmt.Errorf("render %s: %w", name, err)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Going back to a page must show what was changed since.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
	return nil
}

// errorPage is an error's page: its illustration, the status, one
// sentence and the way on.
type errorPage struct {
	Art    string // an art_ template's name, less the prefix
	Code   int    // the status to show; 0 for none
	Title  string // message IDs
	Text   string
	URL    string // "" is the page's own address
	Action string
}

// writeError writes an error page, or nothing and why it couldn't.
func (s *server) writeError(w http.ResponseWriter, r *http.Request, status int, e errorPage) error {
	return s.writePage(w, r, status, "error", &page{Title: e.Title, Data: e})
}

// statusClientClosed is what the request log shows for a client that
// left before its answer (nginx's 499).
const statusClientClosed = 499

// serverError logs the cause and shows the 500 page, which offers the
// same page again when asking twice is safe. Rendering a page is what
// may have failed, so when this one fails too, or the response is
// already under way, the answer is plain text. A client that went away
// isn't an error: nobody is waiting for the page.
func (s *server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
		s.Log.Debug("request abandoned", "method", r.Method, "path", r.URL.Path, "err", err)
		w.WriteHeader(statusClientClosed)
		return
	}
	s.Log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	e := errorPage{Art: "error_500", Code: http.StatusInternalServerError, Title: "error.server", Text: "error.server", URL: "/", Action: "nav.home"}
	if again := r.URL.RequestURI(); r.Method == http.MethodGet && localPath(again) {
		e.URL, e.Action = again, "action.retry"
	}
	started := false
	if rec, ok := w.(*statusRecorder); ok {
		started = rec.status != 0
	}
	if started || s.writeError(w, r, http.StatusInternalServerError, e) != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
	}
}

// fail answers a handler's error: 404 for anything missing, 422 saying
// why for anything refused (leading back to the form's back, else home),
// 500 otherwise.
func (s *server) fail(w http.ResponseWriter, r *http.Request, err error) {
	var v *store.ValidationError
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.notFound(w, r)
	case errors.As(err, &v):
		back := ""
		if b := r.PostFormValue("back"); localPath(b) {
			back = b
		}
		s.render(w, r, http.StatusUnprocessableEntity, "message", "", "error.title", messageData{Message: v.Msg, Back: back})
	default:
		s.serverError(w, r, err)
	}
}

// tooManyUploads answers an upload whose turn never came.
func (s *server) tooManyUploads(w http.ResponseWriter, r *http.Request) {
	e := errorPage{Art: "error_500", Code: http.StatusServiceUnavailable, Title: "error.uploads", Text: "error.uploads", URL: "/", Action: "nav.home"}
	if err := s.writeError(w, r, http.StatusServiceUnavailable, e); err != nil {
		s.serverError(w, r, err)
	}
}

func (s *server) notFound(w http.ResponseWriter, r *http.Request) {
	e := errorPage{Art: "error_404", Code: http.StatusNotFound, Title: "notfound.title", Text: "notfound.body", URL: "/", Action: "nav.home"}
	if err := s.writeError(w, r, http.StatusNotFound, e); err != nil {
		s.serverError(w, r, err)
	}
}

// formError re-renders a form with a validation error, or fails.
func (s *server) formError(w http.ResponseWriter, r *http.Request, err error, name string, p *page) {
	var v *store.ValidationError
	if !errors.As(err, &v) {
		s.fail(w, r, err)
		return
	}
	p.Error = reqCtx(r.Context()).printer.T(v.Msg)
	p.Field = v.Field
	s.renderPage(w, r, http.StatusUnprocessableEntity, name, p)
}

// reqContext is what the user middleware puts in the request context.
type reqContext struct {
	identity Identity
	user     store.User
	printer  *i18n.Printer
}

type reqKey struct{}

func reqCtx(ctx context.Context) *reqContext {
	if rc, ok := ctx.Value(reqKey{}).(*reqContext); ok {
		return rc
	}
	return &reqContext{printer: i18n.For(i18n.Default)}
}

// withUser loads (or creates) the signed-in user and picks the locale:
// the user's setting, else the browser's, else the default. It also
// parses POST forms (parseForm), so handlers can read r.PostForm.
func (s *server) withUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := IdentityFrom(r.Context())
		u, err := s.shared.EnsureUser(r.Context(), id.Login, id.Name)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		lang := u.Locale
		if lang == "" {
			lang = i18n.Match(r.Header.Get("Accept-Language"))
		}
		rc := &reqContext{identity: id, user: u, printer: i18n.For(lang)}
		// The store shows titles in the printer's language.
		ctx := i18n.WithLang(context.WithValue(r.Context(), reqKey{}, rc), rc.printer.Lang)
		if r.Method == http.MethodPost {
			release, err := s.takeUpload(w, r)
			if err != nil {
				s.tooManyUploads(w, r.WithContext(ctx))
				return
			}
			defer release()
			if err := parseForm(w, r); err != nil {
				var big *http.MaxBytesError
				if errors.As(err, &big) && r.URL.Path == importPath {
					s.importRefused(w, r.WithContext(ctx), &export.Error{Code: export.CodeTooLarge})
					return
				}
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			if r.MultipartForm != nil {
				defer r.MultipartForm.RemoveAll()
			}
			s.once(w, r.WithContext(ctx), next)
			return
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func userID(r *http.Request) int64 { return reqCtx(r.Context()).user.ID }

func (s *server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// tzCookie holds the device's IANA time zone, written by app.js.
const tzCookie = "tz"

// clientZone returns the time zone the browser reported, or nil.
func clientZone(r *http.Request) *time.Location {
	c, err := r.Cookie(tzCookie)
	if err != nil || c.Value == "" || len(c.Value) > 64 {
		return nil
	}
	name, err := url.QueryUnescape(c.Value)
	if err != nil {
		return nil
	}
	// LoadLocation refuses paths, so a cookie can't name a file.
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil
	}
	return loc
}

// today is the current time where the user is: in the time zone their
// device reported (app.js keeps it current, so it follows them when they
// travel), else in the server's. Form defaults and quick actions such as
// "done this month" use it.
func (s *server) today(r *http.Request) time.Time {
	now := s.now()
	if loc := clientZone(r); loc != nil {
		return now.In(loc)
	}
	return now
}

// messageData is a page that says one thing (a message ID) and links
// back, to Back or home.
type messageData struct {
	Message, Back string
}

// confirmData is a confirmation page: Text, or Message (an ID) and the
// Label of what it acts on; Lines and Notes on what will happen. The form
// posts Hidden to Action; Gone is a page that goes with it. Button and
// Class name the button, which is a red Delete without them.
type confirmData struct {
	Text, Message, Label string
	Lines                []string
	Notes                string
	Action, Back, Gone   string
	Hidden               map[string]string
	Button, Class        string
}

// confirm renders a confirmation page whose button posts to the same URL.
func (s *server) confirm(w http.ResponseWriter, r *http.Request, msg, label, back string) {
	gone := ""
	if r.URL.Path == back+"/delete" {
		gone = back // the page itself goes
	}
	s.render(w, r, http.StatusOK, "confirm", "", "confirm.title", confirmData{
		Message: msg, Label: label, Action: r.URL.Path, Back: back, Gone: gone,
	})
}
