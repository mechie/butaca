package oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
)

func TestNewChecksConfig(t *testing.T) {
	t.Parallel()
	ok := Config{App: butaca, Issuer: "https://butaca-mcp.example.ts.net/", AppURL: "https://butaca.example.ts.net",
		RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback"}}
	s, err := New(ok)
	if err != nil {
		t.Fatal(err)
	}
	if s.Resource() != "https://butaca-mcp.example.ts.net/mcp" {
		t.Errorf("resource %s", s.Resource())
	}
	for name, mod := range map[string]func(*Config){
		"http issuer":     func(c *Config) { c.Issuer = "http://butaca-mcp.example.ts.net" },
		"issuer path":     func(c *Config) { c.Issuer = "https://butaca-mcp.example.ts.net/x" },
		"same host":       func(c *Config) { c.AppURL = "https://BUTACA-MCP.example.ts.net" },
		"no redirect":     func(c *Config) { c.RedirectURIs = nil },
		"relative":        func(c *Config) { c.RedirectURIs = []string{"/cb"} },
		"app with a path": func(c *Config) { c.AppURL = "https://butaca.example.ts.net/app" },
	} {
		c := ok
		mod(&c)
		if _, err := New(c); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestPKCEAndResource(t *testing.T) {
	t.Parallel()
	v := strings.Repeat("k", 50)
	sum := sha256.Sum256([]byte(v))
	c := base64.RawURLEncoding.EncodeToString(sum[:])
	if !pkceOK(v, c) || pkceOK(v+"x", c) || pkceOK("short", c) || pkceOK(c, c) {
		t.Error("PKCE S256 check")
	}
	s, _ := New(Config{App: butaca, Issuer: "https://a.example", AppURL: "https://b.example", RedirectURIs: []string{"https://c.example/cb"}})
	for v, want := range map[string]bool{
		"https://a.example/mcp": true, "https://A.example/mcp/": true,
		"https://a.example": false, "http://a.example/mcp": false, "https://a.example/mcp?x=1": false, "https://b.example/mcp": false,
	} {
		if got := s.checkResource([]string{v}); got != want {
			t.Errorf("resource %s: %v", v, got)
		}
	}
	if !s.checkResource(nil) {
		t.Error("no resource parameter")
	}
	for _, ok := range []string{"", "library:read offline_access", "library:read library:write", "library:write"} {
		if !s.parseScope(ok) {
			t.Errorf("scope %q refused", ok)
		}
	}
	if s.parseScope("library:admin") {
		t.Error("unknown scope accepted")
	}
}

func TestRedirectMatching(t *testing.T) {
	t.Parallel()
	s, err := New(Config{App: butaca, Issuer: "https://a.example", AppURL: "https://b.example", RedirectURIs: []string{"https://c.example/cb"}})
	if err != nil {
		t.Fatal(err)
	}
	for u, want := range map[string]bool{
		"https://c.example/cb": true, "https://c.example/cb/": false, "https://c.example/cb?x=1": false,
		"http://127.0.0.1:8123/callback": true, "http://[::1]/callback": true, "http://localhost:1/cb": true,
		"https://127.0.0.1/cb": false, "http://127.0.0.2/cb": false, "http://localhost.example/cb": false,
		"http://u@127.0.0.1/cb": false, "http://127.0.0.1/cb#x": false,
	} {
		if s.allowedRedirect(u) != want {
			t.Errorf("allowedRedirect(%s) = %t", u, !want)
		}
	}
	registered := []string{"https://c.example/cb", "http://127.0.0.1:8123/callback"}
	for u, want := range map[string]bool{
		"https://c.example/cb":                true,
		"http://127.0.0.1:8123/callback":      true,
		"http://127.0.0.1:50000/callback":     true,
		"http://127.0.0.1/callback":           true,
		"http://127.0.0.1:50000/other":        false,
		"http://127.0.0.1:50000/callback?x=1": false,
		"http://localhost:8123/callback":      false,
		"http://[::1]:8123/callback":          false,
		"https://c.example:444/cb":            false,
	} {
		if s.matchRedirect(registered, u) != want {
			t.Errorf("matchRedirect(%s) = %t", u, !want)
		}
	}
	if s.matchRedirect([]string{"https://gone.example/cb"}, "https://gone.example/cb") {
		t.Error("a registered URI no longer allowed still matched")
	}
}

// TestApp: another app's name, prefix and noun are in all it gives out,
// and one New can't use is refused.
func TestApp(t *testing.T) {
	t.Parallel()
	cfg := Config{App: App{Name: "Pantry 2", Prefix: "pantry2", Noun: "recipes"}, DB: dbtest.Migrated(t),
		Issuer: "https://a.example", AppURL: "https://b.example", RedirectURIs: []string{"https://c.example/cb"}, AllowedLogins: []string{"alex@example.com"}}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.DB.Exec(`INSERT INTO users (id, display_name, auth_subject) VALUES (1, 'Alex', 'alex@example.com')`); err != nil {
		t.Fatal(err)
	}
	token, id, err := s.NewToken(t.Context(), 1, "Agent", Year, true)
	if err != nil || !strings.HasPrefix(token, "pantry2_p_") {
		t.Fatalf("token %q: %v", token, err)
	}
	if g, err := NewGrants(cfg.DB, nil, nil).Get(t.Context(), 1, id); err != nil || !g.Write {
		t.Errorf("grant %+v: %v", g, err)
	}
	r := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	if g, err := s.Authenticate(t.Context(), r); err != nil || !g.Write {
		t.Errorf("authenticate %+v: %v", g, err)
	}
	w := httptest.NewRecorder()
	s.HandleResourceMetadata(w, r)
	for _, want := range []string{`"resource_name":"Pantry 2"`, `"scopes_supported":["recipes:read","recipes:write"]`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("metadata lacks %s: %s", want, w.Body)
		}
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(`{"redirect_uris":["https://c.example/cb"]}`))
	r.Header.Set("Content-Type", "application/json")
	s.HandleRegister(w, r)
	if !regexp.MustCompile(`"client_id":"pantry2-client-[\w-]{22}"`).MatchString(w.Body.String()) {
		t.Errorf("registered %s", w.Body)
	}
	if s.parseScope("library:read") {
		t.Error("another app's scope accepted")
	}

	for _, app := range []App{{}, {Prefix: "pantry", Noun: "recipes"}, {Name: "Pantry", Noun: "recipes"}, {Name: "Pantry", Prefix: "pantry"},
		{Name: "Pantry", Prefix: "pan_try", Noun: "recipes"}, {Name: "Pantry", Prefix: "pantry", Noun: "my recipes"}} {
		cfg.App = app
		if _, err := New(cfg); err == nil {
			t.Errorf("app %+v accepted", app)
		}
	}
}
