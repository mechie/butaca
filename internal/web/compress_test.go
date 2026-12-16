package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"io"
	"net/http"
	"net/http/httptest"
	goruntime "runtime"
	"strings"
	"testing"
	"testing/fstest"
)

func gunzip(t *testing.T, b []byte) string {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("not gzip: %v", err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestAcceptsGzip(t *testing.T) {
	t.Parallel()
	for header, want := range map[string]bool{
		"":                        false,
		"gzip":                    true,
		"GZip":                    true,
		"x-gzip":                  true,
		"gzip, deflate, br, zstd": true,
		"br, gzip;q=0.5":          true,
		"deflate, br":             false,
		"gzip;q=0":                false,
		"gzip; q=0.0":             false,
		"gzip;Q=0":                false,
		"gzip;q=nope":             false,
		"gzip;level=1":            true,
		"gzip;level=1;q=0":        false,
		"*":                       true,
		"*;q=0":                   false,
		"*, gzip;q=0":             false,
		"gzip;q=0, *":             false,
		"identity":                false,
		"br;q=0, *;q=0.1":         true,
	} {
		if got := acceptsGzip(header); got != want {
			t.Errorf("acceptsGzip(%q) = %v, want %v", header, got, want)
		}
	}
}

func TestCompressible(t *testing.T) {
	t.Parallel()
	for ctype, want := range map[string]bool{
		"text/html; charset=utf-8":  true,
		"text/plain":                true,
		"text/css; charset=utf-8":   true,
		"text/javascript":           true,
		"application/json":          true,
		"application/javascript":    true,
		"application/xml":           true,
		"application/manifest+json": true,
		"image/svg+xml":             true,
		"text/event-stream":         false,
		"image/jpeg":                false,
		"image/png":                 false,
		"font/woff2":                false,
		"application/zip":           false,
		"application/octet-stream":  false,
		"":                          false,
		"text/html; charset":        false,
	} {
		if got := compressible(ctype); got != want {
			t.Errorf("compressible(%q) = %v, want %v", ctype, got, want)
		}
	}
}

// serveCompress runs h behind compress for a GET with these headers.
func serveCompress(h http.HandlerFunc, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	compress(h).ServeHTTP(w, r)
	return w
}

var fromApp = []string{"Accept-Encoding", "gzip", "Sec-Fetch-Site", "same-origin"}

func TestCompressPages(t *testing.T) {
	t.Parallel()
	page := strings.Repeat("<p>Watched with Alex</p>\n", 200)
	html := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Length", "5000")
		w.Header().Set("ETag", `"v1"`)
		w.WriteHeader(http.StatusTeapot)
		// In pieces, so the first is under minCompress.
		io.WriteString(w, page[:100])
		io.WriteString(w, page[100:])
	}

	w := serveCompress(html, fromApp...)
	h := w.Header()
	if w.Code != http.StatusTeapot || h.Get("Content-Encoding") != "gzip" || h.Get("Vary") != "Accept-Encoding" ||
		h.Get("Content-Length") != "" || h.Get("ETag") != `W/"v1"` {
		t.Fatalf("compressed: %d %v", w.Code, h)
	}
	if got := gunzip(t, w.Body.Bytes()); got != page {
		t.Errorf("body changed: %.60q…", got)
	}
	if w.Body.Len() >= len(page)/4 {
		t.Errorf("compressed to %d of %d bytes", w.Body.Len(), len(page))
	}

	for name, hdr := range map[string][]string{
		"no gzip":           {"Sec-Fetch-Site", "same-origin"},
		"gzip refused":      {"Accept-Encoding", "gzip;q=0", "Sec-Fetch-Site", "same-origin"},
		"another site":      {"Accept-Encoding", "gzip", "Sec-Fetch-Site", "cross-site"},
		"same site":         {"Accept-Encoding", "gzip", "Sec-Fetch-Site", "same-site"},
		"no Sec-Fetch-Site": {"Accept-Encoding", "gzip"},
		"a range":           append([]string{"Range", "bytes=0-10"}, fromApp...),
	} {
		w := serveCompress(html, hdr...)
		h := w.Header()
		if w.Code != http.StatusTeapot || h.Get("Content-Encoding") != "" || w.Body.String() != page ||
			h.Get("Content-Length") != "5000" || h.Get("ETag") != `"v1"` {
			t.Errorf("%s: %d %v, body %.30q", name, w.Code, h, w.Body.String())
		}
		if want := "Accept-Encoding"; h.Get("Vary") != want {
			t.Errorf("%s: Vary %q, want %q", name, h.Get("Vary"), want)
		}
	}

	// The user typing the address, a bookmark or the installed app: none.
	if w := serveCompress(html, "Accept-Encoding", "gzip", "Sec-Fetch-Site", "none"); w.Header().Get("Content-Encoding") != "gzip" {
		t.Errorf("Sec-Fetch-Site none: %v", w.Header())
	}
}

func TestCompressLeavesAlone(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("x", 4*minCompress)
	cases := map[string]http.HandlerFunc{
		"short": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			io.WriteString(w, big[:minCompress-1])
		},
		"a JPEG": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/jpeg")
			io.WriteString(w, big)
		},
		"a zip": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/zip")
			io.WriteString(w, big)
		},
		"already encoded": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/css")
			w.Header().Set("Content-Encoding", "gzip")
			io.WriteString(w, big)
		},
		"partial": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusPartialContent)
			io.WriteString(w, big)
		},
		"a range": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Range", "bytes 0-9/100")
			io.WriteString(w, big)
		},
	}
	for name, h := range cases {
		w := serveCompress(h, fromApp...)
		if enc := w.Header().Get("Content-Encoding"); enc != "" && name != "already encoded" || w.Body.String() != big[:w.Body.Len()] || w.Body.Len() < minCompress-1 {
			t.Errorf("%s: %d %v, %d bytes", name, w.Code, w.Header(), w.Body.Len())
		}
		vary := w.Header().Get("Vary")
		if wantVary := name == "short"; (vary != "") != wantVary {
			t.Errorf("%s: Vary %q", name, vary)
		}
	}
}

func TestCompressStatuses(t *testing.T) {
	t.Parallel()
	for _, code := range []int{http.StatusNoContent, http.StatusNotModified, http.StatusSeeOther, http.StatusCreated} {
		w := serveCompress(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(code)
			w.WriteHeader(http.StatusInternalServerError) // ignored, as net/http does
		}, fromApp...)
		if w.Code != code || w.Header().Get("Content-Encoding") != "" || w.Body.Len() != 0 {
			t.Errorf("%d: got %d %v %q", code, w.Code, w.Header(), w.Body.String())
		}
	}
	// Nothing written: net/http's own 200.
	if w := serveCompress(func(http.ResponseWriter, *http.Request) {}, fromApp...); w.Code != http.StatusOK || w.Body.Len() != 0 || w.Header().Get("Content-Encoding") != "" {
		t.Errorf("empty: %d %v", w.Code, w.Header())
	}
}

func TestCompressSniffs(t *testing.T) {
	t.Parallel()
	page := "<!doctype html>" + strings.Repeat("<p>hi</p>", minCompress)
	w := serveCompress(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, page) }, fromApp...)
	if w.Header().Get("Content-Type") != "text/html; charset=utf-8" || w.Header().Get("Content-Encoding") != "gzip" || gunzip(t, w.Body.Bytes()) != page {
		t.Errorf("sniffed: %v", w.Header())
	}
}

// flushRecorder records how much had reached the client at each Flush.
type flushRecorder struct {
	*httptest.ResponseRecorder
	at []int
}

func (f *flushRecorder) Flush() {
	f.at = append(f.at, f.Body.Len())
	f.ResponseRecorder.Flush()
}

func TestCompressFlush(t *testing.T) {
	t.Parallel()
	stream := func(ctype string) (*flushRecorder, string) {
		w := &flushRecorder{ResponseRecorder: httptest.NewRecorder()}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		for i := 0; i < len(fromApp); i += 2 {
			r.Header.Set(fromApp[i], fromApp[i+1])
		}
		compress(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", ctype)
			http.NewResponseController(w).Flush() // headers only
			io.WriteString(w, "first ")
			http.NewResponseController(w).Flush()
			io.WriteString(w, "second")
		})).ServeHTTP(w, r)
		return w, w.Body.String()
	}

	w, body := stream("text/plain")
	if w.Header().Get("Content-Encoding") != "gzip" || w.Code != http.StatusOK || len(w.at) != 2 || w.at[1] <= w.at[0] {
		t.Fatalf("text: %v, flushed at %v", w.Header(), w.at)
	}
	if got := gunzip(t, []byte(body)); got != "first second" {
		t.Errorf("text: %q", got)
	}
	// What a flush sent decodes on its own: the stream isn't held back.
	zr, _ := gzip.NewReader(bytes.NewReader([]byte(body[:w.at[1]])))
	part := make([]byte, 6)
	if _, err := io.ReadFull(zr, part); err != nil || string(part) != "first " {
		t.Errorf("first flush: %q, %v", part, err)
	}

	w, body = stream("image/png")
	if w.Header().Get("Content-Encoding") != "" || body != "first second" || len(w.at) != 2 || w.at[1] != len("first ") {
		t.Errorf("image: %v %q, flushed at %v", w.Header(), body, w.at)
	}
}

// brokenConn is a client gone mid-response: every write fails.
type brokenConn struct {
	*flushRecorder
}

func (b brokenConn) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestCompressFlushBroken(t *testing.T) {
	t.Parallel()
	w := brokenConn{&flushRecorder{ResponseRecorder: httptest.NewRecorder()}}
	cw := &compressWriter{ResponseWriter: w, on: true}
	cw.Header().Set("Content-Type", "text/plain")
	io.WriteString(cw, "short")
	cw.Flush()
	if len(w.at) != 0 {
		t.Errorf("flushed a failed write at %v", w.at)
	}
	if n, err := io.WriteString(cw, "more"); err == nil || n != 0 {
		t.Errorf("write after a failed flush: %d, %v", n, err)
	}
	cw.finish()
}

// A body written in one large piece, as export writes, isn't copied
// into the held buffer: only what's held before it is. Not parallel, so
// the bytes allocated are this test's alone.
func TestCompressLargeWrite(t *testing.T) {
	big := bytes.Repeat([]byte(`{"title": "Alex's pick"},`+"\n"), 300000) // 8 MB
	for name, first := range map[string]string{"alone": "", "after a held piece": "[\n"} {
		rec := httptest.NewRecorder()
		cw := &compressWriter{ResponseWriter: rec, on: true}
		cw.Header().Set("Content-Type", "application/json")
		io.WriteString(cw, first)
		var before, after goruntime.MemStats
		goruntime.ReadMemStats(&before)
		n, err := cw.Write(big)
		goruntime.ReadMemStats(&after)
		if n != len(big) || err != nil {
			t.Fatalf("%s: wrote %d, %v", name, n, err)
		}
		// A gzip writer, when the pool has none, is about 1 MB.
		if got := after.TotalAlloc - before.TotalAlloc; got >= uint64(len(big)/2) {
			t.Errorf("%s: allocated %d bytes for a %d-byte write", name, got, len(big))
		}
		cw.finish()
		if rec.Header().Get("Content-Encoding") != "gzip" || gunzip(t, rec.Body.Bytes()) != first+string(big) {
			t.Errorf("%s: %v", name, rec.Header())
		}
	}
}

func TestCompressUnwraps(t *testing.T) {
	t.Parallel()
	w := httptest.NewRecorder()
	if got := (&compressWriter{ResponseWriter: w}).Unwrap(); got != w {
		t.Errorf("Unwrap: %v", got)
	}
}

func TestStaticFiles(t *testing.T) {
	t.Parallel()
	css := strings.Repeat(".row { color: red; }\n", 200)
	png := strings.Repeat("\x89PNG", 1000)
	h := staticFiles(fstest.MapFS{
		"app.css":       {Data: []byte(css)},
		"small.svg":     {Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)},
		"icon.png":      {Data: []byte(png)},
		"fonts/a.woff2": {Data: []byte(strings.Repeat("w", 3000))},
		"notes":         {Data: []byte(strings.Repeat("plain words ", 300))},
	})
	get := func(path string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	gz := get("/app.css", "Accept-Encoding", "gzip, br")
	plain := get("/app.css")
	if gz.Code != http.StatusOK || gz.Header().Get("Content-Encoding") != "gzip" || gz.Header().Get("Content-Type") != "text/css; charset=utf-8" ||
		gz.Header().Get("Vary") != "Accept-Encoding" || gunzip(t, gz.Body.Bytes()) != css || gz.Body.Len() >= len(css)/4 {
		t.Errorf("gzipped: %d %v", gz.Code, gz.Header())
	}
	if plain.Code != http.StatusOK || plain.Header().Get("Content-Encoding") != "" || plain.Body.String() != css ||
		plain.Header().Get("Vary") != "Accept-Encoding" || plain.Header().Get("Content-Type") != "text/css; charset=utf-8" {
		t.Errorf("plain: %d %v", plain.Code, plain.Header())
	}
	etag, gzETag := plain.Header().Get("ETag"), gz.Header().Get("ETag")
	if !strings.HasPrefix(etag, `"`) || gzETag != strings.TrimSuffix(etag, `"`)+`-gzip"` || len(etag) != 18 {
		t.Errorf("ETags %s and %s", etag, gzETag)
	}
	// The same file asked for twice is compressed once and gives the same bytes.
	if again := get("/app.css", "Accept-Encoding", "gzip"); !bytes.Equal(again.Body.Bytes(), gz.Body.Bytes()) {
		t.Error("second gzip differs")
	}

	// A copy the browser holds: 304 for its own encoding only.
	if w := get("/app.css", "Accept-Encoding", "gzip", "If-None-Match", gzETag); w.Code != http.StatusNotModified {
		t.Errorf("gzip revalidated: %d", w.Code)
	}
	if w := get("/app.css", "If-None-Match", etag); w.Code != http.StatusNotModified {
		t.Errorf("plain revalidated: %d", w.Code)
	}
	if w := get("/app.css", "Accept-Encoding", "gzip", "If-None-Match", etag); w.Code != http.StatusOK {
		t.Errorf("plain ETag for the gzipped copy: %d", w.Code)
	}
	if w := get("/app.css", "Range", "bytes=0-4"); w.Code != http.StatusPartialContent || w.Body.String() != css[:5] {
		t.Errorf("range: %d %q", w.Code, w.Body.String())
	}
	// Ranges are of the plain file, gzip taken or not.
	if w := get("/app.css", "Range", "bytes=0-4", "Accept-Encoding", "gzip"); w.Code != http.StatusPartialContent ||
		w.Body.String() != css[:5] || w.Header().Get("Content-Encoding") != "" || w.Header().Get("ETag") != etag {
		t.Errorf("range with gzip: %d %v %q", w.Code, w.Header(), w.Body.String())
	}
	if w := get("/app.css", "Range", "bytes=0-4,10-14", "Accept-Encoding", "gzip"); w.Code != http.StatusPartialContent ||
		w.Header().Get("Content-Encoding") != "" || !strings.HasPrefix(w.Header().Get("Content-Type"), "multipart/byteranges") ||
		!strings.Contains(w.Body.String(), css[:5]) || !strings.Contains(w.Body.String(), css[10:15]) {
		t.Errorf("ranges with gzip: %d %v", w.Code, w.Header())
	}
	// A range resumed from the gzipped copy: its ETag doesn't match the
	// plain file's, so the whole plain file comes back.
	if w := get("/app.css", "Range", "bytes=0-4", "If-Range", gzETag, "Accept-Encoding", "gzip"); w.Code != http.StatusOK ||
		w.Body.String() != css || w.Header().Get("Content-Encoding") != "" {
		t.Errorf("If-Range of the gzip copy: %d %v", w.Code, w.Header())
	}

	for path, ctype := range map[string]string{"/small.svg": "image/svg+xml", "/icon.png": "image/png", "/fonts/a.woff2": "font/woff2", "/notes": "text/plain; charset=utf-8"} {
		w := get(path, "Accept-Encoding", "gzip")
		wantGzip := path == "/notes"
		if w.Code != http.StatusOK || (w.Header().Get("Content-Encoding") == "gzip") != wantGzip ||
			(w.Header().Get("Vary") != "") != wantGzip || w.Header().Get("Content-Type") != ctype {
			t.Errorf("%s: %d %v", path, w.Code, w.Header())
		}
	}
	for _, path := range []string{"/missing.css", "/fonts", "/fonts/", "/"} {
		if w := get(path); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
}

// The app's own pages and files, as a browser on the app asks for them.
func TestAppCompresses(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	get := func(path string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "https://butaca.example.ts.net"+path, nil)
		r.Header.Set(loginHeader, c.login)
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		c.h.ServeHTTP(w, r)
		return w
	}
	for _, path := range []string{"/", "/settings", "/static/app.css", "/static/app.js"} {
		gz, plain := get(path, fromApp...), get(path, "Sec-Fetch-Site", "same-origin")
		if gz.Code != http.StatusOK || gz.Header().Get("Content-Encoding") != "gzip" {
			t.Errorf("%s: %d %v", path, gz.Code, gz.Header())
			continue
		}
		if got := gunzip(t, gz.Body.Bytes()); got != plain.Body.String() {
			t.Errorf("%s: decompressed body differs", path)
		}
		if gz.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s: no security headers", path)
		}
	}
	if w := get("/", "Accept-Encoding", "gzip", "Sec-Fetch-Site", "cross-site"); w.Header().Get("Content-Encoding") != "" {
		t.Errorf("page for another site compressed: %v", w.Header())
	}
	if w := get("/static/app.css", "Accept-Encoding", "gzip", "Sec-Fetch-Site", "cross-site"); w.Header().Get("Content-Encoding") != "gzip" {
		t.Errorf("static file not compressed: %v", w.Header())
	}
}

// Edges of compressWriter that the cases above pass over.
func TestCompressEdges(t *testing.T) {
	t.Parallel()
	exactly := strings.Repeat("y", minCompress)

	// minCompress bytes is enough; an explicit 200 still waits for the body.
	var n int
	w := serveCompress(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		n, _ = io.WriteString(w, exactly)
	}, fromApp...)
	// Result has the headers as sent, not as changed after.
	if sent := w.Result().Header; sent.Get("Content-Encoding") != "gzip" || gunzip(t, w.Body.Bytes()) != exactly || n != minCompress {
		t.Errorf("exactly minCompress: %v, wrote %d", sent, n)
	}
	if vary := w.Header().Values("Vary"); len(vary) != 1 {
		t.Errorf("Vary %q", vary)
	}
	if _, ok := w.Header()["Etag"]; ok {
		t.Errorf("an ETag appeared: %q", w.Header().Get("ETag"))
	}

	// Held writes add Vary once, and a weak ETag stays as it is.
	w = serveCompress(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("ETag", `W/"v2"`)
		for range 4 {
			io.WriteString(w, exactly[:minCompress/4])
		}
		io.WriteString(w, exactly)
	}, fromApp...)
	if vary := w.Header().Values("Vary"); len(vary) != 1 || w.Header().Get("ETag") != `W/"v2"` {
		t.Errorf("in pieces: %v", w.Header())
	}

	// Headers flushed before any body and with no type: nothing to sniff,
	// so not compressed.
	// A type set once the header has gone out changes nothing, even at a
	// later flush.
	w = serveCompress(func(w http.ResponseWriter, r *http.Request) {
		http.NewResponseController(w).Flush()
		io.WriteString(w, exactly)
		w.Header().Set("Content-Type", "text/plain")
		http.NewResponseController(w).Flush()
		io.WriteString(w, exactly)
	}, fromApp...)
	if sent := w.Result().Header; sent.Get("Content-Encoding") != "" || w.Body.String() != exactly+exactly {
		t.Errorf("flushed untyped: %v, body %d bytes", sent, w.Body.Len())
	}
}

func TestStaticGzipFloor(t *testing.T) {
	t.Parallel()
	h := staticFiles(fstest.MapFS{
		"at.css":    {Data: []byte(strings.Repeat("a", minCompress))},
		"under.css": {Data: []byte(strings.Repeat("a", minCompress-1))},
	})
	for path, want := range map[string]string{"/at.css": "gzip", "/under.css": ""} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if got := w.Header().Get("Content-Encoding"); got != want {
			t.Errorf("%s: Content-Encoding %q, want %q", path, got, want)
		}
	}
}

// noise is n bytes gzip can't shrink.
func noise(n int) []byte {
	var b []byte
	sum := sha256.Sum256(nil)
	for len(b) < n {
		sum = sha256.Sum256(sum[:])
		b = append(b, sum[:]...)
	}
	return b[:n]
}

// Behind compress, a static file is left as staticFiles sends it: one
// Vary, and a text file gzip doesn't shrink goes plain with its strong
// ETag.
func TestStaticBehindCompress(t *testing.T) {
	t.Parallel()
	css := strings.Repeat(".row { color: red; }\n", 200)
	h := compress(staticFiles(fstest.MapFS{"app.css": {Data: []byte(css)}, "noise.txt": {Data: noise(4 * minCompress)}}))
	get := func(path string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, hdr := range [][]string{fromApp, {"Sec-Fetch-Site", "same-origin"}} {
		w := get("/app.css", hdr...)
		if vary := w.Result().Header.Values("Vary"); len(vary) != 1 || vary[0] != "Accept-Encoding" {
			t.Errorf("app.css %v: Vary %q", hdr, vary)
		}
	}
	w := get("/noise.txt", fromApp...)
	if sent := w.Result().Header; sent.Get("Content-Encoding") != "" || !strings.HasPrefix(sent.Get("ETag"), `"`) ||
		sent.Get("Vary") != "" || !bytes.Equal(w.Body.Bytes(), noise(4*minCompress)) {
		t.Errorf("noise.txt: %v", sent)
	}
}

type wrapped struct{ http.ResponseWriter }

func (w wrapped) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func TestLeaveEncoding(t *testing.T) {
	t.Parallel()
	c := &compressWriter{ResponseWriter: httptest.NewRecorder()}
	leaveEncoding(wrapped{wrapped{c}})
	if !c.own {
		t.Error("compressWriter under two wrappers not found")
	}
	leaveEncoding(httptest.NewRecorder()) // nothing to find
	leaveEncoding(wrapped{nil})
}
