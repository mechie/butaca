// Package covers downloads cover images once and serves them from disk,
// so pages never load third-party images (the CSP forbids it) and a
// provider going away never breaks existing entries.
package covers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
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

// hostLimits: 2 requests/s per image host (docs/research/providers.md).
var hostLimits = provider.Limits{Interval: 500 * time.Millisecond, MaxInFlight: 2}

const maxCoverBytes = 5 << 20

// Store keeps covers in Dir as <work id>.<ext>.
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

func (s *Store) client(host string) *provider.Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.clients[host]; ok {
		return c
	}
	var c *provider.Client
	if s.newClient != nil {
		c = s.newClient(host)
	} else {
		c = provider.NewClient("covers:"+host, s.UserAgent, hostLimits, nil, s.Log)
	}
	c.HTTP.CheckRedirect = checkRedirect
	s.clients[host] = c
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

// Download fetches rawURL and saves it as workID's cover, returning the
// file name.
func (s *Store) Download(ctx context.Context, workID int64, rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || !allowed(u, false) {
		return "", fmt.Errorf("%w: %q", ErrHost, rawURL)
	}
	body, err := s.client(u.Hostname()).Do(ctx, provider.Request{URL: u.String()})
	if err != nil {
		return "", err
	}
	if len(body) >= maxCoverBytes {
		return "", errors.New("cover too large")
	}
	var ext string
	switch http.DetectContentType(body) {
	case "image/jpeg":
		ext = ".jpg"
	case "image/png":
		ext = ".png"
	case "image/webp":
		ext = ".webp"
	case "image/gif":
		ext = ".gif"
	default:
		return "", errors.New("cover is not an image")
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return "", err
	}
	name := strconv.FormatInt(workID, 10) + ext
	tmp, err := os.CreateTemp(s.Dir, ".cover-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(s.Dir, name)); err != nil {
		return "", err
	}
	return name, nil
}

var fileName = regexp.MustCompile(`^[0-9]+\.(jpg|png|webp|gif)$`)

// ServeHTTP serves /covers/{name}.
func (s *Store) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !fileName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=2592000")
	http.ServeFile(w, r, filepath.Join(s.Dir, name))
}
