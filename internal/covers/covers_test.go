package covers

import (
	"errors"
	"image/color"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/provider"
)

// A 4×6 PNG.
var png = encodePNG(solid(4, 6, color.NRGBA{200, 40, 40, 255}))

func testStore(t *testing.T, handler http.HandlerFunc) *Store {
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	s := New(t.TempDir(), "Butaca/test", slog.New(slog.DiscardHandler))
	s.newClient = func(host string) *provider.Client {
		c := provider.NewClient("covers:"+host, "Butaca/test", provider.Limits{}, nil, s.Log)
		c.HTTP = &http.Client{Transport: rewrite{base: srv.Listener.Addr().String(), next: srv.Client().Transport}, CheckRedirect: checkRedirect}
		return c
	}
	return s
}

// rewrite sends requests for any host to the test server.
type rewrite struct {
	base string
	next http.RoundTripper
}

func (r rewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Host = r.base
	return r.next.RoundTrip(req)
}

func TestDownload(t *testing.T) {
	s := testStore(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/t/p/w500/ok.png":
			w.Write(png)
		case "/b/id/1-L.jpg":
			http.Redirect(w, r, "https://ia800100.us.archive.org/ok.png", http.StatusFound)
		case "/b/id/2-L.jpg":
			http.Redirect(w, r, "https://evil.example/ok.png", http.StatusFound)
		case "/ok.png":
			w.Write(png)
		case "/t/p/w500/html.png":
			w.Write([]byte("<html>not an image</html>"))
		default:
			http.NotFound(w, r)
		}
	})
	ctx := t.Context()
	name, err := s.Download(ctx, "https://image.tmdb.org/t/p/w500/ok.png", "tmdb")
	if err != nil || !FileName.MatchString(name) || !strings.HasSuffix(name, ".jpg") {
		t.Fatalf("%q %v", name, err)
	}
	if again, err := s.Download(ctx, "https://image.tmdb.org/t/p/w500/ok.png", "tmdb"); err != nil || again == name {
		t.Errorf("second download %q %v, first %q", again, err, name)
	}
	for _, f := range []string{name, Thumb(name)} {
		if _, format := decodeFile(t, filepath.Join(s.Dir, f)); format != "jpeg" {
			t.Errorf("%s: %s, want a JPEG", f, format)
		}
	}
	for _, bad := range []string{
		"https://evil.example/x.png",
		"http://image.tmdb.org/t/p/w500/ok.png",
		"https://image.tmdb.org.evil.example/ok.png",
		"file:///etc/passwd",
	} {
		if _, err := s.Download(ctx, bad, "tmdb"); !errors.Is(err, ErrHost) {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if name, err := s.Download(ctx, "https://covers.openlibrary.org/b/id/1-L.jpg", "openlibrary"); err != nil || !FileName.MatchString(name) {
		t.Errorf("redirect to archive.org: %q %v", name, err)
	}
	if _, err := s.Download(ctx, "https://covers.openlibrary.org/b/id/2-L.jpg", "openlibrary"); !errors.Is(err, ErrHost) {
		t.Errorf("redirect elsewhere: %v", err)
	}
	if _, err := s.Download(ctx, "https://image.tmdb.org/t/p/w500/html.png", "tmdb"); !errors.Is(err, ErrImage) {
		t.Errorf("HTML as a cover: %v", err)
	}
	if _, err := s.Download(ctx, "https://image.tmdb.org/t/p/w500/missing.png", "tmdb"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
}

const coverName = "abcdefghijklmnopqrstuvwxyz.png"

func TestServe(t *testing.T) {
	s := New(t.TempDir(), "", slog.New(slog.DiscardHandler))
	os.WriteFile(filepath.Join(s.Dir, coverName), png, 0o600)
	os.WriteFile(filepath.Join(s.Dir, "7.png"), png, 0o600)
	os.WriteFile(filepath.Join(filepath.Dir(s.Dir), "secret.png"), png, 0o600)
	// A shrunk cover with its thumbnail, and an old JPEG cover without.
	shrunk, err := Save(s.Dir, png)
	if err != nil {
		t.Fatal(err)
	}
	const old = "cbcdefghijklmnopqrstuvwxyz.jpg"
	os.WriteFile(filepath.Join(s.Dir, old), []byte("old cover"), 0o600)
	thumb, _ := os.ReadFile(filepath.Join(s.Dir, Thumb(shrunk)))
	mux := http.NewServeMux()
	mux.Handle("GET /covers/{name}", s)
	for path, want := range map[string]string{
		"/covers/" + coverName:                     string(png),
		"/covers/" + Thumb(shrunk):                 string(thumb),
		"/covers/" + Thumb(old):                    "old cover", // no thumbnail yet: the cover
		"/covers/bbcdefghijklmnopqrstuvwxyz.png":   "",
		"/covers/bbcdefghijklmnopqrstuvwxyz-t.jpg": "",
		"/covers/abcdefghijklmnopqrstuvwxyz-t.png": "",
		"/covers/7.png":                            "", // the old naming
		"/covers/..%2Fsecret.png":                  "",
		"/covers/" + coverName + ".bak":            "",
		"/covers/butaca.db":                        "",
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if want == "" {
			if w.Code != 404 {
				t.Errorf("%s: %d, want 404", path, w.Code)
			}
			continue
		}
		if w.Code != 200 || w.Body.String() != want {
			t.Errorf("%s: %d, %d bytes, want %d", path, w.Code, w.Body.Len(), len(want))
		}
		if w.Header().Get("Last-Modified") != "" {
			t.Errorf("%s: Last-Modified %q", path, w.Header().Get("Last-Modified"))
		}
	}
}

func TestThumbAndCoverOf(t *testing.T) {
	const jpg = "abcdefghijklmnopqrstuvwxyz.jpg"
	if got := Thumb(jpg); got != "abcdefghijklmnopqrstuvwxyz-t.jpg" {
		t.Errorf("Thumb(%s) = %s", jpg, got)
	}
	if got := Thumb(coverName); got != coverName {
		t.Errorf("an old PNG cover is its own thumbnail, got %s", got)
	}
	for name, want := range map[string]string{
		jpg:                                "abcdefghijklmnopqrstuvwxyz.jpg",
		coverName:                          coverName,
		"abcdefghijklmnopqrstuvwxyz-t.jpg": jpg,
		"abcdefghijklmnopqrstuvwxyz-t.png": "",
		"abcdefghijklmnopqrstuvwxy-t.jpg":  "",
		"../x.jpg":                         "",
	} {
		if got := CoverOf(name); got != want {
			t.Errorf("CoverOf(%s) = %q, want %q", name, got, want)
		}
	}
}

func TestRemove(t *testing.T) {
	s := New(t.TempDir(), "", slog.New(slog.DiscardHandler))
	file := filepath.Join(s.Dir, coverName)
	os.WriteFile(file, png, 0o600)
	if err := s.Remove(coverName); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("file kept")
	}
	if err := s.Remove(coverName); err != nil {
		t.Errorf("removing it again: %v", err)
	}
	shrunk, err := Save(s.Dir, png)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(shrunk); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(s.Dir); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if err := s.Remove("../butaca.db"); err == nil {
		t.Error("removed a file that isn't a cover")
	}
}

func TestPublicIP(t *testing.T) {
	for addr, want := range map[string]bool{
		"93.184.216.34":      true,
		"2606:2800:220:1::1": true,
		"127.0.0.1":          false,
		"10.1.2.3":           false,
		"192.168.1.10":       false,
		"172.16.0.1":         false,
		"100.101.102.103":    false, // tailnet (CGNAT)
		"100.63.0.1":         true,
		"169.254.169.254":    false, // cloud metadata
		"::1":                false,
		"fd7a:115c:a1e0::1":  false, // tailnet IPv6
		"fe80::1":            false,
		"0.0.0.0":            false,
	} {
		if got := publicIP(net.ParseIP(addr)); got != want {
			t.Errorf("publicIP(%s) = %v", addr, got)
		}
	}
}

// Podcast artwork may come from any host, but not from a private address.
func TestOpenSourceRefusesPrivateAddresses(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(png) }))
	defer srv.Close()
	s := New(t.TempDir(), "Butaca/test", slog.New(slog.DiscardHandler))
	_, err := s.Download(t.Context(), srv.URL+"/art.png", "podcastindex")
	if !errors.Is(err, ErrHost) {
		t.Errorf("loopback artwork: %v", err)
	}
	if _, err := s.Download(t.Context(), "http://example.com/art.png", "podcastindex"); !errors.Is(err, ErrHost) {
		t.Errorf("plain http: %v", err)
	}
}
