package oauth

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mechie/butaca/internal/db/dbtest"
)

// These endpoints face the internet, through the Funnel sidecar.

const (
	fuzzRedirect = "https://claude.ai/api/mcp/auth_callback"
	// fuzzRetired is a redirect URI the client registered that the server
	// no longer allows.
	fuzzRetired = "https://old.example/cb"
)

func fuzzServer(f *testing.F) *Server {
	f.Helper()
	d := dbtest.Migrated(f)
	if _, err := d.Exec(`INSERT INTO users (id, display_name, auth_subject) VALUES (1, 'Alex', 'alex@example.com')`); err != nil {
		f.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO oauth_clients (id, name, redirect_uris, created_at) VALUES ('c1', 'Claude', ?, '2026-10-24T11:00:00Z')`,
		`["`+fuzzRedirect+`","`+fuzzRetired+`"]`); err != nil {
		f.Fatal(err)
	}
	s, err := New(Config{App: butaca, DB: d, Issuer: "https://butaca-mcp.example.ts.net", AppURL: "https://butaca.example.ts.net",
		RedirectURIs: []string{fuzzRedirect}, AllowedLogins: []string{"alex@example.com"},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC) }})
	if err != nil {
		f.Fatal(err)
	}
	return s
}

// Whatever an authorization request holds, the browser is only ever sent
// to a redirect URI the client registered and the server still allows,
// with the request's state; and the consent form's fields pass the same
// check on the way back.
func FuzzCheckAuthorize(f *testing.F) {
	good := url.Values{"response_type": {"code"}, "client_id": {"c1"}, "redirect_uri": {fuzzRedirect},
		"code_challenge": {strings.Repeat("a", 43)}, "code_challenge_method": {"S256"}, "state": {"s"}}
	f.Add(good.Encode())
	for k, v := range map[string]string{"redirect_uri": fuzzRetired, "response_type": "token", "scope": "admin",
		"resource": "https://evil.example/mcp", "code_challenge_method": "plain", "client_id": "c2", "state": strings.Repeat("s", 2000)} {
		q := url.Values{}
		for k2, v2 := range good {
			q[k2] = v2
		}
		q.Set(k, v)
		f.Add(q.Encode())
	}
	f.Add("client_id=c1&redirect_uri=https%3A%2F%2Fclaude.ai%2Fapi%2Fmcp%2Fauth_callback%3Fx%3D1&state=a%26b")
	f.Add("client_id=c1&client_id=c1")
	s := fuzzServer(f)
	f.Fuzz(func(t *testing.T, query string) {
		v, err := url.ParseQuery(query)
		if err != nil {
			return
		}
		if _, err := s.db.Exec(`DELETE FROM oauth_codes`); err != nil {
			t.Fatal(err)
		}
		a, err := s.CheckAuthorize(t.Context(), v)
		var ae *AuthError
		switch {
		case err == nil:
		case asAuthError(err, &ae):
			if !ae.Redirect {
				return
			}
		default:
			t.Fatalf("%q: %v", query, err)
		}
		if a == nil || a.RedirectURI != fuzzRedirect {
			t.Fatalf("%q: would send the browser to %+v", query, a)
		}
		var to string
		if err == nil {
			if to, err = s.IssueCode(t.Context(), 1, a, Year, false); err != nil {
				t.Fatalf("%q: issuing a code: %v", query, err)
			}
			if again, err := s.CheckAuthorize(t.Context(), a.Fields()); err != nil || again.RedirectURI != a.RedirectURI {
				t.Fatalf("%q: accepted, but its consent form isn't: %v", query, err)
			}
		} else {
			to = s.ErrorRedirect(a, ae)
		}
		u, err := url.Parse(to)
		if err != nil || u.Scheme+"://"+u.Host+u.Path != fuzzRedirect || u.User != nil {
			t.Fatalf("%q: redirects to %q", query, to)
		}
		if u.Query().Get("state") != a.State {
			t.Fatalf("%q: state %q comes back as %q", query, a.State, u.Query().Get("state"))
		}
	})
}

func asAuthError(err error, ae **AuthError) bool {
	e, ok := err.(*AuthError)
	*ae = e
	return ok
}

// Registration takes JSON from anyone. It answers 201, 400 or 503, and a
// client it registers has only allowed redirect URIs and a short,
// printable name.
func FuzzRegister(f *testing.F) {
	f.Add(`{"redirect_uris":["` + fuzzRedirect + `"],"client_name":"Claude"}`)
	f.Add(`{"redirect_uris":["https://evil.example/cb"]}`)
	f.Add(`{"redirect_uris":["` + fuzzRedirect + `"],"client_name":"\u0000\u202e` + strings.Repeat("x", 200) + `","grant_types":["implicit"]}`)
	f.Add(`{"redirect_uris":[]}`)
	f.Add(`[]`)
	s := fuzzServer(f)
	f.Fuzz(func(t *testing.T, body string) {
		r := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.HandleRegister(w, r)
		switch w.Code {
		case http.StatusBadRequest, http.StatusServiceUnavailable:
			return
		case http.StatusCreated:
		default:
			t.Fatalf("%q: %d %s", body, w.Code, w.Body)
		}
		var got struct {
			RedirectURIs []string `json:"redirect_uris"`
			ClientName   string   `json:"client_name"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.RedirectURIs) == 0 || slices.ContainsFunc(got.RedirectURIs, func(u string) bool { return u != fuzzRedirect }) {
			t.Fatalf("%q: registered %v", body, got.RedirectURIs)
		}
		if n := utf8.RuneCountInString(got.ClientName); n == 0 || n > 80 || strings.ContainsFunc(got.ClientName, unicode.IsControl) ||
			!utf8.ValidString(got.ClientName) {
			t.Fatalf("%q: name %q", body, got.ClientName)
		}
	})
}

// No token request can succeed without a code or refresh token the
// server issued, and none makes it fail inside: every answer is an OAuth
// error, never stored by a cache.
func FuzzToken(f *testing.F) {
	f.Add("grant_type=authorization_code&client_id=c1&code=butaca_c_x&redirect_uri=https%3A%2F%2Fclaude.ai%2Fapi%2Fmcp%2Fauth_callback&code_verifier="+strings.Repeat("a", 43), "")
	f.Add("grant_type=refresh_token&client_id=c1&refresh_token=butaca_r_x&resource=https%3A%2F%2Fbutaca-mcp.example.ts.net%2Fmcp", "")
	f.Add("grant_type=client_credentials", "c1:")
	f.Add("client_id=c1&client_id=c2", "c2:x")
	s := fuzzServer(f)
	f.Fuzz(func(t *testing.T, body, basic string) {
		r := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if user, pass, ok := strings.Cut(basic, ":"); ok {
			r.SetBasicAuth(user, pass)
		}
		w := httptest.NewRecorder()
		s.HandleToken(w, r)
		if w.Code != http.StatusBadRequest && w.Code != http.StatusUnauthorized {
			t.Fatalf("%q (%q): %d %s", body, basic, w.Code, w.Body)
		}
		if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%q: Cache-Control %q", body, w.Header().Get("Cache-Control"))
		}
		var e map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || e["error"] == "" {
			t.Fatalf("%q: body %s", body, w.Body)
		}
	})
}

// No revocation ends a token it wasn't given: whatever the body, the
// client's live grant and its tokens, whose secrets the fuzzer can't
// know, stay as they were; and every answer is 200 or an OAuth error,
// never stored by a cache.
func FuzzRevoke(f *testing.F) {
	f.Add("token=butaca_r_x&client_id=c1", "")
	f.Add("token=butaca_a_x&token_type_hint=access_token", "c1:")
	f.Add("token=&client_id=c1", "")
	f.Add("token=x&client_id=c1&client_id=c2", "c2:x")
	f.Add("token=x", "")
	s := fuzzServer(f)
	secret := make([]byte, 32)
	rand.Read(secret)
	for _, q := range []string{
		`INSERT INTO oauth_grants (id, user_id, client_id, scope, resource, created_at, expires_at)
			VALUES (1, 1, 'c1', 'library:read', 'https://butaca-mcp.example.ts.net/mcp', '2026-10-24T11:00:00Z', '2027-01-22T11:00:00Z')`,
		`INSERT INTO oauth_tokens (hash, grant_id, kind, expires_at) VALUES ('` + hashSecret("butaca_a_"+hex.EncodeToString(secret)) + `', 1, 'access', '2026-10-24T13:00:00Z')`,
		`INSERT INTO oauth_tokens (hash, grant_id, kind, expires_at) VALUES ('` + hashSecret("butaca_r_"+hex.EncodeToString(secret)) + `', 1, 'refresh', '2027-01-22T11:00:00Z')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			f.Fatal(err)
		}
	}
	state := func(t *testing.T) string {
		t.Helper()
		var out string
		if err := s.db.QueryRow(`SELECT (g.revoked_at IS NULL) || ' ' || group_concat(t.kind || ':' || t.expires_at, ' ' ORDER BY t.kind)
			FROM oauth_grants g JOIN oauth_tokens t ON t.grant_id = g.id WHERE g.id = 1`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	const live = "1 access:2026-10-24T13:00:00Z refresh:2027-01-22T11:00:00Z"
	f.Fuzz(func(t *testing.T, body, basic string) {
		r := httptest.NewRequest(http.MethodPost, "/oauth/revoke", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if user, pass, ok := strings.Cut(basic, ":"); ok {
			r.SetBasicAuth(user, pass)
		}
		w := httptest.NewRecorder()
		s.HandleRevoke(w, r)
		if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%q: Cache-Control %q", body, w.Header().Get("Cache-Control"))
		}
		switch w.Code {
		case http.StatusOK:
		case http.StatusBadRequest, http.StatusUnauthorized:
			var e map[string]string
			if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || e["error"] == "" {
				t.Fatalf("%q: body %s", body, w.Body)
			}
		default:
			t.Fatalf("%q (%q): %d %s", body, basic, w.Code, w.Body)
		}
		if got := state(t); got != live {
			t.Fatalf("%q (%q) changed the client's grant: %s", body, basic, got)
		}
	})
}
