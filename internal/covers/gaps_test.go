package covers

import (
	"bytes"
	"errors"
	"image/color"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider"
)

func TestHostLimits(t *testing.T) {
	t.Parallel()
	// 2 requests a second per image host (docs/research/providers.md).
	if hostLimits != (provider.Limits{Interval: 500 * time.Millisecond, MaxInFlight: 2}) {
		t.Errorf("hostLimits = %+v", hostLimits)
	}
}

func TestCheckRedirectCount(t *testing.T) {
	t.Parallel()
	u, _ := url.Parse("https://ia800100.us.archive.org/a.jpg")
	req := &http.Request{URL: u}
	if err := checkRedirect(req, make([]*http.Request, 2)); err != nil {
		t.Errorf("third hop: %v", err)
	}
	if err := checkRedirect(req, make([]*http.Request, 3)); !errors.Is(err, provider.ErrRefused) {
		t.Errorf("fourth hop: %v", err)
	}
}

func TestFetchEdges(t *testing.T) {
	t.Parallel()
	s := testStore(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/exact.png":
			w.Header().Set("Content-Length", strconv.Itoa(maxBytes))
			w.Write(make([]byte, maxBytes))
		case "/empty.png":
			w.Header().Set("Content-Length", "0")
		}
	})
	ctx := t.Context()

	// A body of exactly maxBytes is read.
	body, done, err := s.fetch(ctx, "https://image.tmdb.org/exact.png", "tmdb")
	if err != nil || len(body) != maxBytes {
		t.Errorf("maxBytes body: %d bytes, %v", len(body), err)
	}
	done()
	// An empty one holds none of the budget.
	body, done, err = s.fetch(ctx, "https://image.tmdb.org/empty.png", "tmdb")
	if err != nil || len(body) != 0 {
		t.Errorf("empty body: %d bytes, %v", len(body), err)
	}
	if !s.bodies.TryAcquire(maxBytes) {
		t.Error("an empty body holds part of the budget")
	} else {
		s.bodies.Release(maxBytes)
	}
	done()

	for _, bad := range []string{"https://image.tmdb.org/%zz", "ftp://image.tmdb.org/a.png", "ftp://example.com/a.png"} {
		for _, source := range []string{"tmdb", "podcastindex"} {
			if _, done, err := s.fetch(ctx, bad, source); !errors.Is(err, ErrHost) {
				t.Errorf("%s from %s: %v", bad, source, err)
			} else {
				done()
			}
		}
	}
}

func TestSavePhoto(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if name, err := SavePhoto(dir, []byte("not an image"), nil); err == nil || name != "" {
		t.Errorf("not an image: %q %v", name, err)
	}
	name, err := SavePhoto(dir, png, nil)
	if err != nil || !FileName.MatchString(name) {
		t.Fatalf("%q %v", name, err)
	}
	if _, err := os.Stat(filepath.Join(dir, Thumb(name))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a photo has a thumbnail: %v", err)
	}
}

func TestSizeAndSame(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir(), "Butaca/test", nil)
	a, err := Save(s.Dir, png)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Save(s.Dir, png)
	c, _ := Save(s.Dir, encodePNG(solid(6, 4, color.NRGBA{40, 40, 200, 255})))
	img, _ := decodeFile(t, filepath.Join(s.Dir, a))

	size := s.Size(a)
	if size == nil || size.W != img.Bounds().Dx() || size.H != img.Bounds().Dy() {
		t.Fatalf("size %+v, image %v", size, img.Bounds())
	}
	// Read once per name: gone from disk, still known.
	os.Rename(filepath.Join(s.Dir, a), filepath.Join(s.Dir, "a.bak"))
	if got := s.Size(a); got != size {
		t.Errorf("second read: %+v", got)
	}
	os.Rename(filepath.Join(s.Dir, "a.bak"), filepath.Join(s.Dir, a))
	garbage := "abcdefghijklmnopqrstuvwxyz.jpg"
	os.WriteFile(filepath.Join(s.Dir, garbage), []byte("not an image"), 0o600)
	for _, name := range []string{"x.jpg", "../" + a, "bcdefghijklmnopqrstuvwxyza.jpg", garbage} {
		if got := s.Size(name); got != nil {
			t.Errorf("Size(%s) = %+v", name, got)
		}
	}
	if (*Store)(nil).Size(a) != nil {
		t.Error("a nil store knows a size")
	}

	copied := "copy.jpg"
	x, _ := os.ReadFile(filepath.Join(s.Dir, a))
	os.WriteFile(filepath.Join(s.Dir, copied), x, 0o600)
	if y, _ := os.ReadFile(filepath.Join(s.Dir, b)); !bytes.Equal(x, y) {
		t.Fatal("the same image saved twice differs")
	}
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{a, b, true}, {a, c, false}, {a, copied, false}, {copied, a, false},
		{a, "bcdefghijklmnopqrstuvwxyza.jpg", false}, {"bcdefghijklmnopqrstuvwxyza.jpg", a, false},
	} {
		if got := s.Same(tc.a, tc.b); got != tc.want {
			t.Errorf("Same(%s, %s) = %t", tc.a, tc.b, got)
		}
	}
}
