package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/kit/oauth"
)

// The consent page and the Settings section render in both languages;
// the whole flow is tested end to end in kit/remote.
func TestConsentAndConnectionsPages(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	auth, err := oauth.New(oauth.Config{App: OAuthApp,
		DB: d, Issuer: "https://butaca-mcp.example.ts.net", AppURL: "https://butaca.example.ts.net",
		RedirectURIs:  []string{"https://claude.ai/api/mcp/auth_callback"},
		AllowedLogins: []string{alex}, Now: testNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	c := newApp(t, d, func(c *Config) { c.OAuth = auth })

	contains(t, "settings", c.get("/settings"), "Assistant connections", `id="mcp-url" value="https://butaca-mcp.example.ts.net/mcp" readonly`, `data-copy="mcp-url"`, "None yet.", `href="/settings/tokens/new"`)

	if _, err := d.Exec(`INSERT INTO oauth_clients (id, name, redirect_uris, created_at)
		VALUES ('c1', 'Claude', '["https://claude.ai/api/mcp/auth_callback"]', '2026-10-24T11:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	link := func(challenge byte) url.Values {
		return url.Values{
			"response_type": {"code"}, "client_id": {"c1"}, "redirect_uri": {"https://claude.ai/api/mcp/auth_callback"},
			"code_challenge": {strings.Repeat(string(challenge), 43)}, "code_challenge_method": {"S256"}, "state": {"s"},
		}
	}
	// The client's link comes back stamped with when it was opened, which
	// the form posts back.
	open := func(challenge byte) (string, url.Values) {
		t.Helper()
		w := c.req(http.MethodGet, "/oauth/authorize?"+link(challenge).Encode(), nil)
		u, err := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusSeeOther || err != nil || u.Path != "/oauth/authorize" || u.Query().Get("started") == "" {
			t.Fatalf("the client's link: %d %s", w.Code, w.Header().Get("Location"))
		}
		return c.get(u.RequestURI()), u.Query()
	}
	page, q := open('a')
	// A HEAD, which the GET route also takes, answers nothing: a link
	// checker or a prefetch mustn't deny the request (the Allow below
	// would then find it denied).
	if w := c.req(http.MethodHead, "/oauth/authorize?"+link('a').Encode(), nil); w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "started=") {
		t.Errorf("HEAD of the client's link: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := c.req(http.MethodHead, "/oauth/authorize?"+q.Encode(), nil); w.Code != http.StatusOK || w.Header().Get("Location") != "" {
		t.Errorf("HEAD of the consent page: %d %s", w.Code, w.Header().Get("Location"))
	}
	contains(t, "consent", page, `name="started" value="`, "Claude wants to use your Butaca library", `name="access" value="read" checked`, `name="code_challenge" value="aaaa`, `value="allow"`,
		`name="lifetime" value="1y" checked`, "Until 24 Oct 2027.", "Destination: claude.ai")

	// Allowing records a code; the grant itself appears in Settings once
	// the client redeems it, which kit/remote tests.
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
	// Denying is an answer too: the page gone back to says so, and a copy
	// of it can't allow after all.
	_, denied := open('d')
	deny, allow := url.Values{"decision": {"deny"}}, url.Values{"decision": {"allow"}}
	for k, v := range denied {
		deny[k], allow[k] = v, v
	}
	if loc := c.post("/oauth/authorize", deny); !strings.HasPrefix(loc, "https://claude.ai/api/mcp/auth_callback?") || !strings.Contains(loc, "error=access_denied") {
		t.Errorf("after denying: %s", loc)
	}
	contains(t, "consent gone back to after denying", c.get("/oauth/authorize?"+denied.Encode()), "You denied this connection.")
	for name, f := range map[string]url.Values{"allowing after denying": allow, "denying twice": deny} {
		if w := c.req(http.MethodPost, "/oauth/authorize", f); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "You denied this connection.") {
			t.Errorf("%s: %d %s", name, w.Code, w.Header().Get("Location"))
		}
	}
	ca := *c
	ca.lang = "ca"
	contains(t, "consent gone back to after denying, in Catalan", ca.get("/oauth/authorize?"+denied.Encode()), "Has denegat aquesta connexió.")
	// A page whose time to answer is over, or was never stamped, says so.
	forged := link('e')
	forged.Set("started", "1.x")
	contains(t, "expired", c.get("/oauth/authorize?"+forged.Encode()), "This connection request has expired.")
	contains(t, "expired, in Catalan", ca.get("/oauth/authorize?"+forged.Encode()), "Aquesta sol·licitud de connexió ha caducat.")
	// A request someone else with the link answered first isn't this
	// user's.
	_, taken := open('r')
	if _, err := d.Exec(`INSERT INTO users (display_name, auth_subject) VALUES ('Robin', 'robin@example.com')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO oauth_codes (hash, client_id, user_id, redirect_uri, code_challenge, scope, resource, lifetime, expires_at)
		SELECT 'h', 'c1', id, 'https://claude.ai/api/mcp/auth_callback', ?, 'library:read', 'https://butaca-mcp.example.ts.net/mcp', '1y', '2026-10-24T11:01:00Z'
		FROM users WHERE auth_subject = 'robin@example.com'`, strings.Repeat("r", 43)); err != nil {
		t.Fatal(err)
	}
	allow = url.Values{"decision": {"allow"}}
	for k, v := range taken {
		allow[k] = v
	}
	if w := c.req(http.MethodPost, "/oauth/authorize", allow); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "This connection request isn") {
		t.Errorf("allowing what another user answered: %d %s", w.Code, w.Header().Get("Location"))
	}

	if _, err := d.Exec(`INSERT INTO oauth_grants (id, user_id, client_id, scope, resource, created_at, expires_at, used_at)
		SELECT 5, id, 'c1', 'library:read', 'https://butaca-mcp.example.ts.net/mcp', '2026-10-24T11:00:00Z', '2027-01-22T11:00:00Z', '2026-10-24T11:00:00Z'
		FROM users WHERE auth_subject = ?`, alex); err != nil {
		t.Fatal(err)
	}
	contains(t, "settings with a connection", c.get("/settings"), "Claude", `action="/settings/connections/`+c.id(5)+`/revoke"`, "Reads · Seen today · until 22 Jan 2027")
	lacks(t, "settings with a read-only connection", c.get("/settings"), `href="/settings/connections/`+c.id(5)+`"`)
	if w := c.req(http.MethodGet, "/settings/connections/"+c.id(5), nil); w.Code != http.StatusNotFound {
		t.Errorf("activity of a read-only connection: %d", w.Code)
	}
	if loc := c.post("/settings/connections/"+c.id(5)+"/revoke", url.Values{}); loc != "/settings#connections" {
		t.Errorf("after revoking: %s", loc)
	}
	lacks(t, "settings after revoking", c.get("/settings"), "/settings/connections/"+c.id(5)+"/revoke")
	if w := c.req(http.MethodPost, "/settings/connections/"+c.id(5)+"/revoke", url.Values{}); w.Code != http.StatusNotFound {
		t.Errorf("revoking twice: %d", w.Code)
	}

	// An ended connection stays, after the live ones, until deleted. A
	// write one keeps its activity. (Those that write never end: the store
	// goes by the real clock.)
	if _, err := d.Exec(`INSERT INTO oauth_grants (id, user_id, client_id, scope, resource, created_at, expires_at, used_at, revoked_at)
		SELECT 6, id, 'c1', 'library:read library:write', 'https://butaca-mcp.example.ts.net/mcp', '2026-09-01T11:00:00Z', '9999-12-31T23:59:59Z', NULL, NULL FROM users WHERE auth_subject = ?1
		UNION ALL SELECT 7, id, 'c1', 'library:read library:write', 'https://butaca-mcp.example.ts.net/mcp', '2026-09-02T11:00:00Z', '9999-12-31T23:59:59Z', NULL, NULL FROM users WHERE auth_subject = ?1
		UNION ALL SELECT 8, id, 'c1', 'library:read', 'https://butaca-mcp.example.ts.net/mcp', '2026-01-01T11:00:00Z', '2026-04-01T11:00:00Z', NULL, NULL FROM users WHERE auth_subject = ?1`, alex); err != nil {
		t.Fatal(err)
	}
	st := &store.Store{DB: d}
	var u int64
	if err := d.QueryRow(`SELECT id FROM users WHERE auth_subject = ?`, alex).Scan(&u); err != nil {
		t.Fatal(err)
	}
	var added int64
	action, err := st.Record(t.Context(), u, 7, "add_work", func(ctx context.Context) (string, error) {
		var err error
		added, err = st.AddEntry(ctx, u, store.NewEntry{Type: "movie", Title: "Paper Harbour", Backlog: true})
		return "Paper Harbour", err
	})
	if err != nil {
		t.Fatal(err)
	}
	// An action whose entry the user changed since can't be undone: no Undo.
	var edited int64
	changed, err := st.Record(t.Context(), u, 7, "add_work", func(ctx context.Context) (string, error) {
		var err error
		edited, err = st.AddEntry(ctx, u, store.NewEntry{Type: "movie", Title: "Glass Harbour", Backlog: true})
		return "Glass Harbour", err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetBacklog(t.Context(), u, edited, false); err != nil {
		t.Fatal(err)
	}
	activity := c.get("/settings/connections/" + c.id(7))
	contains(t, "an action that can be undone", activity, `action="/settings/actions/`+c.id(action)+`/undo"`)
	lacks(t, "an action changed since", activity, `action="/settings/actions/`+c.id(changed)+`/undo"`)
	if _, err := d.Exec(`UPDATE oauth_grants SET revoked_at = '2026-10-01T11:00:00Z', revoked_by = 'user' WHERE id = 7`); err != nil {
		t.Fatal(err)
	}
	settings := c.get("/settings")
	contains(t, "settings with ended connections", settings, "Reads · Revoked 24 Oct 2026", "Reads and changes · Revoked 1 Oct 2026", "Reads · Expired 1 Apr 2026",
		`href="/settings/connections/`+c.id(7)+`"`, `href="/settings/connections/`+c.id(7)+`/delete"`)
	live := strings.Index(settings, "/settings/connections/"+c.id(6)+"/revoke")
	order := []int{live, strings.Index(settings, c.id(5)+"/delete"), strings.Index(settings, c.id(7)+"/delete"), strings.Index(settings, c.id(8)+"/delete")}
	if !slices.IsSorted(order) || live < 0 {
		t.Errorf("live first, then ended newest first: %v", order)
	}
	lacks(t, "settings with a live connection", settings, c.id(6)+"/delete")
	contains(t, "an ended connection's activity", c.get("/settings/connections/"+c.id(7)), "Revoked 1 Oct 2026", `href="/settings/connections/`+c.id(7)+`/delete"`)
	lacks(t, "an ended connection's activity", c.get("/settings/connections/"+c.id(7)), "/revoke")
	// Its actions can still be undone, by the user.
	contains(t, "undoing a revoked connection's action", c.get("/settings/actions/"+c.id(action)+"/undo"), "Paper Harbour")
	if loc := c.post("/settings/actions/"+c.id(action)+"/undo", url.Values{}); loc != "/settings/connections/"+c.id(7) {
		t.Errorf("after undoing: %s", loc)
	}
	if e, err := st.Entry(t.Context(), u, added); err == nil && e.DeletedAt == "" {
		t.Errorf("the added entry wasn't trashed: %+v", e)
	}
	contains(t, "deleting a write connection", c.get("/settings/connections/"+c.id(7)+"/delete"), "Delete Claude?", "Its activity goes")
	for _, id := range []int64{6, 99} {
		if w := c.req(http.MethodGet, "/settings/connections/"+c.id(id)+"/delete", nil); w.Code != http.StatusNotFound {
			t.Errorf("deleting connection %d: %d", id, w.Code)
		}
		if w := c.req(http.MethodPost, "/settings/connections/"+c.id(id)+"/delete", url.Values{}); w.Code != http.StatusNotFound {
			t.Errorf("deleting connection %d: %d", id, w.Code)
		}
	}
	for _, id := range []int64{5, 7, 8} {
		if loc := c.post("/settings/connections/"+c.id(id)+"/delete", url.Values{}); loc != "/settings#connections" {
			t.Errorf("after deleting %d: %s", id, loc)
		}
	}
	lacks(t, "settings after deleting", c.get("/settings"), "Revoked", "Expired")
	if w := c.req(http.MethodGet, "/settings/connections/"+c.id(7), nil); w.Code != http.StatusNotFound {
		t.Errorf("a deleted connection's activity: %d", w.Code)
	}

	q.Del("decision")
	// Without remote MCP configured, there is no consent page and no section.
	off := newApp(t, d)
	if w := off.req(http.MethodGet, "/oauth/authorize?"+q.Encode(), nil); w.Code != http.StatusNotFound {
		t.Errorf("consent page with remote MCP off: %d", w.Code)
	}
	// What the user connected stays theirs to manage: listed, with its
	// activity, revocable; nothing new can be connected.
	page = off.get("/settings")
	contains(t, "settings with remote MCP off", page, "Assistant connections", `action="/settings/connections/`+c.id(6)+`/revoke"`,
		`href="/settings/connections/`+c.id(6)+`"`)
	lacks(t, "settings with remote MCP off", page, `id="mcp-url"`, "/settings/tokens/new", "Tokens", "None yet.")
	contains(t, "activity with remote MCP off", off.get("/settings/connections/"+c.id(6)), "Claude")
	if loc := off.post("/settings/connections/"+c.id(6)+"/revoke", url.Values{}); loc != "/settings#connections" {
		t.Errorf("revoking with remote MCP off: %s", loc)
	}
	if loc := off.post("/settings/connections/"+c.id(6)+"/delete", url.Values{}); loc != "/settings#connections" {
		t.Errorf("deleting with remote MCP off: %s", loc)
	}
	lacks(t, "settings with remote MCP off and nothing connected", off.get("/settings"), "Assistant connections")
	lacks(t, "robin's settings with remote MCP off", off.as(robin).get("/settings"), "Assistant connections")
}
