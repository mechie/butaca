package covers

import (
	"bytes"
	"context"
	"errors"
	"image/color"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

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
	t.Parallel()
	s := testStore(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/t/p/w500/ok.png":
			w.Write(png)
		case "/b/id/1-L.jpg":
			http.Redirect(w, r, "https://ia800100.us.archive.org/ok.png", http.StatusFound)
		case "/b/id/2-L.jpg":
			http.Redirect(w, r, "https://evil.example/ok.png", http.StatusFound)
		case "/b/id/3-L.jpg":
			http.Redirect(w, r, "https://archive.org/download/item/item.zip/3-L.jpg", http.StatusFound)
		case "/download/item/item.zip/3-L.jpg":
			http.Redirect(w, r, "https://ia800100.us.archive.org/ok.png", http.StatusFound)
		case "/b/id/4-L.jpg":
			http.Redirect(w, r, "https://evilarchive.org/ok.png", http.StatusFound)
		case "/b/id/5-L.jpg":
			http.Redirect(w, r, "https://archive.org.evil.example/ok.png", http.StatusFound)
		case "/b/id/6-L.jpg":
			http.Redirect(w, r, "http://archive.org/ok.png", http.StatusFound)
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
	if _, err := s.Download(ctx, "http://image.tmdb.org/t/p/w500/ok.png", "tmdb"); err != nil {
		t.Errorf("plain http, fetched over https: %v", err)
	}
	for _, f := range []string{name, Thumb(name)} {
		if _, format := decodeFile(t, filepath.Join(s.Dir, f)); format != "jpeg" {
			t.Errorf("%s: %s, want a JPEG", f, format)
		}
	}
	for _, bad := range []string{
		"https://evil.example/x.png",
		"https://image.tmdb.org.evil.example/ok.png",
		"https://archive.org/ok.png",
		"file:///etc/passwd",
	} {
		if _, err := s.Download(ctx, bad, "tmdb"); !errors.Is(err, ErrHost) {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if name, err := s.Download(ctx, "https://covers.openlibrary.org/b/id/1-L.jpg", "openlibrary"); err != nil || !FileName.MatchString(name) {
		t.Errorf("redirect to a mirror: %q %v", name, err)
	}
	if name, err := s.Download(ctx, "https://covers.openlibrary.org/b/id/3-L.jpg", "openlibrary"); err != nil || !FileName.MatchString(name) {
		t.Errorf("redirect through archive.org to a mirror: %q %v", name, err)
	}
	for _, id := range []string{"2", "4", "5", "6"} {
		if _, err := s.Download(ctx, "https://covers.openlibrary.org/b/id/"+id+"-L.jpg", "openlibrary"); !errors.Is(err, ErrHost) {
			t.Errorf("refused redirect %s: %v", id, err)
		}
	}
	if _, err := s.Download(ctx, "https://image.tmdb.org/t/p/w500/html.png", "tmdb"); !errors.Is(err, ErrImage) {
		t.Errorf("HTML as a cover: %v", err)
	}
	if _, err := s.Download(ctx, "https://image.tmdb.org/t/p/w500/missing.png", "tmdb"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
}

func TestServe(t *testing.T) {
	t.Parallel()
	s := New(t.TempDir(), "", slog.New(slog.DiscardHandler))
	os.WriteFile(filepath.Join(filepath.Dir(s.Dir), "secret.jpg"), png, 0o600)
	name, err := Save(s.Dir, png)
	if err != nil {
		t.Fatal(err)
	}
	cover, _ := os.ReadFile(filepath.Join(s.Dir, name))
	thumb, _ := os.ReadFile(filepath.Join(s.Dir, Thumb(name)))
	mux := http.NewServeMux()
	mux.Handle("GET /covers/{name}", s)
	for path, want := range map[string]string{
		"/covers/" + name:                          string(cover),
		"/covers/" + Thumb(name):                   string(thumb),
		"/covers/bbcdefghijklmnopqrstuvwxyz.jpg":   "",
		"/covers/bbcdefghijklmnopqrstuvwxyz-t.jpg": "",
		"/covers/7.jpg":                            "", // not a random name
		"/covers/..%2Fsecret.jpg":                  "",
		"/covers/" + name + ".bak":                 "",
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
	t.Parallel()
	const jpg = "abcdefghijklmnopqrstuvwxyz.jpg"
	if got := Thumb(jpg); got != "abcdefghijklmnopqrstuvwxyz-t.jpg" {
		t.Errorf("Thumb(%s) = %s", jpg, got)
	}
	for name, want := range map[string]string{
		jpg:                                jpg,
		"abcdefghijklmnopqrstuvwxyz-t.jpg": jpg,
		"abcdefghijklmnopqrstuvwxyz.png":   "",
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
	t.Parallel()
	s := New(t.TempDir(), "", slog.New(slog.DiscardHandler))
	name, err := Save(s.Dir, png)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(name); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(s.Dir); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if err := s.Remove(name); err != nil {
		t.Errorf("removing it again: %v", err)
	}
	if err := s.Remove("../butaca.db"); err == nil {
		t.Error("removed a file that isn't a cover")
	}
}

func TestPublicIP(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(png) }))
	defer srv.Close()
	s := New(t.TempDir(), "Butaca/test", slog.New(slog.DiscardHandler))
	_, err := s.Download(t.Context(), srv.URL+"/art.png", "podcastindex")
	if !errors.Is(err, ErrHost) {
		t.Errorf("loopback artwork: %v", err)
	}
	if _, err := s.Download(t.Context(), strings.Replace(srv.URL, "https:", "http:", 1)+"/art.png", "podcastindex"); !errors.Is(err, ErrHost) {
		t.Errorf("loopback artwork over plain http: %v", err)
	}
}

func TestPreview(t *testing.T) {
	t.Parallel()
	s := testStore(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/t/p/w500/ok.png" {
			w.Write(png)
			return
		}
		http.NotFound(w, r)
	})
	img, err := s.Preview(t.Context(), "https://image.tmdb.org/t/p/w500/ok.png", "tmdb")
	if err != nil || len(img) < 3 || string(img[:3]) != "\xff\xd8\xff" {
		t.Fatalf("preview: %d bytes, %v", len(img), err)
	}
	if entries, _ := os.ReadDir(s.Dir); len(entries) != 0 {
		t.Errorf("preview saved %d files", len(entries))
	}
	if _, err := s.Preview(t.Context(), "https://evil.example/ok.png", "tmdb"); !errors.Is(err, ErrHost) {
		t.Errorf("other host: %v", err)
	}
}

// However many hosts are involved, two images at a time are in memory.
// Others wait without holding a body, for as long as their context allows.
func TestSlots(t *testing.T) {
	t.Parallel()
	arrived := make(chan struct{}, 8)
	proceed := make(chan struct{})
	s := testStore(t, func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-proceed
		w.Write(png)
	})
	hosts := []string{"image.tmdb.org", "images.igdb.com", "s4.anilist.co", "assets.hardcover.app"}
	errs := make(chan error, len(hosts))
	for _, host := range hosts {
		go func() {
			_, err := s.Preview(t.Context(), "https://"+host+"/a.png", "tmdb")
			errs <- err
		}()
	}
	<-arrived
	<-arrived
	impatient, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := s.Download(impatient, "https://comicvine.gamespot.com/a.png", "comicvine"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("no slot free: %v", err)
	}
	if n := len(arrived); n != 0 {
		t.Errorf("%d more requests went out with both slots taken", n)
	}
	close(proceed)
	for range hosts {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	if len(s.slots) != 0 {
		t.Errorf("%d slots still taken", len(s.slots))
	}
}

// Bodies in memory share maxBytes, so a big cover waits for room and leaves
// none while it's there; one of unknown size counts as maxBytes, and one
// over it isn't read.
func TestBodyBudget(t *testing.T) {
	t.Parallel()
	big := append(bytes.Clone(png), make([]byte, provider.MaxBodyBytes)...)
	s := testStore(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/small.png":
			w.Write(png)
		case "/big.png":
			w.Header().Set("Content-Length", strconv.Itoa(len(big)))
			w.Write(big)
		case "/unknown.png":
			w.Write(png)
			w.(http.Flusher).Flush()
		case "/huge.png":
			w.Header().Set("Content-Length", strconv.Itoa(maxBytes+1))
		}
	})
	taken := int64(maxBytes - provider.MaxBodyBytes)
	if err := s.bodies.Acquire(t.Context(), taken); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/big.png", "/unknown.png"} {
		impatient, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		if _, err := s.Preview(impatient, "https://image.tmdb.org"+path, "tmdb"); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s with no room: %v", path, err)
		}
		cancel()
	}
	if _, err := s.Preview(t.Context(), "https://image.tmdb.org/small.png", "tmdb"); err != nil {
		t.Errorf("small: %v", err)
	}
	s.bodies.Release(taken)
	for _, path := range []string{"/big.png", "/unknown.png"} {
		if _, err := s.Preview(t.Context(), "https://image.tmdb.org"+path, "tmdb"); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
	if _, err := s.Preview(t.Context(), "https://image.tmdb.org/huge.png", "tmdb"); !errors.Is(err, ErrImage) {
		t.Errorf("over maxBytes: %v", err)
	}
	if !s.bodies.TryAcquire(maxBytes) || len(s.slots) != 0 {
		t.Errorf("budget or slots still held: %d slots", len(s.slots))
	}
}

// A host that hangs gives its slot up rather than blocking every other cover.
func TestSlotHold(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	defer close(release)
	s := testStore(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
		panic(http.ErrAbortHandler) // a response could reach the client as it hangs up
	})
	s.slotHold = 20 * time.Millisecond
	for range slots + 1 {
		if _, err := s.Preview(t.Context(), "https://image.tmdb.org/a.png", "tmdb"); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("hung host: %v", err)
		}
	}
	if len(s.slots) != 0 {
		t.Errorf("%d slots still taken", len(s.slots))
	}
}

// Artwork from any host may redirect only over https, a few times; the
// dialer then refuses private addresses wherever the redirect leads
// (TestOpenSourceRefusesPrivateAddresses).
func TestCheckOpenRedirect(t *testing.T) {
	t.Parallel()
	req := func(u string) *http.Request {
		r, err := http.NewRequest(http.MethodGet, u, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	first := []*http.Request{req("https://art.example.com/a.png")}
	if err := checkOpenRedirect(req("https://cdn.example.net/a.png"), first); err != nil {
		t.Errorf("https elsewhere: %v", err)
	}
	if err := checkOpenRedirect(req("http://cdn.example.net/a.png"), first); !errors.Is(err, provider.ErrRefused) {
		t.Errorf("down to http: %v", err)
	}
	if err := checkOpenRedirect(req("file:///etc/passwd"), first); !errors.Is(err, provider.ErrRefused) {
		t.Errorf("to a file: %v", err)
	}
	three := []*http.Request{first[0], first[0], first[0]}
	if err := checkOpenRedirect(req("https://cdn.example.net/a.png"), three); !errors.Is(err, provider.ErrRefused) {
		t.Errorf("a fourth hop: %v", err)
	}
	// The error names where it went, without a password in the URL.
	err := checkOpenRedirect(req("http://user:secret@cdn.example.net/a.png"), first)
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("error shows the password: %v", err)
	}
}

func TestAllowedHosts(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		url      string
		redirect bool
		want     bool
	}{
		{"https://image.tmdb.org/t/p/w500/a.jpg", false, true},
		{"https://images.igdb.com/a.jpg", false, true},
		{"https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/1/a.jpg", false, true},
		{"https://covers.openlibrary.org/b/id/1-L.jpg", false, true},
		{"https://s4.anilist.co/a.jpg", false, true},
		{"https://assets.hardcover.app/a.jpg", false, true},
		{"https://comicvine.gamespot.com/a.jpg", false, true},
		{"https://cf.geekdo-images.com/a.jpg", false, true},
		{"http://image.tmdb.org/a.jpg", false, false},
		{"https://example.com/a.jpg", false, false},
		{"https://archive.org/a.jpg", false, false},
		{"https://archive.org/a.jpg", true, true},
		{"https://ia800100.us.archive.org/a.jpg", true, true},
		{"https://evilarchive.org/a.jpg", true, false},
	} {
		u, err := url.Parse(c.url)
		if err != nil {
			t.Fatal(err)
		}
		if got := allowed(u, c.redirect); got != c.want {
			t.Errorf("%s (redirect %t): %t", c.url, c.redirect, got)
		}
	}
	if !anyHost("podcastindex") || anyHost("tmdb") || anyHost("") {
		t.Error("only Podcast Index's covers may come from any host")
	}
}
