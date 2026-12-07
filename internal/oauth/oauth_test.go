package oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
)

func TestNewChecksConfig(t *testing.T) {
	t.Parallel()
	ok := Config{Issuer: "https://butaca-mcp.example.ts.net/", AppURL: "https://butaca.example.ts.net",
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

func TestAccessNeedsBothLists(t *testing.T) {
	t.Parallel()
	s, err := New(Config{Issuer: "https://a.example", AppURL: "https://b.example", RedirectURIs: []string{"https://c.example/cb"},
		AllowedLogins: []string{"alex@example.com", "robin@example.com"}, MCPLogins: []string{"ALEX@example.com", "sam@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	if !s.HasAccess("alex@example.com") || s.HasAccess("robin@example.com") || s.HasAccess("sam@example.com") {
		t.Error("remote access is the intersection of both lists")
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
	s, _ := New(Config{Issuer: "https://a.example", AppURL: "https://b.example", RedirectURIs: []string{"https://c.example/cb"}})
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
	if _, ok := parseScope("library:read offline_access"); !ok {
		t.Error("offline_access refused")
	}
	if _, ok := parseScope("library:write"); ok {
		t.Error("unknown scope accepted")
	}
}
