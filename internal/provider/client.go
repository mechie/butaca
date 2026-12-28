// Package provider holds what every metadata provider client shares: the
// rules in docs/research/providers.md. Each provider gets one Client, used
// by request handlers and background jobs alike, which
//
//   - paces requests (a minimum interval plus a cap on requests in flight),
//   - obeys the server first: on 429/503 it waits Retry-After (or backs off
//     exponentially from 2 s, capped at 5 min) and pauses the whole
//     provider meanwhile,
//   - stops calling after 5 consecutive failures, for 15 minutes,
//   - answers from the response cache when it can.
//
// No code may call a provider's API except through its Client.
package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mechie/butaca/internal/db"
)

// Errors a Client returns besides network and decoding errors.
var (
	// ErrUnavailable: the breaker is open after repeated failures.
	ErrUnavailable = errors.New("provider unavailable")
	// ErrRateLimited: the provider asked us to wait longer than the
	// caller's deadline allows.
	ErrRateLimited = errors.New("provider rate limit")
	// ErrNotFound: the provider has no such item (HTTP 404).
	ErrNotFound = errors.New("not found at provider")
	// ErrRefused wraps errors a caller's CheckRedirect returns to refuse a
	// redirect; such requests aren't retried.
	ErrRefused = errors.New("request refused")
	// ErrTooLarge: the response is longer than the request's MaxBytes.
	ErrTooLarge = errors.New("response too large")
)

// StatusError is an unexpected HTTP status from a provider.
type StatusError struct {
	Provider string
	Status   int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s: HTTP %d", e.Provider, e.Status)
}

// Rejected reports whether the provider turned this request down for what
// it asked (HTTP 400 or 422): sending it again gets the same answer, and
// the provider itself is fine.
func Rejected(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && (se.Status == http.StatusBadRequest || se.Status == http.StatusUnprocessableEntity)
}

// Forbidden reports whether the provider refused access (HTTP 403).
func Forbidden(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Status == http.StatusForbidden
}

// Limits is a provider's request budget.
type Limits struct {
	Interval    time.Duration // minimum time between request starts
	MaxInFlight int
}

// Client makes a provider's HTTP requests under its budget.
type Client struct {
	Name      string
	HTTP      *http.Client
	UserAgent string // "" sends none: in a browser, fetch sends its own
	Cache     *Cache // may be nil
	Log       *slog.Logger
	// OnResponse, if set, sees every response's headers, for providers
	// that announce their remaining quota (Hardcover, AniList).
	OnResponse func(status int, h http.Header)
	// RetryAccepted makes a 202 a "queued, ask again later" (BGG): it is
	// retried with backoff like a 503, never returned or cached.
	RetryAccepted bool

	// Now and Sleep are the clock; tests replace them.
	Now   func() time.Time
	Sleep func(context.Context, time.Duration) error

	mu          sync.Mutex
	interval    time.Duration
	next        time.Time // earliest start of the next request
	sem         chan struct{}
	failures    int
	brokenUntil time.Time
}

const (
	maxRetries     = 4
	firstBackoff   = 2 * time.Second
	maxBackoff     = 5 * time.Minute
	breakAfter     = 5
	breakFor       = 15 * time.Minute
	defaultTimeout = 20 * time.Second
)

// MaxBodyBytes is the most of a response Do reads, unless the request
// says otherwise; a longer one is ErrTooLarge.
const MaxBodyBytes = 8 << 20

// NewClient returns a Client for one provider.
func NewClient(name, userAgent string, lim Limits, cache *Cache, log *slog.Logger) *Client {
	if lim.MaxInFlight < 1 {
		lim.MaxInFlight = 1
	}
	return &Client{
		Name:      name,
		HTTP:      &http.Client{Timeout: defaultTimeout},
		UserAgent: userAgent,
		Cache:     cache,
		Log:       log,
		Now:       time.Now,
		Sleep:     sleepCtx,
		interval:  lim.Interval,
		sem:       make(chan struct{}, lim.MaxInFlight),
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 { //nomutant:conditionals-boundary a timer of 0 fires at once: no longer a wait, only a race with ctx
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Request describes one call. CacheKey must identify the response without
// containing secrets; empty means don't cache.
type Request struct {
	Method   string
	URL      string
	Header   http.Header
	Body     []byte
	CacheKey string
	TTL      time.Duration
	// Check, if set, vets a fresh response before it's cached: a body it
	// refuses (an error document sent with HTTP 200) is returned as that
	// error and not cached.
	Check func(body []byte) error
	// Shrink, if set, cuts a fresh response down to what the caller
	// keeps, before it's cached and returned.
	Shrink func(body []byte) ([]byte, error)
	// MaxBytes replaces MaxBodyBytes for this request.
	MaxBytes int64
	// BeforeBody, if set, sees the response's Content-Length (-1 when
	// unknown) before the body is read; an error stops the request.
	BeforeBody func(contentLength int64) error
	// Forbids says a 403 answers this request alone (one private game of
	// many), not the key: it doesn't count towards the breaker.
	Forbids bool
}

type freshKey struct{}

// Fresh makes requests under ctx skip the cache (their responses are still
// stored): a refresh must get today's data, not last week's.
func Fresh(ctx context.Context) context.Context { return context.WithValue(ctx, freshKey{}, true) }

// IsFresh reports whether ctx came from Fresh.
func IsFresh(ctx context.Context) bool {
	fresh, _ := ctx.Value(freshKey{}).(bool)
	return fresh
}

// Do returns the response body for req, from the cache or the provider.
func (c *Client) Do(ctx context.Context, req Request) ([]byte, error) {
	if req.CacheKey != "" && c.Cache != nil && !IsFresh(ctx) {
		if body, ok, err := c.Cache.Get(ctx, c.Name, req.CacheKey, c.Now()); err != nil {
			c.Log.Warn("provider cache read failed", "provider", c.Name, "err", err)
		} else if ok {
			return body, nil
		}
	}
	body, err := c.fetch(ctx, req)
	if err != nil {
		return nil, err
	}
	if req.Check != nil {
		if err := req.Check(body); err != nil {
			return nil, err
		}
	}
	if req.Shrink != nil {
		if body, err = req.Shrink(body); err != nil {
			return nil, fmt.Errorf("%s: %w", c.Name, err)
		}
	}
	if req.CacheKey != "" && c.Cache != nil && req.TTL > 0 {
		if err := c.Cache.Put(ctx, c.Name, req.CacheKey, body, c.Now(), req.TTL); err != nil {
			c.Log.Warn("provider cache write failed", "provider", c.Name, "err", err)
		}
	}
	return body, nil
}

// JSON is Do decoding the body into out; it returns the body too, for
// callers that store the response. Without a Check of its own, a body
// that isn't JSON is refused before it's cached.
func (c *Client) JSON(ctx context.Context, req Request, out any) ([]byte, error) {
	if req.Check == nil {
		req.Check = func(body []byte) error {
			if !json.Valid(body) {
				return fmt.Errorf("%s: response isn't JSON", c.Name)
			}
			return nil
		}
	}
	body, err := c.Do(ctx, req)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return nil, fmt.Errorf("%s: %w", c.Name, err)
	}
	return body, nil
}

func (c *Client) fetch(ctx context.Context, req Request) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		release, err := c.acquire(ctx)
		if err != nil {
			return nil, err
		}
		body, wait, err := c.once(ctx, req)
		release()
		if err == nil {
			c.succeeded()
			return body, nil
		}
		if wait < 0 || attempt == maxRetries {
			// Not worth retrying (or out of tries): a 404 or a rejected
			// request isn't a failure of the provider.
			if !errors.Is(err, ErrNotFound) && !Rejected(err) && !(req.Forbids && Forbidden(err)) {
				c.failed()
			}
			return nil, err
		}
		// asked: the provider set the wait (429, 503); otherwise it's our
		// backoff after a failure such as a refused connection, which
		// mustn't read as a rate limit when it runs out of time.
		asked := wait > 0
		if !asked {
			wait = backoff(attempt)
		}
		if dl, ok := ctx.Deadline(); ok && c.Now().Add(wait).After(dl) {
			c.pause(wait)
			if !asked {
				c.failed()
				return nil, err
			}
			return nil, fmt.Errorf("%w: %s asked to wait %s", ErrRateLimited, c.Name, wait.Round(time.Second))
		}
		c.pause(wait)
		if asked {
			c.Log.Info("provider asked to wait", "provider", c.Name, "wait", wait.String(), "attempt", attempt+1)
		} else {
			c.Log.Info("provider request failed, retrying", "provider", c.Name, "err", err, "wait", wait.String(), "attempt", attempt+1)
		}
	}
}

// once makes one HTTP request. wait says what to do on error: -1 don't
// retry, 0 back off, >0 wait that long first.
func (c *Client) once(ctx context.Context, req Request) ([]byte, time.Duration, error) {
	method := req.Method
	if method == "" {
		method = http.MethodGet
	}
	var body io.Reader
	if req.Body != nil {
		body = bytes.NewReader(req.Body)
	}
	hr, err := http.NewRequestWithContext(ctx, method, req.URL, body)
	if err != nil {
		return nil, -1, fmt.Errorf("%s: %w", c.Name, redactURL(err))
	}
	for k, v := range req.Header {
		hr.Header[k] = v
	}
	if c.UserAgent != "" {
		hr.Header.Set("User-Agent", c.UserAgent)
	}
	resp, err := c.HTTP.Do(hr)
	if err != nil {
		if ctx.Err() != nil {
			return nil, -1, ctx.Err()
		}
		if errors.Is(err, ErrRefused) {
			return nil, -1, fmt.Errorf("%s: %w", c.Name, redactURL(err))
		}
		return nil, 0, fmt.Errorf("%s: %w", c.Name, redactURL(err))
	}
	defer resp.Body.Close()
	if c.OnResponse != nil {
		c.OnResponse(resp.StatusCode, resp.Header)
	}
	if req.BeforeBody != nil {
		if err := req.BeforeBody(resp.ContentLength); err != nil {
			return nil, -1, err
		}
	}
	data, err := readBody(resp, req.MaxBytes)
	if errors.Is(err, ErrTooLarge) {
		return nil, -1, fmt.Errorf("%s: %w", c.Name, err)
	}
	if err != nil {
		return nil, 0, fmt.Errorf("%s: reading response: %w", c.Name, err)
	}
	switch {
	case resp.StatusCode == http.StatusAccepted && c.RetryAccepted:
		return nil, 0, &StatusError{c.Name, resp.StatusCode}
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return data, 0, nil
	case resp.StatusCode == http.StatusNotFound:
		return nil, -1, ErrNotFound
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable:
		return nil, retryAfter(resp.Header, c.Now()), &StatusError{c.Name, resp.StatusCode}
	case resp.StatusCode >= 500:
		return nil, 0, &StatusError{c.Name, resp.StatusCode}
	default:
		return nil, -1, &StatusError{c.Name, resp.StatusCode}
	}
}

// readBody reads the body, or fails with ErrTooLarge past limit bytes
// (MaxBodyBytes if 0), into a buffer of the announced size when there is
// one, so a big body isn't copied as it grows.
func readBody(resp *http.Response, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = MaxBodyBytes
	}
	if resp.ContentLength > limit {
		return nil, fmt.Errorf("%w: %d bytes", ErrTooLarge, resp.ContentLength)
	}
	var buf bytes.Buffer
	if n := resp.ContentLength; n > 0 {
		buf.Grow(int(n) + bytes.MinRead)
	}
	if _, err := buf.ReadFrom(io.LimitReader(resp.Body, limit+1)); err != nil {
		return nil, err
	}
	if int64(buf.Len()) > limit {
		return nil, fmt.Errorf("%w: over %d bytes", ErrTooLarge, limit)
	}
	return buf.Bytes(), nil
}

// redactURL leaves only the host of the URL in a transport error, which
// is logged and kept (jobs.last_error): some providers take keys in the
// query, and a path can name an account. A redirect that can't be parsed
// is quoted by net/http in text of its own, so that goes too.
func redactURL(err error) error {
	ue, ok := errors.AsType[*url.Error](err)
	if !ok {
		return err
	}
	host := "?"
	if u, perr := url.Parse(ue.URL); perr == nil {
		host = u.Host
	}
	if strings.HasPrefix(ue.Err.Error(), "failed to parse Location header") {
		return fmt.Errorf("%s %s: a redirect to nowhere", ue.Op, host)
	}
	return fmt.Errorf("%s %s: %w", ue.Op, host, ue.Err)
}

// retryAfter reads Retry-After (seconds or an HTTP date), else
// X-RateLimit-Reset (Unix seconds); 0 if neither.
func retryAfter(h http.Header, now time.Time) time.Duration {
	if v := h.Get("Retry-After"); v != "" {
		if s, err := strconv.Atoi(v); err == nil {
			return time.Duration(s) * time.Second
		}
		if t, err := http.ParseTime(v); err == nil {
			return max(t.Sub(now), 0)
		}
	}
	if v := h.Get("X-RateLimit-Reset"); v != "" {
		if s, err := strconv.ParseInt(v, 10, 64); err == nil {
			if d := time.Unix(s, 0).Sub(now); d > 0 {
				return d
			}
		}
	}
	return 0
}

func backoff(attempt int) time.Duration {
	d := firstBackoff << attempt
	if d > maxBackoff || d <= 0 {
		d = maxBackoff
	}
	// Up to 25% jitter.
	return d + time.Duration(rand.Int64N(int64(d/4)+1)) // #nosec G404 -- jitter needs no secrecy
}

// acquire waits for a free slot and the provider's next start time.
func (c *Client) acquire(ctx context.Context) (func(), error) {
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	release := func() { <-c.sem }
	for {
		c.mu.Lock()
		now := c.Now()
		if now.Before(c.brokenUntil) {
			until := c.brokenUntil
			c.mu.Unlock()
			release()
			return nil, fmt.Errorf("%w: %s until %s", ErrUnavailable, c.Name, until.Format(time.Kitchen))
		}
		wait := c.next.Sub(now)
		if wait <= 0 {
			c.next = now.Add(c.interval)
			c.mu.Unlock()
			return release, nil
		}
		c.mu.Unlock()
		if err := c.Sleep(ctx, wait); err != nil {
			release()
			return nil, err
		}
	}
}

// pause holds every request to this provider for d.
func (c *Client) pause(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t := c.Now().Add(d); t.After(c.next) {
		c.next = t
	}
}

// PauseUntil holds every request until t, for providers that announce
// their remaining quota (Hardcover, AniList).
func (c *Client) PauseUntil(t time.Time) {
	c.pause(t.Sub(c.Now()))
}

func (c *Client) succeeded() {
	c.mu.Lock()
	c.failures = 0
	c.mu.Unlock()
}

func (c *Client) failed() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures++
	if c.failures >= breakAfter {
		c.brokenUntil = c.Now().Add(breakFor)
		c.failures = 0
		c.Log.Warn("provider parked after repeated failures", "provider", c.Name, "until", c.brokenUntil)
	}
}

// Status is a provider's health for the settings page.
type Status struct {
	Name        string
	BrokenUntil time.Time // zero if working
}

// Status reports whether the breaker is open.
func (c *Client) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := Status{Name: c.Name}
	if c.Now().Before(c.brokenUntil) {
		s.BrokenUntil = c.brokenUntil
	}
	return s
}

// Cache stores provider responses in the database.
type Cache struct {
	DB *sql.DB
}

// Get returns a live cached body.
func (c *Cache) Get(ctx context.Context, provider, key string, now time.Time) ([]byte, bool, error) {
	var body []byte
	err := c.DB.QueryRowContext(ctx, `SELECT body FROM provider_cache WHERE provider = ? AND key = ? AND expires_at > ?`,
		provider, key, db.Time(now)).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	return body, err == nil, err
}

// Put stores a body for ttl.
func (c *Cache) Put(ctx context.Context, provider, key string, body []byte, now time.Time, ttl time.Duration) error {
	_, err := c.DB.ExecContext(ctx, `INSERT INTO provider_cache (provider, key, body, fetched_at, expires_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (provider, key) DO UPDATE SET body = excluded.body, fetched_at = excluded.fetched_at, expires_at = excluded.expires_at`,
		provider, key, body, db.Time(now), db.Time(now.Add(ttl)))
	return err
}

func (c *Cache) Prune(ctx context.Context, now time.Time) (int64, error) {
	res, err := c.DB.ExecContext(ctx, `DELETE FROM provider_cache WHERE expires_at <= ?`, db.Time(now))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// BodyKey makes a cache key for a POST: the endpoint plus a hash of the
// body (e.g. a GraphQL query and its variables).
func BodyKey(endpoint string, body []byte) string {
	sum := sha256.Sum256(body)
	return "POST " + endpoint + " " + hex.EncodeToString(sum[:12])
}

// State keeps small per-provider values (e.g. an access token) in the
// database, so they survive restarts. Values may be secret: never log
// them.
type State struct {
	DB *sql.DB
}

// Get returns a value that hasn't expired.
func (s *State) Get(ctx context.Context, provider, key string, now time.Time) (string, bool, error) {
	var v string
	err := s.DB.QueryRowContext(ctx, `SELECT value FROM provider_state WHERE provider = ? AND key = ?
		AND (expires_at IS NULL OR expires_at > ?)`, provider, key, db.Time(now)).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return v, err == nil, err
}

// Set stores a value until expires (zero: no expiry).
func (s *State) Set(ctx context.Context, provider, key, value string, expires time.Time) error {
	var exp any
	if !expires.IsZero() {
		exp = db.Time(expires)
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO provider_state (provider, key, value, expires_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (provider, key) DO UPDATE SET value = excluded.value, expires_at = excluded.expires_at`,
		provider, key, value, exp)
	return err
}

func (s *State) Delete(ctx context.Context, provider, key string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM provider_state WHERE provider = ? AND key = ?`, provider, key)
	return err
}
