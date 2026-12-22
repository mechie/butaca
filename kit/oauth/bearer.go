package oauth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
)

// Grant is a live grant behind an access token: whose data a request
// may read.
type Grant struct {
	ID       int64
	UserID   int64
	Login    string
	UserName string
	Locale   string // the user's language setting; "" = the browser's
	ClientID string // "" for a token the user made
	Write    bool   // the user allowed it to change their data
}

// Bearer token errors (RFC 6750 §3.1).
var (
	ErrNoToken      = errors.New("no bearer token")
	ErrInvalidToken = errors.New("invalid, expired or revoked token")
)

// Authenticate resolves a request's bearer token (Authorization header
// only, never the query string) to its grant. The token must be a live
// access token minted for this MCP endpoint, its grant live, and its
// user's login still allowed (if not, the grant ends).
func (s *Server) Authenticate(ctx context.Context, r *http.Request) (*Grant, error) {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
		return nil, ErrNoToken
	}
	now := ts(s.now())
	g := &Grant{}
	var expires, grantExpiry, scope, resource string
	var revoked sql.NullString
	var used string
	err := s.db.QueryRowContext(ctx, `SELECT t.expires_at, g.id, g.user_id, coalesce(g.client_id, ''), g.scope, g.resource,
			g.expires_at, g.revoked_at, coalesce(g.used_at, ''), u.auth_subject, u.display_name, coalesce(u.locale, '')
		FROM oauth_tokens t JOIN oauth_grants g ON g.id = t.grant_id JOIN users u ON u.id = g.user_id
		WHERE t.hash = ? AND t.kind = 'access'`, hashSecret(strings.TrimSpace(token))).
		Scan(&expires, &g.ID, &g.UserID, &g.ClientID, &scope, &resource, &grantExpiry, &revoked, &used, &g.Login, &g.UserName, &g.Locale)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	// The audience check: a token for another resource is no token here.
	if expires <= now || grantExpiry <= now || revoked.Valid || resource != s.resource ||
		!slices.Contains(strings.Fields(scope), s.app.ScopeRead()) {
		return nil, ErrInvalidToken
	}
	g.Write = slices.Contains(strings.Fields(scope), s.app.ScopeWrite())
	if !s.allowed(g.Login) {
		if err := revokeGrant(ctx, s.db, g.ID, "access", s.now()); err != nil {
			return nil, err
		}
		s.log.Info("oauth grant ended: login no longer allowed", "grant_id", g.ID, "user_id", g.UserID)
		return nil, ErrInvalidToken
	}
	if seen := s.now().Add(-seenEvery); used == "" || used < ts(seen) {
		if _, err := s.db.ExecContext(ctx, `UPDATE oauth_grants SET used_at = ? WHERE id = ?`, now, g.ID); err != nil {
			return nil, err
		}
	}
	return g, nil
}

// Challenge answers a request Authenticate refused: 401 with a
// WWW-Authenticate header pointing at the resource metadata, which is
// how an MCP client finds out how to sign in.
func (s *Server) Challenge(w http.ResponseWriter, err error) {
	v := `Bearer resource_metadata="` + s.ResourceMetadataURL() + `", scope="` + s.app.Scopes() + `"`
	if errors.Is(err, ErrInvalidToken) {
		v += `, error="invalid_token"`
	}
	w.Header().Set("WWW-Authenticate", v)
	writeJSON(w, http.StatusUnauthorized, oauthErr("unauthorized", "sign in through OAuth; see "+s.ResourceMetadataURL()))
}
