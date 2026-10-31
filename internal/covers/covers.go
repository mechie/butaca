// Package covers downloads cover images once and serves them from disk,
// so pages never load third-party images (the CSP forbids it) and a
// provider going away never breaks existing entries.
package covers

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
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

// redirectDomains may be redirected to from an allowed host: Open
// Library serves covers from archive.org mirrors (ia800100.us.archive.org).
var redirectDomains = []string{".archive.org"}

func allowed(u *url.URL, redirect bool) bool {
	if u.Scheme != "https" {
		return false
	}
	h := u.Hostname()
	if Hosts[h] {
		return true
	}
	if redirect {
		for _, d := range redirectDomains {
			if strings.HasSuffix(h, d) {
				return true
			}
		}
	}
	return false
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

// Store keeps covers in Dir under random names (<26 base32 characters>.jpg),
// so a cover's URL says nothing about which work it is or how many came
// before it. Each cover has a thumbnail next to it (see Thumb). Covers
// from before covers were shrunk may be .png, .webp or .gif, with no
// thumbnail, until ShrinkFile replaces them.
type Store struct {
	Dir       string
	UserAgent string
	Log       *slog.Logger

	mu      sync.Mutex
	clients map[string]*provider.Client
	// newClient builds a host's client; tests replace it.
	newClient func(host string) *provider.Client
}

// New returns a cover store in dir.
func New(dir, userAgent string, log *slog.Logger) *Store {
	return &Store{Dir: dir, UserAgent: userAgent, Log: log, clients: map[string]*provider.Client{}}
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
	u, err := url.Parse(rawURL)
	open := OpenSources[source]
	if err != nil || u.Scheme != "https" || (!open && !allowed(u, false)) {
		return "", fmt.Errorf("%w: %q", ErrHost, rawURL)
	}
	body, err := s.client(u.Hostname(), open).Do(ctx, provider.Request{URL: u.String()})
	if err != nil {
		return "", err
	}
	if len(body) >= provider.MaxBodyBytes {
		return "", fmt.Errorf("%w: over %d bytes", ErrImage, provider.MaxBodyBytes)
	}
	return Save(s.Dir, body)
}

// Save shrinks an image (see Shrink) and saves the cover and its
// thumbnail in dir under a new name, which it returns.
func Save(dir string, body []byte) (string, error) {
	cover, thumb, err := Shrink(body)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// The thumbnail goes first: a cover without one is taken for an old,
	// unshrunk one.
	tmpThumb, err := writeTemp(dir, thumb)
	if err != nil {
		return "", err
	}
	defer os.Remove(tmpThumb)
	tmpCover, err := writeTemp(dir, cover)
	if err != nil {
		return "", err
	}
	defer os.Remove(tmpCover)
	// A hard link never replaces an existing file, so a name that is
	// somehow taken is drawn again rather than overwritten.
	for {
		base := strings.ToLower(rand.Text())
		err := os.Link(tmpThumb, filepath.Join(dir, base+thumbSuffix))
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		name := base + ".jpg"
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

// ShrinkFile saves a shrunk copy of an existing cover, with its
// thumbnail, under a new name; the old file stays until Remove. A cover
// that is already shrunk (it has a thumbnail) is left alone and its own
// name returned. Covers still named by work ID are renamed this way.
func (s *Store) ShrinkFile(name string) (string, error) {
	if !FileName.MatchString(name) && !idName.MatchString(name) {
		return "", fmt.Errorf("not a cover name: %q", name)
	}
	if t := Thumb(name); t != name {
		if _, err := os.Stat(filepath.Join(s.Dir, t)); err == nil { // #nosec G703 -- built from a name that matched FileName
			return name, nil
		}
	}
	body, err := os.ReadFile(filepath.Join(s.Dir, name)) // #nosec G703 -- name matched FileName or idName
	if err != nil {
		return "", err
	}
	return Save(s.Dir, body)
}

// Remove deletes a cover file and its thumbnail; ones already gone are
// fine.
func (s *Store) Remove(name string) error {
	if !FileName.MatchString(name) && !idName.MatchString(name) {
		return fmt.Errorf("not a cover name: %q", name)
	}
	for _, f := range []string{name, Thumb(name)} {
		if err := os.Remove(filepath.Join(s.Dir, f)); err != nil && !errors.Is(err, os.ErrNotExist) { // #nosec G703 -- built from a name that matched FileName or idName
			return err
		}
	}
	return nil
}

// FileName matches the names Download gives covers (and older ones).
var FileName = regexp.MustCompile(`^[a-z2-7]{26}\.(jpg|png|webp|gif)$`)

// idName matches covers named by work ID, from before random names. They
// aren't served; ShrinkFile gives them a FileName.
var idName = regexp.MustCompile(`^[0-9]+\.(jpg|png|webp|gif)$`)

// thumbName matches a thumbnail's name: its cover's, ending -t.jpg.
var thumbName = regexp.MustCompile(`^([a-z2-7]{26})-t\.jpg$`)

const thumbSuffix = "-t.jpg"

// Thumb names a cover's thumbnail. Old covers that aren't JPEG have
// none, so for them it is the cover itself.
func Thumb(name string) string {
	if base, ok := strings.CutSuffix(name, ".jpg"); ok && FileName.MatchString(name) {
		return base + thumbSuffix
	}
	return name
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
// checks the viewer may see its cover (CoverOf). A name never changes content, so it can be cached for good; no
// Last-Modified, which would say when the work was first added.
func (s *Store) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	cover := CoverOf(name)
	if cover == "" {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(s.Dir, name)) // #nosec G703 -- name matched FileName or thumbName
	if err != nil && name != cover {
		// A JPEG cover from before thumbnails; ShrinkFile replaces it.
		f, err = os.Open(filepath.Join(s.Dir, cover)) // #nosec G703 -- built from a name that matched thumbName
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(w, r, name, time.Time{}, f)
}
