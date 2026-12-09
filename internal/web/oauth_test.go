package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/oauth"
)

// The consent page and the Settings section render in both languages;
// the whole flow is tested end to end in internal/remote.
func TestConsentAndConnectionsPages(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	auth, err := oauth.New(oauth.Config{
		DB: d, Issuer: "https://butaca-mcp.example.ts.net", AppURL: "https://butaca.example.ts.net",
		RedirectURIs:  []string{"https://claude.ai/api/mcp/auth_callback"},
		AllowedLogins: []string{alex}, MCPLogins: []string{alex}, Now: testNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	c := newApp(t, d, func(c *Config) { c.OAuth = auth })

	contains(t, "settings", c.get("/settings"), "Assistant connections", "https://butaca-mcp.example.ts.net/mcp", "None yet.", `href="/settings/tokens/new"`)

	if _, err := d.Exec(`INSERT INTO oauth_clients (id, name, redirect_uris, created_at)
		VALUES ('c1', 'Claude', '["https://claude.ai/api/mcp/auth_callback"]', '2026-10-24T11:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	q := url.Values{
		"response_type": {"code"}, "client_id": {"c1"}, "redirect_uri": {"https://claude.ai/api/mcp/auth_callback"},
		"code_challenge": {strings.Repeat("a", 43)}, "code_challenge_method": {"S256"}, "state": {"s"},
	}
	page := c.get("/oauth/authorize?" + q.Encode())
	contains(t, "consent", page, "Claude wants to read your Butaca library", `name="code_challenge" value="aaaa`, `value="allow"`,
		`name="lifetime" value="1y" checked`, "Until 24 Oct 2027.", "Destination: claude.ai")

	// Allowing records a code; the grant itself appears in Settings once
	// the client redeems it, which internal/remote tests.
	q.Set("decision", "allow")
	q.Set("lifetime", "30d")
	if loc := c.post("/oauth/authorize", q); !strings.HasPrefix(loc, "https://claude.ai/api/mcp/auth_callback?") || !strings.Contains(loc, "code=butaca_c_") {
		t.Errorf("after allowing: %s", loc)
	}
	// Going back to the page, or sending it again, finds it answered:
	// another code would make a connection nobody uses.
	get := url.Values{}
	for k, v := range q {
		if k != "decision" && k != "lifetime" {
			get[k] = v
		}
	}
	contains(t, "consent gone back to", c.get("/oauth/authorize?"+get.Encode()), "You already allowed this connection.")
	if w := c.req(http.MethodPost, "/oauth/authorize", q); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "You already allowed this connection.") {
		t.Errorf("allowing twice: %d", w.Code)
	}
	if _, err := d.Exec(`INSERT INTO oauth_grants (id, user_id, client_id, scope, resource, created_at, expires_at, used_at)
		SELECT 5, id, 'c1', 'library:read', 'https://butaca-mcp.example.ts.net/mcp', '2026-10-24T11:00:00Z', '2027-01-22T11:00:00Z', '2026-10-24T11:00:00Z'
		FROM users WHERE auth_subject = ?`, alex); err != nil {
		t.Fatal(err)
	}
	contains(t, "settings with a connection", c.get("/settings"), "Claude", `action="/settings/connections/`+c.id(5)+`/revoke"`, "Seen today · until 22 Jan 2027")
	if loc := c.post("/settings/connections/"+c.id(5)+"/revoke", url.Values{}); loc != "/settings#connections" {
		t.Errorf("after revoking: %s", loc)
	}
	lacks(t, "settings after revoking", c.get("/settings"), "/settings/connections/"+c.id(5)+"/revoke")
	if w := c.req(http.MethodPost, "/settings/connections/"+c.id(5)+"/revoke", url.Values{}); w.Code != http.StatusNotFound {
		t.Errorf("revoking twice: %d", w.Code)
	}

	// A login the app allows but remote MCP doesn't is told so in its
	// own terms, not in the server's configuration.
	other, err := oauth.New(oauth.Config{
		DB: d, Issuer: "https://butaca-mcp.example.ts.net", AppURL: "https://butaca.example.ts.net",
		RedirectURIs:  []string{"https://claude.ai/api/mcp/auth_callback"},
		AllowedLogins: []string{alex, "sam@example.com"}, MCPLogins: []string{"sam@example.com"}, Now: testNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	q.Del("decision")
	w := newApp(t, d, func(c *Config) { c.OAuth = other }).req(http.MethodGet, "/oauth/authorize?"+q.Encode(), nil)
	if w.Code != http.StatusForbidden {
		t.Errorf("consent page for a login without remote access: %d", w.Code)
	}
	contains(t, "no remote access", w.Body.String(), "Ask whoever runs this Butaca to turn it on for you.")
	lacks(t, "no remote access", w.Body.String(), "BUTACA_")

	// Without remote MCP configured, there is no consent page and no section.
	off := newApp(t, d)
	if w := off.req(http.MethodGet, "/oauth/authorize?"+q.Encode(), nil); w.Code != http.StatusNotFound {
		t.Errorf("consent page with remote MCP off: %d", w.Code)
	}
	lacks(t, "settings with remote MCP off", off.get("/settings"), "Assistant connections")
}
