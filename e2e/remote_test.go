package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// TestRemoteMCPConnection connects a client to the remote MCP endpoint the
// way a hosted assistant does: it registers and exchanges tokens on the public socket,
// while the user consents in the browser on the app and later revokes the
// connection in Settings. The client's redirect URI is a server on this
// machine, so the browser never leaves it.
func TestRemoteMCPConnection(t *testing.T) {
	var mu sync.Mutex
	var got url.Values
	callback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = r.URL.Query()
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, "<!doctype html><title>connected</title><p>connected</p>")
	}))
	t.Cleanup(callback.Close)
	redirect := callback.URL + "/cb"

	sock := filepath.Join(t.TempDir(), "mcp.sock")
	const mcpURL = "https://butaca-mcp.example.ts.net"
	s := start(t, withEnv(
		"BUTACA_MCP_ADDR=unix:"+sock,
		"BUTACA_MCP_URL="+mcpURL,
		"BUTACA_APP_URL=https://butaca.example.ts.net",
		"BUTACA_MCP_LOGINS="+login,
		"BUTACA_MCP_REDIRECT_URIS="+redirect,
	))
	// The public listener: what the Funnel sidecar would proxy to.
	public := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", sock)
	}}}
	call := func(method, path, contentType, body string, hdr ...string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, "http://mcp"+path, strings.NewReader(body))
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		res, err := public.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}

	// The app's pages aren't on the public socket.
	if code, _ := call(http.MethodGet, "/settings", "", "", "Tailscale-User-Login", login); code != http.StatusNotFound {
		t.Errorf("app page on the public socket: %d", code)
	}

	code, body := call(http.MethodPost, "/oauth/register", "application/json", `{"redirect_uris":["`+redirect+`"],"client_name":"Claude"}`)
	var reg struct {
		ClientID string `json:"client_id"`
	}
	if json.Unmarshal([]byte(body), &reg); code != http.StatusCreated || reg.ClientID == "" {
		t.Fatalf("register: %d %s", code, body)
	}

	verifier := strings.Repeat("e2e-verifier-", 4)
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"response_type": {"code"}, "client_id": {reg.ClientID}, "redirect_uri": {redirect}, "state": {"e2e"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
		"resource": {mcpURL + "/mcp"},
	}
	s.open("/oauth/authorize?" + q.Encode())
	s.wantContains("main", "Claude")
	s.tapToLoad(`button[name=decision][value=allow]`)
	mu.Lock()
	params := got
	mu.Unlock()
	if params.Get("state") != "e2e" || params.Get("code") == "" {
		t.Fatalf("callback got %v", params)
	}

	code, body = call(http.MethodPost, "/oauth/token", "application/x-www-form-urlencoded", url.Values{
		"grant_type": {"authorization_code"}, "code": {params.Get("code")}, "redirect_uri": {redirect},
		"client_id": {reg.ClientID}, "code_verifier": {verifier},
	}.Encode())
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if json.Unmarshal([]byte(body), &tok); code != http.StatusOK || tok.AccessToken == "" {
		t.Fatalf("token: %d %s", code, body)
	}
	tools := func() int {
		code, _ := call(http.MethodPost, "/mcp", "application/json", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
			"Authorization", "Bearer "+tok.AccessToken)
		return code
	}
	if code := tools(); code != http.StatusOK {
		t.Fatalf("tools/list: %d", code)
	}

	// Settings lists the connection; revoking it cuts the client off.
	s.open("/settings")
	revoke := `form[action^="/settings/connections/"] button`
	if n := s.count(revoke); n != 1 {
		t.Fatalf("%d connections in Settings, want 1", n)
	}
	s.tapToLoad(revoke)
	if s.count(revoke) != 0 {
		t.Error("the revoked connection is still listed")
	}
	if code := tools(); code != http.StatusUnauthorized {
		t.Errorf("tools/list after revoking: %d", code)
	}
}
