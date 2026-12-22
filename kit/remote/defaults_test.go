package remote

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/web"
	"github.com/mechie/butaca/kit/oauth"
)

func TestDefaults(t *testing.T) {
	t.Parallel()
	// The design's numbers (docs/research/mcp.md).
	if DefaultLimits != (Limits{PerGrant: 60, PerUser: 120, UserConcurrency: 1, Concurrency: 2, Wait: 15 * time.Second,
		Run: 35 * time.Second, Token: 60, Register: 10, FailedAuth: 120}) {
		t.Errorf("DefaultLimits %+v", DefaultLimits)
	}
	auth, err := oauth.New(oauth.Config{App: web.OAuthApp, Issuer: mcpURL, AppURL: appURL, RedirectURIs: []string{callback}})
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(Config{OAuth: auth})
	if h.Limits != DefaultLimits || h.Timeout != 10*time.Second || h.Now == nil || h.origin != mcpURL {
		t.Errorf("defaults %+v", h.Config)
	}
	set := Limits{PerGrant: 1}
	h = newHandler(Config{OAuth: auth, Limits: set, Timeout: time.Second})
	if h.Limits != set || h.Timeout != time.Second {
		t.Errorf("set %+v", h.Config)
	}
}

func TestLimiterRetry(t *testing.T) {
	t.Parallel()
	c := &clock{t: time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)}
	l := newLimiter(120, time.Minute, c.Now) // two a second
	for i := range 120 {
		if ok, _ := l.allow("k"); !ok {
			t.Fatalf("call %d refused", i)
		}
	}
	if ok, retry := l.allow("k"); ok || retry != 500*time.Millisecond {
		t.Errorf("empty: %v, retry %s", ok, retry)
	}
	c.advance(250 * time.Millisecond)
	if ok, retry := l.allow("k"); ok || retry != 250*time.Millisecond {
		t.Errorf("half a token: %v, retry %s", ok, retry)
	}
	if ok, _ := l.allow("other"); !ok {
		t.Error("another key shares the bucket")
	}
	c.advance(250 * time.Millisecond)
	if ok, _ := l.allow("k"); !ok {
		t.Error("a token refilled")
	}
	// It refills to its burst, no further.
	c.advance(time.Hour)
	for i := range 120 {
		if ok, _ := l.allow("k"); !ok {
			t.Fatalf("after an hour, call %d refused", i)
		}
	}
	if ok, _ := l.allow("k"); ok {
		t.Error("the bucket held more than its burst")
	}
}

func TestRetryAfter(t *testing.T) {
	t.Parallel()
	for retry, want := range map[time.Duration]string{0: "1", 500 * time.Millisecond: "1", 1500 * time.Millisecond: "2", time.Minute: "61"} {
		w := httptest.NewRecorder()
		tooMany(w, retry)
		if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != want {
			t.Errorf("%s: %d, Retry-After %q", retry, w.Code, w.Header().Get("Retry-After"))
		}
	}
}

// Each request is logged once with the status it got, whether the
// handler set it, wrote a body without it, or wrote nothing.
func TestLogRequests(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		h    http.HandlerFunc
		want int
	}{
		"not found": {func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusNotFound) }, http.StatusNotFound},
		"twice": {func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTeapot)
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte("x"))
		}, http.StatusTeapot},
		"body only": {func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte("x"))
			w.WriteHeader(http.StatusNotFound)
		}, http.StatusOK},
		"nothing": {func(w http.ResponseWriter, r *http.Request) {}, http.StatusOK},
	} {
		var logs bytes.Buffer
		h := logRequests(slog.New(slog.NewJSONHandler(&logs, nil)), c.h)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/x?access_token=secret", nil))
		var line struct {
			Msg, Method, Path string
			Status            int
		}
		if err := json.Unmarshal(logs.Bytes(), &line); err != nil || strings.Count(logs.String(), "\n") != 1 {
			t.Fatalf("%s: log %s", name, logs.String())
		}
		if line.Msg != "mcp request" || line.Method != http.MethodPost || line.Path != "/x" || line.Status != c.want ||
			strings.Contains(logs.String(), "secret") {
			t.Errorf("%s: log %s", name, logs.String())
		}
	}
	rec := &statusRecorder{ResponseWriter: httptest.NewRecorder()}
	if rec.Unwrap() == nil {
		t.Error("Unwrap")
	}
}
