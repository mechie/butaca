package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/fuzzy"
)

func TestClientDefaults(t *testing.T) {
	t.Parallel()
	c := NewClient("test", "", Limits{MaxInFlight: 3}, nil, nil)
	if c.HTTP.Timeout != 20*time.Second || cap(c.sem) != 3 {
		t.Errorf("timeout %v, %d in flight", c.HTTP.Timeout, cap(c.sem))
	}
	if c := NewClient("test", "", Limits{}, nil, nil); cap(c.sem) != 1 {
		t.Errorf("no MaxInFlight: %d in flight", cap(c.sem))
	}
}

func TestBackoff(t *testing.T) {
	t.Parallel()
	for attempt, base := range map[int]time.Duration{
		0: 2 * time.Second, 1: 4 * time.Second, 7: 256 * time.Second, 8: 5 * time.Minute, 64: 5 * time.Minute,
	} {
		for range 200 {
			if d := backoff(attempt); d < base || d > base+base/4 {
				t.Fatalf("backoff(%d) = %v, want %v plus up to a quarter", attempt, d, base)
			}
		}
	}
}

func TestSleepCtx(t *testing.T) {
	t.Parallel()
	if err := sleepCtx(t.Context(), 0); err != nil {
		t.Errorf("no wait: %v", err)
	}
	start := time.Now()
	if err := sleepCtx(t.Context(), 20*time.Millisecond); err != nil || time.Since(start) < 20*time.Millisecond {
		t.Errorf("a short wait: %v after %v", err, time.Since(start))
	}
	done, cancel := context.WithCancel(t.Context())
	cancel()
	if err := sleepCtx(done, 0); !errors.Is(err, context.Canceled) {
		t.Errorf("no wait, cancelled: %v", err)
	}
	if err := sleepCtx(done, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("a long wait, cancelled: %v", err)
	}
}

// statusServer answers each path with its status code, counting hits.
func statusServer(t *testing.T, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		switch r.URL.Path {
		case "/echo":
			b, _ := io.ReadAll(r.Body)
			fmt.Fprintf(w, "%s %s", r.Method, b)
		case "/300":
			w.WriteHeader(http.StatusMultipleChoices)
		case "/403":
			w.WriteHeader(http.StatusForbidden)
		case "/404":
			w.WriteHeader(http.StatusNotFound)
		case "/500":
			if n == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.Write([]byte("ok"))
		case "/503":
			if n == 1 {
				w.Header().Set("Retry-After", "7")
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Write([]byte("ok"))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestStatuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path  string
		hits  int32
		slept []time.Duration
		err   string
	}{
		{"/300", 1, nil, "test: HTTP 300"},
		{"/403", 1, nil, "test: HTTP 403"},
		{"/404", 1, nil, ErrNotFound.Error()},
		{"/500", 2, nil, ""}, // backoff: checked below
		{"/503", 2, []time.Duration{7 * time.Second}, ""},
	} {
		var hits atomic.Int32
		srv := statusServer(t, &hits)
		var log bytes.Buffer
		c, clock := testClient(t, Limits{}, nil)
		c.Log = slog.New(slog.NewTextHandler(&log, nil))
		_, err := c.Do(t.Context(), Request{URL: srv.URL + tc.path})
		if fmt.Sprint(err) != tc.err && (err != nil || tc.err != "") {
			t.Errorf("%s: %v, want %q", tc.path, err, tc.err)
		}
		if hits.Load() != tc.hits {
			t.Errorf("%s: %d requests, want %d", tc.path, hits.Load(), tc.hits)
		}
		switch tc.path {
		case "/500":
			if len(clock.slept) != 1 || clock.slept[0] < firstBackoff || !strings.Contains(log.String(), "msg=\"provider request failed, retrying\" provider=test err=\"test: HTTP 500\" wait=") ||
				!strings.Contains(log.String(), " attempt=1\n") {
				t.Errorf("%s: slept %v, log:\n%s", tc.path, clock.slept, log.String())
			}
		case "/503":
			if !strings.Contains(log.String(), `msg="provider asked to wait" provider=test wait=7s attempt=1`) {
				t.Errorf("%s: log:\n%s", tc.path, log.String())
			}
			fallthrough
		default:
			if fmt.Sprint(clock.slept) != fmt.Sprint(tc.slept) {
				t.Errorf("%s: slept %v, want %v", tc.path, clock.slept, tc.slept)
			}
		}
	}
}

func TestMethodAndBody(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := statusServer(t, &hits)
	c, _ := testClient(t, Limits{}, nil)
	for _, tc := range []struct {
		req  Request
		want string
	}{
		{Request{URL: srv.URL + "/echo"}, "GET "},
		{Request{Method: http.MethodPost, URL: srv.URL + "/echo", Body: []byte("q=1")}, "POST q=1"},
	} {
		if b, err := c.Do(t.Context(), tc.req); string(b) != tc.want || err != nil {
			t.Errorf("got %q %v, want %q", b, err, tc.want)
		}
	}
}

// roundTripper is a transport made of a function.
type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Requests that can't work are not retried: a malformed URL, one refused
// on the way, one whose context ended.
func TestNotRetried(t *testing.T) {
	t.Parallel()
	c, clock := testClient(t, Limits{}, nil)
	var log bytes.Buffer
	c.Log = slog.New(slog.NewTextHandler(&log, nil))
	var calls atomic.Int32
	c.HTTP.Transport = roundTripper(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, fmt.Errorf("blocked: %w", ErrRefused)
	})
	if _, err := c.Do(t.Context(), Request{URL: "http://[::1"}); err == nil || calls.Load() != 0 {
		t.Errorf("malformed URL: %v, %d calls", err, calls.Load())
	}
	if _, err := c.Do(t.Context(), Request{URL: "https://api.example.com/x?key=SECRET"}); !errors.Is(err, ErrRefused) || calls.Load() != 1 ||
		err.Error() != "test: Get api.example.com: blocked: request refused" {
		t.Errorf("refused: %v, %d calls", err, calls.Load())
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c.HTTP.Transport = roundTripper(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		cancel()
		return nil, errors.New("connection reset")
	})
	if _, err := c.Do(ctx, Request{URL: "https://api.example.com/x"}); !errors.Is(err, context.Canceled) || calls.Load() != 2 {
		t.Errorf("cancelled: %v, %d calls", err, calls.Load())
	}
	if len(clock.slept) != 0 || log.Len() != 0 {
		t.Errorf("waited %v before giving up, log:\n%s", clock.slept, log.String())
	}
}

func TestCacheConditions(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := statusServer(t, &hits)
	cache := newCache(t)
	var log bytes.Buffer
	c, clock := testClient(t, Limits{}, cache)
	c.Log = slog.New(slog.NewTextHandler(&log, nil))
	ctx := t.Context()
	keys := func() string {
		var ks []string
		rows, err := cache.DB.Query(`SELECT key FROM provider_cache ORDER BY key`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				t.Fatal(err)
			}
			ks = append(ks, k)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return strings.Join(ks, " ")
	}

	// No key: neither read nor written, even with a body under "".
	cache.Put(ctx, "test", "", []byte("stale"), clock.now, time.Hour)
	if b, _ := c.Do(ctx, Request{URL: srv.URL + "/echo", TTL: time.Hour}); string(b) != "GET " {
		t.Errorf("no key: %q", b)
	}
	// No TTL: not written.
	c.Do(ctx, Request{URL: srv.URL + "/echo", CacheKey: "no-ttl"})
	c.Do(ctx, Request{URL: srv.URL + "/echo", CacheKey: "kept", TTL: time.Hour})
	if got := keys(); got != " kept" {
		t.Errorf("cache keys %q", got)
	}
	if strings.Contains(log.String(), "cache") {
		t.Errorf("log:\n%s", log.String())
	}

	// No cache at all: nothing to read or write.
	c.Cache = nil
	if b, err := c.Do(ctx, Request{URL: srv.URL + "/echo", CacheKey: "kept", TTL: time.Hour}); string(b) != "GET " || err != nil {
		t.Errorf("no cache: %q %v", b, err)
	}
}

func TestCachedGraphQL(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(`{"data":{"n":1}}`))
	}))
	defer srv.Close()
	c, _ := testClient(t, Limits{}, newCache(t))
	ctx := t.Context()
	type answer struct{ N int }

	// The second call comes from the cache, decoded all the same.
	for i := range 2 {
		var out answer
		if data, err := GraphQL(ctx, c, srv.URL, nil, "{n}", nil, time.Hour, &out); err != nil || out.N != 1 || string(data) != `{"n":1}` {
			t.Errorf("call %d: %+v %s %v", i, out, data, err)
		}
	}
	if hits.Load() != 1 {
		t.Errorf("%d requests", hits.Load())
	}

	var out answer
	if ok, err := CachedGraphQL(ctx, c, srv.URL, "{n}", nil, &out); !ok || err != nil || out.N != 1 {
		t.Errorf("cached: %v %v %+v", ok, err, out)
	}
	for name, ctx := range map[string]context.Context{"fresh": Fresh(ctx), "other query": ctx} {
		query := "{n}"
		if name == "other query" {
			query = "{m}"
		}
		if ok, err := CachedGraphQL(ctx, c, srv.URL, query, nil, &out); ok || err != nil {
			t.Errorf("%s: %v %v", name, ok, err)
		}
	}

	// A batch's part, cached as GraphQL would cache it.
	vars := map[string]any{"id": 7}
	if err := CacheGraphQL(ctx, c, srv.URL, "{part}", vars, json.RawMessage(`{"n":7}`), time.Hour); err != nil {
		t.Fatal(err)
	}
	if ok, err := CachedGraphQL(ctx, c, srv.URL, "{part}", vars, &out); !ok || err != nil || out.N != 7 {
		t.Errorf("a cached part: %v %v %+v", ok, err, out)
	}
	// Data that doesn't decode into out is no answer.
	CacheGraphQL(ctx, c, srv.URL, "{bad}", nil, json.RawMessage(`"seven"`), time.Hour)
	if ok, err := CachedGraphQL(ctx, c, srv.URL, "{bad}", nil, &out); ok || err != nil {
		t.Errorf("undecodable: %v %v", ok, err)
	}
	// No TTL, or no cache: nothing stored.
	CacheGraphQL(ctx, c, srv.URL, "{brief}", nil, json.RawMessage(`{"n":2}`), 0)
	var rows int
	if err := c.Cache.DB.QueryRow(`SELECT count(*) FROM provider_cache WHERE CAST(body AS TEXT) LIKE '%"n":2%'`).Scan(&rows); err != nil || rows != 0 {
		t.Errorf("stored with no TTL: %d rows, %v", rows, err)
	}
	c.Cache = nil
	if err := CacheGraphQL(ctx, c, srv.URL, "{n}", nil, json.RawMessage(`{"n":2}`), time.Hour); err != nil {
		t.Error(err)
	}
	if ok, err := CachedGraphQL(ctx, c, srv.URL, "{n}", nil, &out); ok || err != nil {
		t.Errorf("no cache: %v %v", ok, err)
	}
}

func TestState(t *testing.T) {
	t.Parallel()
	s := &State{DB: dbtest.Migrated(t)}
	ctx := t.Context()
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	s.Set(ctx, "test", "token", "abc", now.Add(time.Hour))
	s.Set(ctx, "test", "forever", "xyz", time.Time{})
	for _, tc := range []struct {
		key  string
		at   time.Time
		want string
	}{
		{"token", now, "abc"}, {"token", now.Add(time.Hour), ""}, {"forever", now.AddDate(10, 0, 0), "xyz"}, {"none", now, ""},
	} {
		if v, ok, err := s.Get(ctx, "test", tc.key, tc.at); v != tc.want || ok != (tc.want != "") || err != nil {
			t.Errorf("%s at %v: %q %v %v", tc.key, tc.at, v, ok, err)
		}
	}
	s.Delete(ctx, "test", "forever")
	if _, ok, _ := s.Get(ctx, "test", "forever", now); ok {
		t.Error("deleted value still there")
	}
	s.DB.Close()
	if _, ok, err := s.Get(ctx, "test", "token", now); ok || err == nil {
		t.Errorf("closed database: %v %v", ok, err)
	}
}

func TestWorkTitlesAndPages(t *testing.T) {
	t.Parallel()
	w := &Work{Title: "The Long Orbit", OriginalTitle: "L'òrbita llarga", Titles: map[string]string{"ca": "L'òrbita llarga"}}
	if got := w.TitleIn("ca"); got != "L'òrbita llarga" {
		t.Errorf("TitleIn(ca) = %q", got)
	}
	if got := w.TitleIn("en"); got != "The Long Orbit" {
		t.Errorf("TitleIn(en) = %q", got)
	}
	if got := w.OtherTitlesIn("ca"); fmt.Sprint(got) != "[The Long Orbit]" {
		t.Errorf("OtherTitlesIn(ca) = %q", got)
	}
	if got := (&Work{Title: "Salt"}).OtherTitlesIn("en"); len(got) != 0 {
		t.Errorf("one title: %q", got)
	}

	for in, want := range map[string]fuzzy.Date{"2024-03-08T10:00:00Z": "2024-03-08", "2024-03-08": "2024-03-08", "2024": "2024", "soon": ""} {
		if got := Date(in); got != want {
			t.Errorf("Date(%q) = %q, want %q", in, got, want)
		}
	}

	page := func(typ, id string) string { return typ + "/" + id }
	ids := map[string]any{"test": float64(42)}
	for _, tc := range []struct {
		info Info
		ids  map[string]any
		want string
	}{
		{Info{ID: "test", Page: page}, ids, "movie/42"},
		{Info{ID: "test", Page: page}, map[string]any{}, ""},
		{Info{ID: "test"}, ids, ""},
		{Info{ID: "test", Page: page, StoredPage: func(string, map[string]any) string { return "stored" }}, ids, "stored"},
	} {
		if got := tc.info.WorkPage("movie", tc.ids); got != tc.want {
			t.Errorf("WorkPage = %q, want %q", got, tc.want)
		}
	}

	u := SiteURL{Path: "/book/42/"}
	if u.Seg(0) != "book" || u.Seg(1) != "42" || u.Seg(2) != "" {
		t.Errorf("segments %q %q %q", u.Seg(0), u.Seg(1), u.Seg(2))
	}
}

// A body whose size is announced is read into one buffer of that size,
// not one grown to up to twice it.
func TestReadBodyInPlace(t *testing.T) {
	t.Parallel()
	const n = 5 << 20
	b, err := readBody(&http.Response{ContentLength: n, Body: io.NopCloser(io.LimitReader(zeros{}, n))}, 0)
	if err != nil || len(b) != n || cap(b) > n+n/100 {
		t.Errorf("%d bytes in a buffer of %d, %v", len(b), cap(b), err)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }
