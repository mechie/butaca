package remote

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/mcp"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/web"
	protocol "github.com/mechie/butaca/kit/mcp"
	"github.com/mechie/butaca/kit/oauth"
)

const (
	alex     = "alex@example.com"
	robin    = "robin@example.com"
	mcpURL   = "https://butaca-mcp.example.ts.net"
	appURL   = "https://butaca.example.ts.net"
	callback = "https://claude.ai/api/mcp/auth_callback"
	resource = mcpURL + "/mcp"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// env is a seeded database (users alex and robin, from
// internal/db/testdata) with the app's handler and the public one in
// front of it, sharing a clock.
type env struct {
	t        *testing.T
	rw, ro   *sql.DB
	clock    *clock
	auth     *oauth.Server
	public   http.Handler
	app      http.Handler
	logs     *bytes.Buffer
	clientID string
	ids      *pid.Codec
}

func newEnv(t *testing.T, limits Limits) *env {
	t.Helper()
	rw, path := dbtest.MigratedFile(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "internal", "db", "testdata", "seed.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rw.Exec(string(b)); err != nil {
		t.Fatal(err)
	}
	ro, err := db.OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ro.Close() })
	e := &env{t: t, rw: rw, ro: ro, clock: &clock{t: time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)}, logs: &bytes.Buffer{}}
	log := slog.New(slog.NewJSONHandler(&lockedWriter{w: e.logs}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.auth, err = oauth.New(oauth.Config{
		App: web.OAuthApp, DB: rw, Issuer: mcpURL, AppURL: appURL, RedirectURIs: []string{callback},
		AllowedLogins: []string{alex, robin}, Now: e.clock.Now, Log: log,
	})
	if err != nil {
		t.Fatal(err)
	}
	if e.ids, err = pid.Load(t.Context(), rw); err != nil {
		t.Fatal(err)
	}
	app := web.Config{DB: rw, AllowedLogins: []string{alex, robin}, Log: log, Version: "test", Now: e.clock.Now, OAuth: e.auth, IDs: e.ids}
	writes := web.NewAssistant(app)
	e.public = Handler(Config{OAuth: e.auth, Server: library(ro, e.ids, writes), Log: log, Limits: limits, Now: e.clock.Now})
	e.app = web.New(app)
	return e
}

// library answers a grant with Butaca's tools, as butaca serve does.
func library(ro *sql.DB, ids *pid.Codec, writes *web.Assistant) func(*oauth.Grant) *protocol.Server {
	return func(g *oauth.Grant) *protocol.Server {
		lib := &mcp.Library{DB: ro, IDs: ids, User: mcp.User{ID: g.UserID, DisplayName: g.UserName, Lang: g.Locale}}
		var tools []protocol.Tool
		if g.Write {
			tools = writes.Tools(web.Grant{ID: g.ID, UserID: g.UserID})
		}
		return lib.NewRemoteServer("test", tools)
	}
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func (e *env) do(method, path, contentType, body string, hdr ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	r := httptest.NewRequest(method, mcpURL+path, strings.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	e.public.ServeHTTP(w, r)
	return w
}

func (e *env) post(path string, form url.Values) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.do(http.MethodPost, path, "application/x-www-form-urlencoded", form.Encode())
}

func decode(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("not JSON (%d): %s", w.Code, w.Body)
	}
	return m
}

// register registers a client the way a hosted assistant does.
func (e *env) register() string {
	e.t.Helper()
	w := e.do(http.MethodPost, "/oauth/register", "application/json",
		`{"redirect_uris":["`+callback+`"],"client_name":"Claude","grant_types":["authorization_code","refresh_token"],"response_types":["code"],"token_endpoint_auth_method":"none"}`)
	if w.Code != http.StatusCreated {
		e.t.Fatalf("register: %d %s", w.Code, w.Body)
	}
	m := decode(e.t, w)
	if m["token_endpoint_auth_method"] != "none" || m["client_secret"] != nil {
		e.t.Errorf("registration: %v", m)
	}
	return m["client_id"].(string)
}

// app sends a request to the app as a Tailscale login.
func (e *env) appReq(login, method, path string, form url.Values, site string) *httptest.ResponseRecorder {
	e.t.Helper()
	var body io.Reader = http.NoBody
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	r := httptest.NewRequest(method, appURL+path, body)
	r.Header.Set("Tailscale-User-Login", login)
	r.Header.Set("Tailscale-User-Name", strings.ToUpper(login[:1])+login[1:strings.Index(login, "@")])
	r.Header.Set("Sec-Fetch-Site", site)
	r.Header.Set("Accept-Language", "en")
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	w := httptest.NewRecorder()
	e.app.ServeHTTP(w, r)
	return w
}

// pkce makes a new verifier and its challenge, as a client does for each
// sign-in.
func pkce() (verifier, challenge string) {
	verifier = strings.Repeat("v", 20) + rand.Text()
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func (e *env) authQuery(clientID, challenge string) url.Values {
	return url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {callback},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"},
		"state": {"st-123"}, "scope": {"library:read"}, "resource": {resource},
	}
}

// open follows the client's link to the consent page as login: the app
// stamps it with when it was first shown and shows it. It returns the page
// and its parameters, as its form posts them back.
func (e *env) open(login string, q url.Values) (*httptest.ResponseRecorder, url.Values) {
	e.t.Helper()
	w := e.appReq(login, http.MethodGet, "/oauth/authorize?"+q.Encode(), nil, "cross-site")
	loc, err := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusSeeOther || err != nil || loc.Path != "/oauth/authorize" || loc.Query().Get("started") == "" {
		e.t.Fatalf("the client's link as %s: %d %s\n%s", login, w.Code, w.Header().Get("Location"), w.Body)
	}
	return e.appReq(login, http.MethodGet, loc.RequestURI(), nil, "cross-site"), loc.Query()
}

// answer is the consent form for page, as open returned it, answered with
// decision.
func answer(page url.Values, decision string) url.Values {
	f := url.Values{"decision": {decision}}
	for k, v := range page {
		f[k] = v
	}
	return f
}

// consent runs the consent page as login and returns the code from the
// redirect to the client.
func (e *env) consent(login, clientID, challenge string) string {
	e.t.Helper()
	return e.consentFor(login, clientID, challenge, "")
}

// consentFor is consent picking a lifetime ("" leaves the page's).
func (e *env) consentFor(login, clientID, challenge, lifetime string) string {
	e.t.Helper()
	return e.consentWith(login, clientID, challenge, lifetime, "")
}

// consentWith is consentFor picking the access too ("" leaves it read-only).
func (e *env) consentWith(login, clientID, challenge, lifetime, access string) string {
	e.t.Helper()
	w, q := e.open(login, e.authQuery(clientID, challenge))
	if w.Code != http.StatusOK {
		e.t.Fatalf("consent page as %s: %d\n%s", login, w.Code, w.Body)
	}
	q.Set("decision", "allow")
	if lifetime != "" {
		q.Set("lifetime", lifetime)
	}
	if access != "" {
		q.Set("access", access)
	}
	w = e.appReq(login, http.MethodPost, "/oauth/authorize", q, "same-origin")
	if w.Code != http.StatusSeeOther {
		e.t.Fatalf("consent as %s: %d\n%s", login, w.Code, w.Body)
	}
	loc, _ := url.Parse(w.Header().Get("Location"))
	if !strings.HasPrefix(loc.String(), callback+"?") || loc.Query().Get("state") != "st-123" || loc.Query().Get("iss") != mcpURL {
		e.t.Fatalf("redirect after consent: %s", loc)
	}
	return loc.Query().Get("code")
}

type tokens struct{ access, refresh, scope string }

func (e *env) exchange(clientID, code, verifier string) (tokens, *httptest.ResponseRecorder) {
	e.t.Helper()
	w := e.post("/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {callback},
		"client_id": {clientID}, "code_verifier": {verifier}, "resource": {resource},
	})
	return tokensOf(e.t, w), w
}

func (e *env) refresh(clientID, refresh string) (tokens, *httptest.ResponseRecorder) {
	e.t.Helper()
	w := e.post("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {clientID}})
	return tokensOf(e.t, w), w
}

func tokensOf(t *testing.T, w *httptest.ResponseRecorder) tokens {
	t.Helper()
	if w.Code != http.StatusOK {
		return tokens{}
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Error("token response is cacheable")
	}
	m := decode(t, w)
	if m["token_type"] != "Bearer" {
		t.Errorf("token response: %v", m)
	}
	scope, _ := m["scope"].(string)
	return tokens{m["access_token"].(string), m["refresh_token"].(string), scope}
}

// connect runs the whole flow as login and returns its tokens.
func (e *env) connect(login string) tokens {
	e.t.Helper()
	return e.connectFor(login, "")
}

// connectFor is connect picking a lifetime.
func (e *env) connectFor(login, lifetime string) tokens {
	e.t.Helper()
	if e.clientID == "" {
		e.clientID = e.register()
	}
	verifier, challenge := pkce()
	tk, w := e.exchange(e.clientID, e.consentFor(login, e.clientID, challenge, lifetime), verifier)
	if w.Code != http.StatusOK || tk.scope != "library:read" {
		e.t.Fatalf("token exchange: %d %s", w.Code, w.Body)
	}
	return tk
}

// rpc posts one JSON-RPC message to /mcp with a token.
func (e *env) rpc(token, msg string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.do(http.MethodPost, "/mcp", "application/json", msg,
		"Authorization", "Bearer "+token, "Accept", "application/json, text/event-stream", "MCP-Protocol-Version", "2025-11-25")
}

func (e *env) callTool(token, name, args string) (string, int) {
	e.t.Helper()
	w := e.rpc(token, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"`+name+`","arguments":`+args+`}}`)
	if w.Code != http.StatusOK {
		return w.Body.String(), w.Code
	}
	var res struct {
		Result struct {
			Content []struct{ Text string }
			IsError bool
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || len(res.Result.Content) == 0 {
		e.t.Fatalf("tools/call %s: %s", name, w.Body)
	}
	return res.Result.Content[0].Text, w.Code
}

func TestOAuthFlowAndMCP(t *testing.T) {
	t.Parallel()
	e := newEnv(t, Limits{})

	// Discovery: a request without a token points at the metadata.
	w := e.do(http.MethodPost, "/mcp", "application/json", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Header().Get("WWW-Authenticate"),
		`resource_metadata="`+mcpURL+`/.well-known/oauth-protected-resource/mcp"`) {
		t.Fatalf("no token: %d %q", w.Code, w.Header().Get("WWW-Authenticate"))
	}
	prm := decode(t, e.do(http.MethodGet, "/.well-known/oauth-protected-resource/mcp", "", ""))
	if prm["resource"] != resource || prm["authorization_servers"].([]any)[0] != mcpURL {
		t.Errorf("resource metadata: %v", prm)
	}
	as := decode(t, e.do(http.MethodGet, "/.well-known/oauth-authorization-server", "", ""))
	if as["issuer"] != mcpURL || as["authorization_endpoint"] != appURL+"/oauth/authorize" ||
		as["token_endpoint"] != mcpURL+"/oauth/token" || as["code_challenge_methods_supported"].([]any)[0] != "S256" ||
		as["client_id_metadata_document_supported"] != nil {
		t.Errorf("server metadata: %v", as)
	}

	// Registration takes only the allowed redirect URI.
	w = e.do(http.MethodPost, "/oauth/register", "application/json", `{"redirect_uris":["https://evil.example/cb"],"client_name":"x"}`)
	if w.Code != http.StatusBadRequest || decode(t, w)["error"] != "invalid_redirect_uri" {
		t.Errorf("foreign redirect URI: %d %s", w.Code, w.Body)
	}
	e.clientID = e.register()

	// The consent page names the client and the user, and asks how long.
	_, challenge := pkce()
	w, page := e.open(alex, e.authQuery(e.clientID, challenge))
	if w.Code != http.StatusOK {
		t.Fatalf("consent page: %d %s", w.Code, w.Body)
	}
	for _, want := range []string{"Claude wants to use your Butaca library", "Alex (alex@example.com)", `name="decision" value="allow"`, `name="lifetime" value="1y" checked`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("consent page lacks %q", want)
		}
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "form-action 'self' https://claude.ai;") {
		t.Errorf("consent CSP: %s", csp)
	}

	// A cross-site POST of the consent form is refused.
	if w := e.appReq(alex, http.MethodPost, "/oauth/authorize", answer(page, "allow"), "cross-site"); w.Code != http.StatusForbidden {
		t.Errorf("cross-site consent: %d", w.Code)
	}
	// Declining goes back with access_denied.
	w = e.appReq(alex, http.MethodPost, "/oauth/authorize", answer(page, "deny"), "same-origin")
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || !strings.Contains(loc, "error=access_denied") || !strings.Contains(loc, "state=st-123") {
		t.Errorf("deny: %d %s", w.Code, loc)
	}

	// A wrong verifier spends the code.
	verifier, challenge := pkce()
	q := e.authQuery(e.clientID, challenge)
	allow := e.authQuery(e.clientID, challenge)
	allow.Set("decision", "allow")
	code := e.consent(alex, e.clientID, challenge)
	other, _ := pkce()
	other = strings.Replace(other, "v", "w", 1)
	if _, w := e.exchange(e.clientID, code, other); w.Code != http.StatusBadRequest || decode(t, w)["error"] != "invalid_grant" {
		t.Errorf("wrong verifier: %d %s", w.Code, w.Body)
	}
	if _, w := e.exchange(e.clientID, code, verifier); w.Code != http.StatusBadRequest {
		t.Errorf("code after a failed attempt: %d", w.Code)
	}
	// The consent page gone back to, or sent again, finds the request
	// answered rather than making a second code.
	w = e.appReq(alex, http.MethodGet, "/oauth/authorize?"+q.Encode(), nil, "cross-site")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "You already allowed this connection.") {
		t.Errorf("consent page after allowing: %d", w.Code)
	}
	if w := e.appReq(alex, http.MethodPost, "/oauth/authorize", allow, "same-origin"); w.Code != http.StatusOK || w.Header().Get("Location") != "" {
		t.Errorf("allowing twice: %d %s", w.Code, w.Header().Get("Location"))
	}

	// The right one gets tokens; using the code again revokes the grant.
	verifier, challenge = pkce()
	code = e.consent(alex, e.clientID, challenge)
	first, w := e.exchange(e.clientID, code, verifier)
	if w.Code != http.StatusOK {
		t.Fatalf("exchange: %d %s", w.Code, w.Body)
	}
	if _, w := e.exchange(e.clientID, code, verifier); w.Code != http.StatusBadRequest {
		t.Errorf("code reused: %d", w.Code)
	}
	if w := e.rpc(first.access, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusUnauthorized ||
		!strings.Contains(w.Header().Get("WWW-Authenticate"), `error="invalid_token"`) {
		t.Errorf("token of a grant whose code was reused: %d", w.Code)
	}

	// MCP over HTTP, as Alex and as Robin.
	a, r := e.connect(alex), e.connect(robin)
	w = e.rpc(a.access, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"claude-ai","version":"0"}}}`)
	if w.Code != http.StatusOK || w.Header().Get("Mcp-Session-Id") != "" || !strings.Contains(w.Body.String(), `"protocolVersion":"2025-11-25"`) {
		t.Errorf("initialize: %d %v %s", w.Code, w.Header(), w.Body)
	}
	if w := e.rpc(a.access, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); w.Code != http.StatusAccepted || w.Body.Len() != 0 {
		t.Errorf("notification: %d %s", w.Code, w.Body)
	}
	w = e.rpc(a.access, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	var list struct {
		Result struct{ Tools []struct{ Name string } }
	}
	json.Unmarshal(w.Body.Bytes(), &list)
	var names []string
	for _, tool := range list.Result.Tools {
		names = append(names, tool.Name)
	}
	if strings.Join(names, " ") != "search_library entry year_summary person backlog" {
		t.Errorf("remote tools: %v", names)
	}
	// A 2026-07-28 client: no initialize, its version and headers on every request.
	modern := func(method, name, params string) *httptest.ResponseRecorder {
		t.Helper()
		meta := `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`
		return e.do(http.MethodPost, "/mcp", "application/json", `{"jsonrpc":"2.0","id":1,"method":"`+method+`","params":{`+params+meta+`}}`,
			"Authorization", "Bearer "+a.access, "MCP-Protocol-Version", "2026-07-28", "Mcp-Method", method, "Mcp-Name", name)
	}
	if w := modern("server/discover", "", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"supportedVersions":["2026-07-28"]`) {
		t.Errorf("discover: %d %s", w.Code, w.Body)
	}
	if w := modern("tools/call", "year_summary", `"name":"year_summary","arguments":{"year":2024},`); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `"resultType":"complete"`) || strings.Contains(w.Body.String(), `"isError":true`) {
		t.Errorf("2026-07-28 tools/call: %d %s", w.Code, w.Body)
	}
	if w := e.rpc(a.access, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"query","arguments":{"sql":"SELECT 1"}}}`); !strings.Contains(w.Body.String(), "unknown tool: query") {
		t.Errorf("query over the remote endpoint: %s", w.Body)
	}
	if w := e.rpc(a.access, `{"jsonrpc":"2.0","id":3,"method":"resources/list"}`); strings.Contains(w.Body.String(), "schema") {
		t.Errorf("resources: %s", w.Body)
	}
	if text, _ := e.callTool(a.access, "search_library", `{}`); !strings.Contains(text, "The Long Orbit") {
		t.Errorf("Alex's library: %s", text)
	}
	text, _ := e.callTool(r.access, "search_library", `{}`)
	if strings.Contains(text, "The Long Orbit") || !strings.Contains(text, "Northbound") {
		t.Errorf("Robin's library: %s", text)
	}
	if text, _ := e.callTool(r.access, "entry", `{"id":1}`); strings.Contains(text, "The Long Orbit") {
		t.Errorf("Robin read Alex's entry: %s", text)
	}

	// Refresh tokens rotate; the old one coming back ends the grant.
	a2, w := e.refresh(e.clientID, a.refresh)
	if w.Code != http.StatusOK || a2.refresh == a.refresh || a2.scope != "library:read" {
		t.Fatalf("refresh: %d %s", w.Code, w.Body)
	}
	if text, _ := e.callTool(a2.access, "backlog", `{}`); !strings.Contains(text, "Quiet Valley") {
		t.Errorf("after refresh: %s", text)
	}
	if _, w := e.refresh(e.clientID, a.refresh); w.Code != http.StatusBadRequest || decode(t, w)["error"] != "invalid_grant" {
		t.Errorf("reused refresh token: %d %s", w.Code, w.Body)
	}
	if _, code := e.callTool(a2.access, "backlog", `{}`); code != http.StatusUnauthorized {
		t.Errorf("access token after refresh reuse: %d", code)
	}
	if _, w := e.refresh(e.clientID, a2.refresh); w.Code != http.StatusBadRequest {
		t.Errorf("newest refresh token after reuse: %d", w.Code)
	}
	if !strings.Contains(e.logs.String(), "refresh token reused") {
		t.Error("reuse not logged")
	}

	// Robin's grant is untouched; her own Settings list it, Alex can't
	// revoke it, she can.
	if _, code := e.callTool(r.access, "backlog", `{}`); code != http.StatusOK {
		t.Errorf("Robin after Alex's reuse: %d", code)
	}
	grants, err := oauth.NewGrants(e.rw, e.clock.Now, nil).List(t.Context(), 2)
	if err != nil || len(grants) != 1 {
		t.Fatalf("Robin's grants: %v %v", grants, err)
	}
	settings := e.appReq(robin, http.MethodGet, "/settings", nil, "same-origin")
	revokePath := "/settings/connections/" + e.ids.Encode(grants[0].ID) + "/revoke"
	if !strings.Contains(settings.Body.String(), `action="`+revokePath+`"`) || !strings.Contains(settings.Body.String(), resource) {
		t.Errorf("Robin's settings lack the connection:\n%s", settings.Body)
	}
	if w := e.appReq(alex, http.MethodPost, revokePath, url.Values{}, "same-origin"); w.Code != http.StatusNotFound {
		t.Errorf("Alex revoking Robin's grant: %d", w.Code)
	}
	if w := e.appReq(robin, http.MethodPost, revokePath, url.Values{}, "same-origin"); w.Code != http.StatusSeeOther {
		t.Errorf("Robin revoking her grant: %d", w.Code)
	}
	if _, code := e.callTool(r.access, "backlog", `{}`); code != http.StatusUnauthorized {
		t.Errorf("after revoking in Settings: %d", code)
	}
	if _, w := e.refresh(e.clientID, r.refresh); w.Code != http.StatusBadRequest {
		t.Errorf("refresh after revoking: %d", w.Code)
	}

	// RFC 7009 revocation by the client.
	a3 := e.connect(alex)
	if w := e.post("/oauth/revoke", url.Values{"token": {a3.refresh}, "client_id": {e.clientID}}); w.Code != http.StatusOK {
		t.Errorf("revoke endpoint: %d", w.Code)
	}
	if _, code := e.callTool(a3.access, "backlog", `{}`); code != http.StatusUnauthorized {
		t.Errorf("after the client revoked: %d", code)
	}

	// No secret reaches the log.
	for _, secret := range []string{a.access, a.refresh, a2.access, a2.refresh, r.access, verifier, code} {
		if strings.Contains(e.logs.String(), secret) {
			t.Fatalf("a secret is in the log")
		}
	}
	// And the database keeps only hashes.
	var n int
	e.rw.QueryRow(`SELECT count(*) FROM oauth_tokens WHERE hash IN (?, ?)`, a2.access, a2.refresh).Scan(&n)
	if n != 0 {
		t.Error("a token is stored as is")
	}
}

// Denying answers a request as allowing does: the consent page gone back
// to, or sent again, can't turn it into a connection, for as long as the
// answer is kept (a day, as for an allow).
func TestDenyIsFinal(t *testing.T) {
	t.Parallel()
	e := newEnv(t, Limits{})
	e.clientID = e.register()
	codes := func() (n int) {
		e.rw.QueryRow(`SELECT count(*) FROM oauth_codes WHERE scope != ''`).Scan(&n)
		return n
	}
	answered := func(name, login string, q url.Values, want string) {
		t.Helper()
		method, path, form := http.MethodPost, "/oauth/authorize", q
		if q.Get("decision") == "" {
			method, path, form = http.MethodGet, "/oauth/authorize?"+q.Encode(), nil
		}
		w := e.appReq(login, method, path, form, "same-origin")
		if w.Code != http.StatusOK || w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), want) ||
			strings.Contains(w.Body.String(), `name="decision"`) {
			t.Errorf("%s: %d %s\n%s", name, w.Code, w.Header().Get("Location"), w.Body)
		}
	}

	_, denied := pkce()
	_, page := e.open(alex, e.authQuery(e.clientID, denied))
	deny, allow := answer(page, "deny"), answer(page, "allow")
	w := e.appReq(alex, http.MethodPost, "/oauth/authorize", deny, "same-origin")
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || !strings.Contains(loc, "error=access_denied") {
		t.Fatalf("deny: %d %s", w.Code, loc)
	}
	// Back to the page, it says so and asks nothing; a copy of it kept by
	// the browser can't allow, or deny again.
	answered("page after denying", alex, page, "You denied this connection.")
	answered("allow after denying", alex, allow, "You denied this connection.")
	answered("deny twice", alex, deny, "You denied this connection.")
	// Nor once a code would have expired.
	e.clock.advance(oauth.CodeTTL + time.Minute)
	answered("allow a while after denying", alex, allow, "You denied this connection.")
	if n := codes(); n != 0 {
		t.Errorf("%d codes after denying", n)
	}
	// Nor by another user with the link.
	w = e.appReq(robin, http.MethodPost, "/oauth/authorize", allow, "same-origin")
	if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" || codes() != 0 {
		t.Errorf("Robin allowing what Alex denied: %d %s", w.Code, w.Header().Get("Location"))
	}

	// Allowing, then denying, is still the allow.
	verifier, challenge := pkce()
	deny = answer(e.authQuery(e.clientID, challenge), "deny")
	code := e.consent(alex, e.clientID, challenge)
	answered("deny after allowing", alex, deny, "You already allowed this connection.")
	if _, w := e.exchange(e.clientID, code, verifier); w.Code != http.StatusOK {
		t.Errorf("the code after denying it: %d %s", w.Code, w.Body)
	}

	// Like an allowed one, a denied request is forgotten with its code, a
	// day on; its page expired long before.
	e.clock.advance(25 * time.Hour)
	if _, err := e.auth.Prune(t.Context()); err != nil {
		t.Fatal(err)
	}
	answered("page a day after denying", alex, page, "This connection request has expired.")
	answered("allow a day after denying", alex, allow, "This connection request has expired.")
	if n := codes(); n != 0 {
		t.Errorf("%d codes a day after denying", n)
	}
}

// TestRequestExpiry: the user has RequestTTL from when the consent page
// was first shown to answer it. After that the page, reloaded, gone back
// to or sent as it was, says the request expired and gives out no code.
func TestRequestExpiry(t *testing.T) {
	t.Parallel()
	e := newEnv(t, Limits{})
	e.clientID = e.register()
	codes := func() (n int) {
		e.rw.QueryRow(`SELECT count(*) FROM oauth_codes`).Scan(&n)
		return n
	}
	expired := func(name string, w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code != http.StatusOK || w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), "This connection request has expired.") ||
			strings.Contains(w.Body.String(), `name="decision"`) {
			t.Errorf("%s: %d %s\n%s", name, w.Code, w.Header().Get("Location"), w.Body)
		}
	}

	// Just in time.
	verifier, challenge := pkce()
	_, page := e.open(alex, e.authQuery(e.clientID, challenge))
	e.clock.advance(oauth.RequestTTL - time.Second)
	w := e.appReq(alex, http.MethodPost, "/oauth/authorize", answer(page, "allow"), "same-origin")
	loc, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusSeeOther || loc.Query().Get("code") == "" {
		t.Fatalf("allowing just in time: %d %s", w.Code, loc)
	}
	if _, w := e.exchange(e.clientID, loc.Query().Get("code"), verifier); w.Code != http.StatusOK {
		t.Errorf("the code allowed just in time: %d %s", w.Code, w.Body)
	}

	// Too late: a tab left open, then Allow; going back or reloading;
	// Deny. None leaves a code.
	_, challenge = pkce()
	_, page = e.open(alex, e.authQuery(e.clientID, challenge))
	before := codes()
	e.clock.advance(oauth.RequestTTL)
	expired("allow when it expired", e.appReq(alex, http.MethodPost, "/oauth/authorize", answer(page, "allow"), "same-origin"))
	expired("the page reloaded", e.appReq(alex, http.MethodGet, "/oauth/authorize?"+page.Encode(), nil, "same-origin"))
	expired("deny when it expired", e.appReq(alex, http.MethodPost, "/oauth/authorize", answer(page, "deny"), "same-origin"))
	e.clock.advance(3 * 24 * time.Hour)
	expired("allow days later", e.appReq(alex, http.MethodPost, "/oauth/authorize", answer(page, "allow"), "same-origin"))
	if n := codes(); n != before {
		t.Errorf("%d codes after answering an expired request, %d before", n, before)
	}

	// The time can't be changed, or taken from another request's page, or
	// left out of the form.
	_, page = e.open(alex, e.authQuery(e.clientID, challenge))
	stamp, sig, _ := strings.Cut(page.Get("started"), ".")
	unix, _ := strconv.ParseInt(stamp, 10, 64)
	later := answer(page, "allow")
	later.Set("started", strconv.FormatInt(unix+3600, 10)+"."+sig)
	expired("a later time", e.appReq(alex, http.MethodPost, "/oauth/authorize", later, "same-origin"))
	_, other := pkce()
	_, otherPage := e.open(alex, e.authQuery(e.clientID, other))
	borrowed := answer(page, "allow")
	borrowed.Set("started", otherPage.Get("started"))
	expired("another request's time", e.appReq(alex, http.MethodPost, "/oauth/authorize", borrowed, "same-origin"))
	none := answer(page, "allow")
	none.Del("started")
	expired("no time", e.appReq(alex, http.MethodPost, "/oauth/authorize", none, "same-origin"))
	if n := codes(); n != before {
		t.Errorf("%d codes after forged times, %d before", n, before)
	}
	// The page shown fresh from the client's link is a new request, and
	// still works.
	if w := e.appReq(alex, http.MethodPost, "/oauth/authorize", answer(page, "allow"), "same-origin"); w.Code != http.StatusSeeOther {
		t.Errorf("allowing the fresh page: %d", w.Code)
	}
}

func TestExpiry(t *testing.T) {
	t.Parallel()
	e := newEnv(t, Limits{})
	tk := e.connect(alex)

	// The access token lasts an hour; refreshing gets a new one.
	e.clock.advance(61 * time.Minute)
	if _, code := e.callTool(tk.access, "backlog", `{}`); code != http.StatusUnauthorized {
		t.Errorf("access token after an hour: %d", code)
	}
	tk, w := e.refresh(e.clientID, tk.refresh)
	if w.Code != http.StatusOK {
		t.Fatalf("refresh: %d %s", w.Code, w.Body)
	}

	// Nothing ends a grant for being idle: two months later, a refresh
	// still works (the page offers a year by default).
	e.clock.advance(60 * 24 * time.Hour)
	if tk, w = e.refresh(e.clientID, tk.refresh); w.Code != http.StatusOK {
		t.Fatalf("refresh after 60 idle days: %d %s", w.Code, w.Body)
	}

	// A grant lasts as long as its user chose, however active.
	month := e.connectFor(alex, "30d")
	for range 2 {
		e.clock.advance(14 * 24 * time.Hour)
		if month, w = e.refresh(e.clientID, month.refresh); w.Code != http.StatusOK {
			t.Fatalf("refresh within 30 days: %d %s", w.Code, w.Body)
		}
	}
	e.clock.advance(2*24*time.Hour + time.Minute)
	if _, w := e.refresh(e.clientID, month.refresh); w.Code != http.StatusBadRequest {
		t.Errorf("refresh after 30 days: %d %s", w.Code, w.Body)
	}

	// One with no limit lasts until revoked.
	forever := e.connectFor(alex, "none")
	e.clock.advance(3 * 365 * 24 * time.Hour)
	if _, w := e.refresh(e.clientID, forever.refresh); w.Code != http.StatusOK {
		t.Errorf("refresh of a grant with no limit, years later: %d %s", w.Code, w.Body)
	}

	// An authorization code lasts a minute.
	verifier, challenge := pkce()
	code := e.consent(alex, e.clientID, challenge)
	e.clock.advance(61 * time.Second)
	if _, w := e.exchange(e.clientID, code, verifier); w.Code != http.StatusBadRequest {
		t.Errorf("code after a minute: %d", w.Code)
	}

	// Pruning drops expired tokens and those of ended grants, keeps
	// grants and the live one's refresh token.
	if _, err := e.auth.Prune(t.Context()); err != nil {
		t.Fatal(err)
	}
	var ended, live, grants int
	e.rw.QueryRow(`SELECT count(*) FROM oauth_tokens t JOIN oauth_grants g ON g.id = t.grant_id WHERE g.expires_at <= ?`, db.Time(e.clock.Now())).Scan(&ended)
	e.rw.QueryRow(`SELECT count(*) FROM oauth_tokens WHERE kind = 'refresh' AND used_at IS NULL`).Scan(&live)
	e.rw.QueryRow(`SELECT count(*) FROM oauth_grants`).Scan(&grants)
	if grants != 3 || ended != 0 || live != 1 {
		t.Errorf("after pruning: %d grants, %d tokens of ended ones, %d live refresh tokens", grants, ended, live)
	}
}

func TestAccess(t *testing.T) {
	t.Parallel()
	e := newEnv(t, Limits{})
	e.clientID = e.register()
	_, challenge := pkce()
	q := e.authQuery(e.clientID, challenge)
	q.Set("decision", "allow")
	// Someone not in the allow-list never reaches the page.
	if w := e.appReq("mallory@example.com", http.MethodGet, "/oauth/authorize?"+q.Encode(), nil, "cross-site"); w.Code != http.StatusForbidden {
		t.Errorf("consent as a stranger: %d", w.Code)
	}

	// Bad requests: an unknown client or redirect URI is shown, not
	// redirected; a missing PKCE challenge goes back as an error.
	bad := e.authQuery("nobody", challenge)
	if w := e.appReq(alex, http.MethodGet, "/oauth/authorize?"+bad.Encode(), nil, "cross-site"); w.Code != http.StatusBadRequest {
		t.Errorf("unknown client: %d", w.Code)
	}
	bad = e.authQuery(e.clientID, challenge)
	bad.Set("redirect_uri", "https://claude.ai/api/mcp/auth_callback/x")
	if w := e.appReq(alex, http.MethodGet, "/oauth/authorize?"+bad.Encode(), nil, "cross-site"); w.Code != http.StatusBadRequest {
		t.Errorf("other redirect URI: %d %s", w.Code, w.Header().Get("Location"))
	}
	for k, v := range map[string]string{"code_challenge_method": "plain", "code_challenge": "", "resource": "https://elsewhere.example/mcp", "scope": "admin"} {
		bad = e.authQuery(e.clientID, challenge)
		bad.Set(k, v)
		w := e.appReq(alex, http.MethodGet, "/oauth/authorize?"+bad.Encode(), nil, "cross-site")
		if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || !strings.HasPrefix(loc, callback+"?") || !strings.Contains(loc, "error=") {
			t.Errorf("%s=%s: %d %s", k, v, w.Code, loc)
		}
	}

	// A token for another audience is refused (minted directly: the
	// server never issues one).
	tk := e.connect(alex)
	if _, err := e.rw.Exec(`UPDATE oauth_grants SET resource = 'https://other.example.ts.net/mcp'`); err != nil {
		t.Fatal(err)
	}
	if _, code := e.callTool(tk.access, "backlog", `{}`); code != http.StatusUnauthorized {
		t.Errorf("token for another resource: %d", code)
	}
	e.rw.Exec(`UPDATE oauth_grants SET resource = ?`, resource)
	// So is one whose grant lacks the read scope.
	e.rw.Exec(`UPDATE oauth_grants SET scope = 'other'`)
	if _, code := e.callTool(tk.access, "backlog", `{}`); code != http.StatusUnauthorized {
		t.Errorf("token without library:read: %d", code)
	}
	e.rw.Exec(`UPDATE oauth_grants SET scope = 'library:read'`)
	verifier, challenge := pkce()
	pending := e.consent(alex, e.clientID, challenge)

	// Taking Alex off BUTACA_ALLOWED_LOGINS ends his grant on its next use.
	off, err := oauth.New(oauth.Config{App: web.OAuthApp, DB: e.rw, Issuer: mcpURL, AppURL: appURL, RedirectURIs: []string{callback},
		AllowedLogins: []string{robin}, Now: e.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	h := Handler(Config{OAuth: off, Server: library(e.ro, e.ids, nil), Log: slog.New(slog.DiscardHandler), Now: e.clock.Now})
	// A code given before is no longer redeemed.
	tr := httptest.NewRequest(http.MethodPost, mcpURL+"/oauth/token", strings.NewReader(url.Values{
		"grant_type": {"authorization_code"}, "code": {pending}, "redirect_uri": {callback},
		"client_id": {e.clientID}, "code_verifier": {verifier}, "resource": {resource}}.Encode()))
	tr.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tw := httptest.NewRecorder()
	h.ServeHTTP(tw, tr)
	if tw.Code != http.StatusBadRequest || decode(t, tw)["error"] != "invalid_grant" {
		t.Errorf("code redeemed after the login was taken off: %d %s", tw.Code, tw.Body)
	}
	r := httptest.NewRequest(http.MethodPost, mcpURL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+tk.access)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("after the login was taken off: %d", w.Code)
	}
	var by string
	e.rw.QueryRow(`SELECT revoked_by FROM oauth_grants ORDER BY id DESC LIMIT 1`).Scan(&by)
	if by != "access" {
		t.Errorf("grant revoked_by = %q", by)
	}
}

func TestPublicHandlerServesNothingElse(t *testing.T) {
	t.Parallel()
	e := newEnv(t, Limits{})
	for _, p := range []string{"/", "/settings", "/entries/1", "/healthz", "/oauth/authorize", "/static/app.css",
		"/library", "/export/json", "/mcp/", "/.well-known/openid-configuration"} {
		for _, m := range []string{http.MethodGet, http.MethodPost} {
			w := e.do(m, p, "application/x-www-form-urlencoded", "", "Tailscale-User-Login", alex)
			if w.Code != http.StatusNotFound {
				t.Errorf("%s %s: %d, want 404", m, p, w.Code)
			}
			if strings.Contains(w.Body.String(), "<html") {
				t.Errorf("%s %s: an app page", m, p)
			}
		}
	}
	// The identity header means nothing on /mcp.
	w := e.do(http.MethodPost, "/mcp", "application/json", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, "Tailscale-User-Login", alex)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("/mcp with an identity header: %d", w.Code)
	}
	// Tokens are read from the header only, never the query string.
	tk := e.connect(alex)
	w = e.do(http.MethodPost, "/mcp?access_token="+tk.access, "application/json", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("token in the query string: %d", w.Code)
	}
	// Transport rules: POST only, JSON only, a known protocol version, our
	// Origin or none, bounded bodies.
	auth := []string{"Authorization", "Bearer " + tk.access}
	if w := e.do(http.MethodGet, "/mcp", "", "", auth...); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET /mcp: %d", w.Code)
	}
	if w := e.do(http.MethodPost, "/mcp", "text/plain", "{}", auth...); w.Code != http.StatusUnsupportedMediaType {
		t.Errorf("text body: %d", w.Code)
	}
	if w := e.do(http.MethodPost, "/mcp", "application/json", `{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		append(auth, "MCP-Protocol-Version", "1999-01-01")...); w.Code != http.StatusBadRequest {
		t.Errorf("unknown protocol version: %d", w.Code)
	}
	if w := e.do(http.MethodPost, "/mcp", "application/json", `{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		append(auth, "Origin", "https://evil.example")...); w.Code != http.StatusForbidden {
		t.Errorf("foreign Origin: %d", w.Code)
	}
	if w := e.do(http.MethodPost, "/mcp", "application/json", `{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		append(auth, "Origin", mcpURL)...); w.Code != http.StatusOK {
		t.Errorf("own Origin: %d", w.Code)
	}
	if w := e.do(http.MethodPost, "/mcp", "application/json", "{"+strings.Repeat(" ", maxBody)+"}", auth...); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("huge body: %d", w.Code)
	}
	if w := e.do(http.MethodPost, "/mcp", "application/json", `{not json`, auth...); w.Code != http.StatusBadRequest {
		t.Errorf("bad JSON: %d", w.Code)
	}
	if w := e.do(http.MethodPost, "/oauth/token", "application/x-www-form-urlencoded", "grant_type="+strings.Repeat("x", 20<<10)); w.Code != http.StatusBadRequest {
		t.Errorf("huge token request: %d", w.Code)
	}
}

func TestRateLimits(t *testing.T) {
	t.Parallel()
	e := newEnv(t, Limits{
		PerGrant: 3, PerUser: 4, UserConcurrency: 1, Concurrency: 2, Wait: 50 * time.Millisecond,
		Token: 100, Register: 2, FailedAuth: 2,
	})
	a1, a2, r := e.connect(alex), e.connect(alex), e.connect(robin)
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	for i := range 3 {
		if w := e.rpc(a1.access, ping); w.Code != http.StatusOK {
			t.Fatalf("call %d: %d", i, w.Code)
		}
	}
	w := e.rpc(a1.access, ping)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Errorf("4th call in a minute on one grant: %d", w.Code)
	}
	// Alex's other grant shares his per-user budget (4): one more call.
	if w := e.rpc(a2.access, ping); w.Code != http.StatusOK {
		t.Errorf("other grant: %d", w.Code)
	}
	if w := e.rpc(a2.access, ping); w.Code != http.StatusTooManyRequests {
		t.Errorf("past the per-user budget: %d", w.Code)
	}
	// Robin isn't affected.
	if w := e.rpc(r.access, ping); w.Code != http.StatusOK {
		t.Errorf("Robin: %d", w.Code)
	}
	// The budget refills.
	e.clock.advance(time.Minute)
	if w := e.rpc(a1.access, ping); w.Code != http.StatusOK {
		t.Errorf("after a minute: %d", w.Code)
	}
	// Registration: two an hour here (one was used by connect).
	e.register()
	if w := e.do(http.MethodPost, "/oauth/register", "application/json", `{"redirect_uris":["`+callback+`"]}`); w.Code != http.StatusTooManyRequests {
		t.Errorf("third registration: %d", w.Code)
	}
	// Failed authentication: two a minute, then 429.
	for range 2 {
		e.do(http.MethodPost, "/mcp", "application/json", ping, "Authorization", "Bearer nope")
	}
	if w := e.do(http.MethodPost, "/mcp", "application/json", ping, "Authorization", "Bearer nope"); w.Code != http.StatusTooManyRequests {
		t.Errorf("failed auth flood: %d", w.Code)
	}
	if w := e.rpc(r.access, ping); w.Code != http.StatusOK {
		t.Errorf("a valid token during a flood: %d", w.Code)
	}
}

func TestSlots(t *testing.T) {
	t.Parallel()
	s := newSlots(1, 2)
	ctx := t.Context()
	rel1, ok := s.acquire(ctx, 1, 0)
	if !ok {
		t.Fatal("first slot")
	}
	if _, ok := s.acquire(ctx, 1, 0); ok {
		t.Error("a second call for the same user ran at once")
	}
	rel2, ok := s.acquire(ctx, 2, 0)
	if !ok {
		t.Fatal("another user")
	}
	if _, ok := s.acquire(ctx, 3, 0); ok {
		t.Error("a third call overall ran at once")
	}
	rel1()
	rel3, ok := s.acquire(ctx, 3, 0)
	if !ok {
		t.Error("slot not freed")
	}
	go rel2()
	rel4, ok := s.acquire(ctx, 4, time.Hour)
	if !ok {
		t.Error("a call waiting for a slot didn't get the one freed")
	}
	rel3()
	rel4()
}

// A code is bound to everything about the request that made it: the
// client, the redirect URI, the resource and a well-formed PKCE verifier.
// A request that differs in any is refused, and the code is spent.
func TestCodeExchangeRefusals(t *testing.T) {
	t.Parallel()
	e := newEnv(t, Limits{})
	e.clientID = e.register()
	other := e.register()
	short := strings.Repeat("a", 42) // one under RFC 7636's minimum
	sum := sha256.Sum256([]byte(short))
	shortChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
	for _, c := range []struct {
		name      string
		challenge string
		change    func(f url.Values, verifier string)
		want      string
	}{
		{"another client", "", func(f url.Values, _ string) { f.Set("client_id", other) }, "invalid_grant"},
		{"another redirect URI", "", func(f url.Values, _ string) { f.Set("redirect_uri", callback+"x") }, "invalid_grant"},
		{"another resource", "", func(f url.Values, _ string) { f.Set("resource", mcpURL+"/other") }, "invalid_target"},
		{"no verifier", "", func(f url.Values, _ string) { f.Del("code_verifier") }, "invalid_grant"},
		{"a verifier too short, though it hashes right", shortChallenge, func(f url.Values, _ string) { f.Set("code_verifier", short) }, "invalid_grant"},
	} {
		verifier, challenge := pkce()
		if c.challenge != "" {
			challenge = c.challenge
		}
		code := e.consent(alex, e.clientID, challenge)
		f := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {callback},
			"client_id": {e.clientID}, "code_verifier": {verifier}, "resource": {resource}}
		c.change(f, verifier)
		w := e.post("/oauth/token", f)
		if w.Code != http.StatusBadRequest || decode(t, w)["error"] != c.want {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body)
		}
		if c.challenge == "" {
			if _, w := e.exchange(e.clientID, code, verifier); w.Code != http.StatusBadRequest {
				t.Errorf("%s: the right request after it: %d", c.name, w.Code)
			}
		}
	}
}

// RFC 7009: a client revokes only its own tokens, an access token ends
// alone, and an unknown token is answered like a known one.
func TestRevoke(t *testing.T) {
	t.Parallel()
	e := newEnv(t, Limits{})
	a := e.connect(alex)
	revoke := func(clientID, token string) *httptest.ResponseRecorder {
		return e.post("/oauth/revoke", url.Values{"token": {token}, "client_id": {clientID}})
	}

	// Another client holding the token can't end it, and learns nothing.
	other := e.register()
	if w := revoke(other, a.refresh); w.Code != http.StatusOK {
		t.Errorf("another client's revoke: %d", w.Code)
	}
	if w := revoke(other, a.access); w.Code != http.StatusOK {
		t.Errorf("another client's revoke of the access token: %d", w.Code)
	}
	if _, code := e.callTool(a.access, "backlog", `{}`); code != http.StatusOK {
		t.Errorf("after another client's revoke: %d", code)
	}

	// Unknown tokens get the same answer.
	if w := revoke(e.clientID, "butaca_r_unknown"); w.Code != http.StatusOK {
		t.Errorf("unknown token: %d", w.Code)
	}
	if w := revoke(e.clientID, ""); w.Code != http.StatusBadRequest || decode(t, w)["error"] != "invalid_request" {
		t.Errorf("no token: %d %s", w.Code, w.Body)
	}

	// Revoking the access token ends it; the grant goes on.
	if w := revoke(e.clientID, a.access); w.Code != http.StatusOK {
		t.Errorf("revoking the access token: %d", w.Code)
	}
	if _, code := e.callTool(a.access, "backlog", `{}`); code != http.StatusUnauthorized {
		t.Errorf("revoked access token: %d", code)
	}
	a2, w := e.refresh(e.clientID, a.refresh)
	if w.Code != http.StatusOK {
		t.Fatalf("refresh after revoking the access token: %d %s", w.Code, w.Body)
	}
	if _, code := e.callTool(a2.access, "backlog", `{}`); code != http.StatusOK {
		t.Errorf("new access token: %d", code)
	}
}

// An over-long state goes back to the client as an error, not into a
// code.
func TestAuthorizeStateTooLong(t *testing.T) {
	t.Parallel()
	e := newEnv(t, Limits{})
	e.clientID = e.register()
	_, challenge := pkce()
	q := e.authQuery(e.clientID, challenge)
	q.Set("state", strings.Repeat("s", 1025))
	w := e.appReq(alex, http.MethodGet, "/oauth/authorize?"+q.Encode(), nil, "cross-site")
	loc, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusSeeOther || loc == nil || !strings.HasPrefix(loc.String(), callback+"?") || loc.Query().Get("error") != "invalid_request" {
		t.Errorf("state of 1025 bytes: %d %s", w.Code, w.Header().Get("Location"))
	}
}

// TestTokens makes a token in Settings and uses it as a client that
// takes a pasted one does: shown once, read-only like a connection,
// seen in Settings, and gone when revoked or when its time is up.
func TestTokens(t *testing.T) {
	t.Parallel()
	e := newEnv(t, Limits{})
	page := func(path string) string {
		t.Helper()
		w := e.appReq(alex, http.MethodGet, path, nil, "same-origin")
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d", path, w.Code)
		}
		return w.Body.String()
	}
	if !strings.Contains(page("/settings/tokens/new"), `name="lifetime" value="90d" checked`) {
		t.Error("a first token isn't offered 90 days")
	}
	// A refused form makes nothing and comes back as sent; a lifetime it
	// doesn't offer comes back as the default.
	tokens := func() (n int) {
		e.rw.QueryRow(`SELECT count(*) FROM oauth_grants`).Scan(&n)
		return n
	}
	before := tokens()
	for _, c := range []struct {
		name       string
		form       url.Values
		want, lack string
	}{
		{"a blank name", url.Values{"name": {"  "}, "lifetime": {"30d"}}, `name="lifetime" value="30d" checked`, ""},
		{"an unknown lifetime", url.Values{"name": {"Laptop"}, "lifetime": {"7y"}}, `name="lifetime" value="90d" checked`, `value="7y"`},
	} {
		w := e.appReq(alex, http.MethodPost, "/settings/tokens", c.form, "same-origin")
		body := w.Body.String()
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(body, c.want) || (c.lack != "" && strings.Contains(body, c.lack)) {
			t.Errorf("%s: %d\n%s", c.name, w.Code, body)
		}
		if c.form.Get("name") == "Laptop" && !strings.Contains(body, `value="Laptop"`) {
			t.Errorf("%s: the name isn't kept", c.name)
		}
	}
	if n := tokens(); n != before {
		t.Errorf("refused forms made %d tokens", n-before)
	}
	w := e.appReq(alex, http.MethodPost, "/settings/tokens", url.Values{"name": {"Steve laptop"}, "lifetime": {"30d"}}, "same-origin")
	shown := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(shown, "/settings/tokens/") {
		t.Fatalf("making a token: %d %s", w.Code, shown)
	}
	w = e.appReq(alex, http.MethodGet, shown, nil, "same-origin")
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Error("the token's page may be stored")
	}
	token := regexp.MustCompile(`value="(butaca_p_[^"]+)"`).FindStringSubmatch(w.Body.String())
	if token == nil {
		t.Fatalf("no token on its page:\n%s", w.Body)
	}
	if again := page(shown); strings.Contains(again, token[1]) || !strings.Contains(again, "was shown once") {
		t.Error("the token is shown twice")
	}
	if !strings.Contains(page("/settings"), "…"+token[1][len(token[1])-4:]+" · Reads · Never seen") {
		t.Error("Settings doesn't tell the token apart, or says it was seen")
	}
	if !strings.Contains(page("/settings/tokens/new"), `name="lifetime" value="30d" checked`) {
		t.Error("the next token isn't offered the last one's lifetime")
	}

	if _, code := e.callTool(token[1], "backlog", `{}`); code != http.StatusOK {
		t.Fatalf("calling a tool with the token: %d", code)
	}
	if !strings.Contains(page("/settings"), "· Seen today ·") {
		t.Error("Settings doesn't say the token was seen")
	}

	// It lasts its 30 days, then works no more.
	e.clock.advance(29 * 24 * time.Hour)
	if _, code := e.callTool(token[1], "backlog", `{}`); code != http.StatusOK {
		t.Errorf("token on day 29: %d", code)
	}
	e.clock.advance(24*time.Hour + time.Minute)
	if _, code := e.callTool(token[1], "backlog", `{}`); code != http.StatusUnauthorized {
		t.Errorf("token after 30 days: %d", code)
	}

	// Revoking one ends it at once.
	w = e.appReq(alex, http.MethodPost, "/settings/tokens", url.Values{"name": {"Script"}, "lifetime": {"none"}}, "same-origin")
	second := w.Header().Get("Location")
	token = regexp.MustCompile(`value="(butaca_p_[^"]+)"`).FindStringSubmatch(page(second))
	if token == nil {
		t.Fatal("no second token")
	}
	if !strings.Contains(page("/settings"), "no end date") {
		t.Error("a token with no limit doesn't say so")
	}
	id := strings.TrimPrefix(second, "/settings/tokens/")
	if w := e.appReq(alex, http.MethodPost, "/settings/connections/"+id+"/revoke", url.Values{}, "same-origin"); w.Code != http.StatusSeeOther {
		t.Fatalf("revoking: %d", w.Code)
	}
	if _, code := e.callTool(token[1], "backlog", `{}`); code != http.StatusUnauthorized {
		t.Errorf("revoked token: %d", code)
	}
	if w := e.appReq(alex, http.MethodGet, second, nil, "same-origin"); w.Code != http.StatusNotFound {
		t.Errorf("a revoked token's page: %d", w.Code)
	}
	// Every login the app allows can make one.
	if w := e.appReq(robin, http.MethodGet, "/settings/tokens/new", nil, "same-origin"); w.Code != http.StatusOK {
		t.Errorf("new token as another user: %d", w.Code)
	}
}
