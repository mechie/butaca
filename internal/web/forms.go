package web

import (
	"context"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/mechie/butaca/internal/export"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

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
// Every redirect but OAuth's and the stores' sign-ins' goes through here,
// so a target built from a request can't leave the site; gosec's G710
// flags any that doesn't.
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
// and "/\t/evil.example" leave it like "//evil.example". http.Redirect
// cleans dot segments across the fragment too, so either can come from
// anywhere in p: "/a/../\evil.example", "/#\t/../\t/evil.example".
func localPath(p string) bool {
	_, err := url.Parse(p)
	return err == nil && strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") &&
		!strings.ContainsFunc(p, func(r rune) bool { return r == '\\' || unicode.IsControl(r) })
}

// pathID decodes a row's opaque ID (internal/pid) from the path.
func (s *server) pathID(r *http.Request, name string) (int64, bool) {
	return s.IDs.Decode(r.PathValue(name))
}

// act runs do, as the signed-in user, on the row the path's id names. A
// malformed ID is a 404 and do's error is answered as fail does; either
// way it returns false. On true the caller says where to go next.
func (s *server) act(w http.ResponseWriter, r *http.Request, do func(ctx context.Context, u, id int64) error) (int64, bool) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return 0, false
	}
	if err := do(r.Context(), userID(r), id); err != nil {
		s.fail(w, r, err)
		return 0, false
	}
	return id, true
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

// noScore is what forms send as the score of something the user won't
// score.
const noScore = "none"

// formRating reads a score field: a score, noScore, or nothing yet
// (empty or 0).
func formRating(v url.Values, name string) store.Rating {
	if v.Get(name) == noScore {
		return store.Rating{Declined: true}
	}
	return store.Rating{Score: formInt(v, name)}
}

// setRating fills a score field as formRating reads it.
func setRating(v url.Values, name string, r store.Rating) {
	switch {
	case r.Declined:
		v.Set(name, noScore)
	case r.Score != 0:
		v.Set(name, strconv.Itoa(r.Score))
	}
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

// maxUpload bounds a form that carries an image (a cover, a photo): the
// largest image Butaca takes (covers' limit) and the form around it.
const maxUpload = 21 << 20

// maxExportUpload bounds the import form: the largest export and the form
// around it.
const maxExportUpload = export.MaxSize + 1<<20

// uploadTime is how long an upload may take to send, and as long again
// to answer: the server's own timeouts (cmd/butaca, serve) fit forms, not
// a large file sent from a phone on a slow connection.
const uploadTime = 10 * time.Minute

// maxForm bounds a form without files.
const maxForm = 1 << 20

func isUpload(r *http.Request) bool {
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return mt == "multipart/form-data"
}

// takeUpload waits until r's files fit beside the other uploads, before
// any of them is read, and gives r uploadTime from then to send them. Uploads share
// maxUpload between them until release, as downloaded covers do (decision
// "Covers: small files, decoded within a budget"): an image is held in
// memory while it waits to be decoded. An export may be
// larger, but then it's the only upload; one of unknown size counts as
// that. A form no larger than one without files doesn't wait.
func (s *server) takeUpload(w http.ResponseWriter, r *http.Request) (release func(), err error) {
	if !isUpload(r) {
		return func() {}, nil
	}
	uploadDeadlines(w) // a small zip can unpack to a long import
	n := r.ContentLength
	if n < 0 {
		n = maxUpload
	}
	if n <= maxForm {
		return func() {}, nil
	}
	n = min(n, maxUpload)
	ctx, cancel := context.WithTimeout(r.Context(), uploadTime)
	defer cancel()
	if err := s.uploads.Acquire(ctx, n); err != nil {
		return nil, err
	}
	uploadDeadlines(w)
	return func() { s.uploads.Release(n) }, nil
}

// uploadDeadlines gives a request uploadTime from now to be read, and as
// long again to be answered.
func uploadDeadlines(w http.ResponseWriter) {
	rc := http.NewResponseController(w)
	now := time.Now()
	// Not supported by a test's recorder: the server's own timeouts stay.
	_ = rc.SetReadDeadline(now.Add(uploadTime))
	_ = rc.SetWriteDeadline(now.Add(2 * uploadTime))
}

// parseForm reads a POST form into r.PostForm: up to maxForm, or maxUpload
// for one sent as multipart (maxExportUpload on the import page), whose files
// go to r.MultipartForm (on disk past a few MB).
func parseForm(w http.ResponseWriter, r *http.Request) error {
	if isUpload(r) {
		limit := int64(maxUpload)
		if r.URL.Path == importPath {
			limit = maxExportUpload
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		return r.ParseMultipartForm(4 << 20) // #nosec G120 -- the body is capped just above
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	return r.ParseForm()
}
