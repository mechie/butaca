package provider

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	_ "github.com/mechie/butaca/internal/provider/providertest" // a test's server closing breaks no other's request
)

// fakeClock advances only when the client sleeps.
type fakeClock struct {
	now   time.Time
	slept []time.Duration
}

func (f *fakeClock) Now() time.Time { return f.now }
func (f *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	f.slept = append(f.slept, d)
	f.now = f.now.Add(d)
	return ctx.Err()
}

func newCache(t *testing.T) *Cache {
	t.Helper()
	d := dbtest.Migrated(t)
	return &Cache{DB: d}
}

func testClient(t *testing.T, lim Limits, cache *Cache) (*Client, *fakeClock) {
	clock := &fakeClock{now: time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)}
	c := NewClient("test", "Butaca/test", lim, cache, slog.New(slog.DiscardHandler))
	c.Now, c.Sleep = clock.Now, clock.Sleep
	return c, clock
}

func TestCacheAndPacing(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("User-Agent") != "Butaca/test" {
			t.Errorf("User-Agent %q", r.Header.Get("User-Agent"))
		}
		w.Write([]byte(r.URL.Query().Get("q")))
	}))
	defer srv.Close()
	c, clock := testClient(t, Limits{Interval: 250 * time.Millisecond}, newCache(t))
	ctx := t.Context()

	get := func(q string) string {
		t.Helper()
		b, err := c.Do(ctx, Request{URL: srv.URL + "?q=" + q, CacheKey: "q=" + q, TTL: time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if get("a") != "a" {
		t.Fatal("wrong body")
	}
	if get("a") != "a" {
		t.Fatal("wrong cached body")
	}
	if hits.Load() != 1 {
		t.Errorf("cached request hit the server %d times", hits.Load())
	}
	if b, err := c.Do(Fresh(ctx), Request{URL: srv.URL + "?q=a", CacheKey: "q=a", TTL: time.Hour}); err != nil || string(b) != "a" || hits.Load() != 2 {
		t.Errorf("Fresh didn't skip the cache: %q %v, %d hits", b, err, hits.Load())
	}
	hits.Store(1)
	get("b")
	if len(clock.slept) != 2 || clock.slept[1] != 250*time.Millisecond {
		t.Errorf("pacing slept %v", clock.slept)
	}
	// Expired entries are fetched again and pruned.
	clock.now = clock.now.Add(2 * time.Hour)
	get("a")
	if hits.Load() != 3 {
		t.Errorf("expired entry not refetched: %d hits", hits.Load())
	}
	n, err := c.Cache.Prune(ctx, clock.now)
	if err != nil || n != 1 {
		t.Errorf("pruned %d, %v", n, err)
	}
}

// A cache that can't be read is skipped, not a failed request.
func TestCacheReadErrorFetches(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	}))
	defer srv.Close()
	cache := newCache(t)
	if _, err := cache.DB.ExecContext(t.Context(), `DROP TABLE provider_cache`); err != nil {
		t.Fatal(err)
	}
	c, _ := testClient(t, Limits{}, cache)
	if b, err := c.Do(t.Context(), Request{URL: srv.URL, CacheKey: "k", TTL: time.Hour}); err != nil || string(b) != "ok" {
		t.Errorf("%q %v", b, err)
	}
}

func TestRetryAfter(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Write([]byte("ok"))
	}))
	defer srv.Close()
	c, clock := testClient(t, Limits{}, nil)
	b, err := c.Do(t.Context(), Request{URL: srv.URL})
	if err != nil || string(b) != "ok" {
		t.Fatalf("%q %v", b, err)
	}
	if len(clock.slept) != 1 || clock.slept[0] != 7*time.Second {
		t.Errorf("slept %v, want Retry-After's 7s", clock.slept)
	}
}

func TestRateLimitBeyondDeadline(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	c, clock := testClient(t, Limits{}, nil)
	clock.now = time.Now() // the deadline is on the real clock
	ctx, cancel := context.WithDeadline(t.Context(), clock.now.Add(10*time.Second))
	defer cancel()
	if _, err := c.Do(ctx, Request{URL: srv.URL}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("got %v", err)
	}
	// The pause holds the next request too.
	c.Do(t.Context(), Request{URL: srv.URL + "/other"})
	if len(clock.slept) == 0 || clock.slept[0] < 119*time.Second {
		t.Errorf("next request didn't wait out the pause: %v", clock.slept)
	}
}

// A failure we back off from (here a refused connection) isn't the
// provider asking us to wait: running out of time says what failed.
func TestBackoffBeyondDeadlineIsNoRateLimit(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	c, clock := testClient(t, Limits{}, nil)
	clock.now = time.Now()
	ctx, cancel := context.WithDeadline(t.Context(), clock.now.Add(10*time.Millisecond))
	defer cancel()
	_, err := c.Do(ctx, Request{URL: url})
	if err == nil || errors.Is(err, ErrRateLimited) {
		t.Fatalf("got %v, want the connection error", err)
	}
}

func TestBreaker(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/rejected" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	c, clock := testClient(t, Limits{}, nil)
	ctx := t.Context()
	// 404s and rejected requests don't count against the provider.
	for range 10 {
		if _, err := c.Do(ctx, Request{URL: srv.URL + "/missing"}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("404: %v", err)
		}
		if _, err := c.Do(ctx, Request{URL: srv.URL + "/rejected"}); !Rejected(err) {
			t.Fatalf("422: %v", err)
		}
	}
	for i := range breakAfter {
		var se *StatusError
		if _, err := c.Do(ctx, Request{URL: srv.URL}); !errors.As(err, &se) || se.Status != 403 {
			t.Fatalf("failure %d: %v", i, err)
		}
	}
	before := hits.Load()
	if _, err := c.Do(ctx, Request{URL: srv.URL}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("breaker open: %v", err)
	}
	if hits.Load() != before {
		t.Error("open breaker still called the provider")
	}
	if c.Status().BrokenUntil.IsZero() {
		t.Error("status doesn't show the breaker")
	}
	clock.now = clock.now.Add(breakFor + time.Second)
	if _, err := c.Do(ctx, Request{URL: srv.URL + "/missing"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("after the break: %v", err)
	}
}

func TestServerErrorsRetried(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Write([]byte("ok"))
	}))
	defer srv.Close()
	c, clock := testClient(t, Limits{}, nil)
	if b, err := c.Do(t.Context(), Request{URL: srv.URL}); err != nil || string(b) != "ok" {
		t.Fatalf("%q %v", b, err)
	}
	if len(clock.slept) != 2 || clock.slept[0] < firstBackoff || clock.slept[1] < 2*firstBackoff {
		t.Errorf("backoff %v", clock.slept)
	}
}

// A 202 is a queued request (BGG) when the client says so: retried, and
// the "come back later" body is never returned or cached.
func TestAcceptedRetried(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) < 2 {
			w.WriteHeader(http.StatusAccepted)
			w.Write([]byte("queued"))
			return
		}
		w.Write([]byte("ok"))
	}))
	defer srv.Close()
	cache := newCache(t)
	c, clock := testClient(t, Limits{}, cache)
	c.RetryAccepted = true
	req := Request{URL: srv.URL, CacheKey: "k", TTL: time.Hour}
	if b, err := c.Do(t.Context(), req); err != nil || string(b) != "ok" {
		t.Fatalf("%q %v", b, err)
	}
	if len(clock.slept) != 1 || clock.slept[0] < firstBackoff {
		t.Errorf("backoff %v", clock.slept)
	}
	// Without the option a 202 is a success, as before.
	hits.Store(0)
	plain, _ := testClient(t, Limits{}, nil)
	if b, err := plain.Do(t.Context(), Request{URL: srv.URL}); err != nil || string(b) != "queued" {
		t.Errorf("plain client: %q %v", b, err)
	}
}

// A body Check refuses is an error and stays out of the cache.
func TestCheckRefusesBody(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Write([]byte("error"))
			return
		}
		w.Write([]byte("ok"))
	}))
	defer srv.Close()
	c, _ := testClient(t, Limits{}, newCache(t))
	bad := errors.New("error document")
	req := Request{URL: srv.URL, CacheKey: "k", TTL: time.Hour, Check: func(b []byte) error {
		if string(b) == "error" {
			return bad
		}
		return nil
	}}
	if _, err := c.Do(t.Context(), req); !errors.Is(err, bad) {
		t.Fatalf("got %v", err)
	}
	for range 2 {
		if b, err := c.Do(t.Context(), req); err != nil || string(b) != "ok" {
			t.Fatalf("%q %v", b, err)
		}
	}
	if hits.Load() != 2 {
		t.Errorf("%d requests: the refused body was cached, or the good one wasn't", hits.Load())
	}
}

func TestJSON(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"n":` + r.URL.Query().Get("n") + `}`))
	}))
	defer srv.Close()
	c, _ := testClient(t, Limits{}, nil)
	var v struct{ N int }
	if b, err := c.JSON(t.Context(), Request{URL: srv.URL + "?n=7"}, &v); err != nil || v.N != 7 || string(b) != `{"n":7}` {
		t.Fatalf("%q %+v %v", b, v, err)
	}
	if _, err := c.JSON(t.Context(), Request{URL: srv.URL + "?n=x"}, &v); err == nil || !strings.HasPrefix(err.Error(), "test: ") {
		t.Errorf("bad body: %v", err)
	}
}

// An error page sent with HTTP 200 isn't cached: the next call asks again.
func TestJSONRefusesNonJSON(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Write([]byte("<html>Service busy</html>"))
			return
		}
		w.Write([]byte(`{"n":1}`))
	}))
	defer srv.Close()
	c, _ := testClient(t, Limits{}, newCache(t))
	req := Request{URL: srv.URL, CacheKey: "k", TTL: time.Hour}
	var v struct{ N int }
	if _, err := c.JSON(t.Context(), req, &v); err == nil {
		t.Fatal("HTML body decoded")
	}
	if _, err := c.JSON(t.Context(), req, &v); err != nil || v.N != 1 || hits.Load() != 2 {
		t.Errorf("%+v %v after %d requests", v, err, hits.Load())
	}
}

func TestErrorsHideQuery(t *testing.T) {
	t.Parallel()
	c, _ := testClient(t, Limits{}, nil)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	c.HTTP.Transport = failingTransport{}
	_, err := c.Do(ctx, Request{URL: "https://api.example.com/search?api_key=SECRET"})
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("error %v", err)
	}
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("connection refused")
}

func TestRetryAfterParsing(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	h := http.Header{}
	if retryAfter(h, now) != 0 {
		t.Error("empty header")
	}
	h.Set("Retry-After", now.Add(30*time.Second).Format(http.TimeFormat))
	if d := retryAfter(h, now); d != 30*time.Second {
		t.Errorf("HTTP date: %v", d)
	}
	h.Set("Retry-After", now.Add(-30*time.Second).Format(http.TimeFormat))
	if d := retryAfter(h, now); d != 0 {
		t.Errorf("past HTTP date: %v", d)
	}
	h = http.Header{}
	h.Set("X-RateLimit-Reset", strconv.FormatInt(now.Add(time.Minute).Unix(), 10))
	if d := retryAfter(h, now); d != time.Minute {
		t.Errorf("reset header: %v", d)
	}
}

func TestScrubEmail(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"Harbor Tales (private feed for someone@example.com)": "Harbor Tales",
		"Harbor Tales [someone@example.com]":                  "Harbor Tales",
		"Harbor Tales - private feed for someone@example.com": "Harbor Tales",
		"Harbor Tales: someone.else+tag@mail.example.org":     "Harbor Tales",
		"someone@example.com":                                 "",
		"Harbor Tales someone@example.com@relay.example.net":  "Harbor Tales",
		"someone@example.com: Harbor Tales":                   "Harbor Tales",
	} {
		if got, scrubbed := ScrubEmail(in); got != want || !scrubbed {
			t.Errorf("%q: %q, %v", in, got, scrubbed)
		}
	}
	for _, same := range []string{"Harbor Tales", "Meet @ Noon", "Harbor (the private feed)", "Q@A"} {
		if got, scrubbed := ScrubEmail(same); got != same || scrubbed {
			t.Errorf("%q: %q, %v", same, got, scrubbed)
		}
	}
}

func TestBodyLimit(t *testing.T) {
	t.Parallel()
	body := strings.Repeat("x", MaxBodyBytes+10)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/chunked" {
			w.(http.Flusher).Flush()
		} else {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		}
		w.Write([]byte(body))
	}))
	defer srv.Close()
	c, _ := testClient(t, Limits{}, nil)
	for _, path := range []string{"/", "/chunked"} {
		hits.Store(0)
		if _, err := c.Do(t.Context(), Request{URL: srv.URL + path}); !errors.Is(err, ErrTooLarge) || hits.Load() != 1 {
			t.Errorf("%s: %v after %d requests, want one ErrTooLarge", path, err, hits.Load())
		}
		if b, err := c.Do(t.Context(), Request{URL: srv.URL + path, MaxBytes: int64(len(body))}); err != nil || len(b) != len(body) {
			t.Errorf("%s, MaxBytes: %d bytes, %v", path, len(b), err)
		}
	}
	var seen []int64
	stop := errors.New("stop")
	_, err := c.Do(t.Context(), Request{URL: srv.URL, BeforeBody: func(n int64) error { seen = append(seen, n); return stop }})
	if !errors.Is(err, stop) || len(seen) != 1 || seen[0] != int64(len(body)) {
		t.Errorf("BeforeBody saw %v, Do returned %v", seen, err)
	}
}

func TestGraphQLErrorsNotCached(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Write([]byte(`{"errors":[{"message":"too complex"}]}`))
			return
		}
		w.Write([]byte(`{"data":{"n":1}}`))
	}))
	defer srv.Close()
	c, _ := testClient(t, Limits{}, newCache(t))
	var out struct{ N int }
	if _, err := GraphQL(t.Context(), c, srv.URL, nil, "{n}", nil, time.Hour, &out); err == nil || !strings.Contains(err.Error(), "too complex") {
		t.Fatalf("got %v", err)
	}
	for range 2 {
		if _, err := GraphQL(t.Context(), c, srv.URL, nil, "{n}", nil, time.Hour, &out); err != nil || out.N != 1 {
			t.Fatalf("%+v %v", out, err)
		}
	}
	if hits.Load() != 2 {
		t.Errorf("%d requests: the error was cached, or the answer wasn't", hits.Load())
	}
}

// With no User-Agent the client sends none of its own: in a browser,
// where a set one would make Open Library refuse the request's preflight.
func TestNoUserAgent(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ua := r.Header.Get("User-Agent"); !strings.HasPrefix(ua, "Go-http-client/") {
			t.Errorf("User-Agent %q, want Go's own", ua)
		}
	}))
	defer srv.Close()
	c, _ := testClient(t, Limits{}, nil)
	c.UserAgent = ""
	if _, err := c.Do(t.Context(), Request{URL: srv.URL}); err != nil {
		t.Fatal(err)
	}
}

// Shrink cuts a fresh body before it's cached, so the cache holds only
// what the caller keeps.
func TestShrinkBeforeCache(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte("keep+drop"))
	}))
	defer srv.Close()
	c, _ := testClient(t, Limits{}, newCache(t))
	req := Request{URL: srv.URL, CacheKey: "k", TTL: time.Hour, Shrink: func(b []byte) ([]byte, error) {
		return []byte(strings.TrimSuffix(string(b), "+drop")), nil
	}}
	for range 2 {
		if b, err := c.Do(t.Context(), req); err != nil || string(b) != "keep" {
			t.Fatalf("%q %v", b, err)
		}
	}
	if hits.Load() != 1 {
		t.Errorf("%d requests, want 1", hits.Load())
	}
	if b, ok, err := c.Cache.Get(t.Context(), "test", "k", c.Now()); err != nil || !ok || string(b) != "keep" {
		t.Errorf("cached %q %v %v", b, ok, err)
	}
}

func TestForbidden(t *testing.T) {
	for err, want := range map[error]bool{&StatusError{Status: http.StatusForbidden}: true, &StatusError{Status: http.StatusNotFound}: false, ErrNotFound: false} {
		if Forbidden(err) != want {
			t.Errorf("%v: forbidden %t", err, !want)
		}
	}
}

// Keys in a query and names in a path stay out of what's logged and kept.
func TestErrorsNameOnlyTheHost(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, url string
		fails     error
		want      string
	}{
		{"no connection", "https://api.example/u/alex/games?key=hunter2", errors.New("no route"), "test: Get api.example: no route"},
		{"a refused redirect", "https://api.example/u/alex?key=hunter2", ErrRefused, "test: Get api.example: request refused"},
		{"not a URL", "https://api.example/u/alex/%zz?key=hunter2", nil, `test: parse ?: invalid URL escape "%zz"`},
		{"a redirect that isn't a URL", "https://api.example/u/alex?key=hunter2", nil, "test: Get api.example: a redirect to nowhere"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var log strings.Builder
			cl, _ := testClient(t, Limits{}, nil)
			cl.Log = slog.New(slog.NewTextHandler(&log, nil))
			cl.HTTP = &http.Client{Transport: roundTripper(func(*http.Request) (*http.Response, error) {
				if c.fails != nil {
					return nil, c.fails
				}
				return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"/u/alex/%zz?key=hunter2"}}, Body: http.NoBody}, nil
			})}
			_, err := cl.Do(t.Context(), Request{URL: c.url})
			if err == nil || err.Error() != c.want || c.fails != nil && !errors.Is(err, c.fails) {
				t.Errorf("error %v, want %s", err, c.want)
			}
			if strings.Contains(log.String(), "alex") || strings.Contains(log.String(), "hunter2") || c.name == "no connection" && !strings.Contains(log.String(), "api.example: no route") {
				t.Errorf("logged %s", log.String())
			}
		})
	}
}
