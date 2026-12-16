package web

import (
	"bytes"
	"database/sql"
	"fmt"
	"hash/fnv"
	"log/slog"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/store"
)

// FuzzForms posts fuzzed bodies to every form the app takes, through the
// whole router as robin (signed in, from the same origin, so past
// cross-origin protection), on a copy of the sweep's database
// (sweepRoutes says where each form goes). No body may crash the app or
// answer 500, and one that's refused writes nothing: not a row, not an
// image. Refused is any error status, a 502 too (a provider work that
// fakeSource doesn't have).
//
// Each input is the route's pattern (one that isn't a POST route picks
// one by its hash), its body with sweepRoutes' {column} placeholders
// filled with robin's IDs, whether to send it as multipart, and an image
// file to send with it then.
func FuzzForms(f *testing.F) {
	fx := loadSweepFixture(f)
	read := fx.app(f)
	var posts []sweepRoute
	values := map[string]map[string]string{}
	for _, r := range sweepRoutes {
		if strings.HasPrefix(r.pattern, "POST ") {
			posts = append(posts, r)
			values[r.pattern] = fx.values(f, read.d, r, sweepAttacker)
		}
	}
	for _, r := range posts {
		for _, body := range []string{r.form, r.invalid} {
			f.Add(r.pattern, body, false, []byte(nil))
			f.Add(r.pattern, body, true, []byte(nil))
		}
	}
	// A blank row of known players named nobody, which the database refused.
	f.Add("POST /entries/{id}/plays", "date=2026-10-01&outcome=competitive&won=1&player=&winner=Sam", false, []byte(nil))
	f.Add("POST /entries/{id}/edit", "title=Renamed", true, []byte("not an image"))
	f.Add("POST /people/{id}/edit", "name=Renamed&image_frame=0+0+1+1", true, []byte("\xff\xd8\xff"))

	rig := &formRig{fx: fx, dir: f.TempDir()}
	f.Cleanup(rig.close)
	f.Fuzz(func(t *testing.T, pattern, body string, asMultipart bool, file []byte) {
		r := pickRoute(posts, pattern)
		_, path, _ := fill(t, r.pattern, "", values[r.pattern])
		body = fillBody(body, values[r.pattern])
		req := httptest.NewRequest(http.MethodPost, "https://butaca.example.ts.net"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if asMultipart {
			req = multipartRequest(t, path, body, file)
		}
		req.Header.Set(loginHeader, sweepAttacker)
		req.Header.Set("Sec-Fetch-Site", "same-origin")

		a := rig.app(t)
		images := rig.images(t)
		w := httptest.NewRecorder()
		a.h.ServeHTTP(w, req)
		if w.Code == http.StatusInternalServerError {
			t.Fatalf("%s %q (multipart %v): %d\n%s", r.pattern, body, asMultipart, w.Code, rig.log.String())
		}
		if w.Code < http.StatusBadRequest {
			rig.discard() // it may have written: the next input gets a fresh copy
			return
		}
		d, err := exactDigest(t.Context(), a.d)
		if err != nil {
			t.Fatal(err)
		}
		if c := changed(fx.digest, d); len(c) > 0 {
			rig.discard()
			t.Fatalf("%s %q (multipart %v): %d, but changed %v", r.pattern, body, asMultipart, w.Code, c)
		}
		if after := rig.images(t); !slices.Equal(images, after) {
			t.Fatalf("%s %q (multipart %v): %d, but saved an image (%d files, then %d)", r.pattern, body, asMultipart, w.Code, len(images), len(after))
		}
	})
}

// pickRoute is the POST route pattern names, or one picked by its hash.
func pickRoute(posts []sweepRoute, pattern string) sweepRoute {
	for _, r := range posts {
		if r.pattern == pattern {
			return r
		}
	}
	h := fnv.New32a()
	h.Write([]byte(pattern))
	return posts[h.Sum32()%uint32(len(posts))]
}

// fillBody swaps the placeholders in body that v has, and {long} for
// text longer than any field takes; it leaves the rest as they are.
func fillBody(body string, v map[string]string) string {
	return wildcardRE.ReplaceAllStringFunc(body, func(m string) string {
		name := m[1 : len(m)-1]
		if name == "long" {
			return strings.Repeat("a", store.MaxNotes+1)
		}
		if val, ok := v[name]; ok {
			return val
		}
		return m
	})
}

// multipartRequest sends body's fields (as much of it as parses) as
// multipart, with file as the image field when there is one.
func multipartRequest(t *testing.T, path, body string, file []byte) *http.Request {
	t.Helper()
	fields, _ := url.ParseQuery(body)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		for _, v := range fields[name] {
			if err := mw.WriteField(name, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	if file != nil {
		fw, err := mw.CreateFormFile("image", "image.jpg")
		if err != nil {
			t.Fatal(err)
		}
		fw.Write(file)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "https://butaca.example.ts.net"+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

// formRig keeps one copy of the fixture's database while inputs leave it
// as it was, since copying it is most of an input's time. Each input gets
// a new server on it, so nothing an input leaves in memory (searches
// under way, tokens to show) reaches the next, and a saved failing input
// fails again on its own.
type formRig struct {
	fx   *sweepFixture
	dir  string
	n    int
	path string
	d    *sql.DB
	log  bytes.Buffer
}

func (r *formRig) app(t *testing.T) *sweepApp {
	t.Helper()
	r.log.Reset()
	if r.d == nil {
		r.n++
		r.path = filepath.Join(r.dir, fmt.Sprintf("forms-%d.db", r.n))
		r.d = r.fx.copyAt(t, r.path)
	}
	cfg := fullConfig(t, r.d, r.fx.ids, r.fx.coversDir)
	cfg.Log = slog.New(slog.NewTextHandler(&r.log, &slog.HandlerOptions{Level: slog.LevelError}))
	return &sweepApp{d: r.d, h: New(cfg)}
}

// discard drops the copy, which the next input replaces.
func (r *formRig) discard() {
	if r.d == nil {
		return
	}
	r.d.Close()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		os.Remove(r.path + suffix)
	}
	r.d = nil
}

func (r *formRig) close() { r.discard() }

// images lists the files in the covers folder, where covers and photos
// are saved.
func (r *formRig) images(t *testing.T) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(r.fx.coversDir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
