package oauth

import (
	"database/sql"
	"errors"
	"net/http"
)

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
	// A token the user made has no client ('' here), so no client's
	// request matches it.
	err := s.db.QueryRowContext(ctx, `SELECT t.kind, t.grant_id, coalesce(g.client_id, '') FROM oauth_tokens t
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
