package web

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/provider"
)

// TMDB's image host, answered in this process for every test here:
// /red.png and /blue.png are pictures, /text.png isn't one, and anything
// else is missing. Other hosts go out as usual.
func init() { http.DefaultTransport = imageHost{next: http.DefaultTransport} }

type imageHost struct{ next http.RoundTripper }

func (h imageHost) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "image.tmdb.org" {
		return h.next.RoundTrip(r)
	}
	res := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"image/png"}}, Request: r}
	switch r.URL.Path {
	case "/red.png":
		res.Body = io.NopCloser(bytes.NewReader(pictureOf(color.RGBA{200, 40, 40, 255})))
	case "/blue.png":
		res.Body = io.NopCloser(bytes.NewReader(pictureOf(color.RGBA{40, 40, 200, 255})))
	case "/text.png":
		res.Body = io.NopCloser(bytes.NewReader([]byte("not a picture")))
	default:
		res.StatusCode, res.Body = http.StatusNotFound, http.NoBody
	}
	if done, ok := r.Context().Value(afterPicture{}).(context.CancelFunc); ok {
		res.Body = closer{res.Body, done}
	}
	return res, nil
}

// afterPicture is the context key of what to call once a picture has
// been read, before it's decoded.
type afterPicture struct{}

type closer struct {
	io.Reader
	done func()
}

func (c closer) Close() error { c.done(); return nil }

func pictureOf(c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 200, 300))
	for i := 0; i < len(img.Pix); i += 4 {
		copy(img.Pix[i:], []uint8{c.R, c.G, c.B, c.A})
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// A refresh's cover replaces the old one only once it has downloaded
// and differs from it; whichever file loses is deleted, and nothing else.
func TestRefreshReplacesCover(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		src := &fakeSource{works: map[string]provider.Work{}}
		dir := t.TempDir()
		d := dbtest.Migrated(t)
		alex := newApp(t, d, withSources(src), withCovers(dir))
		entry := alex.post("/add/catalog", form("source", "tmdb", "id", "101", "type", "movie", "then", "none"))
		cover := func() string {
			t.Helper()
			var name string
			if err := d.QueryRowContext(t.Context(), `SELECT coalesce(cover_path, '') FROM works WHERE external_ids ->> '$.tmdb' = 101`).Scan(&name); err != nil {
				t.Fatal(err)
			}
			return name
		}
		files := func() []string {
			t.Helper()
			ents, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, e := range ents {
				out = append(out, e.Name())
			}
			return out
		}
		refresh := func(coverURL, want string) {
			t.Helper()
			w := fakeWorks["101"]
			w.CoverURL = coverURL
			src.works["101"] = w
			if got := toastOf(t, alex.req(http.MethodPost, entry+"/refresh", url.Values{})); got != want {
				t.Errorf("refresh with %s: toast %q, want %q", coverURL, got, want)
			}
		}

		refresh("https://image.tmdb.org/red.png", "toast.refreshed")
		red := cover()
		if red == "" || !slices.Equal(files(), []string{red[:26] + "-t.jpg", red}) {
			t.Fatalf("after the first cover: %q, files %v", red, files())
		}

		refresh("https://image.tmdb.org/red.png", "toast.refresh_same")
		if got := cover(); got != red || len(files()) != 2 {
			t.Errorf("the same picture again: cover %q (was %q), files %v", got, red, files())
		}

		for _, broken := range []string{"https://image.tmdb.org/text.png", "https://image.tmdb.org/gone.png"} {
			refresh(broken, "toast.refresh_same")
			if got := cover(); got != red || len(files()) != 2 {
				t.Errorf("%s: cover %q (was %q), files %v", broken, got, red, files())
			}
		}

		refresh("https://image.tmdb.org/blue.png", "toast.refreshed")
		blue := cover()
		if blue == red || !slices.Contains(files(), blue) || slices.Contains(files(), red) || len(files()) != 2 {
			t.Errorf("a new picture: cover %q (was %q), files %v", blue, red, files())
		}
	})
}

// A picture that has downloaded is kept even if the time for it runs out
// while it's decoded, for a new work and a refreshed one alike.
func TestLateCoverIsKept(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		src := &fakeSource{works: map[string]provider.Work{}}
		dir := t.TempDir()
		d := dbtest.Migrated(t)
		alex := newApp(t, d, withSources(src), withCovers(dir))
		late := func(path string, form url.Values) {
			t.Helper()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx = context.WithValue(ctx, afterPicture{}, cancel)
			r := httptest.NewRequestWithContext(ctx, http.MethodPost, "https://butaca.example.ts.net"+path, strings.NewReader(form.Encode()))
			r.Header.Set(loginHeader, alex.login)
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			alex.h.ServeHTTP(httptest.NewRecorder(), r)
			if ctx.Err() == nil {
				t.Fatalf("%s downloaded no picture", path)
			}
		}
		cover := func() (entry int64, name string) {
			t.Helper()
			if err := d.QueryRowContext(t.Context(), `SELECT e.id, coalesce(w.cover_path, '') FROM library_entries e JOIN works w ON w.id = e.work_id
			WHERE w.external_ids ->> '$.tmdb' = 101`).Scan(&entry, &name); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
				t.Errorf("the cover's file: %v", err)
			}
			return entry, name
		}
		picture := func(url string) {
			w := fakeWorks["101"]
			w.CoverURL = url
			src.works["101"] = w
		}

		picture("https://image.tmdb.org/red.png")
		late("/add/catalog", form("source", "tmdb", "id", "101", "type", "movie", "then", "none"))
		entry, red := cover()
		if red == "" {
			t.Fatal("the new work has no cover")
		}
		picture("https://image.tmdb.org/blue.png")
		late("/entries/"+alex.id(entry)+"/refresh", url.Values{})
		if _, blue := cover(); blue == "" || blue == red {
			t.Errorf("after the refresh: cover %q (was %q)", blue, red)
		}
	})
}
