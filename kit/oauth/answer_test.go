package oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
)

// A request is answered once, allowed or denied: the consent page gone
// back to, or sent again, can't answer it again either way.
func TestAnswerOnce(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	if _, err := d.Exec(`INSERT INTO users (id, display_name, auth_subject) VALUES (1, 'Alex', 'alex@example.com'), (2, 'Robin', 'robin@example.com');
		INSERT INTO oauth_clients (id, name, redirect_uris, created_at) VALUES ('c1', 'Claude', '["https://claude.ai/api/mcp/auth_callback"]', '2026-10-24T11:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	s, err := New(Config{App: butaca, DB: d, Issuer: "https://butaca-mcp.example.ts.net", AppURL: "https://butaca.example.ts.net",
		RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback"}, AllowedLogins: []string{"alex@example.com"},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	request := func(c byte) *AuthRequest {
		return &AuthRequest{Client: Client{ID: "c1"}, RedirectURI: "https://claude.ai/api/mcp/auth_callback",
			CodeChallenge: strings.Repeat(string(c), 43), Resource: s.Resource()}
	}
	answer := func(name string, user int64, a *AuthRequest, want Answer) {
		t.Helper()
		if got, err := s.Answered(t.Context(), user, a); err != nil || got != want {
			t.Errorf("%s: %v, %v; want %v", name, got, err, want)
		}
	}

	denied, allowed := request('d'), request('a')
	answer("before an answer", 1, denied, Unanswered)
	if err := s.Decline(t.Context(), 1, denied); err != nil {
		t.Fatal(err)
	}
	answer("denied", 1, denied, Declined)
	answer("denied, as another user", 2, denied, Unanswered)
	if err := s.Decline(t.Context(), 1, denied); !errors.Is(err, ErrAnswered) {
		t.Errorf("denying twice: %v", err)
	}
	if _, err := s.IssueCode(t.Context(), 1, denied, Year, false); !errors.Is(err, ErrAnswered) {
		t.Errorf("allowing after denying: %v", err)
	}
	// The denial grants nothing and is already over: there is no code to
	// redeem, and nothing for the client to wait for.
	var scope, expires string
	if err := d.QueryRow(`SELECT scope, expires_at FROM oauth_codes WHERE code_challenge = ?`, denied.CodeChallenge).Scan(&scope, &expires); err != nil {
		t.Fatal(err)
	}
	if scope != "" || expires != ts(now) {
		t.Errorf("the denial's row: scope %q, expires %s", scope, expires)
	}

	if _, err := s.IssueCode(t.Context(), 1, allowed, Year, false); err != nil {
		t.Fatal(err)
	}
	answer("allowed", 1, allowed, Allowed)
	if err := s.Decline(t.Context(), 1, allowed); !errors.Is(err, ErrAnswered) {
		t.Errorf("denying after allowing: %v", err)
	}
	answer("allowed, then denied", 1, allowed, Allowed)

	// Were a denial's code ever known, it still wouldn't redeem.
	verifier := strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	if _, err := d.Exec(`INSERT INTO oauth_codes (hash, client_id, user_id, redirect_uri, code_challenge, scope, resource, lifetime, expires_at)
		VALUES (?, 'c1', 1, 'https://claude.ai/api/mcp/auth_callback', ?, '', ?, '1y', ?)`,
		hashSecret("butaca_c_known"), base64.RawURLEncoding.EncodeToString(sum[:]), s.Resource(), ts(now.Add(time.Minute))); err != nil {
		t.Fatal(err)
	}
	if _, e := s.exchangeCode(t.Context(), "c1", url.Values{"code": {"butaca_c_known"}, "redirect_uri": {"https://claude.ai/api/mcp/auth_callback"},
		"code_verifier": {verifier}}); e == nil || e.code != "invalid_grant" {
		t.Errorf("a denial's code redeemed: %+v", e)
	}

	// An allowed code redeems for the minute the docs give it, and not
	// from then.
	exchange := func(c byte, after time.Duration) *tokenError {
		t.Helper()
		verifier := strings.Repeat(string(c), 50)
		sum := sha256.Sum256([]byte(verifier))
		a := request('x')
		a.CodeChallenge = base64.RawURLEncoding.EncodeToString(sum[:])
		to, err := s.IssueCode(t.Context(), 1, a, Year, false)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(to)
		if err != nil {
			t.Fatal(err)
		}
		code := u.Query().Get("code")
		was := now
		now = now.Add(after)
		defer func() { now = was }()
		_, e := s.exchangeCode(t.Context(), "c1", url.Values{"code": {code}, "redirect_uri": {a.RedirectURI}, "code_verifier": {verifier}})
		return e
	}
	if e := exchange('i', 59*time.Second); e != nil {
		t.Errorf("a code a second before it expires: %+v", e)
	}
	if e := exchange('j', CodeTTL); e == nil || e.code != "invalid_grant" {
		t.Errorf("a code once it expires: %+v", e)
	}

	d.Close()
	if _, err := s.Answered(t.Context(), 1, request('x')); err == nil {
		t.Error("Answered with the database closed: no error")
	}
	if err := s.Decline(t.Context(), 1, request('x')); err == nil || errors.Is(err, ErrAnswered) {
		t.Errorf("Decline with the database closed: %v", err)
	}
}

// The consent page's time to answer runs from when it was first shown,
// as only this run of the server can sign it.
func TestRequestStarted(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
	cfg := Config{App: butaca, Issuer: "https://butaca-mcp.example.ts.net", AppURL: "https://butaca.example.ts.net",
		RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback"}, Now: func() time.Time { return now }}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	restarted, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a := &AuthRequest{Client: Client{ID: "c1"}, RedirectURI: "https://claude.ai/api/mcp/auth_callback", CodeChallenge: strings.Repeat("a", 43), Resource: s.Resource()}
	u, err := url.Parse(s.StartedURL("/oauth/authorize", a))
	if err != nil || u.Path != "/oauth/authorize" {
		t.Fatalf("started URL %v: %v", u, err)
	}
	for k, v := range a.Fields() {
		if u.Query().Get(k) != v[0] {
			t.Errorf("started URL: %s is %q, want %q", k, u.Query().Get(k), v[0])
		}
	}
	a.Started = u.Query().Get("started")
	if a.Fields().Get("started") != a.Started {
		t.Error("the form doesn't post the time back")
	}
	start := now
	for _, c := range []struct {
		name    string
		at      time.Time
		s       *Server
		started string
		want    bool
	}{
		{"just shown", start, s, a.Started, false},
		{"a second left", start.Add(RequestTTL - time.Second), s, a.Started, false},
		{"over", start.Add(RequestTTL), s, a.Started, true},
		{"after a restart", start, restarted, a.Started, true},
		{"not stamped", start, s, "", true},
		{"no signature", start, s, strconv.FormatInt(start.Unix(), 10), true},
		{"not a time", start, s, "soon." + strings.SplitN(a.Started, ".", 2)[1], true},
	} {
		now = c.at
		b := *a
		b.Started = c.started
		if got := c.s.Expired(&b); got != c.want {
			t.Errorf("%s: expired %v", c.name, got)
		}
	}
	now = start
	other := *a
	other.CodeChallenge = strings.Repeat("b", 43)
	if !s.Expired(&other) {
		t.Error("another request's time counts")
	}
	other = *a
	other.Client.ID = "c2"
	if !s.Expired(&other) {
		t.Error("another client's time counts")
	}
}
