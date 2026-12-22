package oauth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// AuthRequest is a checked authorization request (RFC 6749 §4.1.1 with
// PKCE), as the consent page shows it and posts it back.
type AuthRequest struct {
	Client        Client
	RedirectURI   string
	State         string
	CodeChallenge string
	Scope         string // as requested; the user picks what is granted
	Resource      string
	// Started is when the consent page was first shown, signed
	// (StartedURL); "" on the client's own link.
	Started string
}

type Client struct {
	ID           string
	Name         string
	RedirectURIs []string
	CreatedAt    time.Time
}

// AuthError is a refused authorization request. When Redirect is false
// (unknown client, or a redirect URI it didn't register) the user is
// shown the error and never sent anywhere; otherwise it goes back to the
// client's redirect URI.
type AuthError struct {
	Code        string // RFC 6749 error code
	Description string
	Redirect    bool
}

func (e *AuthError) Error() string { return e.Code + ": " + e.Description }

// challengeRE: an S256 challenge is a base64url SHA-256, 43 characters.
var challengeRE = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

const maxState = 1024

// CheckAuthorize checks an authorization request's parameters, as they
// arrive at the consent page (GET) and come back from it (POST). An
// *AuthError says what is wrong; any other error is the database's.
func (s *Server) CheckAuthorize(ctx context.Context, v url.Values) (*AuthRequest, error) {
	for k, vals := range v {
		if len(vals) > 1 && k != "resource" {
			return nil, &AuthError{Code: "invalid_request", Description: "repeated parameter " + k}
		}
	}
	c, err := s.client(ctx, v.Get("client_id"))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &AuthError{Code: "invalid_client", Description: "unknown client"}
	}
	if err != nil {
		return nil, err
	}
	a := &AuthRequest{Client: c, RedirectURI: v.Get("redirect_uri"), State: v.Get("state")}
	if a.RedirectURI == "" && len(c.RedirectURIs) == 1 {
		a.RedirectURI = c.RedirectURIs[0]
	}
	if !s.matchRedirect(c.RedirectURIs, a.RedirectURI) {
		return nil, &AuthError{Code: "invalid_request", Description: "redirect_uri not registered for this client"}
	}
	fail := func(code, desc string) (*AuthRequest, error) {
		return a, &AuthError{Code: code, Description: desc, Redirect: true}
	}
	if len(a.State) > maxState {
		return fail("invalid_request", "state too long")
	}
	if v.Get("response_type") != "code" {
		return fail("unsupported_response_type", "only response_type=code")
	}
	if v.Get("code_challenge_method") != "S256" {
		return fail("invalid_request", "PKCE with code_challenge_method=S256 is required")
	}
	if a.CodeChallenge = v.Get("code_challenge"); !challengeRE.MatchString(a.CodeChallenge) {
		return fail("invalid_request", "invalid code_challenge")
	}
	if a.Scope = v.Get("scope"); !s.parseScope(a.Scope) {
		return fail("invalid_scope", "the scopes are "+s.app.Scopes())
	}
	if !s.checkResource(v["resource"]) {
		return fail("invalid_target", "resource must be "+s.resource)
	}
	a.Resource = s.resource
	a.Started = v.Get(startedParam)
	return a, nil
}

// startedParam is the consent page's own parameter, beside the client's:
// when the page was first shown, as Unix seconds and a signature.
const startedParam = "started"

// StartedURL is the consent page at path for a request the client just
// sent the user to, stamped with the time: from then on, reloading the
// page or going back to it finds how long it has been open.
func (s *Server) StartedURL(path string, a *AuthRequest) string {
	q := a.Fields()
	q.Set(startedParam, s.startStamp(a, s.now().Unix()))
	return path + "?" + q.Encode()
}

func (s *Server) startStamp(a *AuthRequest, unix int64) string {
	t := strconv.FormatInt(unix, 10)
	m := hmac.New(sha256.New, s.startKey)
	m.Write([]byte(a.Client.ID + "\n" + a.CodeChallenge + "\n" + t))
	return t + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// Expired reports whether the user's time to answer the request is over:
// RequestTTL since its page was first shown, or a page this run of the
// server didn't show.
func (s *Server) Expired(a *AuthRequest) bool {
	t, _, _ := strings.Cut(a.Started, ".")
	unix, err := strconv.ParseInt(t, 10, 64)
	if err != nil || !hmac.Equal([]byte(a.Started), []byte(s.startStamp(a, unix))) {
		return true
	}
	return !s.now().Before(time.Unix(unix, 0).Add(RequestTTL))
}

func (s *Server) client(ctx context.Context, id string) (Client, error) {
	c := Client{ID: id}
	if id == "" {
		return c, sql.ErrNoRows
	}
	var uris, created string
	err := s.db.QueryRowContext(ctx, `SELECT name, redirect_uris, created_at FROM oauth_clients WHERE id = ?`, id).
		Scan(&c.Name, &uris, &created)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal([]byte(uris), &c.RedirectURIs); err != nil {
		return c, fmt.Errorf("client %s: redirect_uris: %w", id, err)
	}
	c.CreatedAt = parseTS(created)
	return c, nil
}

// Fields are the request's parameters, for the consent form to post back.
func (a *AuthRequest) Fields() url.Values {
	v := url.Values{
		"response_type":         {"code"},
		"client_id":             {a.Client.ID},
		"redirect_uri":          {a.RedirectURI},
		"state":                 {a.State},
		"code_challenge":        {a.CodeChallenge},
		"code_challenge_method": {"S256"},
		"scope":                 {a.Scope},
		"resource":              {a.Resource},
	}
	if a.Started != "" {
		v.Set(startedParam, a.Started)
	}
	return v
}

// RedirectHost is the redirect URI's host, which the consent page names.
func (a *AuthRequest) RedirectHost() string {
	u, err := url.Parse(a.RedirectURI)
	if err != nil {
		return a.RedirectURI
	}
	return u.Host
}

// RedirectOrigin is the redirect URI's origin, which the consent page's
// Content-Security-Policy must allow forms to end up at.
func (a *AuthRequest) RedirectOrigin() string {
	u, err := url.Parse(a.RedirectURI)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// ErrorRedirect is where to send the browser for a refused request with
// e.Redirect set (including the user declining: access_denied).
func (s *Server) ErrorRedirect(a *AuthRequest, e *AuthError) string {
	q := url.Values{"error": {e.Code}, "iss": {s.issuer}}
	if e.Description != "" {
		q.Set("error_description", e.Description)
	}
	if a.State != "" {
		q.Set("state", a.State)
	}
	return withQuery(a.RedirectURI, q)
}

// Denied is the error for a user who declined.
var Denied = &AuthError{Code: "access_denied", Description: "the user declined", Redirect: true}

// Answer is what the user said to an authorization request.
type Answer int

const (
	Unanswered Answer = iota
	Allowed           // the client has had its code
	Declined          // the client was sent access_denied
)

// Answered says whether the user with this ID already answered this
// request: a consent page gone back to, or sent again, can't answer it a
// second time. The answer is kept as long as a spent code (codeMemory,
// until the daily prune), well past RequestTTL (Expired).
func (s *Server) Answered(ctx context.Context, userID int64, a *AuthRequest) (Answer, error) {
	var scope string
	err := s.db.QueryRowContext(ctx, `SELECT scope FROM oauth_codes WHERE client_id = ? AND code_challenge = ? AND user_id = ?`,
		a.Client.ID, a.CodeChallenge, userID).Scan(&scope)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return Unanswered, nil
	case err != nil:
		return Unanswered, err
	case scope == declinedScope:
		return Declined, nil
	}
	return Allowed, nil
}

// declinedScope marks a declined request's row in oauth_codes: it grants
// nothing, has already expired, and its code was never handed out.
const declinedScope = ""

// Decline records that the user with this ID declined a checked request,
// so the consent page gone back to can't allow it after all. ErrAnswered
// if the request was answered before.
func (s *Server) Decline(ctx context.Context, userID int64, a *AuthRequest) error {
	_, hash := s.newSecret(kindCode)
	res, err := s.db.ExecContext(ctx, `INSERT INTO oauth_codes
		(hash, client_id, user_id, redirect_uri, code_challenge, scope, resource, lifetime, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (client_id, code_challenge) DO NOTHING`,
		hash, a.Client.ID, userID, a.RedirectURI, a.CodeChallenge, declinedScope, a.Resource, string(DefaultConnection), ts(s.now()))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAnswered
	}
	s.log.Info("oauth consent declined", "user_id", userID, "client_id", a.Client.ID)
	return nil
}

// IssueCode records the consent of the user with this ID to a checked
// request, for a grant lasting l that may write if write is set, and
// returns where to send the browser: the client's redirect URI with a
// single-use code. ErrAnswered if the request was answered before.
func (s *Server) IssueCode(ctx context.Context, userID int64, a *AuthRequest, l Lifetime, write bool) (string, error) {
	code, hash := s.newSecret(kindCode)
	now := s.now()
	res, err := s.db.ExecContext(ctx, `INSERT INTO oauth_codes
		(hash, client_id, user_id, redirect_uri, code_challenge, scope, resource, lifetime, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (client_id, code_challenge) DO NOTHING`,
		hash, a.Client.ID, userID, a.RedirectURI, a.CodeChallenge, s.app.GrantScope(write), a.Resource, string(l), ts(now.Add(CodeTTL)))
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", ErrAnswered
	}
	s.log.Info("oauth consent", "user_id", userID, "client_id", a.Client.ID, "write", write)
	q := url.Values{"code": {code}, "iss": {s.issuer}}
	if a.State != "" {
		q.Set("state", a.State)
	}
	return withQuery(a.RedirectURI, q), nil
}

// withQuery adds q to u's query, keeping what u already has.
func withQuery(u string, q url.Values) string {
	p, err := url.Parse(u)
	if err != nil {
		return u
	}
	old := p.Query()
	for k, v := range q {
		old[k] = v
	}
	p.RawQuery = old.Encode()
	return p.String()
}
