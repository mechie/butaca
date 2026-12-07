package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"html/template"
	"io/fs"
	"math"
	"mime"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/markdown"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/store"
)

// assetVersion changes whenever a static file does, so browsers that
// cached the old one (for a day; see cacheStatic) fetch the new one.
var assetVersion = hashStatic()

func hashStatic() string {
	h := sha256.New()
	fs.WalkDir(staticFS, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := fs.ReadFile(staticFS, p)
			h.Write([]byte(p))
			h.Write(b)
		}
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// Each page template is parsed together with the layout and the shared
// partials into its own set, so every page can define "content".
var pages = mustPages()

// funcStubs lets templates parse; the real, locale-bound functions are
// installed per request in render.
var funcStubs = template.FuncMap{
	"t":         func(string, ...any) string { return "" },
	"tn":        func(string, int, ...any) string { return "" },
	"date":      func(fuzzy.Date) string { return "" },
	"passDates": func(string, fuzzy.Date, fuzzy.Date) string { return "" },
	"num":       func(float64) string { return "" },
	"month":     func(int) string { return "" },
	"typ":       func(string) string { return "" },
	"status":    func(string) string { return "" },
	"format":    func(string) string { return "" },
	"seq":       seq,
	"dict":      dict,
	"inList":    func(v string, list []string) bool { return slices.Contains(list, v) },
	"forTypes":  forTypes,
	"fits":      filterFits,
	"pct":       pct,
	"scale":     scale,
	"fixed":     fixed,
	"pid":       func(int64) string { return "" },
	"icon":      icon,
	"typeIcon":  typeIcon,
	"json":      jsonText,
	"list":      func(v ...string) []string { return v },
	"add":       func(a, b int) int { return a + b },
	"sub":       func(a, b int) int { return a - b },
	"hue":       func(id int64) int64 { return id % 8 },
	"shade":     shade,
	"initial": func(name string) string {
		for _, r := range name {
			return strings.ToUpper(string(r))
		}
		return "?"
	},
	"rateKey":   func(store.RateKey) string { return "" },
	"thumb":     covers.Thumb,
	"coverSize": func(string) *covers.Size { return nil },
	"tint":      func(string) string { return "" },
	"photo":     func(int64) string { return "" },
	"md":        markdown.Render,
	"maxNotes":  func() int { return store.MaxNotes },
}

func mustPages() map[string]*template.Template {
	base := template.Must(template.New("").Funcs(funcStubs).ParseFS(templateFS, "templates/layout.html", "templates/partials.html", "templates/art.html"))
	names, err := fs.Glob(templateFS, "templates/*.html")
	if err != nil {
		panic(err)
	}
	out := map[string]*template.Template{}
	for _, n := range names {
		name := path.Base(n)
		if name == "layout.html" || name == "partials.html" || name == "art.html" {
			continue
		}
		out[strings.TrimSuffix(name, ".html")] = template.Must(template.Must(base.Clone()).ParseFS(templateFS, n))
	}
	return out
}

func funcsFor(p *i18n.Printer, ids *pid.Codec, cs *covers.Store) template.FuncMap {
	return template.FuncMap{
		"pid":       ids.Encode,
		"rateKey":   func(k store.RateKey) string { return rateKey(ids, k) },
		"coverSize": cs.Size,
		"tint":      cs.Tint,
		"t":         p.T,
		"tn":        p.N,
		"date":      p.Date,
		"passDates": p.PassDates,
		"num":       p.Number,
		"month":     p.MonthName,
		"typ":       func(t string) string { return p.T("type." + t) },
		"status":    func(s string) string { return p.T("status." + s) },
		"format": func(f string) string {
			if knownFormat(f) {
				return p.T("format." + f)
			}
			return f
		},
	}
}

// jsonText writes v as JSON, for a data attribute app.js reads.
func jsonText(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

// pct is part/whole as a whole percentage, 0 when whole is 0.
func pct(part, whole int) int {
	if whole == 0 {
		return 0
	}
	return (200*part + whole) / (2 * whole) // rounded half up
}

// scale is n as a share of most, in an SVG bar's 0–100 viewBox units.
// Anything above zero stays visible.
func scale(n, most int) string {
	if n <= 0 || most <= 0 {
		return "0"
	}
	return fixed(max(1, 100*float64(n)/float64(most)))
}

// fixed writes a number for an SVG attribute: a dot, two decimals at
// most, whatever the locale.
func fixed(f float64) string {
	return strconv.FormatFloat(math.Round(f*100)/100, 'f', -1, 64)
}

func seq(from, to int) []int {
	var out []int
	for i := from; i <= to; i++ {
		out = append(out, i)
	}
	return out
}

func dict(kv ...any) (map[string]any, error) {
	if len(kv)%2 != 0 {
		return nil, errors.New("dict: odd number of arguments")
	}
	m := map[string]any{}
	for i := 0; i < len(kv); i += 2 {
		k, ok := kv[i].(string)
		if !ok {
			return nil, errors.New("dict: key is not a string")
		}
		m[k] = kv[i+1]
	}
	return m, nil
}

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
	Data  map[string]any
	Error string // a translated message for the whole form
	Field string // the form field the error is about
	Form  url.Values
}

// render writes a page with the request's locale. Rendering goes to a
// buffer first, so a template error becomes a clean 500.
func (s *server) render(w http.ResponseWriter, r *http.Request, status int, name, nav, title string, data map[string]any) {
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
		w, err := s.store.Waiting(r.Context(), rc.user.ID, fuzzy.DayOf(s.today(r)))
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
	if p.Data == nil {
		p.Data = map[string]any{}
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
	funcs := funcsFor(rc.printer, s.IDs, s.Covers)
	var photos map[int64]string
	// A person's photo file, if they have one: read for the whole page
	// the first time an avatar asks.
	funcs["photo"] = func(id int64) (string, error) {
		if photos == nil {
			var err error
			if photos, err = s.store.PeoplePhotos(r.Context(), rc.user.ID); err != nil {
				return "", err
			}
		}
		return photos[id], nil
	}
	var buf bytes.Buffer
	if err := t.Funcs(funcs).ExecuteTemplate(&buf, "layout", p); err != nil {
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
	URL    string
	Action string
}

// writeError writes an error page, or nothing and why it couldn't.
func (s *server) writeError(w http.ResponseWriter, r *http.Request, status int, e errorPage) error {
	return s.writePage(w, r, status, "error", &page{Title: e.Title, Data: map[string]any{"Error": e}})
}

// serverError logs the cause and shows the 500 page, which offers the
// same page again when asking twice is safe. Rendering a page is what
// may have failed, so when this one fails too, or the response is
// already under way, the answer is plain text.
func (s *server) serverError(w http.ResponseWriter, r *http.Request, err error) {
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

// fail answers a handler's error: 404 for anything missing, 500 otherwise.
func (s *server) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	s.serverError(w, r, err)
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

// redirect sends the browser on after a POST. back, if a local path from
// the form, wins over def.
func redirect(w http.ResponseWriter, r *http.Request, def string) {
	to := def
	if b := r.PostFormValue("back"); localPath(b) {
		to = b
	}
	seeOther(w, r, to)
}

// queryBack is the page a link should go back to: the query's back if it
// is a local path, else def. A page shows it as a link, so a crafted
// back mustn't lead off the site.
func queryBack(r *http.Request, def string) string {
	if b := r.URL.Query().Get("back"); localPath(b) {
		return b
	}
	return def
}

// goHeader marks a form app.js sent itself, and in the answer says which
// page comes next: app.js goes there without leaving the form behind in
// the browser's history.
const goHeader = "Butaca-Go"

// seeOther redirects to a page on this site, or else to the home page.
// Every redirect but OAuth's goes through here, so a target built from a
// request can't leave the site; gosec's G710 flags any that doesn't.
func seeOther(w http.ResponseWriter, r *http.Request, to string) {
	if !localPath(to) {
		to = "/"
	}
	if r.Method == http.MethodPost && r.Header.Get(goHeader) != "" {
		w.Header().Set(goHeader, to)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, to, http.StatusSeeOther) // #nosec G710 -- localPath checked to
}

// localPath says whether a redirect to p stays on this site. Browsers read
// a backslash as a slash and drop tabs and newlines, so "/\evil.example"
// and "/\t/evil.example" leave it like "//evil.example"; url.Parse refuses
// control characters.
func localPath(p string) bool {
	_, err := url.Parse(p)
	return err == nil && strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && !strings.HasPrefix(p, `/\`)
}

// pathID decodes a row's opaque ID (internal/pid) from the path.
func (s *server) pathID(r *http.Request, name string) (int64, bool) {
	return s.IDs.Decode(r.PathValue(name))
}

// pathInt reads a positive integer from the path that isn't one of our
// IDs (a Steam app).
func pathInt(r *http.Request, name string) (int64, bool) {
	n, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	return n, err == nil && n > 0
}

// formInt reads an integer field; empty or invalid is 0.
func formInt(v url.Values, name string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(v.Get(name)))
	return n
}

// formHours reads a pass's hours: empty is 0, anything but a number of
// hours is the field's error.
func formHours(v url.Values, name string) (float64, error) {
	h := strings.TrimSpace(v.Get(name))
	if h == "" {
		return 0, nil
	}
	n, err := i18n.ParseNumber(h)
	if err != nil || !store.ValidHours(n) {
		return 0, &store.ValidationError{Field: name, Msg: "error.hours"}
	}
	return n, nil
}

// formIntIn is formInt for a field with a range: outside it, or not a
// number, is 0 (no filter).
func formIntIn(v url.Values, name string, lo, hi int) int {
	if n := formInt(v, name); n >= lo && n <= hi {
		return n
	}
	return 0
}

// formID decodes a row's opaque ID from a form or query field; missing or
// invalid is 0.
func (s *server) formID(v url.Values, name string) int64 {
	id, _ := s.IDs.Decode(strings.TrimSpace(v.Get(name)))
	return id
}

// formDate reads a fuzzy date from the fields name_y, name_m and name_d.
func formDate(v url.Values, name string) (fuzzy.Date, error) {
	d, err := fuzzy.FromParts(v.Get(name+"_y"), v.Get(name+"_m"), v.Get(name+"_d"))
	if err != nil {
		return "", &store.ValidationError{Field: name, Msg: "error.date"}
	}
	return d, nil
}

// dateForm fills the y/m/d fields of a form from a date.
func dateForm(v url.Values, name string, d fuzzy.Date) {
	if d == "" {
		return
	}
	v.Set(name+"_y", strconv.Itoa(d.Year()))
	if m := d.Month(); m != 0 {
		v.Set(name+"_m", strconv.Itoa(m))
	}
	if day := d.Day(); day != 0 {
		v.Set(name+"_d", strconv.Itoa(day))
	}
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
// parses POST forms (up to 1 MB), so handlers can read r.PostForm.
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
			if err := parseForm(w, r); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			if r.MultipartForm != nil {
				defer r.MultipartForm.RemoveAll()
			}
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// maxUpload bounds a form that carries an image (a cover, a photo): the
// largest image Butaca takes (covers' limit) and the form around it.
const maxUpload = 21 << 20

// parseForm reads a POST form into r.PostForm: up to 1 MB, or maxUpload
// for one sent as multipart, whose files go to r.MultipartForm (on disk
// past a few MB).
func parseForm(w http.ResponseWriter, r *http.Request) error {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt == "multipart/form-data" {
		r.Body = http.MaxBytesReader(w, r.Body, maxUpload)
		return r.ParseMultipartForm(4 << 20) // #nosec G120 -- the body is capped at maxUpload just above
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	return r.ParseForm()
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

// shade picks one of a ticket's five shades for a title, the same one
// each time, so titles without covers side by side look apart.
func shade(title string) uint32 {
	h := fnv.New32a()
	h.Write([]byte(title))
	return h.Sum32() % 5
}

// confirm renders a confirmation page whose button posts to the same URL.
func (s *server) confirm(w http.ResponseWriter, r *http.Request, msg, label, back string) {
	gone := ""
	if r.URL.Path == back+"/delete" {
		gone = back // the page itself goes
	}
	s.render(w, r, http.StatusOK, "confirm", "", "confirm.title", map[string]any{
		"Message": msg, "Label": label, "Action": r.URL.Path, "Back": back, "Gone": gone,
	})
}
