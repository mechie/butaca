package oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/url"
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
	s, err := New(Config{DB: d, Issuer: "https://butaca-mcp.example.ts.net", AppURL: "https://butaca.example.ts.net",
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

	d.Close()
	if _, err := s.Answered(t.Context(), 1, request('x')); err == nil {
		t.Error("Answered with the database closed: no error")
	}
	if err := s.Decline(t.Context(), 1, request('x')); err == nil || errors.Is(err, ErrAnswered) {
		t.Errorf("Decline with the database closed: %v", err)
	}
}
