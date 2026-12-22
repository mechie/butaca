package oauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"time"
)

// tokenError is an RFC 6749 §5.2 error from the token endpoint.
type tokenError struct {
	status      int
	code, desc  string
	internalErr error
}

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
		clientID, redirectURI, challenge, scope, resource, expires, lifetime string
		userID                                                               int64
		grantID                                                              sql.NullInt64
	}
	err = tx.QueryRowContext(ctx, `SELECT client_id, user_id, redirect_uri, code_challenge, scope, resource, lifetime, expires_at, grant_id
		FROM oauth_codes WHERE hash = ?`, hash).
		Scan(&c.clientID, &c.userID, &c.redirectURI, &c.challenge, &c.scope, &c.resource, &c.lifetime, &c.expires, &c.grantID)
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
	case c.expires <= ts(now), c.scope == declinedScope: // a denial has no code to give out, but check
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
	if ok, err := s.userAllowed(ctx, tx, c.userID); err != nil {
		return nil, &tokenError{internalErr: err}
	} else if !ok {
		return refuse(invalidGrant("this user is no longer allowed"))
	}
	end := Lifetime(c.lifetime).End(now)
	res, err := tx.ExecContext(ctx, `INSERT INTO oauth_grants (user_id, client_id, scope, resource, created_at, expires_at, used_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, c.userID, c.clientID, c.scope, c.resource, ts(now), ts(end), ts(now))
	if err != nil {
		return nil, &tokenError{internalErr: err}
	}
	grantID, _ := res.LastInsertId()
	if _, err := tx.ExecContext(ctx, `UPDATE oauth_codes SET grant_id = ? WHERE hash = ?`, grantID, hash); err != nil {
		return nil, &tokenError{internalErr: err}
	}
	out, err := s.issueTokens(ctx, tx, grantID, c.scope, end, now)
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
	// The grant's scope is what the user allowed, whatever is asked here.
	if !s.parseScope(form.Get("scope")) {
		return nil, &tokenError{status: http.StatusBadRequest, code: "invalid_scope", desc: "the scopes are " + s.app.Scopes()}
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
		grantID, userID             int64
		expires, scope, grantExpiry string
		grantClient, used, revoked  sql.NullString
	}
	err = tx.QueryRowContext(ctx, `SELECT t.grant_id, t.expires_at, t.used_at, g.client_id, g.user_id, g.scope,
			g.expires_at, g.revoked_at
		FROM oauth_tokens t JOIN oauth_grants g ON g.id = t.grant_id
		WHERE t.hash = ? AND t.kind = 'refresh'`, hash).
		Scan(&t.grantID, &t.expires, &t.used, &t.grantClient, &t.userID, &t.scope, &t.grantExpiry, &t.revoked)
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
	case t.grantClient.String != clientID:
		return nil, invalidGrant("refresh token issued to another client")
	case t.revoked.Valid:
		return nil, invalidGrant("the grant was revoked")
	case t.used.Valid:
		// RFC 9700 §4.14.2: a rotated-out token came back, so it leaked
		// (or the client lost the new one). End the whole grant.
		s.log.Warn("oauth refresh token reused: grant revoked", "grant_id", t.grantID, "user_id", t.userID)
		return end("reuse", invalidGrant("refresh token already used; the grant is revoked"))
	case t.expires <= ts(now) || t.grantExpiry <= ts(now):
		return nil, invalidGrant("the grant expired; connect again")
	}
	if ok, err := s.userAllowed(ctx, tx, t.userID); err != nil {
		return nil, &tokenError{internalErr: err}
	} else if !ok {
		return end("access", invalidGrant("this user is no longer allowed"))
	}
	if _, err := tx.ExecContext(ctx, `UPDATE oauth_tokens SET used_at = ? WHERE hash = ?`, ts(now), hash); err != nil {
		return nil, &tokenError{internalErr: err}
	}
	out, err := s.issueTokens(ctx, tx, t.grantID, t.scope, parseTS(t.grantExpiry), now)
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
func (s *Server) issueTokens(ctx context.Context, tx *sql.Tx, grantID int64, scope string, grantExpiry, now time.Time) (*tokenResponse, error) {
	access, accessHash := s.newSecret(kindAccess)
	refresh, refreshHash := s.newSecret(kindRefresh)
	accessExp := minTime(now.Add(AccessTTL), grantExpiry)
	refreshExp := grantExpiry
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

// userAllowed checks a user's login against the allowed ones now: a
// grant ends when its login is taken off it.
func (s *Server) userAllowed(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, userID int64) (bool, error) {
	var login string
	err := q.QueryRowContext(ctx, `SELECT auth_subject FROM users WHERE id = ?`, userID).Scan(&login)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && s.allowed(login), err
}
