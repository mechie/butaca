package oauth

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
)

// The whole flow is also tested end to end, through the public handler,
// in kit/remote; these pin each step here, where a change to this
// package is mutation-tested against its own tests.

const (
	testIssuer   = "https://butaca-mcp.example.ts.net"
	testApp      = "https://butaca.example.ts.net"
	testCallback = "https://claude.ai/api/mcp/auth_callback"
	testResource = testIssuer + "/mcp"
	testLoopback = "http://127.0.0.1:8123/cb"
)

var butaca = App{Name: "Butaca", Prefix: "butaca", Noun: "library"}

var testStart = time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)

// testEnv is a migrated database with three users (alex and robin
// allowed, sam not) and two clients (c1 with one redirect URI, c2 with
// two), and a server whose clock the test moves.
type testEnv struct {
	t    *testing.T
	db   *sql.DB
	s    *Server
	g    *Grants
	now  time.Time
	logs *bytes.Buffer
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	e := &testEnv{t: t, db: dbtest.Migrated(t), now: testStart, logs: &bytes.Buffer{}}
	e.exec(`INSERT INTO users (id, display_name, auth_subject, locale) VALUES
		(1, 'Alex', 'alex@example.com', 'ca'), (2, 'Robin', 'robin@example.com', NULL), (3, 'Sam', 'sam@example.com', NULL)`)
	e.exec(`INSERT INTO oauth_clients (id, name, redirect_uris, created_at) VALUES ('c1', 'Claude', ?, ?), ('c2', 'Agent', ?, ?)`,
		`["`+testCallback+`"]`, ts(testStart), `["`+testCallback+`","`+testLoopback+`"]`, ts(testStart))
	log := slog.New(slog.NewTextHandler(e.logs, nil))
	var err error
	e.s, err = New(Config{App: butaca, DB: e.db, Issuer: testIssuer, AppURL: testApp, RedirectURIs: []string{testCallback},
		AllowedLogins: []string{" Alex@Example.com ", "robin@example.com", "  "}, Now: e.clock, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	e.g = NewGrants(e.db, e.clock, log)
	return e
}

func (e *testEnv) clock() time.Time { return e.now }

func (e *testEnv) advance(d time.Duration) { e.now = e.now.Add(d) }

func (e *testEnv) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.db.Exec(q, args...); err != nil {
		e.t.Fatal(err)
	}
}

// str reads one value as text, NULL as "<null>".
func (e *testEnv) str(q string, args ...any) string {
	e.t.Helper()
	var v sql.NullString
	if err := e.db.QueryRow(q, args...).Scan(&v); err != nil {
		e.t.Fatal(err)
	}
	if !v.Valid {
		return "<null>"
	}
	return v.String
}

// pkcePair returns a verifier made of c and its S256 challenge.
func pkcePair(c string) (verifier, challenge string) {
	verifier = strings.Repeat(c, 43)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func authQuery(client, challenge string) url.Values {
	return url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {testCallback},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "state": {"st"}}
}

// code has the user consent to client's request and returns the code.
func (e *testEnv) code(client string, user int64, challenge string, l Lifetime, write bool) string {
	e.t.Helper()
	a, err := e.s.CheckAuthorize(e.t.Context(), authQuery(client, challenge))
	if err != nil {
		e.t.Fatal(err)
	}
	to, err := e.s.IssueCode(e.t.Context(), user, a, l, write)
	if err != nil {
		e.t.Fatal(err)
	}
	u, err := url.Parse(to)
	if err != nil {
		e.t.Fatal(err)
	}
	return u.Query().Get("code")
}

func (e *testEnv) postBody(h http.HandlerFunc, ctype, body string, basic ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, testIssuer+"/oauth/x", strings.NewReader(body))
	r.Header.Set("Content-Type", ctype)
	if len(basic) > 0 {
		r.SetBasicAuth(basic[0], "")
	}
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

func (e *testEnv) post(h http.HandlerFunc, form url.Values, basic ...string) *httptest.ResponseRecorder {
	return e.postBody(h, "application/x-www-form-urlencoded", form.Encode(), basic...)
}

func (e *testEnv) exchange(client, code, verifier string) *httptest.ResponseRecorder {
	return e.post(e.s.HandleToken, url.Values{"grant_type": {"authorization_code"}, "client_id": {client}, "code": {code},
		"redirect_uri": {testCallback}, "code_verifier": {verifier}})
}

func (e *testEnv) refresh(client, token string) *httptest.ResponseRecorder {
	return e.post(e.s.HandleToken, url.Values{"grant_type": {"refresh_token"}, "client_id": {client}, "refresh_token": {token}})
}

func (e *testEnv) tokens(w *httptest.ResponseRecorder) tokenResponse {
	e.t.Helper()
	var tr tokenResponse
	if w.Code != http.StatusOK {
		e.t.Fatalf("token request: %d %s", w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &tr); err != nil {
		e.t.Fatal(err)
	}
	return tr
}

// connect makes a connection for user on c1 and returns its tokens.
func (e *testEnv) connect(user int64, l Lifetime, write bool) tokenResponse {
	e.t.Helper()
	v, c := pkcePair(string(rune('a' + e.now.Second()%26)))
	e.exec(`DELETE FROM oauth_codes WHERE code_challenge = ?`, c)
	return e.tokens(e.exchange("c1", e.code("c1", user, c, l, write), v))
}

func (e *testEnv) authn(header string) (*Grant, error) {
	r := httptest.NewRequest(http.MethodPost, testResource, nil)
	if header != "" {
		r.Header.Set("Authorization", header)
	}
	return e.s.Authenticate(e.t.Context(), r)
}

// oauthError is a refused request's status, error and description.
func oauthError(w *httptest.ResponseRecorder) string {
	var m map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return strings.TrimSpace(http.StatusText(w.Code) + " " + m["error"] + ": " + m["error_description"])
}

func TestNewRedirectURIs(t *testing.T) {
	t.Parallel()
	for _, u := range []string{"//c.example/cb", "https://c.example/cb#x", "https:///cb", "mailto:x@example.com", "%zz"} {
		if _, err := New(Config{App: butaca, Issuer: testIssuer, AppURL: testApp, RedirectURIs: []string{u}}); err == nil {
			t.Errorf("redirect URI %q accepted", u)
		}
	}
	s, err := New(Config{App: butaca, Issuer: testIssuer, AppURL: testApp, RedirectURIs: []string{testCallback},
		AllowedLogins: []string{" Alex@Example.com ", "", "  "}})
	if err != nil {
		t.Fatal(err)
	}
	if !s.allowed("alex@example.com") || !s.allowed(" ALEX@example.com") || s.allowed("") || s.allowed("robin@example.com") {
		t.Errorf("allowed logins: %v", s.logins)
	}
	if s.now == nil || s.log == nil {
		t.Error("no default clock or log")
	}
	if s.Issuer() != testIssuer || s.ResourceMetadataURL() != testIssuer+"/.well-known/oauth-protected-resource/mcp" {
		t.Errorf("issuer %s, metadata %s", s.Issuer(), s.ResourceMetadataURL())
	}
	if butaca.GrantScope(true) != "library:read library:write" || butaca.GrantScope(false) != "library:read" {
		t.Error("GrantScope")
	}
}

func TestCheckAuthorize(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t)
	_, c := pkcePair("a")
	check := func(q url.Values) (*AuthRequest, *AuthError) {
		t.Helper()
		a, err := e.s.CheckAuthorize(t.Context(), q)
		if err == nil {
			return a, nil
		}
		ae, ok := err.(*AuthError)
		if !ok {
			t.Fatalf("%v: %v", q, err)
		}
		return a, ae
	}
	with := func(k string, v ...string) url.Values {
		q := authQuery("c1", c)
		q[k] = v
		return q
	}
	without := func(k string) url.Values {
		q := authQuery("c1", c)
		q.Del(k)
		return q
	}

	a, ae := check(authQuery("c1", c))
	if ae != nil {
		t.Fatal(ae)
	}
	if a.Client.ID != "c1" || a.Client.Name != "Claude" || !a.Client.CreatedAt.Equal(testStart) || a.RedirectURI != testCallback ||
		a.State != "st" || a.CodeChallenge != c || a.Scope != "" || a.Resource != testResource {
		t.Errorf("request %+v", a)
	}
	if a.RedirectHost() != "claude.ai" || a.RedirectOrigin() != "https://claude.ai" {
		t.Errorf("host %s, origin %s", a.RedirectHost(), a.RedirectOrigin())
	}
	if again, ae := check(a.Fields()); ae != nil || again.RedirectURI != testCallback || again.Resource != testResource {
		t.Errorf("its own fields: %+v %v", again, ae)
	}
	// A client with one redirect URI may leave it out; with two it may not.
	if a, ae := check(without("redirect_uri")); ae != nil || a.RedirectURI != testCallback {
		t.Errorf("no redirect_uri, one registered: %+v %v", a, ae)
	}
	q := authQuery("c2", c)
	q.Del("redirect_uri")
	if _, ae := check(q); ae == nil || ae.Redirect || ae.Code != "invalid_request" {
		t.Errorf("no redirect_uri, two registered: %v", ae)
	}
	// A loopback one matches on any port.
	q = authQuery("c2", c)
	q.Set("redirect_uri", "http://127.0.0.1:50000/cb")
	if a, ae := check(q); ae != nil || a.RedirectURI != "http://127.0.0.1:50000/cb" {
		t.Errorf("loopback on another port: %+v %v", a, ae)
	}
	// resource may repeat (each must name the MCP endpoint); nothing else.
	if _, ae := check(with("resource", testResource, testResource+"/")); ae != nil {
		t.Errorf("repeated resource: %v", ae)
	}
	if _, ae := check(with("resource", testResource, "https://evil.example/mcp")); ae == nil || ae.Code != "invalid_target" || !ae.Redirect {
		t.Errorf("a repeated resource naming another: %v", ae)
	}
	for _, k := range []string{"state", "scope", "client_id"} {
		v := authQuery("c1", c).Get(k)
		if _, ae := check(with(k, v, v)); ae == nil || ae.Code != "invalid_request" || ae.Description != "repeated parameter "+k || ae.Redirect {
			t.Errorf("repeated %s: %v", k, ae)
		}
	}
	if _, ae := check(with("state", strings.Repeat("s", maxState))); ae != nil {
		t.Errorf("state of %d: %v", maxState, ae)
	}
	if a, ae := check(with("state", strings.Repeat("s", maxState+1))); ae == nil || ae.Description != "state too long" || !ae.Redirect || a == nil {
		t.Errorf("state of %d: %v", maxState+1, ae)
	}
	for name, c := range map[string]struct {
		q              url.Values
		code, desc     string
		redirect       bool
		requestShowing bool
	}{
		"no client":       {without("client_id"), "invalid_client", "unknown client", false, false},
		"unknown client":  {with("client_id", "c9"), "invalid_client", "unknown client", false, false},
		"other redirect":  {with("redirect_uri", "https://claude.ai/other"), "invalid_request", "redirect_uri not registered for this client", false, false},
		"token":           {with("response_type", "token"), "unsupported_response_type", "only response_type=code", true, true},
		"plain":           {with("code_challenge_method", "plain"), "invalid_request", "PKCE with code_challenge_method=S256 is required", true, true},
		"short challenge": {with("code_challenge", c[:42]), "invalid_request", "invalid code_challenge", true, true},
		"scope":           {with("scope", "library:admin"), "invalid_scope", "the scopes are " + butaca.Scopes(), true, true},
		"resource":        {with("resource", "https://evil.example/mcp"), "invalid_target", "resource must be " + testResource, true, true},
	} {
		a, ae := check(c.q)
		if ae == nil || ae.Code != c.code || ae.Description != c.desc || ae.Redirect != c.redirect || (a != nil) != c.requestShowing {
			t.Errorf("%s: %+v %v", name, a, ae)
		}
		if ae != nil && ae.Error() != c.code+": "+c.desc {
			t.Errorf("%s: Error() %q", name, ae.Error())
		}
	}
}

func TestIssueCodeAndRedirects(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t)
	_, c := pkcePair("a")
	a, err := e.s.CheckAuthorize(t.Context(), authQuery("c1", c))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.s.Answered(t.Context(), 1, a); err != nil || got != Unanswered {
		t.Fatalf("answered before consent: %v %v", got, err)
	}
	to, err := e.s.IssueCode(t.Context(), 1, a, Days90, true)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(to)
	code := u.Query().Get("code")
	if u.Scheme+"://"+u.Host+u.Path != testCallback || u.Query().Get("iss") != testIssuer || u.Query().Get("state") != "st" ||
		!strings.HasPrefix(code, "butaca_c_") || len(code) != len("butaca_c_")+43 {
		t.Errorf("redirect %s", to)
	}
	if got := e.str(`SELECT client_id || ' ' || user_id || ' ' || redirect_uri || ' ' || scope || ' ' || resource || ' ' || lifetime || ' ' || expires_at
		FROM oauth_codes WHERE hash = ?`, hashSecret(code)); got != "c1 1 "+testCallback+" library:read library:write "+testResource+" 90d 2026-10-24T12:01:00Z" {
		t.Errorf("stored code %s", got)
	}
	if !strings.Contains(e.logs.String(), "oauth consent") || strings.Contains(e.logs.String(), code) {
		t.Errorf("log %s", e.logs)
	}
	if got, err := e.s.Answered(t.Context(), 1, a); err != nil || got != Allowed {
		t.Errorf("not allowed after consent: %v %v", got, err)
	}
	if got, _ := e.s.Answered(t.Context(), 2, a); got != Unanswered {
		t.Errorf("answered for another user: %v", got)
	}
	if _, err := e.s.IssueCode(t.Context(), 1, a, Days90, true); !errors.Is(err, ErrAnswered) {
		t.Errorf("a second consent: %v", err)
	}

	// No state: none comes back. The redirect URI's own query stays.
	a.State = ""
	a.RedirectURI = testCallback + "?x=1"
	a.CodeChallenge = strings.Repeat("b", 43)
	to, err = e.s.IssueCode(t.Context(), 1, a, Days90, false)
	if err != nil {
		t.Fatal(err)
	}
	if u, _ := url.Parse(to); u.Query().Has("state") || u.Query().Get("x") != "1" || u.Query().Get("code") == "" {
		t.Errorf("redirect %s", to)
	}

	a.State = "s t"
	if got := e.s.ErrorRedirect(a, Denied); got != testCallback+"?error=access_denied&error_description=the+user+declined&iss="+url.QueryEscape(testIssuer)+"&state=s+t&x=1" {
		t.Errorf("denied: %s", got)
	}
	a.State = ""
	if got := e.s.ErrorRedirect(a, &AuthError{Code: "invalid_scope", Redirect: true}); got != testCallback+"?error=invalid_scope&iss="+url.QueryEscape(testIssuer)+"&x=1" {
		t.Errorf("no description, no state: %s", got)
	}
	if got := withQuery("%zz", url.Values{"a": {"b"}}); got != "%zz" {
		t.Errorf("withQuery of an unparsable URI: %s", got)
	}
	bad := &AuthRequest{RedirectURI: "%zz"}
	if bad.RedirectHost() != "%zz" || bad.RedirectOrigin() != "" {
		t.Errorf("unparsable redirect: host %q origin %q", bad.RedirectHost(), bad.RedirectOrigin())
	}
	loop := &AuthRequest{RedirectURI: "http://127.0.0.1:8123/cb?x=1"}
	if loop.RedirectHost() != "127.0.0.1:8123" || loop.RedirectOrigin() != "http://127.0.0.1:8123" {
		t.Errorf("loopback: host %q origin %q", loop.RedirectHost(), loop.RedirectOrigin())
	}
}

func TestRegister(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t)
	reg := func(ctype, body string) *httptest.ResponseRecorder {
		return e.postBody(e.s.HandleRegister, ctype, body)
	}
	const ok = `{"redirect_uris":["` + testCallback + `"],"client_name":" Claude\u0007 ","grant_types":["authorization_code","refresh_token"],"response_types":["code"]}`
	e.advance(time.Hour)
	w := reg("application/json; charset=utf-8", ok)
	if w.Code != http.StatusCreated || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Pragma") != "no-cache" ||
		w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("register: %d %v %s", w.Code, w.Header(), w.Body)
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	id, _ := got["client_id"].(string)
	if !strings.HasPrefix(id, "butaca-client-") || len(id) != len("butaca-client-")+22 || got["client_name"] != "Claude" ||
		got["client_id_issued_at"] != float64(e.now.Unix()) || got["token_endpoint_auth_method"] != "none" || got["scope"] != butaca.Scopes() {
		t.Errorf("registered %v", got)
	}
	if s := e.str(`SELECT name || ' ' || redirect_uris || ' ' || created_at FROM oauth_clients WHERE id = ?`, id); s != `Claude ["`+testCallback+`"] 2026-10-24T13:00:00Z` {
		t.Errorf("stored %s", s)
	}
	uris := func(n int) string {
		var u []string
		for i := range n {
			u = append(u, `"http://127.0.0.1:`+string(rune('1'+i))+`/cb"`)
		}
		return `{"redirect_uris":[` + strings.Join(u, ",") + `]}`
	}
	if w := reg("application/json", uris(5)); w.Code != http.StatusCreated {
		t.Errorf("five redirect URIs: %d %s", w.Code, w.Body)
	}
	for name, c := range map[string]struct{ ctype, body, want string }{
		"form":           {"application/x-www-form-urlencoded", ok, "Bad Request invalid_client_metadata: want Content-Type: application/json"},
		"no type":        {"", ok, "Bad Request invalid_client_metadata: want Content-Type: application/json"},
		"not JSON":       {"application/json", `{`, "Bad Request invalid_client_metadata: unreadable JSON body"},
		"too large":      {"application/json", `{"client_name":"` + strings.Repeat("x", maxForm) + `"}`, "Bad Request invalid_client_metadata: unreadable JSON body"},
		"no URIs":        {"application/json", `{"redirect_uris":[]}`, "Bad Request invalid_redirect_uri: redirect_uris: one to five"},
		"six URIs":       {"application/json", uris(6), "Bad Request invalid_redirect_uri: redirect_uris: one to five"},
		"unknown URI":    {"application/json", `{"redirect_uris":["` + testCallback + `","https://evil.example/cb"]}`, "Bad Request invalid_redirect_uri: this server accepts only known clients' redirect URIs"},
		"implicit":       {"application/json", `{"redirect_uris":["` + testCallback + `"],"grant_types":["refresh_token","implicit"]}`, "Bad Request invalid_client_metadata: grant_types: authorization_code and refresh_token only"},
		"token response": {"application/json", `{"redirect_uris":["` + testCallback + `"],"response_types":["code","token"]}`, "Bad Request invalid_client_metadata: response_types: code only"},
	} {
		if w := reg(c.ctype, c.body); oauthError(w) != c.want {
			t.Errorf("%s: %s", name, oauthError(w))
		}
	}
	if !strings.Contains(e.logs.String(), `redirect_uri=https://evil.example/cb`) {
		t.Errorf("the refused URI isn't logged: %s", e.logs)
	}

	// At most maxClients at once: c1, c2 and the two above are four.
	for i := range maxClients - 5 {
		e.exec(`INSERT INTO oauth_clients (id, name, redirect_uris, created_at) VALUES (?, 'x', '[]', ?)`, "fill"+string(rune('A'+i/26))+string(rune('a'+i%26)), ts(e.now))
	}
	if w := reg("application/json", ok); w.Code != http.StatusCreated {
		t.Errorf("client %d: %d %s", maxClients, w.Code, w.Body)
	}
	if w := reg("application/json", ok); oauthError(w) != "Service Unavailable temporarily_unavailable: too many registered clients" {
		t.Errorf("client %d: %s", maxClients+1, oauthError(w))
	}
	// Registering prunes first: a day later, unused clients are gone.
	e.advance(25 * time.Hour)
	if w := reg("application/json", ok); w.Code != http.StatusCreated {
		t.Errorf("after the prune: %d %s", w.Code, w.Body)
	}
}

func TestCleanName(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", 80)
	for in, want := range map[string]string{
		"  Claude  ":             "Claude",
		"Cl\x00au\u0085de\x7f":   "Claude",
		"Cla\xffude":             "Claude",
		"Cla�ude":                "Claude",
		"":                       "MCP client",
		" \x01 ":                 "MCP client",
		long:                     long,
		long + "x":               long,
		strings.Repeat("ab", 41): strings.Repeat("ab", 40),
	} {
		if got := cleanName(in); got != want {
			t.Errorf("cleanName(%q) = %q", in, got)
		}
	}
}

func TestTokenForm(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t)
	// A refresh token unknown to the server reaches the grant: the form
	// was read.
	unknown := "Bad Request invalid_grant: unknown or expired refresh token"
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"butaca_r_x"}}
	withClient := func(c ...string) url.Values {
		f := url.Values{}
		for k, v := range form {
			f[k] = v
		}
		if len(c) > 0 {
			f["client_id"] = c
		}
		return f
	}
	for name, c := range map[string]struct {
		w    *httptest.ResponseRecorder
		want string
	}{
		"client_id":          {e.post(e.s.HandleToken, withClient("c1")), unknown},
		"basic":              {e.post(e.s.HandleToken, withClient(), "c1"), unknown},
		"both, same":         {e.post(e.s.HandleToken, withClient("c1"), "c1"), unknown},
		"basic escaped":      {e.post(e.s.HandleToken, withClient("c1"), "c%31"), unknown},
		"basic bad escape":   {e.post(e.s.HandleToken, withClient("c%zz"), "c%zz"), unknown},
		"both, different":    {e.post(e.s.HandleToken, withClient("c1"), "c2"), "Bad Request invalid_request: client_id differs from the Authorization header"},
		"no client":          {e.post(e.s.HandleToken, withClient()), "Unauthorized invalid_client: client_id is required"},
		"repeated client_id": {e.post(e.s.HandleToken, withClient("c1", "c1")), "Bad Request invalid_request: repeated parameter client_id"},
		"repeated resource": {e.post(e.s.HandleToken, func() url.Values {
			f := withClient("c1")
			f["resource"] = []string{testResource, testResource}
			return f
		}()), unknown},
		"form with a charset": {e.postBody(e.s.HandleToken, "application/x-www-form-urlencoded; charset=utf-8", withClient("c1").Encode()), unknown},
		"JSON":                {e.postBody(e.s.HandleToken, "application/json", withClient("c1").Encode()), "Bad Request invalid_request: want Content-Type: application/x-www-form-urlencoded"},
		"bad type":            {e.postBody(e.s.HandleToken, "a/b/c", withClient("c1").Encode()), "Bad Request invalid_request: want Content-Type: application/x-www-form-urlencoded"},
		"too large":           {e.postBody(e.s.HandleToken, "application/x-www-form-urlencoded", withClient("c1").Encode()+"&x="+strings.Repeat("x", maxForm)), "Bad Request invalid_request: body too large"},
		"unreadable":          {e.postBody(e.s.HandleToken, "application/x-www-form-urlencoded", "client_id=c1&x=%zz"), "Bad Request invalid_request: unreadable form"},
		"no grant type":       {e.post(e.s.HandleToken, url.Values{"client_id": {"c1"}}), "Bad Request invalid_request: grant_type is required"},
		"password":            {e.post(e.s.HandleToken, url.Values{"client_id": {"c1"}, "grant_type": {"password"}}), "Bad Request unsupported_grant_type: authorization_code or refresh_token"},
	} {
		if got := oauthError(c.w); got != c.want {
			t.Errorf("%s: %s", name, got)
		}
		if c.w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: Cache-Control %q", name, c.w.Header().Get("Cache-Control"))
		}
	}
}

func TestExchangeCode(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t)
	v, c := pkcePair("a")
	code := e.code("c1", 1, c, Year, true)
	e.advance(CodeTTL - time.Second)
	tr := e.tokens(e.exchange("c1", code, v))
	if !strings.HasPrefix(tr.AccessToken, "butaca_a_") || !strings.HasPrefix(tr.RefreshToken, "butaca_r_") || tr.TokenType != "Bearer" ||
		tr.ExpiresIn != 3600 || tr.Scope != "library:read library:write" {
		t.Errorf("tokens %+v", tr)
	}
	now := ts(e.now)
	end := ts(e.now.AddDate(1, 0, 0))
	if got := e.str(`SELECT user_id || ' ' || client_id || ' ' || scope || ' ' || resource || ' ' || created_at || ' ' || expires_at || ' ' || used_at
		FROM oauth_grants`); got != "1 c1 library:read library:write "+testResource+" "+now+" "+end+" "+now {
		t.Errorf("grant %s", got)
	}
	if got := e.str(`SELECT group_concat(kind || ' ' || expires_at || ' ' || coalesce(used_at, '-'), ', ') FROM (SELECT * FROM oauth_tokens ORDER BY kind)`); got != "access "+ts(e.now.Add(time.Hour))+" -, refresh "+end+" -" {
		t.Errorf("tokens stored %s", got)
	}
	g, err := e.authn("Bearer " + tr.AccessToken)
	if err != nil || g.UserID != 1 || g.ClientID != "c1" || !g.Write {
		t.Fatalf("authenticate: %+v %v", g, err)
	}
	if !strings.Contains(e.logs.String(), "oauth grant created") {
		t.Errorf("log %s", e.logs)
	}

	// The code again: refused, and what it granted ends.
	if got := oauthError(e.exchange("c1", code, v)); got != "Bad Request invalid_grant: code already used" {
		t.Errorf("code reused: %s", got)
	}
	if by := e.str(`SELECT revoked_by FROM oauth_grants WHERE id = ?`, g.ID); by != "reuse" {
		t.Errorf("after reuse, revoked by %s", by)
	}
	if _, err := e.authn("Bearer " + tr.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("token of a reused code: %v", err)
	}

	// Each refusal spends the code: the right request after it fails too.
	for name, c := range map[string]struct {
		send func(code, verifier string) *httptest.ResponseRecorder
		want string
	}{
		"other client": {func(code, v string) *httptest.ResponseRecorder { return e.exchange("c2", code, v) }, "Bad Request invalid_grant: code issued to another client"},
		"other redirect": {func(code, v string) *httptest.ResponseRecorder {
			return e.post(e.s.HandleToken, url.Values{"grant_type": {"authorization_code"}, "client_id": {"c1"}, "code": {code},
				"redirect_uri": {testCallback + "/"}, "code_verifier": {v}})
		}, "Bad Request invalid_grant: redirect_uri differs from the authorization request"},
		"no redirect": {func(code, v string) *httptest.ResponseRecorder {
			return e.post(e.s.HandleToken, url.Values{"grant_type": {"authorization_code"}, "client_id": {"c1"}, "code": {code}, "code_verifier": {v}})
		}, "Bad Request invalid_grant: redirect_uri differs from the authorization request"},
		"wrong verifier": {func(code, v string) *httptest.ResponseRecorder { return e.exchange("c1", code, v[1:]+"b") }, "Bad Request invalid_grant: code_verifier does not match"},
		"other resource": {func(code, v string) *httptest.ResponseRecorder {
			return e.post(e.s.HandleToken, url.Values{"grant_type": {"authorization_code"}, "client_id": {"c1"}, "code": {code},
				"redirect_uri": {testCallback}, "code_verifier": {v}, "resource": {testApp + "/mcp"}})
		}, "Bad Request invalid_target: resource must be " + testResource},
		"expired": {func(code, v string) *httptest.ResponseRecorder {
			e.advance(CodeTTL)
			return e.exchange("c1", code, v)
		}, "Bad Request invalid_grant: unknown or expired code"},
	} {
		v, ch := pkcePair(string(rune('b' + len(name)%20)))
		e.exec(`DELETE FROM oauth_codes WHERE code_challenge = ?`, ch)
		code := e.code("c1", 1, ch, Year, false)
		if got := oauthError(c.send(code, v)); got != c.want {
			t.Errorf("%s: %s", name, got)
		}
		if got := oauthError(e.exchange("c1", code, v)); got != "Bad Request invalid_grant: unknown or expired code" {
			t.Errorf("%s, then the right request: %s", name, got)
		}
	}

	// A user taken off the allowed logins can't redeem a code.
	v, c = pkcePair("s")
	code = e.code("c1", 3, c, Year, false)
	if got := oauthError(e.exchange("c1", code, v)); got != "Bad Request invalid_grant: this user is no longer allowed" {
		t.Errorf("user not allowed: %s", got)
	}
	for id, want := range map[int64]bool{1: true, 2: true, 3: false, 99: false} {
		if ok, err := e.s.userAllowed(t.Context(), e.db, id); err != nil || ok != want {
			t.Errorf("userAllowed(%d) = %v, %v", id, ok, err)
		}
	}
	for name, form := range map[string]url.Values{
		"no code":      {"grant_type": {"authorization_code"}, "client_id": {"c1"}},
		"unknown code": {"grant_type": {"authorization_code"}, "client_id": {"c1"}, "code": {"butaca_c_x"}},
	} {
		want := map[string]string{"no code": "Bad Request invalid_request: code is required", "unknown code": "Bad Request invalid_grant: unknown or expired code"}[name]
		if got := oauthError(e.post(e.s.HandleToken, form)); got != want {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func TestRefresh(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t)
	first := e.connect(1, Days30, false)
	e.advance(time.Hour)
	second := e.tokens(e.refresh("c1", first.RefreshToken))
	if second.AccessToken == first.AccessToken || second.RefreshToken == first.RefreshToken || second.ExpiresIn != 3600 || second.Scope != "library:read" {
		t.Errorf("rotated %+v", second)
	}
	if got := e.str(`SELECT used_at FROM oauth_tokens WHERE hash = ?`, hashSecret(first.RefreshToken)); got != ts(e.now) {
		t.Errorf("the old refresh token's used_at %s", got)
	}
	if got := e.str(`SELECT used_at FROM oauth_grants`); got != ts(e.now) {
		t.Errorf("the grant's used_at %s", got)
	}
	// What is asked for doesn't widen what was granted.
	third := e.tokens(e.post(e.s.HandleToken, url.Values{"grant_type": {"refresh_token"}, "client_id": {"c1"}, "refresh_token": {second.RefreshToken},
		"scope": {"library:read library:write offline_access"}, "resource": {testResource, testResource + "/"}}))
	if third.Scope != "library:read" {
		t.Errorf("scope %s", third.Scope)
	}
	for name, c := range map[string]struct {
		form url.Values
		want string
	}{
		"no token":   {url.Values{}, "Bad Request invalid_request: refresh_token is required"},
		"bad scope":  {url.Values{"refresh_token": {third.RefreshToken}, "scope": {"library:admin"}}, "Bad Request invalid_scope: the scopes are " + butaca.Scopes()},
		"resource":   {url.Values{"refresh_token": {third.RefreshToken}, "resource": {testApp + "/mcp"}}, "Bad Request invalid_target: resource must be " + testResource},
		"unknown":    {url.Values{"refresh_token": {"butaca_r_x"}}, "Bad Request invalid_grant: unknown or expired refresh token"},
		"an access":  {url.Values{"refresh_token": {third.AccessToken}}, "Bad Request invalid_grant: unknown or expired refresh token"},
		"other user": {url.Values{"refresh_token": {third.RefreshToken}, "client_id": {"c2"}}, "Bad Request invalid_grant: refresh token issued to another client"},
	} {
		c.form.Set("grant_type", "refresh_token")
		if !c.form.Has("client_id") {
			c.form.Set("client_id", "c1")
		}
		if got := oauthError(e.post(e.s.HandleToken, c.form)); got != c.want {
			t.Errorf("%s: %s", name, got)
		}
	}
	// None of those ended the grant or spent the token.
	if _, err := e.authn("Bearer " + third.AccessToken); err != nil {
		t.Fatalf("after refused refreshes: %v", err)
	}
	// An old refresh token again: it leaked, so the grant ends.
	if got := oauthError(e.refresh("c1", first.RefreshToken)); got != "Bad Request invalid_grant: refresh token already used; the grant is revoked" {
		t.Errorf("reuse: %s", got)
	}
	if got := e.str(`SELECT revoked_by || ' ' || revoked_at FROM oauth_grants`); got != "reuse "+ts(e.now) {
		t.Errorf("after reuse: %s", got)
	}
	if _, err := e.authn("Bearer " + third.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("access after reuse: %v", err)
	}
	if got := oauthError(e.refresh("c1", third.RefreshToken)); got != "Bad Request invalid_grant: the grant was revoked" {
		t.Errorf("the newest after reuse: %s", got)
	}
	if !strings.Contains(e.logs.String(), "oauth refresh token reused") {
		t.Errorf("log %s", e.logs)
	}
}

func TestRefreshEnds(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t)
	start := e.now
	tr := e.connect(1, Days30, false)
	end := start.AddDate(0, 0, 30)
	// The last access token stops when the grant does.
	e.now = end.Add(-10 * time.Minute)
	tr = e.tokens(e.refresh("c1", tr.RefreshToken))
	if tr.ExpiresIn != 600 {
		t.Errorf("an access token near the end lasts %d s", tr.ExpiresIn)
	}
	if got := e.str(`SELECT expires_at FROM oauth_tokens WHERE hash = ?`, hashSecret(tr.AccessToken)); got != ts(end) {
		t.Errorf("its expiry %s", got)
	}
	e.now = end
	if got := oauthError(e.refresh("c1", tr.RefreshToken)); got != "Bad Request invalid_grant: the grant expired; connect again" {
		t.Errorf("at the end: %s", got)
	}
	// The token and the grant each end it, whichever comes first.
	e.now = start
	for name, q := range map[string]string{
		"token": `UPDATE oauth_tokens SET expires_at = ? WHERE hash = ?`,
		"grant": `UPDATE oauth_grants SET expires_at = ? WHERE id = (SELECT grant_id FROM oauth_tokens WHERE hash = ?)`,
	} {
		e.advance(time.Second)
		tr := e.connect(2, Year, false)
		e.exec(q, ts(e.now), hashSecret(tr.RefreshToken))
		if got := oauthError(e.refresh("c1", tr.RefreshToken)); got != "Bad Request invalid_grant: the grant expired; connect again" {
			t.Errorf("%s ends now: %s", name, got)
		}
		e.exec(q, ts(e.now.Add(time.Second)), hashSecret(tr.RefreshToken))
		if w := e.refresh("c1", tr.RefreshToken); w.Code != http.StatusOK {
			t.Errorf("%s ends in a second: %s", name, oauthError(w))
		}
	}
	// A login taken off the list ends the grant on its next refresh.
	tr = e.connect(1, Year, false)
	e.exec(`UPDATE users SET auth_subject = 'gone@example.com' WHERE id = 1`)
	if got := oauthError(e.refresh("c1", tr.RefreshToken)); got != "Bad Request invalid_grant: this user is no longer allowed" {
		t.Errorf("login gone: %s", got)
	}
	if got := e.str(`SELECT revoked_by FROM oauth_grants WHERE id = (SELECT grant_id FROM oauth_tokens WHERE hash = ?)`, hashSecret(tr.RefreshToken)); got != "access" {
		t.Errorf("login gone: revoked by %s", got)
	}
}

func TestAuthenticate(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t)
	tr := e.connect(1, Year, true)
	for _, h := range []string{"", "Bearer", "Bearer ", "Bearer   ", "Basic " + tr.AccessToken, tr.AccessToken} {
		if _, err := e.authn(h); !errors.Is(err, ErrNoToken) {
			t.Errorf("%q: %v", h, err)
		}
	}
	for _, h := range []string{"Bearer butaca_a_x", "Bearer " + tr.RefreshToken, "Bearer " + tr.AccessToken + "x"} {
		if _, err := e.authn(h); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%q: %v", h, err)
		}
	}
	g, err := e.authn("bearer  " + tr.AccessToken + " ")
	if err != nil {
		t.Fatal(err)
	}
	if *g != (Grant{ID: g.ID, UserID: 1, Login: "alex@example.com", UserName: "Alex", Locale: "ca", ClientID: "c1", Write: true}) {
		t.Errorf("grant %+v", g)
	}
	// Seen times are written at most once a minute.
	used := func() string { return e.str(`SELECT used_at FROM oauth_grants WHERE id = ?`, g.ID) }
	start := e.now
	e.advance(seenEvery)
	if _, err := e.authn("Bearer " + tr.AccessToken); err != nil || used() != ts(start) {
		t.Errorf("a minute on: used %s, %v", used(), err)
	}
	e.advance(time.Second)
	if _, err := e.authn("Bearer " + tr.AccessToken); err != nil || used() != ts(e.now) {
		t.Errorf("a minute and a second on: used %s, %v", used(), err)
	}

	// Each of these alone makes the token no token here.
	check := func(name, set string, args ...any) {
		t.Helper()
		e.advance(time.Second)
		tr := e.connect(2, Year, false)
		if _, err := e.authn("Bearer " + tr.AccessToken); err != nil {
			t.Fatalf("%s, before: %v", name, err)
		}
		e.exec(set, append(args, hashSecret(tr.AccessToken))...)
		if _, err := e.authn("Bearer " + tr.AccessToken); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s: %v", name, err)
		}
	}
	grantOf := ` WHERE id = (SELECT grant_id FROM oauth_tokens WHERE hash = ?)`
	// The arguments are read before check moves the clock a second on, so
	// e.now.Add(time.Second) is the time inside check: "now" there.
	check("token expires now", `UPDATE oauth_tokens SET expires_at = ? WHERE hash = ?`, ts(e.now.Add(time.Second)))
	check("grant expires now", `UPDATE oauth_grants SET expires_at = ?`+grantOf, ts(e.now.Add(time.Second)))
	check("revoked", `UPDATE oauth_grants SET revoked_at = ?`+grantOf, ts(e.now))
	check("other resource", `UPDATE oauth_grants SET resource = ?`+grantOf, testApp+"/mcp")
	check("no read scope", `UPDATE oauth_grants SET scope = 'library:write'`+grantOf)
	// The access token lasts an hour.
	e.advance(time.Second)
	tr = e.connect(2, Year, false)
	e.advance(AccessTTL - time.Second)
	if g, err := e.authn("Bearer " + tr.AccessToken); err != nil || g.Write || g.Locale != "" || g.UserName != "Robin" {
		t.Errorf("before the hour: %+v %v", g, err)
	}
	e.advance(time.Second)
	if _, err := e.authn("Bearer " + tr.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("after the hour: %v", err)
	}

	// A login taken off the list ends the grant.
	tr = e.connect(1, Year, false)
	e.exec(`UPDATE users SET auth_subject = 'gone@example.com' WHERE id = 1`)
	if _, err := e.authn("Bearer " + tr.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("login gone: %v", err)
	}
	if got := e.str(`SELECT revoked_by || ' ' || revoked_at FROM oauth_grants`+grantOf, hashSecret(tr.AccessToken)); got != "access "+ts(e.now) {
		t.Errorf("login gone: %s", got)
	}
	if !strings.Contains(e.logs.String(), "login no longer allowed") {
		t.Errorf("log %s", e.logs)
	}

	// A token the user made: no client, never seen until used.
	e.exec(`UPDATE users SET auth_subject = 'alex@example.com' WHERE id = 1`)
	token, id, err := e.s.NewToken(t.Context(), 1, "CLI", Days30, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.str(`SELECT used_at FROM oauth_grants WHERE id = ?`, id); got != "<null>" {
		t.Errorf("a new token's used_at %s", got)
	}
	if g, err := e.authn("Bearer " + token); err != nil || g.ClientID != "" || g.ID != id || g.Write {
		t.Errorf("a token: %+v %v", g, err)
	}
	if got := e.str(`SELECT used_at FROM oauth_grants WHERE id = ?`, id); got != ts(e.now) {
		t.Errorf("a used token's used_at %s", got)
	}

	e.db.Close()
	if _, err := e.authn("Bearer " + token); err == nil || errors.Is(err, ErrInvalidToken) {
		t.Errorf("database closed: %v", err)
	}
}

func TestChallengeAndMetadata(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t)
	meta := testIssuer + "/.well-known/oauth-protected-resource/mcp"
	for err, want := range map[error]string{
		ErrNoToken:      `Bearer resource_metadata="` + meta + `", scope="library:read library:write"`,
		ErrInvalidToken: `Bearer resource_metadata="` + meta + `", scope="library:read library:write", error="invalid_token"`,
	} {
		w := httptest.NewRecorder()
		e.s.Challenge(w, err)
		if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != want ||
			oauthError(w) != "Unauthorized unauthorized: sign in through OAuth; see "+meta {
			t.Errorf("%v: %d %q %s", err, w.Code, w.Header().Get("WWW-Authenticate"), w.Body)
		}
	}
	for path, h := range map[string]http.HandlerFunc{"server": e.s.HandleServerMetadata, "resource": e.s.HandleResourceMetadata} {
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest(http.MethodGet, "/", nil))
		var m map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%s: %d %v", path, w.Code, err)
		}
		switch path {
		case "server":
			if m["issuer"] != testIssuer || m["authorization_endpoint"] != testApp+"/oauth/authorize" || m["token_endpoint"] != testIssuer+"/oauth/token" {
				t.Errorf("server metadata %v", m)
			}
		case "resource":
			if m["resource"] != testResource {
				t.Errorf("resource metadata %v", m)
			}
		}
	}
	w := httptest.NewRecorder()
	writeJSON(w, http.StatusOK, func() {})
	if w.Code != http.StatusInternalServerError {
		t.Errorf("unencodable: %d", w.Code)
	}
}

func TestRevokeEndpoint(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t)
	revoke := func(client, token string) *httptest.ResponseRecorder {
		f := url.Values{"client_id": {client}}
		if token != "" {
			f.Set("token", token)
		}
		return e.post(e.s.HandleRevoke, f)
	}
	live := func(tr tokenResponse) bool {
		_, err := e.authn("Bearer " + tr.AccessToken)
		return err == nil
	}
	a := e.connect(1, Year, false)
	// Another client's token, an unknown one, or a token the user made:
	// 200, and nothing happens.
	token, _, err := e.s.NewToken(t.Context(), 1, "CLI", Year, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{a.RefreshToken, a.AccessToken, "butaca_r_x", token} {
		if w := revoke("c2", tok); w.Code != http.StatusOK || w.Body.Len() != 0 || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("revoking %.9s as c2: %d %s", tok, w.Code, w.Body)
		}
	}
	if !live(a) || !live(tokenResponse{AccessToken: token}) {
		t.Fatal("another client's revocation ended a grant")
	}
	if got := oauthError(revoke("c1", "")); got != "Bad Request invalid_request: token is required" {
		t.Errorf("no token: %s", got)
	}
	if got := oauthError(e.postBody(e.s.HandleRevoke, "text/plain", "client_id=c1&token="+a.AccessToken)); got != "Bad Request invalid_request: want Content-Type: application/x-www-form-urlencoded" {
		t.Errorf("text: %s", got)
	}
	// An access token: that token ends, the grant goes on.
	if w := revoke("c1", a.AccessToken); w.Code != http.StatusOK {
		t.Fatalf("revoke access: %d %s", w.Code, w.Body)
	}
	if live(a) {
		t.Error("a revoked access token still works")
	}
	b := e.tokens(e.refresh("c1", a.RefreshToken))
	if !live(b) {
		t.Fatal("revoking an access token ended its grant")
	}
	// A refresh token: the grant ends.
	if w := revoke("c1", b.RefreshToken); w.Code != http.StatusOK {
		t.Fatalf("revoke refresh: %d %s", w.Code, w.Body)
	}
	if live(b) || e.str(`SELECT revoked_by FROM oauth_grants WHERE client_id = 'c1'`) != "client" {
		t.Error("revoking a refresh token left its grant")
	}
	if w := revoke("c1", b.RefreshToken); w.Code != http.StatusOK {
		t.Errorf("again: %d", w.Code)
	}
}

func TestGrants(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t)
	ctx := t.Context()
	token, id, err := e.s.NewToken(ctx, 1, " My\x00 CLI ", Days30, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(token, "butaca_p_") || len(token) != len("butaca_p_")+43 {
		t.Errorf("token %q", token)
	}
	if got := e.str(`SELECT name || ' ' || token_tail || ' ' || scope || ' ' || resource || ' ' || created_at || ' ' || expires_at || ' ' || coalesce(client_id, '-')
		FROM oauth_grants WHERE id = ?`, id); got != "My CLI "+token[len(token)-4:]+" library:read library:write "+testResource+" "+ts(e.now)+" "+ts(e.now.AddDate(0, 0, 30))+" -" {
		t.Errorf("token's grant %s", got)
	}
	if got := e.str(`SELECT kind || ' ' || expires_at FROM oauth_tokens WHERE hash = ?`, hashSecret(token)); got != "access "+ts(e.now.AddDate(0, 0, 30)) {
		t.Errorf("token %s", got)
	}
	e.advance(time.Minute)
	e.connect(1, Forever, false)
	connID := id + 1
	e.advance(time.Minute)
	e.connect(2, Days90, false)
	robinID := id + 2

	list := func(user int64) string {
		t.Helper()
		gs, err := e.g.List(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, g := range gs {
			out = append(out, strings.Join([]string{g.Name, g.State, g.TokenTail}, "/"))
		}
		return strings.Join(out, ", ")
	}
	if got := list(1); got != "Claude/active/, My CLI/active/"+token[len(token)-4:] {
		t.Errorf("list %s", got)
	}
	g, err := e.g.Get(ctx, 1, id)
	if err != nil {
		t.Fatal(err)
	}
	if !g.Token() || !g.Ends() || g.Ended() || !g.Write || g.Login != "alex@example.com" || g.UserID != 1 || g.ClientID != "" ||
		!g.UsedAt.IsZero() || !g.RevokedAt.IsZero() || !g.CreatedAt.Equal(testStart) || !g.EndedAt().Equal(testStart.AddDate(0, 0, 30)) {
		t.Errorf("token %+v", g)
	}
	c, err := e.g.Get(ctx, 1, connID)
	if err != nil {
		t.Fatal(err)
	}
	if c.Token() || c.Ends() || c.Write || c.ClientID != "c1" || c.Name != "Claude" || !c.UsedAt.Equal(e.now.Add(-time.Minute)) || !c.ExpiresAt.Equal(NoEnd) {
		t.Errorf("connection %+v", c)
	}
	for _, ids := range [][2]int64{{1, robinID}, {2, id}, {1, 99}} {
		if _, err := e.g.Get(ctx, ids[0], ids[1]); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%d, %d): %v", ids[0], ids[1], err)
		}
		if err := e.g.Revoke(ctx, ids[0], ids[1]); !errors.Is(err, ErrNotFound) {
			t.Errorf("Revoke(%d, %d): %v", ids[0], ids[1], err)
		}
	}
	if err := e.g.Delete(ctx, 1, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleting a live grant: %v", err)
	}

	// The token ends at its end; ended grants come after live ones.
	e.now = testStart.AddDate(0, 0, 30)
	if got := list(1); got != "Claude/active/, My CLI/expired/"+token[len(token)-4:] {
		t.Errorf("list at the token's end %s", got)
	}
	if err := e.g.Revoke(ctx, 1, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoking an expired grant: %v", err)
	}
	if err := e.g.Revoke(ctx, 1, connID); err != nil {
		t.Fatal(err)
	}
	if c, _ := e.g.Get(ctx, 1, connID); c.State != "revoked" || c.RevokedBy != "user" || !c.RevokedAt.Equal(e.now) || !c.EndedAt().Equal(e.now) || !c.Ended() {
		t.Errorf("revoked %+v", c)
	}
	if err := e.g.Revoke(ctx, 1, connID); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoking twice: %v", err)
	}
	if !strings.Contains(e.logs.String(), "oauth grant revoked") {
		t.Errorf("log %s", e.logs)
	}
	if err := e.g.Delete(ctx, 2, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleting another's: %v", err)
	}
	for _, gid := range []int64{id, connID} {
		if err := e.g.Delete(ctx, 1, gid); err != nil {
			t.Fatal(err)
		}
		if err := e.g.Delete(ctx, 1, gid); !errors.Is(err, ErrNotFound) {
			t.Errorf("deleting twice: %v", err)
		}
		if _, err := e.g.Get(ctx, 1, gid); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get after Delete: %v", err)
		}
	}
	if got := list(1); got != "" {
		t.Errorf("list after deleting %s", got)
	}

	// The operator sees and revokes everyone's, deleted ones too.
	all, err := AllGrants(ctx, e.db, e.now)
	if err != nil || len(all) != 3 || all[0].ID != robinID || all[0].Login != "robin@example.com" || all[0].State != "active" {
		t.Fatalf("all grants %+v %v", all, err)
	}
	if err := RevokeAnyGrant(ctx, e.db, robinID, e.now); err != nil {
		t.Fatal(err)
	}
	if err := RevokeAnyGrant(ctx, e.db, robinID, e.now); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoking twice: %v", err)
	}
	if got := e.str(`SELECT revoked_by || ' ' || revoked_at FROM oauth_grants WHERE id = ?`, robinID); got != "operator "+ts(e.now) {
		t.Errorf("operator revoke %s", got)
	}

	// Without a clock or a log, Grants uses the time and logs nothing.
	ng := NewGrants(e.db, nil, nil)
	e.now = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, _, err := e.s.NewToken(ctx, 2, "x", Days30, false); err != nil {
		t.Fatal(err)
	}
	gs, err := ng.List(ctx, 2)
	if err != nil || len(gs) != 2 || gs[0].State != "revoked" || gs[1].State != "expired" {
		t.Errorf("list in real time: %+v %v", gs, err)
	}
	if err := ng.Revoke(ctx, 2, robinID+1); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoking an expired grant in real time: %v", err)
	}
	e.db.Close()
	if _, err := e.g.List(ctx, 1); err == nil {
		t.Error("List on a closed database")
	}
	if _, err := e.g.Get(ctx, 1, id); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("Get on a closed database: %v", err)
	}
	if err := e.g.Revoke(ctx, 1, id); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("Revoke on a closed database: %v", err)
	}
	if err := e.g.Delete(ctx, 1, id); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("Delete on a closed database: %v", err)
	}
	if _, err := AllGrants(ctx, e.db, e.now); err == nil {
		t.Error("AllGrants on a closed database")
	}
	if err := RevokeAnyGrant(ctx, e.db, id, e.now); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("RevokeAnyGrant on a closed database: %v", err)
	}
	if _, _, err := e.s.NewToken(ctx, 1, "x", Days30, false); err == nil {
		t.Error("NewToken on a closed database")
	}
}

func TestLifetimes(t *testing.T) {
	t.Parallel()
	from := time.Date(2026, 1, 31, 23, 30, 0, 999, time.FixedZone("x", 3600))
	for l, want := range map[Lifetime]string{Days30: "2026-03-02T22:30:00Z", Days90: "2026-05-01T22:30:00Z", Year: "2027-01-31T22:30:00Z", Forever: "9999-12-31T23:59:59Z"} {
		if got := l.End(from); ts(got) != want || got.Nanosecond() != 0 || got.Location() != time.UTC {
			t.Errorf("%s: %v", l, got)
		}
		if p, ok := ParseLifetime(string(l)); !ok || p != l {
			t.Errorf("ParseLifetime(%s) = %s, %v", l, p, ok)
		}
	}
	for _, s := range []string{"", "1d", "30D", "forever"} {
		if p, ok := ParseLifetime(s); ok || p != "" {
			t.Errorf("ParseLifetime(%q) = %q, %v", s, p, ok)
		}
	}

	e := newTestEnv(t)
	ctx := t.Context()
	last := func(user int64, token bool) Lifetime {
		t.Helper()
		l, err := e.s.LastLifetime(ctx, user, token, DefaultToken)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	if last(1, true) != DefaultToken || last(1, false) != DefaultToken {
		t.Error("no grants yet")
	}
	if _, _, err := e.s.NewToken(ctx, 1, "x", Forever, false); err != nil {
		t.Fatal(err)
	}
	e.advance(time.Second)
	e.connect(1, Days30, false)
	if last(1, true) != Forever || last(1, false) != Days30 || last(2, true) != DefaultToken {
		t.Errorf("token %s, connection %s, another user's %s", last(1, true), last(1, false), last(2, true))
	}
	e.advance(time.Second)
	if _, _, err := e.s.NewToken(ctx, 1, "y", Year, false); err != nil {
		t.Fatal(err)
	}
	if last(1, true) != Year {
		t.Errorf("the newest token's %s", last(1, true))
	}
	// A grant made with a lifetime no longer offered: the default.
	e.exec(`UPDATE oauth_grants SET expires_at = '2030-01-01T00:00:00Z' WHERE name = 'y'`)
	if last(1, true) != DefaultToken {
		t.Errorf("an unknown lifetime %s", last(1, true))
	}
	e.db.Close()
	if _, err := e.s.LastLifetime(ctx, 1, true, DefaultToken); err == nil {
		t.Error("closed database")
	}
}

func TestPrune(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t)
	now := e.now
	at := func(d time.Duration) string { return ts(now.Add(d)) }
	far := at(1000 * time.Hour)
	e.exec(`INSERT INTO oauth_clients (id, name, redirect_uris, created_at) VALUES
		('old', 'x', '[]', ?), ('young', 'x', '[]', ?), ('coded', 'x', '[]', ?), ('granted', 'x', '[]', ?)`,
		at(-24*time.Hour), at(-24*time.Hour+time.Second), at(-48*time.Hour), at(-48*time.Hour))
	e.exec(`INSERT INTO oauth_grants (id, user_id, client_id, scope, resource, created_at, expires_at, revoked_at) VALUES
		(1, 1, 'granted', 'library:read', ?, ?, ?, NULL), (2, 1, 'c1', 'library:read', ?, ?, ?, ?), (3, 1, 'c1', 'library:read', ?, ?, ?, NULL)`,
		testResource, at(-time.Hour), far, testResource, at(-time.Hour), far, at(-time.Minute), testResource, at(-time.Hour), ts(now))
	e.exec(`INSERT INTO oauth_tokens (hash, grant_id, kind, expires_at, used_at) VALUES
		('expired', 1, 'access', ?, NULL), ('live', 1, 'access', ?, NULL),
		('spent', 1, 'refresh', ?, ?), ('recently spent', 1, 'refresh', ?, ?), ('unspent', 1, 'refresh', ?, NULL),
		('of a revoked grant', 2, 'refresh', ?, NULL), ('of an expired grant', 3, 'refresh', ?, NULL)`,
		ts(now), at(time.Second), far, at(-30*24*time.Hour), far, at(-30*24*time.Hour+time.Second), far, far, far)
	e.exec(`INSERT INTO oauth_codes (hash, client_id, user_id, redirect_uri, code_challenge, scope, resource, lifetime, expires_at) VALUES
		('forgotten', 'c1', 1, 'x', 'a', 'library:read', 'x', '1y', ?), ('remembered', 'coded', 1, 'x', 'b', 'library:read', 'x', '1y', ?)`,
		at(-24*time.Hour), at(-24*time.Hour+time.Second))
	n, err := e.s.Prune(t.Context())
	if err != nil || n != 6 {
		t.Errorf("pruned %d, %v", n, err)
	}
	for table, want := range map[string]string{
		"oauth_tokens":  "live, recently spent, unspent",
		"oauth_codes":   "remembered",
		"oauth_clients": "c1, c2, coded, granted, young",
	} {
		key := map[string]string{"oauth_tokens": "hash", "oauth_codes": "hash", "oauth_clients": "id"}[table]
		if got := e.str(`SELECT group_concat(` + key + `, ', ') FROM (SELECT ` + key + ` FROM ` + table + ` ORDER BY 1)`); got != want {
			t.Errorf("%s left: %s", table, got)
		}
	}
	if n, err := Prune(t.Context(), e.db, now); err != nil || n != 0 {
		t.Errorf("again: %d, %v", n, err)
	}
	if got := e.str(`SELECT count(*) FROM oauth_grants`); got != "3" {
		t.Errorf("grants left: %s", got)
	}
}
