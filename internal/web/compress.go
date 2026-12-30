package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// minCompress is the smallest body worth compressing: below about one
// packet, gzip saves no round trip and costs its header.
const minCompress = 1400

// compressible reports whether a response of this Content-Type is text
// that gzip shrinks; images, fonts, zips and JPEG share images already
// are compressed.
func compressible(ctype string) bool {
	mt, _, err := mime.ParseMediaType(ctype)
	if err != nil {
		return false
	}
	switch {
	case mt == "text/event-stream":
		return false
	case strings.HasPrefix(mt, "text/"), strings.HasSuffix(mt, "+json"), strings.HasSuffix(mt, "+xml"):
		return true
	}
	switch mt {
	case "application/json", "application/javascript", "application/xml":
		return true
	}
	return false
}

// acceptsGzip reports whether an Accept-Encoding value takes gzip: named
// (or as x-gzip) with a weight above zero, or through "*" when gzip
// isn't named.
func acceptsGzip(header string) bool {
	star, named := false, false
	for part := range strings.SplitSeq(header, ",") {
		coding, params, _ := strings.Cut(part, ";")
		coding = strings.ToLower(strings.TrimSpace(coding))
		ok := weight(params) > 0
		switch coding {
		case "gzip", "x-gzip":
			if !ok {
				return false
			}
			named = true
		case "*":
			star = ok
		}
	}
	return named || star
}

// weight reads q from an Accept-Encoding coding's parameters (1 when
// absent, 0 when unreadable).
func weight(params string) float64 {
	for p := range strings.SplitSeq(params, ";") {
		k, v, _ := strings.Cut(p, "=")
		if strings.ToLower(strings.TrimSpace(k)) != "q" {
			continue
		}
		q, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return 0
		}
		return q
	}
	return 1
}

// sameOriginRequest reports whether the browser says the request comes
// from one of the app's own pages, or from the user (typed, a bookmark,
// the installed app): Sec-Fetch-Site same-origin or none.
//
// Only these get compressed pages. BREACH reads a secret out of a
// compressed page by having the victim's browser load it many times with
// guesses reflected beside the secret, and watching the sizes on the
// wire. Butaca has no CSRF tokens or cookies in pages (cross-origin
// protection reads Sec-Fetch-Site), but a page can show a token just
// made, signed picture URLs, or private notes next to a search the URL
// fills in; and Serve signs in any request from the user's device, so
// another site's <img> or link would load the page as them. Requests
// another site starts say cross-site, so they're never compressed.
func sameOriginRequest(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return true
	}
	return false
}

// compress gzips text responses (pages, the JSON export) of minCompress
// bytes or more, when the client takes gzip and
// the request comes from the app itself (sameOriginRequest). It leaves
// alone responses that set their own Content-Encoding or call
// leaveEncoding (static files are compressed once, by staticFiles),
// partial content and Range requests,
// and bodiless statuses. A strong ETag on a compressed response turns
// weak, since the bytes differ from the uncompressed ones.
func compress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cw := &compressWriter{ResponseWriter: w,
			on: acceptsGzip(r.Header.Get("Accept-Encoding")) && sameOriginRequest(r) && r.Header.Get("Range") == ""}
		defer cw.finish()
		next.ServeHTTP(cw, r)
	})
}

var gzipWriters = sync.Pool{New: func() any { return gzip.NewWriter(nil) }}

// compressWriter holds a compressible body back until it reaches
// minCompress, then sends it gzipped; a shorter one goes out as it is
// when the handler returns.
type compressWriter struct {
	http.ResponseWriter
	on      bool // the request may get a compressed response
	own     bool // the handler picks the encoding itself (leaveEncoding)
	status  int  // the handler's status, held until the body decides
	decided bool // the header has gone out, plain or compressed
	held    bool // compressible: the body is buffered in buf
	buf     []byte
	gz      *gzip.Writer
}

func (c *compressWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// leaveEncoding tells compress, if it's behind w, that the handler
// encodes its body and says how it varies itself.
func leaveEncoding(w http.ResponseWriter) {
	for w != nil {
		if c, ok := w.(*compressWriter); ok {
			c.own = true
			return
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return
		}
		w = u.Unwrap()
	}
}

func (c *compressWriter) WriteHeader(code int) {
	if c.decided || c.status != 0 {
		return
	}
	if code < 200 { // 1xx: informational, more headers to come
		c.ResponseWriter.WriteHeader(code)
		return
	}
	c.status = code
}

// eligible decides, once the headers are final, whether the body may be
// compressed; first is the body's first bytes, to sniff a missing
// Content-Type as net/http would.
func (c *compressWriter) eligible(first []byte) bool {
	if c.own {
		return false
	}
	h := c.Header()
	if h.Get("Content-Type") == "" && len(first) > 0 && h.Get("Content-Encoding") == "" {
		h.Set("Content-Type", http.DetectContentType(first))
	}
	switch c.status {
	case http.StatusNoContent, http.StatusNotModified, http.StatusPartialContent:
		return false
	}
	if h.Get("Content-Encoding") != "" || h.Get("Content-Range") != "" || !compressible(h.Get("Content-Type")) {
		return false
	}
	h.Add("Vary", "Accept-Encoding")
	return c.on
}

func (c *compressWriter) Write(b []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	if !c.decided && !c.held {
		if !c.eligible(b) {
			c.sendHeader()
		} else {
			c.held = true
		}
	}
	if c.held {
		if len(c.buf)+len(b) < minCompress {
			c.buf = append(c.buf, b...)
			return len(b), nil
		}
		// Only what's held is copied: a large write (an export, built
		// whole) goes to the gzip writer as it is.
		if err := c.startGzip(); err != nil {
			return 0, err
		}
	}
	if c.gz != nil {
		return c.gz.Write(b)
	}
	return c.ResponseWriter.Write(b)
}

func (c *compressWriter) sendHeader() {
	c.decided = true
	c.ResponseWriter.WriteHeader(c.status)
}

// startGzip sends the header for a compressed body and what's held.
func (c *compressWriter) startGzip() error {
	h := c.Header()
	h.Del("Content-Length")
	h.Set("Content-Encoding", "gzip")
	if etag := h.Get("ETag"); etag != "" && !strings.HasPrefix(etag, "W/") {
		h.Set("ETag", "W/"+etag)
	}
	c.sendHeader()
	c.gz = gzipWriters.Get().(*gzip.Writer)
	c.gz.Reset(c.ResponseWriter)
	buf := c.buf
	c.buf, c.held = nil, false
	_, err := c.gz.Write(buf)
	return err
}

// Flush sends what's written so far: a held body starts compressing, so
// a streamed one isn't stuck until minCompress.
func (c *compressWriter) Flush() {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	if !c.decided && !c.held && c.eligible(nil) {
		c.held = true
	}
	if c.held {
		// A failed write means the client is gone: nothing to flush, and
		// the gzip writer keeps the error for the handler's next write.
		if err := c.startGzip(); err != nil {
			return
		}
	} else if !c.decided {
		c.sendHeader()
	}
	if c.gz != nil {
		c.gz.Flush()
	}
	http.NewResponseController(c.ResponseWriter).Flush()
}

// finish sends a held body that stayed short, plain, or ends the gzip
// stream.
func (c *compressWriter) finish() {
	switch {
	case c.gz != nil:
		c.gz.Close()
		c.gz.Reset(nil)
		gzipWriters.Put(c.gz)
		c.gz = nil
	case c.held:
		c.sendHeader()
		c.ResponseWriter.Write(c.buf)
	case !c.decided && c.status != 0:
		c.sendHeader()
	}
}

// staticFile is one file under /static/, with its gzipped copy made the
// first time someone asks for it.
type staticFile struct {
	name  string
	plain []byte
	ctype string
	etag  string // of the plain bytes, quoted

	once sync.Once
	gz   []byte // nil when gzip wouldn't shrink it
}

func (f *staticFile) gzipped() []byte {
	f.once.Do(func() {
		if len(f.plain) < minCompress || !compressible(f.ctype) {
			return
		}
		var b bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
		zw.Write(f.plain)
		zw.Close()
		if b.Len() < len(f.plain) {
			f.gz = b.Bytes()
		}
	})
	return f.gz
}

// staticFiles serves the embedded static files, gzipped for clients that
// take it, each compressed once and kept. Each encoding has its own
// strong ETag (the plain one's hash, then "-gzip"), so a stale copy is
// a 304 rather than the whole file; http.ServeContent answers Range and
// conditional requests over the bytes sent. A file gzip doesn't shrink
// always goes plain, and so does a Range request. Directories aren't
// listed.
func staticFiles(fsys fs.FS) http.Handler {
	files := map[string]*staticFile{}
	fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		ctype := mime.TypeByExtension(path.Ext(p))
		if ctype == "" {
			ctype = http.DetectContentType(b)
		}
		files[p] = &staticFile{name: path.Base(p), plain: b, ctype: ctype, etag: hex.EncodeToString(sum[:8])}
		return nil
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f := files[strings.TrimPrefix(r.URL.Path, "/")]
		if f == nil {
			w.Header().Set("Cache-Control", "no-store") // an update may bring it
			http.NotFound(w, r)
			return
		}
		leaveEncoding(w)
		h := w.Header()
		h.Set("Content-Type", f.ctype)
		body, etag := f.plain, f.etag
		if gz := f.gzipped(); gz != nil {
			h.Add("Vary", "Accept-Encoding")
			// A range is of the plain file, as compress does: a slice of a
			// gzip stream doesn't decode, and several ranges would label
			// a plain multipart body gzip. Browsers don't ask for ranges
			// of these files.
			if r.Header.Get("Range") == "" && acceptsGzip(r.Header.Get("Accept-Encoding")) {
				body, etag = gz, etag+"-gzip"
				h.Set("Content-Encoding", "gzip")
			}
		}
		h.Set("ETag", `"`+etag+`"`)
		http.ServeContent(w, r, f.name, time.Time{}, bytes.NewReader(body))
	})
}
