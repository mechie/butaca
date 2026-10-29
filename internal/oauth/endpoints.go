package oauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// maxForm bounds the body of a token, revocation or registration request.
const maxForm = 16 << 10

// HandleServerMetadata serves RFC 8414 authorization server metadata at
// /.well-known/oauth-authorization-server. Only DCR is offered for
// registration: advertising Client ID Metadata Documents would have the
// server fetch URLs a client names.
func (s *Server) HandleServerMetadata(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         s.issuer,
		"authorization_endpoint":                         s.appURL + "/oauth/authorize",
		"token_endpoint":                                 s.issuer + "/oauth/token",
		"registration_endpoint":                          s.issuer + "/oauth/register",
		"revocation_endpoint":                            s.issuer + "/oauth/revoke",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"revocation_endpoint_auth_methods_supported":     []string{"none"},
		"scopes_supported":                               []string{Scope},
		"authorization_response_iss_parameter_supported": true,
	})
}

// HandleResourceMetadata serves RFC 9728 protected resource metadata for
// the MCP endpoint.
func (s *Server) HandleResourceMetadata(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 s.resource,
		"authorization_servers":    []string{s.issuer},
		"scopes_supported":         []string{Scope},
		"bearer_methods_supported": []string{"header"},
		"resource_name":            "Butaca",
	})
}

// HandleRegister is Dynamic Client Registration (RFC 7591). Clients are
// public (no secret) and may register only redirect URIs on the allowed
// list; at most maxClients exist at once.
func (s *Server) HandleRegister(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		writeJSON(w, http.StatusBadRequest, oauthErr("invalid_client_metadata", "want Content-Type: application/json"))
		return
	}
	var m struct {
		RedirectURIs  []string `json:"redirect_uris"`
		ClientName    string   `json:"client_name"`
		GrantTypes    []string `json:"grant_types"`
		ResponseTypes []string `json:"response_types"`
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxForm))
	if err != nil || json.Unmarshal(body, &m) != nil {
		writeJSON(w, http.StatusBadRequest, oauthErr("invalid_client_metadata", "unreadable JSON body"))
		return
	}
	if len(m.RedirectURIs) == 0 || len(m.RedirectURIs) > 5 {
		writeJSON(w, http.StatusBadRequest, oauthErr("invalid_redirect_uri", "redirect_uris: one to five"))
		return
	}
	for _, u := range m.RedirectURIs {
		if !s.redirectURIs[u] {
			writeJSON(w, http.StatusBadRequest, oauthErr("invalid_redirect_uri", "this server accepts only known clients' redirect URIs"))
			return
		}
	}
	for _, g := range m.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			writeJSON(w, http.StatusBadRequest, oauthErr("invalid_client_metadata", "grant_types: authorization_code and refresh_token only"))
			return
		}
	}
	for _, t := range m.ResponseTypes {
		if t != "code" {
			writeJSON(w, http.StatusBadRequest, oauthErr("invalid_client_metadata", "response_types: code only"))
			return
		}
	}
	name := cleanName(m.ClientName)
	ctx := r.Context()
	now := s.now()
	if _, err := s.Prune(ctx); err != nil {
		s.serverError(w, "oauth register: prune", err)
		return
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM oauth_clients`).Scan(&n); err != nil {
		s.serverError(w, "oauth register", err)
		return
	}
	if n >= maxClients {
		s.log.Warn("oauth register refused: too many clients", "clients", n)
		writeJSON(w, http.StatusServiceUnavailable, oauthErr("temporarily_unavailable", "too many registered clients"))
		return
	}
	id, _ := newSecret("butaca-client-")
	id = id[:len("butaca-client-")+22] // 132 bits: an identifier, not a secret
	uris, _ := json.Marshal(m.RedirectURIs)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO oauth_clients (id, name, redirect_uris, created_at) VALUES (?, ?, ?, ?)`,
		id, name, string(uris), ts(now)); err != nil {
		s.serverError(w, "oauth register", err)
		return
	}
	s.log.Info("oauth client registered", "client_id", id, "name", name)
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  id,
		"client_id_issued_at":        now.Unix(),
		"client_name":                name,
		"redirect_uris":              m.RedirectURIs,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
		"scope":                      Scope,
	})
}

// cleanName keeps a client's name printable and short; it is shown on
// the consent page (escaped there like any text).
func cleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80])
	}
	if s == "" {
		s = "MCP client"
	}
	return s
}

// tokenError is an RFC 6749 §5.2 error from the token endpoint.
type tokenError struct {
	status      int
	code, desc  string
	internalErr error
}

func (e *tokenError) Error() string { return e.code + ": " + e.desc }

func invalidGrant(desc string) *tokenError {
	return &tokenError{status: http.StatusBadRequest, code: "invalid_grant", desc: desc}
}

func invalidRequest(desc string) *tokenError {
	return &tokenError{status: http.StatusBadRequest, code: "invalid_request", desc: desc}
}

// tokenResponse is a successful token response (RFC 6749 §5.1).
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
}

// HandleToken is the token endpoint: authorization_code (with PKCE) and
// refresh_token grants, for public clients.
func (s *Server) HandleToken(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	form, clientID, terr := s.tokenForm(w, r)
	var res *tokenResponse
	if terr == nil {
		switch form.Get("grant_type") {
		case "authorization_code":
			res, terr = s.exchangeCode(r.Context(), clientID, form)
		case "refresh_token":
			res, terr = s.refresh(r.Context(), clientID, form)
		case "":
			terr = invalidRequest("grant_type is required")
		default:
			terr = &tokenError{status: http.StatusBadRequest, code: "unsupported_grant_type", desc: "authorization_code or refresh_token"}
		}
	}
	if terr != nil {
		if terr.internalErr != nil {
			s.serverError(w, "oauth token", terr.internalErr)
			return
		}
		writeJSON(w, terr.status, oauthErr(terr.code, terr.desc))
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// tokenForm reads a token or revocation request: a form body with each
// parameter once, and the client's ID from client_id or HTTP Basic.
func (s *Server) tokenForm(w http.ResponseWriter, r *http.Request) (url.Values, string, *tokenError) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/x-www-form-urlencoded" {
		return nil, "", invalidRequest("want Content-Type: application/x-www-form-urlencoded")
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxForm))
	if err != nil {
		return nil, "", invalidRequest("body too large")
	}
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, "", invalidRequest("unreadable form")
	}
	for k, v := range form {
		if len(v) > 1 && k != "resource" {
			return nil, "", invalidRequest("repeated parameter " + k)
		}
	}
	clientID := form.Get("client_id")
	if user, _, ok := r.BasicAuth(); ok {
		if u, err := url.QueryUnescape(user); err == nil {
			user = u
		}
		if clientID != "" && clientID != user {
			return nil, "", invalidRequest("client_id differs from the Authorization header")
		}
		clientID = user
	}
	if clientID == "" {
		return nil, "", &tokenError{status: http.StatusUnauthorized, code: "invalid_client", desc: "client_id is required"}
	}
	return form, clientID, nil
}

// verifierRE is RFC 7636's code_verifier.
var verifierRE = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

// pkceOK reports whether verifier hashes to challenge (S256), comparing
// in constant time.
func pkceOK(verifier, challenge string) bool {
	if !verifierRE.MatchString(verifier) {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	got := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(challenge)) == 1
}

func (s *Server) exchangeCode(ctx context.Context, clientID string, form url.Values) (*tokenResponse, *tokenError) {
	code := form.Get("code")
	if code == "" {
		return nil, invalidRequest("code is required")
	}
	now := s.now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, &tokenError{internalErr: err}
	}
	defer tx.Rollback()
	hash := hashSecret(code)
	var c struct {
		clientID, redirectURI, challenge, scope, resource, expires string
		userID                                                     int64
		grantID                                                    sql.NullInt64
	}
	err = tx.QueryRowContext(ctx, `SELECT client_id, user_id, redirect_uri, code_challenge, scope, resource, expires_at, grant_id
		FROM oauth_codes WHERE hash = ?`, hash).
		Scan(&c.clientID, &c.userID, &c.redirectURI, &c.challenge, &c.scope, &c.resource, &c.expires, &c.grantID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, invalidGrant("unknown or expired code")
	}
	if err != nil {
		return nil, &tokenError{internalErr: err}
	}
	// From here on the code is spent, whatever happens.
	refuse := func(e *tokenError) (*tokenResponse, *tokenError) {
		if _, err := tx.ExecContext(ctx, `UPDATE oauth_codes SET expires_at = min(expires_at, ?) WHERE hash = ?`, ts(now), hash); err != nil {
			return nil, &tokenError{internalErr: err}
		}
		if err := tx.Commit(); err != nil {
			return nil, &tokenError{internalErr: err}
		}
		return nil, e
	}
	if c.grantID.Valid {
		// Used twice: someone else may hold it. End what it granted.
		if err := revokeGrant(ctx, tx, c.grantID.Int64, "reuse", now); err != nil {
			return nil, &tokenError{internalErr: err}
		}
		s.log.Warn("oauth code reused: grant revoked", "grant_id", c.grantID.Int64, "client_id", clientID)
		return refuse(invalidGrant("code already used"))
	}
	switch {
	case c.expires <= ts(now):
		return refuse(invalidGrant("unknown or expired code"))
	case c.clientID != clientID:
		return refuse(invalidGrant("code issued to another client"))
	case form.Get("redirect_uri") != c.redirectURI:
		return refuse(invalidGrant("redirect_uri differs from the authorization request"))
	case !pkceOK(form.Get("code_verifier"), c.challenge):
		return refuse(invalidGrant("code_verifier does not match"))
	case !s.checkResource(form["resource"]):
		return refuse(&tokenError{status: http.StatusBadRequest, code: "invalid_target", desc: "resource must be " + s.resource})
	}
	if ok, err := s.userHasAccess(ctx, tx, c.userID); err != nil {
		return nil, &tokenError{internalErr: err}
	} else if !ok {
		return refuse(invalidGrant("remote access is off for this user"))
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO oauth_grants (user_id, client_id, scope, resource, created_at, expires_at, used_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, c.userID, c.clientID, c.scope, c.resource, ts(now), ts(now.Add(GrantTTL)), ts(now))
	if err != nil {
		return nil, &tokenError{internalErr: err}
	}
	grantID, _ := res.LastInsertId()
	if _, err := tx.ExecContext(ctx, `UPDATE oauth_codes SET grant_id = ? WHERE hash = ?`, grantID, hash); err != nil {
		return nil, &tokenError{internalErr: err}
	}
	out, err := issueTokens(ctx, tx, grantID, c.scope, now.Add(GrantTTL), now)
	if err != nil {
		return nil, &tokenError{internalErr: err}
	}
	if err := tx.Commit(); err != nil {
		return nil, &tokenError{internalErr: err}
	}
	s.log.Info("oauth grant created", "grant_id", grantID, "user_id", c.userID, "client_id", c.clientID)
	return out, nil
}

func (s *Server) refresh(ctx context.Context, clientID string, form url.Values) (*tokenResponse, *tokenError) {
	token := form.Get("refresh_token")
	if token == "" {
		return nil, invalidRequest("refresh_token is required")
	}
	if _, ok := parseScope(form.Get("scope")); !ok {
		return nil, &tokenError{status: http.StatusBadRequest, code: "invalid_scope", desc: "the only scope is " + Scope}
	}
	if !s.checkResource(form["resource"]) {
		return nil, &tokenError{status: http.StatusBadRequest, code: "invalid_target", desc: "resource must be " + s.resource}
	}
	now := s.now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, &tokenError{internalErr: err}
	}
	defer tx.Rollback()
	hash := hashSecret(token)
	var t struct {
		grantID, userID                          int64
		expires, grantClient, scope, grantExpiry string
		grantUsed                                string
		used, revoked                            sql.NullString
	}
	err = tx.QueryRowContext(ctx, `SELECT t.grant_id, t.expires_at, t.used_at, g.client_id, g.user_id, g.scope,
			g.expires_at, g.used_at, g.revoked_at
		FROM oauth_tokens t JOIN oauth_grants g ON g.id = t.grant_id
		WHERE t.hash = ? AND t.kind = 'refresh'`, hash).
		Scan(&t.grantID, &t.expires, &t.used, &t.grantClient, &t.userID, &t.scope, &t.grantExpiry, &t.grantUsed, &t.revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, invalidGrant("unknown or expired refresh token")
	}
	if err != nil {
		return nil, &tokenError{internalErr: err}
	}
	end := func(by string, e *tokenError) (*tokenResponse, *tokenError) {
		if err := revokeGrant(ctx, tx, t.grantID, by, now); err != nil {
			return nil, &tokenError{internalErr: err}
		}
		if err := tx.Commit(); err != nil {
			return nil, &tokenError{internalErr: err}
		}
		return nil, e
	}
	switch {
	case t.grantClient != clientID:
		return nil, invalidGrant("refresh token issued to another client")
	case t.revoked.Valid:
		return nil, invalidGrant("the grant was revoked")
	case t.used.Valid:
		// RFC 9700 §4.14.2: a rotated-out token came back, so it leaked
		// (or the client lost the new one). End the whole grant.
		s.log.Warn("oauth refresh token reused: grant revoked", "grant_id", t.grantID, "user_id", t.userID)
		return end("reuse", invalidGrant("refresh token already used; the grant is revoked"))
	case t.expires <= ts(now), t.grantExpiry <= ts(now), parseTS(t.grantUsed).Add(IdleLimit).Before(now):
		return nil, invalidGrant("the grant expired; connect again")
	}
	if ok, err := s.userHasAccess(ctx, tx, t.userID); err != nil {
		return nil, &tokenError{internalErr: err}
	} else if !ok {
		return end("access", invalidGrant("remote access is off for this user"))
	}
	if _, err := tx.ExecContext(ctx, `UPDATE oauth_tokens SET used_at = ? WHERE hash = ?`, ts(now), hash); err != nil {
		return nil, &tokenError{internalErr: err}
	}
	out, err := issueTokens(ctx, tx, t.grantID, t.scope, parseTS(t.grantExpiry), now)
	if err != nil {
		return nil, &tokenError{internalErr: err}
	}
	if err := tx.Commit(); err != nil {
		return nil, &tokenError{internalErr: err}
	}
	return out, nil
}

// issueTokens stores a new access and refresh token for a grant, neither
// outliving it, and marks the grant used.
func issueTokens(ctx context.Context, tx *sql.Tx, grantID int64, scope string, grantExpiry, now time.Time) (*tokenResponse, error) {
	access, accessHash := newSecret(prefixAccess)
	refresh, refreshHash := newSecret(prefixRefresh)
	accessExp := minTime(now.Add(AccessTTL), grantExpiry)
	refreshExp := minTime(now.Add(IdleLimit), grantExpiry)
	if _, err := tx.ExecContext(ctx, `INSERT INTO oauth_tokens (hash, grant_id, kind, expires_at) VALUES (?, ?, 'access', ?), (?, ?, 'refresh', ?)`,
		accessHash, grantID, ts(accessExp), refreshHash, grantID, ts(refreshExp)); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE oauth_grants SET used_at = ? WHERE id = ?`, ts(now), grantID); err != nil {
		return nil, err
	}
	return &tokenResponse{
		AccessToken: access, TokenType: "Bearer", RefreshToken: refresh, Scope: scope,
		ExpiresIn: int64(accessExp.Sub(now) / time.Second),
	}, nil
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// userHasAccess checks a user's login against the access lists now: a
// grant ends when its login loses remote access.
func (s *Server) userHasAccess(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, userID int64) (bool, error) {
	var login string
	err := q.QueryRowContext(ctx, `SELECT auth_subject FROM users WHERE id = ?`, userID).Scan(&login)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && s.HasAccess(login), err
}

// HandleRevoke is token revocation (RFC 7009). Revoking a refresh token
// ends its grant; revoking an access token ends that token. The answer
// is 200 whether or not the token was known.
func (s *Server) HandleRevoke(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	form, clientID, terr := s.tokenForm(w, r)
	if terr != nil {
		writeJSON(w, terr.status, oauthErr(terr.code, terr.desc))
		return
	}
	token := form.Get("token")
	if token == "" {
		writeJSON(w, http.StatusBadRequest, oauthErr("invalid_request", "token is required"))
		return
	}
	ctx := r.Context()
	hash := hashSecret(token)
	var kind, client string
	var grantID int64
	err := s.db.QueryRowContext(ctx, `SELECT t.kind, t.grant_id, g.client_id FROM oauth_tokens t
		JOIN oauth_grants g ON g.id = t.grant_id WHERE t.hash = ?`, hash).Scan(&kind, &grantID, &client)
	switch {
	case errors.Is(err, sql.ErrNoRows) || (err == nil && client != clientID):
		// Unknown, or another client's: nothing to do, and nothing to say.
	case err != nil:
		s.serverError(w, "oauth revoke", err)
		return
	case kind == "refresh":
		err = revokeGrant(ctx, s.db, grantID, "client", s.now())
	default:
		_, err = s.db.ExecContext(ctx, `UPDATE oauth_tokens SET expires_at = min(expires_at, ?) WHERE hash = ?`, ts(s.now()), hash)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.serverError(w, "oauth revoke", err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// Grant is a live grant behind an access token: whose library a request
// may read.
type Grant struct {
	ID       int64
	UserID   int64
	Login    string
	UserName string
	Locale   string // the user's language setting; "" = the browser's
	ClientID string
}

// Bearer token errors (RFC 6750 §3.1).
var (
	ErrNoToken      = errors.New("no bearer token")
	ErrInvalidToken = errors.New("invalid, expired or revoked token")
)

// Authenticate resolves a request's bearer token (Authorization header
// only, never the query string) to its grant. The token must be a live
// access token minted for this MCP endpoint, its grant live, and its
// user's login still allowed remote access (if not, the grant ends).
func (s *Server) Authenticate(ctx context.Context, r *http.Request) (*Grant, error) {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
		return nil, ErrNoToken
	}
	now := ts(s.now())
	g := &Grant{}
	var expires, grantExpiry, scope, resource string
	var revoked sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT t.expires_at, g.id, g.user_id, g.client_id, g.scope, g.resource,
			g.expires_at, g.revoked_at, u.auth_subject, u.display_name, coalesce(u.locale, '')
		FROM oauth_tokens t JOIN oauth_grants g ON g.id = t.grant_id JOIN users u ON u.id = g.user_id
		WHERE t.hash = ? AND t.kind = 'access'`, hashSecret(strings.TrimSpace(token))).
		Scan(&expires, &g.ID, &g.UserID, &g.ClientID, &scope, &resource, &grantExpiry, &revoked, &g.Login, &g.UserName, &g.Locale)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	// The audience check: a token for another resource is no token here.
	if expires <= now || grantExpiry <= now || revoked.Valid || resource != s.resource ||
		!slices.Contains(strings.Fields(scope), Scope) {
		return nil, ErrInvalidToken
	}
	if !s.HasAccess(g.Login) {
		if err := revokeGrant(ctx, s.db, g.ID, "access", s.now()); err != nil {
			return nil, err
		}
		s.log.Info("oauth grant ended: login lost remote access", "grant_id", g.ID, "user_id", g.UserID)
		return nil, ErrInvalidToken
	}
	return g, nil
}

// Challenge answers a request Authenticate refused: 401 with a
// WWW-Authenticate header pointing at the resource metadata, which is
// how an MCP client finds out how to sign in.
func (s *Server) Challenge(w http.ResponseWriter, err error) {
	v := `Bearer resource_metadata="` + s.ResourceMetadataURL() + `", scope="` + Scope + `"`
	if errors.Is(err, ErrInvalidToken) {
		v += `, error="invalid_token"`
	}
	w.Header().Set("WWW-Authenticate", v)
	writeJSON(w, http.StatusUnauthorized, oauthErr("unauthorized", "sign in through OAuth; see "+s.ResourceMetadataURL()))
}

func oauthErr(code, desc string) map[string]string {
	return map[string]string{"error": code, "error_description": desc}
}

func noStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(append(b, '\n'))
}

func (s *Server) serverError(w http.ResponseWriter, what string, err error) {
	s.log.Error(what, "err", err)
	writeJSON(w, http.StatusInternalServerError, oauthErr("server_error", "internal error"))
}
