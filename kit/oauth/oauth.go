// Package oauth makes an app its own OAuth 2.1 authorization server for
// the remote MCP endpoint, as MCP's authorization spec asks of HTTP
// servers: authorization code with PKCE (S256) only, Dynamic Client
// Registration limited to known or loopback redirect URIs, opaque tokens bound to the
// MCP URL (RFC 8707), rotating refresh tokens with reuse detection, and
// revocation. The design and its lifetimes are in docs/research/mcp.md.
//
// Users consent on the app's tailnet origin, where Tailscale identifies
// them (the app serves that page through Server.CheckAuthorize,
// Server.IssueCode and Server.Decline); everything else here is served
// on the public listener (kit/remote).
//
// Tokens and codes are 256-bit random strings, stored only as SHA-256
// hashes and looked up on every use, so revocation is immediate. Nothing
// here logs a token, a code or a verifier.
//
// The database has the oauth_* tables of Butaca's migrations, and a users
// table with id, auth_subject (the login), display_name and locale.
package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/db"
)

// App is the app clients are signed in to, as its tokens, client IDs and
// scopes name it. Changing its Prefix leaves tokens already made working;
// changing its Noun ends every grant.
type App struct {
	Name   string // shown by clients: "Butaca"
	Prefix string // of tokens and client IDs, so a leaked one is recognisable: "butaca"
	Noun   string // what the scopes read and write: "library" for library:read
}

// ScopeRead is the scope every grant has: reading the user's data.
func (a App) ScopeRead() string { return a.Noun + ":read" }

// ScopeWrite is the scope of a grant the user allowed to change it
// (decision "Assistants may write, when the user allows it").
func (a App) ScopeWrite() string { return a.Noun + writeSuffix }

const writeSuffix = ":write"

// Scopes is what the 401 and the metadata name: a client asks for
// exactly that, and the consent page decides.
func (a App) Scopes() string { return a.ScopeRead() + " " + a.ScopeWrite() }

// GrantScope is the scope a grant gets: reading, and writing if allowed.
func (a App) GrantScope(write bool) string {
	if write {
		return a.Scopes()
	}
	return a.ScopeRead()
}

// canWrite reports whether a stored scope allows writing, whatever the
// app's noun: Grants knows only the database.
func canWrite(scope string) bool {
	return slices.ContainsFunc(strings.Fields(scope), func(f string) bool { return strings.HasSuffix(f, writeSuffix) })
}

var appWord = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

func (a App) check() error {
	if a.Name == "" || !appWord.MatchString(a.Prefix) || !appWord.MatchString(a.Noun) {
		return fmt.Errorf("app %+v: want a name, and a prefix and noun of lowercase letters and digits", a)
	}
	return nil
}

// Lifetimes; see the table in docs/research/mcp.md.
const (
	CodeTTL = 60 * time.Second
	// RequestTTL is how long the user has to answer the consent page,
	// from when it was first shown.
	RequestTTL = 10 * time.Minute
	AccessTTL  = time.Hour
	// A spent or expired code is kept this long, so going back to the
	// consent page finds the request answered.
	codeMemory = 24 * time.Hour
	// A rotated-out refresh token is kept this long to catch its reuse.
	spentRefreshMemory = 30 * 24 * time.Hour
	// A grant's last-seen time is written at most this often.
	seenEvery = time.Minute

	maxClients      = 100            // registered clients at once
	unusedClientTTL = 24 * time.Hour // a client with no grant is pruned after this
)

var (
	// ErrNotFound: no such grant for this user (or no longer live).
	ErrNotFound = errors.New("not found")
	// ErrAnswered: the user already allowed or declined this
	// authorization request.
	ErrAnswered = errors.New("authorization request already answered")
)

// Config is what the authorization server needs.
type Config struct {
	App App
	DB  *sql.DB // read-write
	// Issuer is the public origin of the MCP listener, e.g.
	// https://butaca-mcp.example.ts.net. The MCP endpoint is Issuer/mcp.
	Issuer string
	// AppURL is the app's tailnet origin, e.g. https://butaca.example.ts.net,
	// where users consent (AppURL/oauth/authorize).
	AppURL string
	// RedirectURIs are the only redirect URIs a client may register.
	RedirectURIs []string
	// AllowedLogins are the logins that may use the app: a grant ends once its
	// login is no longer among them.
	AllowedLogins []string
	Now           func() time.Time // nil: time.Now
	Log           *slog.Logger
}

// Server is the authorization server. Its methods are safe for
// concurrent use.
type Server struct {
	app          App
	db           *sql.DB
	issuer       string
	appURL       string
	resource     string
	redirectURIs map[string]bool
	logins       map[string]bool
	now          func() time.Time
	log          *slog.Logger
	// startKey signs when a consent page was first shown (StartedURL); a
	// new one each run, so a restart ends the requests under way.
	startKey []byte
}

func New(cfg Config) (*Server, error) {
	if err := cfg.App.check(); err != nil {
		return nil, err
	}
	issuer, err := origin("issuer", cfg.Issuer)
	if err != nil {
		return nil, err
	}
	app, err := origin("app URL", cfg.AppURL)
	if err != nil {
		return nil, err
	}
	if issuer == app {
		return nil, errors.New("the MCP URL and the app URL must be different hosts: the app's must never be public")
	}
	s := &Server{
		app: cfg.App, db: cfg.DB, issuer: issuer, appURL: app, resource: issuer + "/mcp",
		redirectURIs: map[string]bool{}, logins: loginSet(cfg.AllowedLogins), startKey: make([]byte, 32),
		now: cfg.Now, log: cfg.Log,
	}
	rand.Read(s.startKey) // never fails
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	for _, u := range cfg.RedirectURIs {
		p, err := url.Parse(u)
		if err != nil || !p.IsAbs() || p.Fragment != "" || p.Host == "" {
			return nil, fmt.Errorf("redirect URI %q: want an absolute URL without a fragment", u)
		}
		s.redirectURIs[u] = true
	}
	if len(s.redirectURIs) == 0 {
		return nil, errors.New("no redirect URIs allowed")
	}
	return s, nil
}

// origin checks that u is an https origin (no path, query or fragment)
// and returns it without a trailing slash.
func origin(what, u string) (string, error) {
	p, err := url.Parse(strings.TrimSuffix(u, "/"))
	if err != nil || p.Scheme != "https" || p.Host == "" || p.User != nil ||
		(p.Path != "" && p.Path != "/") || p.RawQuery != "" || p.Fragment != "" {
		return "", fmt.Errorf("%s %q: want https://host with no path", what, u)
	}
	return "https://" + strings.ToLower(p.Host), nil
}

func loginSet(logins []string) map[string]bool {
	m := map[string]bool{}
	for _, l := range logins {
		if l = strings.ToLower(strings.TrimSpace(l)); l != "" {
			m[l] = true
		}
	}
	return m
}

// Issuer is the authorization server's identifier, the public origin.
func (s *Server) Issuer() string { return s.issuer }

// Resource is the MCP endpoint's URL, the audience of every token.
func (s *Server) Resource() string { return s.resource }

// ResourceMetadataURL is where the protected resource metadata is.
func (s *Server) ResourceMetadataURL() string {
	return s.issuer + "/.well-known/oauth-protected-resource/mcp"
}

// allowed reports whether login may still use the app.
func (s *Server) allowed(login string) bool {
	return s.logins[strings.ToLower(strings.TrimSpace(login))]
}

func ts(t time.Time) string { return db.Time(t) }

func parseTS(s string) time.Time {
	t, _ := time.Parse(db.TimeLayout, s)
	return t
}

// newSecret returns a 256-bit random token with a prefix naming the
// app and its kind (so a leaked one is recognisable), and the hash it is
// stored under.
func (s *Server) newSecret(kind string) (token, hash string) {
	b := make([]byte, 32)
	rand.Read(b) // never fails
	token = s.app.Prefix + kind + base64.RawURLEncoding.EncodeToString(b)
	return token, hashSecret(token)
}

// hashSecret is what a token or code is stored and looked up under. A
// lookup by hash leaks nothing useful through timing: the hash of a
// guess says nothing about the stored one.
func hashSecret(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

const (
	kindCode    = "_c_"
	kindAccess  = "_a_"
	kindRefresh = "_r_"
	kindToken   = "_p_" // a token a user made (personal)
	kindClient  = "-client-"
)

// allowedRedirect reports whether a client may register u: one of the
// configured URIs, or a native app's loopback redirect.
func (s *Server) allowedRedirect(u string) bool {
	_, ok := loopback(u)
	return ok || s.redirectURIs[u]
}

// matchRedirect reports whether u is one of a client's registered
// redirect URIs: exactly, or for loopback ones on any port (RFC 8252
// §7.3), since native apps listen wherever they can.
func (s *Server) matchRedirect(registered []string, u string) bool {
	if slices.Contains(registered, u) {
		return s.allowedRedirect(u)
	}
	want, ok := loopback(u)
	if !ok {
		return false
	}
	return slices.ContainsFunc(registered, func(r string) bool {
		got, ok := loopback(r)
		return ok && got.Hostname() == want.Hostname() && got.Path == want.Path && got.RawQuery == want.RawQuery
	})
}

// loopback parses u if it's a loopback redirect: plain http to this
// device, whose code reaches only the device the user consented on.
func loopback(u string) (*url.URL, bool) {
	p, err := url.Parse(u)
	if err != nil || p.Scheme != "http" || p.User != nil || p.Fragment != "" || p.Opaque != "" {
		return nil, false
	}
	switch p.Hostname() {
	case "127.0.0.1", "::1", "localhost":
		return p, true
	}
	return nil, false
}

// parseScope checks a requested scope: the app's two (App.Scopes),
// plus offline_access, which some clients add to ask for refresh tokens
// (always issued here). What is granted is the user's choice on the
// consent page, whatever was asked.
func (s *Server) parseScope(scope string) bool {
	for f := range strings.FieldsSeq(scope) {
		if f != s.app.ScopeRead() && f != s.app.ScopeWrite() && f != "offline_access" {
			return false
		}
	}
	return true
}

// checkResource checks RFC 8707 resource parameters: each must name the
// MCP endpoint. None means the MCP endpoint, the only resource here.
func (s *Server) checkResource(values []string) bool {
	for _, v := range values {
		p, err := url.Parse(v)
		if err != nil || p.Scheme != "https" || p.User != nil || p.RawQuery != "" || p.Fragment != "" ||
			"https://"+strings.ToLower(p.Host)+strings.TrimSuffix(p.EscapedPath(), "/") != s.resource {
			return false
		}
	}
	return true
}

// revokeGrant ends a grant unless it already ended.
func revokeGrant(ctx context.Context, q execer, id int64, by string, now time.Time) error {
	_, err := q.ExecContext(ctx, `UPDATE oauth_grants SET revoked_at = ?, revoked_by = ? WHERE id = ? AND revoked_at IS NULL`,
		ts(now), by, id)
	return err
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}
