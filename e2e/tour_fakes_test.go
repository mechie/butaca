package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

// The tour runs with providers, Steam and remote MCP configured against
// fakes on this machine, so their pages show what they were designed to
// show rather than their failures.

// tourTMDB answers searches with a page of invented films (one of them
// the demo's, so a result is in the library) and more to fetch; a search
// for slowQuery hangs, so its page shows the provider still searching.
// Anything else, the background refreshes' fetches, is refused as TMDB
// refuses a request: at once, leaving the demo's works as they are. (A
// server error would be retried for half a minute, holding up the jobs
// queued behind it, the Steam sync among them.)
func tourTMDB(t *testing.T) string {
	t.Helper()
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/search/") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"success":false,"status_code":7,"status_message":"Invalid API key: You must be granted a valid key."}`)
			return
		}
		q := r.URL.Query().Get("query")
		if strings.EqualFold(q, slowQuery) {
			select {
			case <-done:
			case <-r.Context().Done():
			}
			return
		}
		results := []string{`{"id":910001,"title":"The Lighthouse Keeper","release_date":"2019-05-03","poster_path":null,
			"overview":"A keeper and his daughter wait out a winter on a rock in the North Sea."}`}
		for i, title := range []string{"Lighthouse at the End of the Pier", "The Lighthouse Shift", "Keeper of Small Lights",
			"Lighthouse", "Signals from the Lighthouse", "A Lighthouse in Winter", "The Last Lighthouse Keeper"} {
			results = append(results, fmt.Sprintf(`{"id":%d,"title":%q,"original_title":%q,"release_date":"%d-0%d-1%d","poster_path":null,
				"overview":"An invented film for the tour."}`, 980001+i, title, title, 1990+5*i, 1+i, i))
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"page":1,"total_pages":1,"total_results":%d,"results":[%s]}`, len(results), strings.Join(results, ","))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(done) }) // before Close, which waits for the hung search
	return srv.URL
}

// slowQuery is the search tourTMDB never answers.
const slowQuery = "Slow Boat"

// tourSteam answers every sync with an empty library: the demo's games
// stay as they are, and the sync shows as done.
func tourSteam(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"response":{"game_count":0,"games":[]}}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// tourWikidata knows nothing about the demo's invented works, as
// Wikidata wouldn't. (A closed port would be retried for half a minute
// per query, holding up the jobs queued behind it.)
func tourWikidata(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/sparql-results+json")
		io.WriteString(w, `{"head":{"vars":[]},"results":{"bindings":[]}}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// assistant is a remote MCP client, as a hosted assistant connects: registered on the
// app's public socket, with a redirect URI on this machine.
type assistant struct {
	public   *http.Client
	redirect string
	codes    chan url.Values
}

// tourMCP turns remote MCP on for login and returns the app's
// environment for it and the client that will connect.
func tourMCP(t *testing.T) (*assistant, []string) {
	t.Helper()
	c := &assistant{codes: make(chan url.Values, 1)}
	callback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case c.codes <- r.URL.Query():
		default:
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, "<!doctype html><title>connected</title><h1>connected</h1>")
	}))
	t.Cleanup(callback.Close)
	c.redirect = callback.URL + "/cb"
	sock := filepath.Join(t.TempDir(), "mcp.sock")
	c.public = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", sock)
	}}}
	return c, []string{
		"BUTACA_MCP_ADDR=unix:" + sock,
		"BUTACA_MCP_URL=" + tourMCPURL,
		"BUTACA_APP_URL=https://butaca.example.ts.net",
		"BUTACA_MCP_LOGINS=" + login,
		"BUTACA_MCP_REDIRECT_URIS=" + c.redirect,
	}
}

const tourMCPURL = "https://butaca-mcp.example.ts.net"

func (c *assistant) post(t *testing.T, path, contentType, body string) string {
	t.Helper()
	res, err := c.public.Post("http://mcp"+path, contentType, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode >= 300 {
		t.Fatalf("%s: HTTP %d %s", path, res.StatusCode, b)
	}
	return string(b)
}

// authorize registers the client and returns the consent page's path,
// and the verifier that exchanges its code.
func (c *assistant) authorize(t *testing.T) (path, verifier string) {
	t.Helper()
	var reg struct {
		ClientID string `json:"client_id"`
	}
	body := c.post(t, "/oauth/register", "application/json", `{"redirect_uris":["`+c.redirect+`"],"client_name":"Claude"}`)
	if err := json.Unmarshal([]byte(body), &reg); err != nil {
		t.Fatal(err)
	}
	verifier = strings.Repeat("tour-verifier-", 4)
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"response_type": {"code"}, "client_id": {reg.ClientID}, "redirect_uri": {c.redirect}, "state": {"tour"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
		"resource": {tourMCPURL + "/mcp"},
	}
	return "/oauth/authorize?" + q.Encode(), verifier
}

// exchange trades the code the consent sent for tokens: the grant
// Settings lists as a connection.
func (c *assistant) exchange(t *testing.T, authorize, verifier string) {
	t.Helper()
	var got url.Values
	select {
	case got = <-c.codes:
	default:
		t.Fatal("the consent sent no code")
	}
	u, _ := url.Parse(authorize)
	c.post(t, "/oauth/token", "application/x-www-form-urlencoded", url.Values{
		"grant_type": {"authorization_code"}, "code": {got.Get("code")}, "redirect_uri": {c.redirect},
		"client_id": {u.Query().Get("client_id")}, "code_verifier": {verifier},
	}.Encode())
}
