package web

import (
	"bytes"
	"database/sql"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/pid"
)

func newTest(t *testing.T, allowed ...string) (http.Handler, *bytes.Buffer) {
	t.Helper()
	h, logs, _ := newTestIDs(t, allowed...)
	return h, logs
}

// newTestIDs is newTest, with the codec of the app's opaque IDs.
func newTestIDs(t *testing.T, allowed ...string) (http.Handler, *bytes.Buffer, *pid.Codec) {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(t.Context(), d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	now := func() time.Time { return time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC) }
	ids := testIDs(t, d)
	return New(Config{DB: d, AllowedLogins: allowed, Log: log, Version: "test", Now: now, IDs: ids}), &logs, ids
}

func testIDs(t *testing.T, d *sql.DB) *pid.Codec {
	t.Helper()
	ids, err := pid.Load(t.Context(), d)
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

type req struct {
	method, path string
	hdr          map[string]string
}

func do(h http.Handler, r req) *httptest.ResponseRecorder {
	if r.method == "" {
		r.method = http.MethodGet
	}
	hr := httptest.NewRequest(r.method, "https://butaca.example.ts.net:8444"+r.path, nil)
	for k, v := range r.hdr {
		hr.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, hr)
	return w
}

func body(w *httptest.ResponseRecorder) string {
	b, _ := io.ReadAll(w.Result().Body)
	return string(b)
}

const alex = "alex@example.com"

func TestIdentity(t *testing.T) {
	h, logs := newTest(t, alex, " sam@github ")
	cases := []struct {
		name  string
		login string
		want  int
	}{
		{"no header", "", http.StatusForbidden},
		{"allowed", alex, http.StatusOK},
		{"allowed, other case", "Alex@Example.com", http.StatusOK},
		{"allowed, trimmed entry", "sam@github", http.StatusOK},
		{"not allowed", "mallory@example.com", http.StatusForbidden},
	}
	for _, c := range cases {
		r := req{path: "/"}
		if c.login != "" {
			r.hdr = map[string]string{loginHeader: c.login}
		}
		if got := do(h, r).Code; got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
	if !strings.Contains(logs.String(), `"login":"mallory@example.com"`) {
		t.Error("refused login not logged")
	}
}

func TestEmptyAllowListRefusesEveryone(t *testing.T) {
	h, _ := newTest(t)
	if got := do(h, req{path: "/", hdr: map[string]string{loginHeader: alex}}).Code; got != http.StatusForbidden {
		t.Errorf("got %d", got)
	}
}

func TestIndexShowsIdentity(t *testing.T) {
	h, _ := newTest(t, alex)
	w := do(h, req{path: "/settings", hdr: map[string]string{
		loginHeader: alex,
		nameHeader:  "=?utf-8?q?Alex_Mart=C3=AD?=",
	}})
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	b := body(w)
	for _, want := range []string{alex, "Alex Martí"} {
		if !strings.Contains(b, want) {
			t.Errorf("page lacks %q:\n%s", want, b)
		}
	}
}

func TestIndexEscapesName(t *testing.T) {
	h, _ := newTest(t, alex)
	b := body(do(h, req{path: "/", hdr: map[string]string{loginHeader: alex, nameHeader: "<script>x</script>"}}))
	if strings.Contains(b, "<script>") {
		t.Error("name not escaped")
	}
}

func TestHealthz(t *testing.T) {
	h, _ := newTest(t) // no logins allowed: healthz must not need one
	w := do(h, req{path: "/healthz"})
	if w.Code != http.StatusOK || body(w) != "ok\n" {
		t.Errorf("got %d %q", w.Code, body(w))
	}
}

func TestHealthzDatabaseDown(t *testing.T) {
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	h := New(Config{DB: d, Log: slog.New(slog.DiscardHandler)}) // healthz needs no IDs
	if got := do(h, req{path: "/healthz"}).Code; got != http.StatusServiceUnavailable {
		t.Errorf("got %d", got)
	}
}

func TestSecurityHeaders(t *testing.T) {
	h, _ := newTest(t, alex)
	for _, r := range []req{
		{path: "/", hdr: map[string]string{loginHeader: alex}},
		{path: "/"}, // 403
		{path: "/healthz"},
		{path: "/static/app.css", hdr: map[string]string{loginHeader: alex}},
		{path: "/nope", hdr: map[string]string{loginHeader: alex}},
	} {
		w := do(h, r)
		if got := w.Header().Get("Content-Security-Policy"); got != contentSecurityPolicy {
			t.Errorf("%s (%d): CSP %q", r.path, w.Code, got)
		}
		if got := w.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s: nosniff %q", r.path, got)
		}
		if got := w.Header().Get("Cross-Origin-Resource-Policy"); got != "same-origin" {
			t.Errorf("%s: CORP %q", r.path, got)
		}
	}
}

func TestStaticNeedsIdentity(t *testing.T) {
	h, _ := newTest(t, alex)
	if got := do(h, req{path: "/static/app.css"}).Code; got != http.StatusForbidden {
		t.Errorf("without identity: %d", got)
	}
	w := do(h, req{path: "/static/app.css", hdr: map[string]string{loginHeader: alex}})
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") {
		t.Errorf("with identity: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
}

func TestCrossOriginProtection(t *testing.T) {
	h, _ := newTest(t, alex)
	cases := []struct {
		name string
		hdr  map[string]string
		want int
	}{
		// POST / isn't routed, so a request that gets past the check is a 404.
		{"same-origin", map[string]string{"Sec-Fetch-Site": "same-origin"}, http.StatusNotFound},
		{"cross-site", map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"}, http.StatusForbidden},
		{"same-site, other port", map[string]string{"Sec-Fetch-Site": "same-site", "Origin": "https://butaca.example.ts.net"}, http.StatusForbidden},
	}
	for _, c := range cases {
		c.hdr[loginHeader] = alex
		if got := do(h, req{method: http.MethodPost, path: "/", hdr: c.hdr}).Code; got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

func TestLogsOnlyLogin(t *testing.T) {
	h, logs := newTest(t, alex)
	do(h, req{path: "/?q=secret-query", hdr: map[string]string{
		loginHeader:     alex,
		"Cookie":        "session=secret-cookie",
		"Authorization": "Bearer secret-token",
	}})
	out := logs.String()
	for _, secret := range []string{"secret-query", "secret-cookie", "secret-token"} {
		if strings.Contains(out, secret) {
			t.Errorf("log contains %s:\n%s", secret, out)
		}
	}
	if !strings.Contains(out, `"login":"`+alex+`"`) {
		t.Errorf("log lacks login:\n%s", out)
	}
}

func TestSeeOtherStaysOnSite(t *testing.T) {
	for to, want := range map[string]string{
		"/entries/7?edit=1":     "/entries/7?edit=1",
		"/settings#steam":       "/settings#steam",
		"//evil.example":        "/",
		`/\evil.example`:        "/",
		"/\t/evil.example":      "/",
		"https://evil.example/": "/",
		"":                      "/",
	} {
		w := httptest.NewRecorder()
		seeOther(w, httptest.NewRequest(http.MethodPost, "/x", nil), to)
		if got := w.Header().Get("Location"); w.Code != http.StatusSeeOther || got != want {
			t.Errorf("%q: %d to %q, want %q", to, w.Code, got, want)
		}
	}
}

// A failure inside the app logs its cause and shows the browser only the
// 500 page: no SQL, paths or other internals.
func TestServerErrorHidesCause(t *testing.T) {
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Migrate(t.Context(), d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))
	h := New(Config{DB: d, IDs: testIDs(t, d), AllowedLogins: []string{alex}, Log: log, Version: "test"})
	d.Close()
	w := do(h, req{path: "/library", hdr: map[string]string{loginHeader: alex}})
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("with the database gone: %d", w.Code)
	}
	contains(t, "500 page", w.Body.String(), `class="art"`, "Error 500", "Something went wrong", `<a class="button primary" href="/library">Try again</a>`)
	lacks(t, "500 page", w.Body.String(), "database", "sql")
	if !strings.Contains(logs.String(), "database is closed") {
		t.Errorf("the log lacks the cause:\n%s", logs.String())
	}
	// Asking again is only offered where it's safe, and never off the site.
	w = do(h, req{method: http.MethodPost, path: "/library", hdr: map[string]string{loginHeader: alex}})
	contains(t, "after a POST", w.Body.String(), `<a class="button primary" href="/">Home</a>`)
	w = httptest.NewRecorder()
	s := &server{Config: Config{Log: slog.New(slog.DiscardHandler)}}
	s.serverError(w, &http.Request{Method: http.MethodGet, URL: &url.URL{Path: "//example.com/x"}}, errors.New("x"))
	contains(t, "a path that reads as another site", w.Body.String(), `<a class="button primary" href="/">Home</a>`)
}

// When the error page itself can't be drawn, or the response is already
// under way, a failure still gets a plain 500 rather than failing again.
func TestServerErrorFallsBack(t *testing.T) {
	c := newClient(t)
	s := &server{Config: Config{Log: slog.New(slog.DiscardHandler)}}
	plain := func(what string, w *httptest.ResponseRecorder) {
		t.Helper()
		if body := w.Body.String(); w.Code != http.StatusInternalServerError || !strings.HasSuffix(body, "Internal Server Error\n") || strings.Contains(body, "<html") {
			t.Errorf("%s: %d %q", what, w.Code, body)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/library", nil)

	started := httptest.NewRecorder()
	rec := &statusRecorder{ResponseWriter: started}
	rec.WriteHeader(http.StatusInternalServerError)
	s.serverError(rec, r, errors.New("late"))
	plain("a response under way", started)

	good := pages["error"]
	pages["error"] = template.Must(template.New("layout").Parse(`{{template "missing"}}`))
	t.Cleanup(func() { pages["error"] = good })
	w := httptest.NewRecorder()
	s.serverError(w, r, errors.New("first"))
	plain("a broken error page", w)
	if w := c.req(http.MethodGet, "/nope", nil); w.Code != http.StatusInternalServerError {
		t.Errorf("a 404 with a broken error page: %d", w.Code)
	} else {
		plain("a 404 with a broken error page", w)
	}
}
