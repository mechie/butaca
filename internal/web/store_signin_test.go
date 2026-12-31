package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/storesync"
)

// fakeSignIn is an account at a store that's signed in to on its own site,
// with one code, once.
type fakeSignIn struct {
	account   fakeAccount
	challenge string
	asked     int // times SignedIn was called
}

func (f *fakeSignIn) Service() string { return f.account.service }

func (f *fakeSignIn) Games(ctx context.Context, secret string, renewed func(string) error) ([]storesync.Game, error) {
	return f.account.Games(ctx, secret, renewed)
}

func (f *fakeSignIn) SignInURL(origin, state, challenge string) string {
	f.challenge = challenge
	return "https://store.example/?" + url.Values{"to": {origin}, "state": {state}}.Encode()
}

func (f *fakeSignIn) SignedIn(_ context.Context, code, verifier string) (storesync.Credentials, error) {
	f.asked++
	switch {
	case f.account.err != nil:
		return storesync.Credentials{}, f.account.err
	case code != "c0de" || sha256URL(verifier) != f.challenge:
		return storesync.Credentials{}, storesync.ErrInput
	}
	f.challenge = ""
	return storesync.Credentials{Name: "moss_lantern", Secret: "t0ken"}, nil
}

func TestStoreSignIn(t *testing.T) {
	t.Parallel()
	itch, epic := &fakeSignIn{account: fakeAccount{service: "itch"}}, &fakeSignIn{account: fakeAccount{service: "epic"}}
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	c := newApp(t, dbtest.Migrated(t), func(cfg *Config) {
		cfg.Now = func() time.Time { return now }
		cfg.Stores = &storesync.Syncer{Store: &store.Store{DB: cfg.DB}, Shared: &store.Shared{DB: cfg.DB}, Queue: &jobs.Queue{DB: cfg.DB},
			Accounts: []storesync.Account{itch, epic, &fakeAccount{service: "gog"}}, Log: cfg.Log, Now: cfg.Now}
	})
	const path = "/settings/stores/itch"
	start := func() string {
		t.Helper()
		w := c.req(http.MethodGet, path+"/sign-in", nil)
		to, err := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusSeeOther || err != nil || to.Host != "store.example" || to.Query().Get("to") != "https://butaca.example.ts.net" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("signing in: %d %s", w.Code, w.Header())
		}
		return to.Query().Get("state")
	}
	back := func(c *client, method string, kv ...string) *httptest.ResponseRecorder {
		return c.req(method, path+"/callback?"+form(kv...).Encode(), nil)
	}
	connected := func() bool { return strings.Contains(c.get(path), path+"/disconnect") }

	state := start()
	other := *c
	other.login = "robin@example.com"
	last := state[:len(state)-1] + map[bool]string{true: "b", false: "a"}[strings.HasSuffix(state, "a")]
	when := strings.Split(state, ".")
	refused := func(what string, w *httptest.ResponseRecorder, asked int) {
		t.Helper()
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Couldn&#39;t sign in. Try again.") {
			t.Errorf("%s: %d", what, w.Code)
		}
		if n := itch.asked + epic.asked; n != asked {
			t.Errorf("%s: the store was asked %d times", what, n)
		}
		itch.asked, epic.asked = 0, 0
	}
	refused("no state", back(c, http.MethodGet, "code", "c0de"), 0)
	refused("another proof", back(c, http.MethodGet, "code", "c0de", "state", last), 0)
	refused("another time", back(c, http.MethodGet, "code", "c0de", "state", when[0]+".9999999999."+when[2]), 0)
	refused("another user", back(&other, http.MethodGet, "code", "c0de", "state", state), 0)
	refused("another store's", c.req(http.MethodGet, "/settings/stores/epic/callback?"+form("code", "c0de", "state", state).Encode(), nil), 0)
	refused("no code", back(c, http.MethodGet, "state", state), 0)
	refused("another code", back(c, http.MethodGet, "code", "wrong", "state", state), 1)
	refused("declined, no state", back(c, http.MethodGet, "error", "access_denied"), 0)
	refused("declined, another proof", back(c, http.MethodGet, "error", "access_denied", "state", last), 0)
	for name, w := range map[string]*httptest.ResponseRecorder{
		"declined": back(c, http.MethodGet, "error", "access_denied", "state", state),
		"HEAD":     back(c, http.MethodHead, "code", "c0de", "state", state),
	} {
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != path {
			t.Errorf("%s: %d %s", name, w.Code, w.Header().Get("Location"))
		}
	}
	if connected() {
		t.Fatal("connected by none of those")
	}

	itch.account.err = errors.New("no route")
	if w := back(c, http.MethodGet, "code", "c0de", "state", state); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "itch.io isn&#39;t answering") {
		t.Errorf("no answer: %d", w.Code)
	}
	itch.account.err = nil

	now, itch.asked = now.Add(time.Hour), 0
	refused("an hour later", back(c, http.MethodGet, "code", "c0de", "state", state), 0)
	now = now.Add(-time.Second)
	if w := back(c, http.MethodGet, "code", "c0de", "state", state); w.Code != http.StatusSeeOther || w.Header().Get("Location") != path || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("signed in: %d %s", w.Code, w.Header())
	}
	if !connected() {
		t.Error("not connected")
	}
	if a, b := start(), start(); a == b {
		t.Error("two sign-ins with one state")
	}

	// Nothing typed connects it.
	if w := c.req(http.MethodPost, path, form("input", "s3cret-key")); w.Code != http.StatusNotFound {
		t.Errorf("typing a key: %d", w.Code)
	}

	// A store without one.
	lacks(t, "GOG", c.get("/settings/stores/gog"), "sign-in")
	for _, p := range []string{"/settings/stores/gog/sign-in", "/settings/stores/gog/callback?code=c0de&state=" + state, "/settings/stores/none/sign-in"} {
		if w := c.req(http.MethodGet, p, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
}

// A store that signed the user out offers its sign-in again, in place of a
// form.
func TestStoreSignedOutSignIn(t *testing.T) {
	t.Parallel()
	itch := &fakeSignIn{account: fakeAccount{service: "itch"}}
	var r *jobs.Runner
	c := newApp(t, dbtest.Migrated(t), func(cfg *Config) {
		cfg.Stores = &storesync.Syncer{Store: &store.Store{DB: cfg.DB}, Shared: &store.Shared{DB: cfg.DB}, Queue: &jobs.Queue{DB: cfg.DB},
			Accounts: []storesync.Account{itch}, Log: cfg.Log, Now: cfg.Now}
		r = &jobs.Runner{Queue: cfg.Stores.Queue, Handlers: cfg.Stores.Handlers(), Log: cfg.Log}
	})
	const path, connect = "/settings/stores/itch", `href="/settings/stores/itch/sign-in"`
	contains(t, "not connected", c.get(path), connect)
	contains(t, "Settings", c.get("/settings"), `class="title" href="`+path+`"`, `class="button small" `+connect)
	lacks(t, "not connected", c.get(path), `name="input"`)

	to, err := url.Parse(c.req(http.MethodGet, path+"/sign-in", nil).Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	c.req(http.MethodGet, path+"/callback?"+form("code", "c0de", "state", to.Query().Get("state")).Encode(), nil)
	runJobs(t, r)
	lacks(t, "connected", c.get(path), connect)
	itch.account.err = storesync.ErrSignedOut
	c.post(path+"/sync", nil)
	runJobs(t, r)
	for locale, gone := range map[string]string{"en": "You&#39;re signed out of itch.io", "ca": "No tens la sessió iniciada a itch.io"} {
		c.post("/settings", form("locale", locale))
		contains(t, locale, c.get(path), `role="alert">`+gone+"<", connect)
		contains(t, locale, c.get("/inbox"), gone)
		lacks(t, locale, c.get("/settings"), connect)
	}
}

func TestOwnOrigin(t *testing.T) {
	for _, tc := range []struct{ url, proto, host, want string }{
		{"http://127.0.0.1:8080/x", "", "", "http://127.0.0.1:8080"},
		{"http://butaca.example.ts.net/x", "https", "", "https://butaca.example.ts.net"},
		{"http://butaca.example.ts.net/x", "http", "", "http://butaca.example.ts.net"},
		{"https://butaca.example.ts.net:8443/x", "", "", "https://butaca.example.ts.net:8443"},
		{"http://localhost/x", "https", "butaca.example.ts.net", "https://butaca.example.ts.net"},
		{"http://localhost/x", "https", "butaca.example.ts.net:8443", "https://butaca.example.ts.net:8443"},
	} {
		r := httptest.NewRequest(http.MethodGet, tc.url, nil)
		if tc.proto != "" {
			r.Header.Set("X-Forwarded-Proto", tc.proto)
		}
		if tc.host != "" {
			r.Header.Set("X-Forwarded-Host", tc.host)
		}
		if got := ownOrigin(r); got != tc.want {
			t.Errorf("%s, forwarded from %q: %s", tc.url, tc.proto, got)
		}
	}
}
