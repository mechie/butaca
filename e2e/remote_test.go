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

	"github.com/chromedp/chromedp"
)

// TestRemoteMCPConnection connects a client to the remote MCP endpoint the
// way a hosted assistant does: it registers and exchanges tokens on the
// public socket, while the user consents in the browser on the app,
// picking how long the connection lasts, and later revokes it in
// Settings. Going back to the consent page after denying or allowing
// finds it answered. Then the user makes a token, which is shown once, works as a
// bearer token, and is revoked too. The client's redirect URI is a server
// on this machine, so the browser never leaves it.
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

	authorize := func(verifier string) url.Values {
		sum := sha256.Sum256([]byte(verifier))
		return url.Values{
			"response_type": {"code"}, "client_id": {reg.ClientID}, "redirect_uri": {redirect}, "state": {"e2e"},
			"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
			"resource": {mcpURL + "/mcp"},
		}
	}

	// Denying sends the client access_denied, and Back can't undo it.
	s.open("/oauth/authorize?" + authorize(strings.Repeat("e2e-denied-", 4)).Encode())
	s.tapToLoad(`button[name=decision][value=deny]`)
	mu.Lock()
	params := got
	mu.Unlock()
	if params.Get("error") != "access_denied" || params.Get("code") != "" {
		t.Fatalf("callback after denying got %v", params)
	}
	s.history("back", "/oauth/authorize")
	s.waitText("main", "You denied this connection.")
	if n := s.count(`button[name=decision]`); n != 0 {
		t.Errorf("the consent page gone back to after denying still asks (%d buttons)", n)
	}
	// A browser that keeps the page for Back (this headless Chrome
	// doesn't) brings it back as it was left, buttons and all. Sending
	// the form marks the tab, so the kept page draws itself again: here
	// the form is held back and the return from Back played.
	s.open("/oauth/authorize?" + authorize(strings.Repeat("e2e-kept-", 5)).Encode())
	step(s, "keep the page", chromedp.Evaluate[bool](`window.kept = true;
		addEventListener("submit", function (ev) { ev.preventDefault(); });
		true`))
	s.tap(`button[name=decision][value=deny]`)
	step(s, "come back to the kept page", chromedp.Evaluate[bool](`dispatchEvent(new PageTransitionEvent("pageshow", {persisted: true}))`))
	s.eventually("the kept page drawn again", func(ctx context.Context) bool {
		kept, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`window.kept === true`))
		return err == nil && !kept
	})

	verifier := strings.Repeat("e2e-verifier-", 4)
	q := authorize(verifier)
	consent := "/oauth/authorize?" + q.Encode()
	s.open(consent)
	s.wantContains("main", "Claude")
	s.tap(`input[name=lifetime][value=none] + span`)
	s.wantText(`.lifetime .until-none`, "Until you revoke it.")
	// Read only is the default; picking changes shows what they allow.
	s.wantText(`.access .access-read`, "Answers questions about your library.")
	s.tap(`input[name=access][value=write] + span`)
	s.wantText(`.access .access-write`, "Can also add works, log what you watch, read and play, and take things off the backlog. Each change is listed under this connection in Settings, with Undo.")
	s.tapToLoad(`button[name=decision][value=allow]`)
	mu.Lock()
	params = got
	mu.Unlock()
	if params.Get("state") != "e2e" || params.Get("code") == "" {
		t.Fatalf("callback got %v", params)
	}
	// Back on the consent page, there's nothing left to allow.
	s.history("back", "/oauth/authorize")
	s.waitText("main", "You already allowed this connection.")
	if n := s.count(`button[name=decision]`); n != 0 {
		t.Errorf("the consent page gone back to still asks (%d buttons)", n)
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

	// Settings lists the connection, as lasting until revoked; revoking
	// it cuts the client off, and it stays listed, as revoked, until
	// deleted.
	s.open("/settings")
	revoke := `[data-hook=connections] form[action^="/settings/connections/"] button`
	if n := s.count(revoke); n != 1 {
		t.Fatalf("%d connections in Settings, want 1", n)
	}
	s.wantContains(`[data-hook=connections]`, "Reads and changes · Seen today · no end date")
	// Its activity, empty so far.
	s.tapToLoad(`[data-hook=connections] a[href^="/settings/connections/"]`)
	s.waitText("main", "No changes yet.")
	s.history("back", "/settings")
	s.tapToLoad(revoke)
	if s.count(revoke) != 0 {
		t.Error("the revoked connection can still be revoked")
	}
	s.wantContains(`[data-hook=connections]`, "Reads and changes · Revoked ")
	if code := tools(); code != http.StatusUnauthorized {
		t.Errorf("tools/list after revoking: %d", code)
	}
	s.tapToLoad(`[data-hook=connections] a[href$="/delete"]`)
	s.tapToLoad(`[data-hook=confirm]`)
	s.wantContains(`[data-hook=connections]`, "None yet.")

	// A token, made in its sheet, is shown once with a button to copy it.
	s.tap(`a[href="/settings/tokens/new"]`)
	s.typeIn(`form[action="/settings/tokens"] input[name=name]`, "Steve laptop")
	s.tap(`form[action="/settings/tokens"] input[name=lifetime][value="30d"] + span`)
	s.tapToLoad(`form[action="/settings/tokens"] button.primary`)
	shown := s.path()
	if !strings.HasPrefix(shown, "/settings/tokens/") {
		t.Fatalf("after making a token: %s", shown)
	}
	token := s.attr(`[data-hook=token]`, "value")
	if !strings.HasPrefix(token, "butaca_p_") {
		t.Fatalf("token shown: %q", token)
	}
	if s.count(`button[data-copy]:not([hidden])`) != 1 {
		t.Error("no copy button")
	}
	// Refused the clipboard, it selects the token to copy by hand.
	step(s, "refuse the clipboard", chromedp.Evaluate[bool](`(navigator.clipboard.writeText = () => Promise.reject(new DOMException("no", "NotAllowedError")), true)`))
	s.tap(`button[data-copy]`)
	s.eventually("the message", func(context.Context) bool { return s.count(`[data-hook=toast][role=alert]`) == 1 })
	if got := step(s, "the selection", chromedp.Evaluate[string](`getSelection().toString()`)); got != token {
		t.Errorf("selected %q, want the token", got)
	}
	code, _ = call(http.MethodPost, "/mcp", "application/json", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "Authorization", "Bearer "+token)
	if code != http.StatusOK {
		t.Errorf("tools/list with the token: %d", code)
	}
	// Back goes to Settings, which tells the token apart; forward, or a
	// reload, doesn't show it again, and no second token was made.
	s.history("back", "/settings")
	s.waitText("main", "Steve laptop")
	tokens := `[data-hook=tokens] form button`
	if n := s.count(tokens); n != 1 {
		t.Errorf("%d tokens in Settings after going back, want 1", n)
	}
	s.wantContains(`[data-hook=tokens]`, "…"+token[len(token)-4:]+" · Reads · Seen today")
	s.history("forward", shown)
	s.waitText("main", "was shown once")
	if s.count(`[data-hook=token]`) != 0 {
		t.Error("the token is shown again")
	}
	s.tapToLoad(`main a[href="/settings#connections"]`)
	if n := s.count(tokens); n != 1 {
		t.Errorf("%d tokens in Settings, want 1", n)
	}
	s.tapToLoad(tokens)
	if s.count(tokens) != 0 {
		t.Error("the revoked token can still be revoked")
	}
	code, _ = call(http.MethodPost, "/mcp", "application/json", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "Authorization", "Bearer "+token)
	if code != http.StatusUnauthorized {
		t.Errorf("tools/list with the revoked token: %d", code)
	}

	// The form's Cancel leaves no form behind Back.
	s.open("/settings/tokens/new")
	s.tapToLoad(`main a[data-leave]`)
	if p := s.path(); p != "/settings" {
		t.Errorf("after cancelling: %s", p)
	}
}

// waitText waits for the page just gone to by history to show text in
// sel: its address changes before its document is there to read.
func (s *session) waitText(sel, text string) {
	s.t.Helper()
	args, _ := json.Marshal([]string{sel, text})
	s.eventually(sel+" to show "+text, func(ctx context.Context) bool {
		ok, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`(([sel, text]) => !!document.querySelector(sel)?.textContent.includes(text))(`+string(args)+`)`))
		return err == nil && ok
	})
	s.settle()
}
