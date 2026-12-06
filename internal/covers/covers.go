// Package covers downloads cover images once and serves them from disk,
// so pages never load third-party images (the CSP forbids it) and a
// provider going away never breaks existing entries.
package covers

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"golang.org/x/sync/semaphore"
)

// Hosts are the image hosts covers may come from. Anything else is
// refused, so data from a provider can't make the server fetch arbitrary
// URLs.
var Hosts = map[string]bool{
	"image.tmdb.org":         true,
	"images.igdb.com":        true,
	"covers.openlibrary.org": true,
	"s4.anilist.co":          true,
	"assets.hardcover.app":   true,
	"comicvine.gamespot.com": true,
	"cf.geekdo-images.com":   true,
}

// archiveHost reports whether an allowed host may redirect to h: Open
// Library serves covers through archive.org, which redirects again to a
// mirror (ia800100.us.archive.org).
func archiveHost(h string) bool {
	return h == "archive.org" || strings.HasSuffix(h, ".archive.org")
}

func allowed(u *url.URL, redirect bool) bool {
	if u.Scheme != "https" {
		return false
	}
	h := u.Hostname()
	return Hosts[h] || (redirect && archiveHost(h))
}

// OpenSources are providers whose covers live on arbitrary hosts (a
// podcast's artwork is wherever its feed says). Their covers may come from
// any https host, but only over connections to public IP addresses, so a
// feed can't point Butaca at the tailnet, the LAN or the host itself.
var OpenSources = map[string]bool{"podcastindex": true}

// publicIP reports whether ip is on the public internet: not loopback,
// private, link-local, multicast, unspecified, or CGNAT (100.64.0.0/10,
// which Tailscale uses).
func publicIP(ip net.IP) bool {
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	if v4 := ip.To4(); v4 != nil && v4[0] == 100 && v4[1]&0xc0 == 64 {
		return false
	}
	return true
}

// publicOnly refuses connections to non-public addresses. It runs after
// DNS resolution, so a hostname can't smuggle in a private address.
func publicOnly(network, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if !publicIP(net.ParseIP(host)) {
		return fmt.Errorf("%w: %w: address %s is not public", provider.ErrRefused, ErrHost, host)
	}
	return nil
}

// hostLimits: 2 requests/s per image host (docs/research/providers.md).
var hostLimits = provider.Limits{Interval: 500 * time.Millisecond, MaxInFlight: 2}

// A slot covers an image from before its download until it's shrunk, across
// all hosts: bodies waiting to decode are what a burst of covers would
// otherwise pile up in memory. slotHold keeps a slow or rate-limited host
// from keeping one (decision "Cover decoding fits the container's memory").
// Bodies share maxBytes between them, whatever the slots: a cover may be that
// big, but then it's the only one in memory. One of unknown size counts as
// maxBytes.
const (
	slots    = 2
	slotHold = time.Minute
	maxBytes = 20 << 20
)

// Store keeps covers in Dir under random names (<26 base32 characters>.jpg),
// so a cover's URL says nothing about which work it is or how many came
// before it. Each cover has a thumbnail next to it (see Thumb).
type Store struct {
	Dir       string
	UserAgent string
	Log       *slog.Logger

	mu       sync.Mutex
	clients  map[string]*provider.Client
	sizes    sync.Map // cover name → *Size; a name never changes content
	tints    sync.Map // cover name → Tint
	slots    chan struct{}
	bodies   *semaphore.Weighted
	slotHold time.Duration
	// newClient builds a host's client; tests replace it.
	newClient func(host string) *provider.Client
}

// New returns a cover store in dir.
func New(dir, userAgent string, log *slog.Logger) *Store {
	return &Store{
		Dir: dir, UserAgent: userAgent, Log: log, clients: map[string]*provider.Client{},
		slots: make(chan struct{}, slots), bodies: semaphore.NewWeighted(maxBytes), slotHold: slotHold,
	}
}

func (s *Store) client(host string, open bool) *provider.Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := host
	if open {
		key = "open:" + host
	}
	if c, ok := s.clients[key]; ok {
		return c
	}
	var c *provider.Client
	if s.newClient != nil {
		c = s.newClient(host)
	} else {
		c = provider.NewClient("covers:"+host, s.UserAgent, hostLimits, nil, s.Log)
		if open {
			tr := http.DefaultTransport.(*http.Transport).Clone()
			tr.Proxy = nil
			tr.DialContext = (&net.Dialer{Timeout: 10 * time.Second, Control: publicOnly}).DialContext
			c.HTTP.Transport = tr
		}
	}
	c.HTTP.CheckRedirect = checkRedirect
	if open {
		c.HTTP.CheckRedirect = checkOpenRedirect
	}
	s.clients[key] = c
	return c
}

var ErrHost = errors.New("cover host not allowed")

func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 3 {
		return fmt.Errorf("%w: too many redirects", provider.ErrRefused)
	}
	if !allowed(req.URL, true) {
		return fmt.Errorf("%w: %w: redirect to %s", provider.ErrRefused, ErrHost, req.URL.Hostname())
	}
	return nil
}

// checkOpenRedirect allows https redirects anywhere; the dialer still
// refuses non-public addresses.
func checkOpenRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 3 || req.URL.Scheme != "https" {
		return fmt.Errorf("%w: redirect to %s", provider.ErrRefused, req.URL.Redacted())
	}
	return nil
}

// Download fetches rawURL and saves it under a new name, which it returns.
// source is the provider the URL came from (see OpenSources).
func (s *Store) Download(ctx context.Context, rawURL, source string) (string, error) {
	ctx, release, err := s.takeSlot(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	body, done, err := s.fetch(ctx, rawURL, source)
	defer done()
	if err != nil {
		return "", err
	}
	return Save(s.Dir, body)
}

// Preview fetches rawURL as Download does and returns its thumbnail,
// saving nothing: the picture by a search result.
func (s *Store) Preview(ctx context.Context, rawURL, source string) ([]byte, error) {
	ctx, release, err := s.takeSlot(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	body, done, err := s.fetch(ctx, rawURL, source)
	defer done()
	if err != nil {
		return nil, err
	}
	_, thumb, err := Shrink(body)
	return thumb, err
}

// takeSlot waits for a slot, for as long as ctx allows, and returns a context
// for the fetch that runs out after slotHold.
func (s *Store) takeSlot(ctx context.Context) (context.Context, func(), error) {
	select {
	case s.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, s.slotHold)
	return ctx, func() {
		cancel()
		<-s.slots
	}, nil
}

// fetch downloads a cover. Call done once its body is no longer needed.
func (s *Store) fetch(ctx context.Context, rawURL, source string) (body []byte, done func(), err error) {
	var held int64
	done = func() { s.bodies.Release(held) }
	u, err := url.Parse(rawURL)
	if err == nil && u.Scheme == "http" {
		u.Scheme = "https"
	}
	open := OpenSources[source]
	if err != nil || u.Scheme != "https" || (!open && !allowed(u, false)) {
		return nil, done, fmt.Errorf("%w: %q", ErrHost, rawURL)
	}
	body, err = s.client(u.Hostname(), open).Do(ctx, provider.Request{
		URL:      u.String(),
		MaxBytes: maxBytes,
		BeforeBody: func(n int64) error {
			if n > maxBytes {
				return fmt.Errorf("%w: %d bytes", ErrImage, n)
			}
			if n < 0 {
				n = maxBytes
			}
			s.bodies.Release(held) // a retry's size may differ
			held = 0
			if err := s.bodies.Acquire(ctx, n); err != nil {
				return err
			}
			held = n
			return nil
		},
	})
	if err != nil {
		return nil, done, err
	}
	if len(body) >= maxBytes {
		return nil, done, fmt.Errorf("%w: over %d bytes", ErrImage, maxBytes)
	}
	return body, done, nil
}

// Save shrinks an image (see Shrink) and saves the cover and its
// thumbnail in dir under a new name, which it returns.
func Save(dir string, body []byte) (string, error) { return SaveFramed(dir, body, nil) }

// SaveFramed is Save with the image first cut down to fr (an upload the
// user framed); nil keeps all of it.
func SaveFramed(dir string, body []byte, fr *Frame) (string, error) {
	cover, thumb, err := ShrinkFramed(body, fr)
	if err != nil {
		return "", err
	}
	// The thumbnail goes first: a cover without one is taken for an old,
	// unshrunk one.
	return saveFiles(dir, thumb, cover)
}

// SavePhoto turns an image into a person's photo (ShrinkPhoto) and saves
// it in dir under a new name, which it returns. Photos live with the
// covers, named alike, so backups take them too; they have no thumbnail.
func SavePhoto(dir string, body []byte, fr *Frame) (string, error) {
	photo, err := ShrinkPhoto(body, fr)
	if err != nil {
		return "", err
	}
	return saveFiles(dir, nil, photo)
}

// saveFiles writes a cover (and its thumbnail, unless nil) under a new
// name, which it returns.
func saveFiles(dir string, thumb, cover []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	var tmpThumb string
	if thumb != nil {
		var err error
		if tmpThumb, err = writeTemp(dir, thumb); err != nil {
			return "", err
		}
		defer os.Remove(tmpThumb)
	}
	tmpCover, err := writeTemp(dir, cover)
	if err != nil {
		return "", err
	}
	defer os.Remove(tmpCover)
	// A hard link never replaces an existing file, so a name that is
	// somehow taken is drawn again rather than overwritten.
	for {
		base := strings.ToLower(rand.Text())
		first, firstName := tmpCover, base+".jpg"
		if thumb != nil {
			first, firstName = tmpThumb, base+thumbSuffix
		}
		err := os.Link(first, filepath.Join(dir, firstName))
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		name := base + ".jpg"
		if thumb == nil {
			return name, nil
		}
		if err := os.Link(tmpCover, filepath.Join(dir, name)); err != nil {
			return "", errors.Join(err, os.Remove(filepath.Join(dir, base+thumbSuffix)))
		}
		return name, nil
	}
}

func writeTemp(dir string, body []byte) (string, error) {
	tmp, err := os.CreateTemp(dir, ".cover-*")
	if err != nil {
		return "", err
	}
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return tmp.Name(), nil
}

// Size is a cover's width and height in pixels.
type Size struct{ W, H int }

// Size returns a cover's dimensions, for the width and height attributes
// that let a page lay out before the image arrives; nil if the file
// can't be read. It reads only the file's header, once per name.
func (s *Store) Size(name string) *Size {
	if s == nil || !FileName.MatchString(name) {
		return nil
	}
	if v, ok := s.sizes.Load(name); ok {
		return v.(*Size)
	}
	f, err := os.Open(filepath.Join(s.Dir, name)) // #nosec G703 -- name matched FileName
	if err != nil {
		return nil
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return nil
	}
	size := &Size{cfg.Width, cfg.Height}
	s.sizes.Store(name, size)
	return size
}

// Remove deletes a cover file and its thumbnail; ones already gone are
// fine.
func (s *Store) Remove(name string) error {
	if !FileName.MatchString(name) {
		return fmt.Errorf("not a cover name: %q", name)
	}
	for _, f := range []string{name, Thumb(name)} {
		if err := os.Remove(filepath.Join(s.Dir, f)); err != nil && !errors.Is(err, os.ErrNotExist) { // #nosec G703 -- built from a name that matched FileName
			return err
		}
	}
	return nil
}

// Same reports whether two covers hold the same image: a refresh that
// downloads the cover it already has keeps the old file. Shrinking is
// deterministic, so the same download gives the same bytes.
func (s *Store) Same(a, b string) bool {
	if !FileName.MatchString(a) || !FileName.MatchString(b) {
		return false
	}
	x, err := os.ReadFile(filepath.Join(s.Dir, a)) // #nosec G703 -- name matched FileName
	if err != nil {
		return false
	}
	y, err := os.ReadFile(filepath.Join(s.Dir, b)) // #nosec G703 -- name matched FileName
	return err == nil && bytes.Equal(x, y)
}

// FileName matches the names Save gives covers.
var FileName = regexp.MustCompile(`^[a-z2-7]{26}\.jpg$`)

// thumbName matches a thumbnail's name: its cover's, ending -t.jpg.
var thumbName = regexp.MustCompile(`^([a-z2-7]{26})-t\.jpg$`)

const thumbSuffix = "-t.jpg"

// Thumb names a cover's thumbnail.
func Thumb(name string) string {
	return strings.TrimSuffix(name, ".jpg") + thumbSuffix
}

// CoverOf names the cover a /covers/ name shows: the cover itself or a
// thumbnail's cover. It is "" for anything else.
func CoverOf(name string) string {
	if FileName.MatchString(name) {
		return name
	}
	if m := thumbName.FindStringSubmatch(name); m != nil {
		return m[1] + ".jpg"
	}
	return ""
}

// ServeHTTP serves /covers/{name}, a cover or a thumbnail. The caller
// checks the viewer may see its cover (CoverOf). A name never changes
// content, so it can be cached for good; no Last-Modified, which would
// say when the work was first added.
func (s *Store) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	cover := CoverOf(name)
	if cover == "" {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(s.Dir, name)) // #nosec G703 -- name matched FileName or thumbName
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(w, r, name, time.Time{}, f)
}
